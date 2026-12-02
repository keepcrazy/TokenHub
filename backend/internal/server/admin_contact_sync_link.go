package server

import (
	"net/http"
	"strings"
)

func (s *Server) handleAdminContactSyncLink(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r, "identity", r.Method)
	if !ok {
		return
	}
	var request struct {
		ExternalID string `json:"external_id"`
		UserID     string `json:"user_id"`
	}
	if err := s.decodeJSON(w, r, &request); err != nil {
		writeError(w, r, err)
		return
	}
	request.ExternalID = strings.TrimSpace(request.ExternalID)
	request.UserID = strings.TrimSpace(request.UserID)
	if request.ExternalID == "" || request.UserID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_directory_link", "External ID and user ID are required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	if err := store.linkDirectoryEmployee(r.Context(), request.ExternalID, request.UserID); err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, actor, "link", "directory_employee", request.ExternalID, "", map[string]any{"admin_user_id": request.UserID})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "external_id": request.ExternalID, "admin_user_id": request.UserID})
}
