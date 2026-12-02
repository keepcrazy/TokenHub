package server

import (
	"net/http"
	"strings"
)

type contactSyncProvisionRequest struct {
	ExternalIDs []string                              `json:"external_ids"`
	ProjectID   string                                `json:"project_id"`
	Overrides   map[string]directoryProvisionOverride `json:"overrides,omitempty"`
}

type directoryProvisionOverride struct {
	Username  string `json:"username,omitempty"`
	Email     string `json:"email,omitempty"`
	Password  string `json:"password,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

func (s *Server) handleAdminContactSyncProvision(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r, "identity", r.Method)
	if !ok {
		return
	}
	var request contactSyncProvisionRequest
	if err := s.decodeJSON(w, r, &request); err != nil {
		writeError(w, r, err)
		return
	}
	if len(request.ExternalIDs) == 0 || len(request.ExternalIDs) > 100 {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_external_ids", "Provide between 1 and 100 external IDs"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	results := make([]directoryProvisionResult, 0, len(request.ExternalIDs))
	succeeded := 0
	for _, externalID := range request.ExternalIDs {
		externalID = strings.TrimSpace(externalID)
		input := directoryProvisionInput{ExternalID: externalID, ProjectID: request.ProjectID}
		if override, exists := request.Overrides[externalID]; exists {
			if override.ProjectID != "" {
				input.ProjectID = override.ProjectID
			}
			input.Username, input.Email, input.Password = override.Username, override.Email, override.Password
		}
		if err := s.authorizeProvisionProject(actor, input.ProjectID); err != nil {
			results = append(results, directoryProvisionResult{ExternalID: externalID, Error: provisionDirectoryErrorMessage(err)})
			continue
		}
		outcome, err := store.provisionDirectoryEmployee(r.Context(), input, s.config.FeishuEmailDomain)
		result := directoryProvisionResult{
			ExternalID: externalID, AdminUser: outcome.User,
			Username: outcome.Username, Email: outcome.Email, InitialPassword: outcome.Password,
			Error: provisionDirectoryErrorMessage(err),
		}
		if err == nil {
			succeeded++
			s.recordAdminAudit(r, actor, "provision", "directory_employee", externalID, "", map[string]any{
				"admin_user_id": outcome.User.ID, "project_id": input.ProjectID, "team_id": outcome.User.TeamID,
			})
		}
		results = append(results, result)
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": succeeded, "failed": len(results) - succeeded, "results": results})
}

// authorizeProvisionProject rejects a project the actor cannot access. The team
// is derived from the project, so project access is the only boundary left.
func (s *Server) authorizeProvisionProject(actor AdminUser, projectID string) error {
	project, ok := s.store.GetProject(strings.TrimSpace(projectID))
	if !ok {
		return NewHTTPError(http.StatusNotFound, "project_not_found", "Project not found")
	}
	if !s.canAccessProject(actor, project) {
		return NewHTTPError(http.StatusForbidden, "project_forbidden", "Project is not available for this user")
	}
	return nil
}
