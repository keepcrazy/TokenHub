package server

import (
	"context"
	"testing"
	"time"
)

func newSyncStateTestServer(t *testing.T) *Server {
	db, store := newDirectoryTestStore(t)
	if err := db.AutoMigrate(&directorySyncState{}); err != nil {
		t.Fatal(err)
	}
	s := &Server{store: store}
	t.Cleanup(func() { contactSyncJobs.Delete(s); contactSyncSuccessfulJob.Delete(s) })
	return s
}
func syncFixture(name string) feishuSnapshot {
	return feishuSnapshot{Departments: map[string]feishuDepartment{"0": {ID: "0"}}, Employees: map[string]feishuEmployeeSnapshot{"union-1": {User: feishuUser{UnionID: "union-1", OpenID: "open-1", Name: name}}}}
}
func finishFixture(s *Server, id string, snapshot feishuSnapshot, err error) *contactSyncJob {
	job := &contactSyncJob{ID: id, Status: "running", StartedAt: time.Now().UTC()}
	contactSyncJobs.Store(s, job)
	s.finishDirectorySync(job, snapshot, err)
	return job
}
func TestDirectorySyncRejectsPartialAndRestoresSuccess(t *testing.T) {
	s := newSyncStateTestServer(t)
	store := s.store.(*GormStore)
	first := finishFixture(s, "first", syncFixture("Original"), nil)
	if first.Status != "succeeded" {
		t.Fatal(first.Error)
	}
	partial := syncFixture("Partial overwrite")
	partial.FailedDepartments = 1
	partial.Error = "invalid page"
	if err := store.upsertDirectorySnapshot(context.Background(), partial); err == nil {
		t.Fatal("store accepted incomplete snapshot")
	}
	failed := finishFixture(s, "partial", partial, nil)
	if failed.Status != "failed" {
		t.Fatalf("partial status=%s", failed.Status)
	}
	var row DirectoryEmployee
	if err := store.db.First(&row, "external_id = ?", "union-1").Error; err != nil {
		t.Fatal(err)
	}
	if row.Name != "Original" {
		t.Fatalf("failed sync wrote employee: %s", row.Name)
	}
	restored := &Server{store: store}
	t.Cleanup(func() { contactSyncJobs.Delete(restored); contactSyncSuccessfulJob.Delete(restored) })
	if err := restored.restoreDirectorySyncState(); err != nil {
		t.Fatal(err)
	}
	visible, _, ok := contactSyncVisibility(restored)
	if !ok || !visible.Equal(first.StartedAt) {
		t.Fatalf("success baseline lost: %v %v", visible, ok)
	}
	latest, _ := contactSyncJobs.Load(restored)
	if latest.(*contactSyncJob).Status != "failed" {
		t.Fatal("latest failure lost")
	}
	interrupted := &contactSyncJob{ID: "interrupted", Status: "running", StartedAt: time.Now().UTC()}
	if err := saveDirectorySyncJob(store.db, interrupted, false); err != nil {
		t.Fatal(err)
	}
	if err := restored.restoreDirectorySyncState(); err != nil {
		t.Fatal(err)
	}
	latest, _ = contactSyncJobs.Load(restored)
	if latest.(*contactSyncJob).Status != "failed" {
		t.Fatal("interrupted run left running")
	}
}
func TestDirectorySyncEmptyRequiresExactConfirmation(t *testing.T) {
	s := newSyncStateTestServer(t)
	store := s.store.(*GormStore)
	baseline := finishFixture(s, "initial", syncFixture("Original"), nil)
	pending := finishFixture(s, "empty", feishuSnapshot{}, nil)
	if pending.Status != "awaiting_empty_confirmation" {
		t.Fatal(pending.Status)
	}
	contactSyncJobs.Delete(s)
	contactSyncSuccessfulJob.Delete(s)
	if err := s.restoreDirectorySyncState(); err != nil {
		t.Fatal(err)
	}
	restored, _ := contactSyncJobs.Load(s)
	if restored.(*contactSyncJob).Status != "awaiting_empty_confirmation" {
		t.Fatal("pending empty confirmation lost after restart")
	}
	visible, _, _ := contactSyncVisibility(s)
	if !visible.Equal(baseline.StartedAt) {
		t.Fatal("empty sync advanced baseline before confirmation")
	}
	if _, err := s.confirmEmptyDirectorySync(store, "stale"); AsHTTPError(err).Status != 409 {
		t.Fatalf("stale confirmation error=%v", err)
	}
	confirmed, err := s.confirmEmptyDirectorySync(store, "empty")
	if err != nil {
		t.Fatal(err)
	}
	if confirmed.Status != "succeeded" {
		t.Fatal(confirmed.Status)
	}
	if _, err := s.confirmEmptyDirectorySync(store, "empty"); err == nil {
		t.Fatal("duplicate confirmation accepted")
	}
	var count int64
	store.db.Model(&DirectoryEmployee{}).Count(&count)
	if count != 1 {
		t.Fatal("empty confirmation deleted employee history")
	}
	finishFixture(s, "new-empty", feishuSnapshot{}, nil)
	finishFixture(s, "replacement", syncFixture("Updated"), nil)
	if _, err := s.confirmEmptyDirectorySync(store, "new-empty"); err == nil {
		t.Fatal("superseded pending confirmation accepted")
	}
}
func TestDirectorySyncRollbackKeepsEmployeeAndBaselineAtomic(t *testing.T) {
	s := newSyncStateTestServer(t)
	store := s.store.(*GormStore)
	baseline := finishFixture(s, "first", syncFixture("Original"), nil)
	if err := store.db.Exec(`CREATE TRIGGER reject_success BEFORE UPDATE ON directory_sync_states WHEN NEW.latest_job_id = 'rollback' BEGIN SELECT RAISE(ABORT, 'forced marker failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	job := finishFixture(s, "rollback", syncFixture("Must rollback"), nil)
	if job.Status != "failed" {
		t.Fatal(job.Status)
	}
	var row DirectoryEmployee
	if err := store.db.First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Name != "Original" {
		t.Fatal("employee committed without baseline")
	}
	visible, _, _ := contactSyncVisibility(s)
	if !visible.Equal(baseline.StartedAt) {
		t.Fatal("memory baseline advanced after rollback")
	}
	expired := &contactSyncJob{ID: "timeout", Status: "running", StartedAt: time.Now().UTC().Add(-11 * time.Minute)}
	s.finishDirectorySync(expired, syncFixture("Timeout overwrite"), nil)
	if expired.Status != "failed" {
		t.Fatal("expired snapshot committed")
	}
}
