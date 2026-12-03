package server

import (
	"testing"
	"time"
)

func TestSeedContactSyncDemoIsAdditiveAndEnablesCandidates(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	if err := seedContactSyncDemo(store); err != nil {
		t.Fatal(err)
	}
	if err := seedContactSyncDemo(store); err != nil {
		t.Fatal(err)
	}
	var employees int64
	if err := db.Model(&DirectoryEmployee{}).Count(&employees).Error; err != nil || employees != 30 {
		t.Fatalf("demo employees=%d err=%v", employees, err)
	}
	var users int64
	if err := db.Model(&AdminUser{}).Where("id LIKE ?", "cs-demo-%").Count(&users).Error; err != nil || users != 4 {
		t.Fatalf("demo users=%d err=%v", users, err)
	}
	var keys int64
	if err := db.Model(&APIKey{}).Where("id LIKE ?", "cs-demo-%").Count(&keys).Error; err != nil || keys != 3 {
		t.Fatalf("demo keys=%d err=%v", keys, err)
	}
	server := &Server{store: store}
	job := &contactSyncJob{StartedAt: time.Now().UTC()}
	server.runContactSyncDemo(job)
	t.Cleanup(func() { contactSyncSuccessfulJob.Delete(server) })
	if job.Status != "succeeded" {
		t.Fatalf("demo sync failed: %s", job.Error)
	}
	var allEmployees []DirectoryEmployee
	if err := db.Find(&allEmployees).Error; err != nil {
		t.Fatal(err)
	}
	rows := buildContactSyncCandidates(allEmployees, store.ListAdminUsers(), map[string]int{}, job.StartedAt, 0, true)
	states := map[string]bool{}
	for _, row := range rows {
		states[row.State] = true
	}
	for _, state := range []string{"new", "matched", "departed", "suggested", "unseen"} {
		if !states[state] {
			t.Errorf("missing candidate state %q: %v", state, states)
		}
	}
	var departed DirectoryEmployee
	if err := db.First(&departed, "external_id = ?", "cs-demo-departed").Error; err != nil {
		t.Fatal(err)
	}
	if !departed.LastSeenAt.Before(time.Now().Add(-time.Hour)) {
		t.Fatal("departed fixture should be stale")
	}
}
