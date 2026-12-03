package server

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDirectoryEmployeeUpsertPreservesLockedFields(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	oldTime := time.Now().UTC().Add(-time.Hour)
	row := DirectoryEmployee{
		ID: "directory-existing", Source: directorySourceFeishu, ExternalID: "union-1",
		Name: "Old Name", Username: "locked-user", Email: "locked@example.test",
		InitialPassword: "locked-password", ProjectID: "locked-project", AdminUserID: "admin-1",
		AssignedAt: &oldTime, LastSeenAt: oldTime,
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	snapshot := feishuSnapshot{
		Departments: map[string]feishuDepartment{"0": {ID: "0", Name: "root"}},
		Employees: map[string]feishuEmployeeSnapshot{"union-1": {
			User: feishuUser{OpenID: "open-1", UserID: "user-1", UnionID: "union-1", Name: "李明", Status: feishuUserStatus{Activated: true}},
		}},
	}
	if err := store.upsertDirectorySnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	var got DirectoryEmployee
	if err := db.First(&got, "source = ? AND external_id = ?", directorySourceFeishu, "union-1").Error; err != nil {
		t.Fatal(err)
	}
	if got.Name != "李明" || got.PinyinFull != "liming" || got.Initials != "lm" || got.Username != row.Username || got.Email != row.Email || got.InitialPassword != row.InitialPassword || got.ProjectID != row.ProjectID || got.AdminUserID != row.AdminUserID || got.AssignedAt == nil || !got.AssignedAt.Equal(oldTime) {
		t.Fatalf("upsert changed locked or searchable values: %+v", got)
	}
	var count int64
	if err := db.Model(&DirectoryEmployee{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("row count = %d, error = %v", count, err)
	}
	var indexCount int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN (?, ?)", "idx_directory_source_external", "idx_directory_admin_user").Scan(&indexCount).Error; err != nil || indexCount != 2 {
		t.Fatalf("directory indexes = %d, error = %v", indexCount, err)
	}
	lastSeen, updatedAt := got.LastSeenAt, got.UpdatedAt
	time.Sleep(2 * time.Millisecond)
	if err := store.upsertDirectorySnapshot(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&got, "source = ? AND external_id = ?", directorySourceFeishu, "union-1").Error; err != nil {
		t.Fatal(err)
	}
	if !got.LastSeenAt.After(lastSeen) || !got.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("unchanged upsert should only refresh last_seen_at: last_seen=%v updated_at=%v", got.LastSeenAt, got.UpdatedAt)
	}
}

func TestProvisionDirectoryEmployeeCommitsAccountAndMappingWithoutKey(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	if err := db.Create(&DirectoryEmployee{ID: "dir-1", Source: directorySourceFeishu, ExternalID: "union-1", Name: "王瑞东", EmployeeNo: "00001"}).Error; err != nil {
		t.Fatal(err)
	}
	outcome, err := store.provisionDirectoryEmployee(context.Background(), directoryProvisionInput{ExternalID: "union-1", ProjectID: "project-1"}, "suijin.com")
	if err != nil {
		t.Fatal(err)
	}
	user := outcome.User
	if user.Username != "wangruidong" || user.Email != "wrd@suijin.com" || user.TeamID != "team-1" {
		t.Fatalf("created user = %+v", user)
	}
	if outcome.Username != "wangruidong" || outcome.Email != "wrd@suijin.com" || outcome.Password != "Wrd@123" {
		t.Fatalf("provision outcome identity = %+v", outcome)
	}
	var row DirectoryEmployee
	if err := db.First(&row, "id = ?", "dir-1").Error; err != nil {
		t.Fatal(err)
	}
	if row.AdminUserID != user.ID || row.ProjectID != "project-1" || row.Username != user.Username || row.Email != user.Email || row.InitialPassword != "Wrd@123" || row.AssignedAt == nil {
		t.Fatalf("directory mapping = %+v", row)
	}
	var keyCount int64
	if err := db.Model(&APIKey{}).Count(&keyCount).Error; err != nil || keyCount != 0 {
		t.Fatalf("provision created %d keys, error=%v", keyCount, err)
	}
}

func TestProvisionDirectoryEmployeeRollsBackOnInvalidTeam(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	if err := db.Create(&Project{ID: "project-broken", Name: "Broken", TeamID: "missing", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&DirectoryEmployee{ID: "dir-2", Source: directorySourceFeishu, ExternalID: "union-2", Name: "John Smith"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.provisionDirectoryEmployee(context.Background(), directoryProvisionInput{ExternalID: "union-2", ProjectID: "project-broken"}, "suijin.com"); err == nil {
		t.Fatal("expected invalid team error")
	}
	var userCount, keyCount int64
	_ = db.Model(&AdminUser{}).Count(&userCount).Error
	_ = db.Model(&APIKey{}).Count(&keyCount).Error
	var row DirectoryEmployee
	_ = db.First(&row, "id = ?", "dir-2").Error
	if userCount != 0 || keyCount != 0 || row.AdminUserID != "" || row.AssignedAt != nil {
		t.Fatalf("failed provision left partial writes: users=%d keys=%d row=%+v", userCount, keyCount, row)
	}
}

func TestBindDirectoryProjectChangesOnlyDefaultProject(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	if err := db.Create(&Project{ID: "project-2", Name: "Second", TeamID: "team-1", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	assigned := time.Now().UTC().Add(-time.Hour)
	row := DirectoryEmployee{ID: "dir-project", Source: directorySourceFeishu, ExternalID: "union-project", AdminUserID: "admin-project", Username: "locked-user", Email: "locked@example.test", InitialPassword: "locked-password", ProjectID: "project-1", AssignedAt: &assigned}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.bindDirectoryProject(context.Background(), "union-project", "project-2"); err != nil {
		t.Fatal(err)
	}
	var got DirectoryEmployee
	if err := db.First(&got, "id = ?", row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != "project-2" || got.AdminUserID != row.AdminUserID || got.Username != row.Username || got.Email != row.Email || got.InitialPassword != row.InitialPassword || got.AssignedAt == nil || !got.AssignedAt.Equal(assigned) {
		t.Fatalf("project bind changed unrelated fields: %+v", got)
	}
}

func TestBindDirectoryProjectRejectsUnboundEmployee(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	if err := db.Create(&DirectoryEmployee{ID: "dir-unbound", Source: directorySourceFeishu, ExternalID: "union-unbound"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.bindDirectoryProject(context.Background(), "union-unbound", "project-1"); err == nil {
		t.Fatal("unbound employee accepted a project binding")
	}
}

func TestLinkDirectoryEmployeePreservesPreviousMappingOnConflict(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	firstAssigned := time.Now().UTC().Add(-time.Hour)
	if err := db.Create(&AdminUser{ID: "admin-link", Username: "link-user", Name: "Linked", Email: "link@example.test", Role: "user", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]DirectoryEmployee{
		{ID: "dir-old", Source: directorySourceFeishu, ExternalID: "union-old", Name: "Old", AdminUserID: "admin-link", AssignedAt: &firstAssigned},
		{ID: "dir-new", Source: directorySourceFeishu, ExternalID: "union-new", Name: "New"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.linkDirectoryEmployee(context.Background(), "union-new", "admin-link"); AsHTTPError(err).Code != "directory_account_already_bound" {
		t.Fatalf("expected prior mapping conflict, got %v", err)
	}
	var oldRow, newRow DirectoryEmployee
	if err := db.First(&oldRow, "id = ?", "dir-old").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&newRow, "id = ?", "dir-new").Error; err != nil {
		t.Fatal(err)
	}
	if oldRow.AdminUserID != "admin-link" || oldRow.AssignedAt == nil || !oldRow.AssignedAt.Equal(firstAssigned) {
		t.Fatalf("old mapping changed: %+v", oldRow)
	}
	if newRow.AdminUserID != "" || newRow.AssignedAt != nil {
		t.Fatalf("new mapping changed on conflict: %+v", newRow)
	}
	var count int64
	if err := db.Model(&DirectoryEmployee{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("directory rows = %d, error=%v", count, err)
	}
}

func newDirectoryTestStore(t *testing.T) (*gorm.DB, *GormStore) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "directory.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&DirectoryEmployee{}, &AdminUser{}, &AdminResource{}, &Project{}, &APIKey{}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"CREATE UNIQUE INDEX idx_directory_source_external ON directory_employees(source, external_id)",
		"CREATE INDEX idx_directory_admin_user ON directory_employees(admin_user_id)",
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db, &GormStore{db: db, mu: &sync.Mutex{}}
}

func seedDirectoryProvision(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Create(&Project{ID: "project-1", Name: "Test", TeamID: "team-1", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&AdminResource{ID: "team-1", Kind: "teams", Name: "Test team", Status: StatusActive}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestDepartmentPathUsesDeepestDepartmentAndStableTieBreak(t *testing.T) {
	departments := map[string]feishuDepartment{
		"0": {ID: "0", Name: "(root)"},
		"a": {ID: "a", Name: "A", ParentID: "0"},
		"b": {ID: "b", Name: "B", ParentID: "a"},
		"c": {ID: "c", Name: "C", ParentID: "a"},
	}
	if got := departmentPath(departments, []string{"a", "b", "c"}); got != "A / B" {
		t.Fatalf("department path = %q, want A / B", got)
	}
}
