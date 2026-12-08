package server

import (
	"net/http"
	"strconv"
	"strings"
)

type contactSyncIssueKeyRequest struct {
	ExternalID string `json:"external_id"`
	ProjectID  string `json:"project_id,omitempty"`
}

func (s *Server) handleAdminContactSyncIssueKey(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireContactSyncAdmin(w, r)
	if !ok {
		return
	}
	var request contactSyncIssueKeyRequest
	if err := s.decodeJSON(w, r, &request); err != nil {
		writeError(w, r, err)
		return
	}
	externalID := strings.TrimSpace(request.ExternalID)
	if externalID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_external_id", "External ID is required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	var employee DirectoryEmployee
	if err := store.db.WithContext(r.Context()).Where("source = ? AND external_id = ?", directorySourceFeishu, externalID).First(&employee).Error; err != nil {
		writeError(w, r, notFound(err, "directory_employee_not_found", "Directory employee not found"))
		return
	}
	if employee.AdminUserID == "" {
		writeError(w, r, NewHTTPError(http.StatusConflict, "directory_employee_unbound", "Directory employee has no account"))
		return
	}
	var owner AdminUser
	ownerFound := false
	for _, candidate := range s.store.ListAdminUsers() {
		if candidate.ID == employee.AdminUserID {
			owner = candidate
			ownerFound = true
			break
		}
	}
	if !ownerFound {
		writeError(w, r, NewHTTPError(http.StatusConflict, "api_key_owner_not_found", "API key owner not found"))
		return
	}
	if owner.Status != "" && owner.Status != StatusActive {
		writeError(w, r, NewHTTPError(http.StatusConflict, "api_key_owner_inactive", "API key owner is inactive"))
		return
	}
	projectID := strings.TrimSpace(request.ProjectID)
	if projectID == "" {
		projectID = employee.ProjectID
	}
	if projectID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "project_required", "Project ID is required"))
		return
	}
	project, ok := s.store.GetProject(projectID)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusNotFound, "project_not_found", "Project not found"))
		return
	}
	if project.Status != "" && project.Status != StatusActive {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "project_inactive", "Only an active project can receive a key"))
		return
	}
	name := nextContactSyncKeyName(employee.Name, s.store.ListProjectKeys(projectID))
	limits := QuotaLimits{DailyTokens: 100_000_000, MaxConcurrency: 20}
	payload := map[string]any{
		"external_id": externalID, "project_id": projectID, "owner_user_id": owner.ID,
		"name": name, "group": "default", "limits": limits, "requested_action": "contact_sync_issue_key",
	}
	if approval, required := s.approvalRequired(actor, "api_key_create", "api_key", "", payload); required {
		s.recordAdminAudit(r, actor, "request_approval", "api_key", approval.ID, "", approval)
		writeJSON(w, http.StatusAccepted, map[string]any{"approval_required": true, "approval": approval})
		return
	}
	key, secret, err := store.CreateAPIKey(projectID, APIKey{
		Name: name, Group: "default", OwnerUserID: owner.ID, Status: StatusActive, Limits: limits,
		Metadata: map[string]string{"created_by": actor.ID, "created_by_role": normalizeAdminRole(actor.Role)},
	}, "")
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, actor, "create", "api_key", key.ID, "", map[string]any{"key_id": key.ID, "name": key.Name})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": key.ID, "api_key": secret, "name": key.Name, "project_id": key.ProjectID,
		"owner_user_id": key.OwnerUserID, "plain_text_visible_once": true,
	})
}

func nextContactSyncKeyName(base string, keys []APIKey) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "TokenHub Key"
	}
	used := make(map[string]bool, len(keys))
	for _, key := range keys {
		used[key.Name] = true
	}
	if !used[base] {
		return base
	}
	for suffix := 2; ; suffix++ {
		candidate := base + formatContactSyncKeySuffix(suffix)
		if !used[candidate] {
			return candidate
		}
	}
}

func formatContactSyncKeySuffix(value int) string {
	return strings.TrimSpace(strconv.Itoa(value))
}
