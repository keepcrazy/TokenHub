package server

import (
	"context"
	"testing"
	"time"
)

func TestLinkDirectoryEmployeeRejectsOccupiedTargetAndIsIdempotent(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	assigned := time.Now().UTC().Add(-time.Hour)
	users := []AdminUser{
		{ID: "link-a", Username: "link-a", Email: "link-a@example.test", Role: "user", Status: StatusActive},
		{ID: "link-b", Username: "link-b", Email: "link-b@example.test", Role: "user", Status: StatusActive},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	row := DirectoryEmployee{ID: "link-target", Source: directorySourceFeishu, ExternalID: "link-target", AdminUserID: "link-a", AssignedAt: &assigned}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.linkDirectoryEmployee(context.Background(), row.ExternalID, "link-b"); AsHTTPError(err).Code != "directory_employee_already_bound" {
		t.Fatalf("occupied target accepted: %v", err)
	}
	if err := store.linkDirectoryEmployee(context.Background(), row.ExternalID, "link-a"); err != nil {
		t.Fatalf("same-pair retry failed: %v", err)
	}
	var after DirectoryEmployee
	if err := db.First(&after, "id = ?", row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.AdminUserID != "link-a" || after.AssignedAt == nil || !after.AssignedAt.Equal(assigned) {
		t.Fatalf("link altered existing mapping: %+v", after)
	}
	newRow := DirectoryEmployee{ID: "link-empty", Source: directorySourceFeishu, ExternalID: "link-empty"}
	if err := db.Create(&newRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.linkDirectoryEmployee(context.Background(), newRow.ExternalID, "link-b"); err != nil {
		t.Fatalf("unbound pair failed: %v", err)
	}
	if err := store.linkDirectoryEmployee(context.Background(), newRow.ExternalID, "link-b"); err != nil {
		t.Fatalf("new pair retry failed: %v", err)
	}
}
