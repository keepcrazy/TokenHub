package server

import (
	"net/http"
	"time"
)

func (s *Server) handleAdminContactSyncCandidates(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireContactSyncAdmin(w, r); !ok {
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	if _, synced := contactSyncSuccessfulJob.Load(s); !synced {
		writeJSON(w, http.StatusOK, map[string]any{"data": []contactSyncCandidate{}, "has_successful_sync": false})
		return
	}
	var employees []DirectoryEmployee
	if err := store.db.WithContext(r.Context()).Order("name, external_id").Find(&employees).Error; err != nil {
		writeError(w, r, err)
		return
	}
	admins := s.store.ListAdminUsers()
	keysByOwner := make(map[string]int)
	for _, key := range s.store.ListAPIKeys() {
		keysByOwner[key.OwnerUserID]++
	}
	visibleAt, failed, syncOK := contactSyncVisibility(s)
	writeJSON(w, http.StatusOK, map[string]any{
		"has_successful_sync": true,
		"data":                buildContactSyncCandidates(employees, admins, keysByOwner, visibleAt, failed, syncOK),
	})
}

func contactSyncVisibility(s *Server) (time.Time, int, bool) {
	value, ok := contactSyncSuccessfulJob.Load(s)
	if !ok {
		return time.Time{}, 0, false
	}
	job := value.(*contactSyncJob)
	job.mu.RLock()
	defer job.mu.RUnlock()
	return job.StartedAt, job.FailedDepartments, job.Status == "succeeded"
}
