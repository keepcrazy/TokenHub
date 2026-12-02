package server

import (
	"net/http"
	"strings"
)

func (s *Server) handleAdminContactSyncBindProject(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r, "identity", r.Method)
	if !ok {
		return
	}
	var request struct {
		ExternalID string `json:"external_id"`
		ProjectID  string `json:"project_id"`
	}
	if err := s.decodeJSON(w, r, &request); err != nil {
		writeError(w, r, err)
		return
	}
	request.ExternalID = strings.TrimSpace(request.ExternalID)
	request.ProjectID = strings.TrimSpace(request.ProjectID)
	if request.ExternalID == "" || request.ProjectID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_directory_project_binding", "External ID and project ID are required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	if err := store.bindDirectoryProject(r.Context(), request.ExternalID, request.ProjectID); err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, actor, "bind_project", "directory_employee", request.ExternalID, "", map[string]any{"project_id": request.ProjectID})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "external_id": request.ExternalID, "project_id": request.ProjectID})
}
