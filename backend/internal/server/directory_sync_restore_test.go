package server

import "testing"

func TestDirectorySyncRestoreRejectsCorruptState(t *testing.T) {
	s := newSyncStateTestServer(t)
	store := s.store.(*GormStore)
	if err := store.db.Create(&directorySyncState{Source: directorySourceFeishu, LatestJobID: "corrupt", LatestJob: "{invalid", SuccessfulJob: "{invalid"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.restoreDirectorySyncState(); err == nil {
		t.Fatal("corrupt durable state was ignored")
	}
	if _, ok := contactSyncSuccessfulJob.Load(s); ok {
		t.Fatal("corrupt state published successful baseline")
	}
}
