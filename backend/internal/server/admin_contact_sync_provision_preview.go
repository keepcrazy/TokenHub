package server

import (
	"net/http"
	"strings"
)

type directoryProvisionPreview struct {
	ExternalID string `json:"external_id"`
	Name       string `json:"name"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	Password   string `json:"password"`
}

func (s *Server) handleAdminContactSyncProvisionPreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "identity", r.Method); !ok {
		return
	}
	var request struct {
		ExternalIDs []string `json:"external_ids"`
	}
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
	store.mu.Lock()
	defer store.mu.Unlock()
	var users []AdminUser
	if err := store.db.WithContext(r.Context()).Select("username", "email").Find(&users).Error; err != nil {
		writeError(w, r, err)
		return
	}
	var directoryRows []DirectoryEmployee
	if err := store.db.WithContext(r.Context()).Select("username", "email").Where("username <> '' OR email <> ''").Find(&directoryRows).Error; err != nil {
		writeError(w, r, err)
		return
	}
	usernames := make([]string, 0, len(users)+len(directoryRows)+len(request.ExternalIDs))
	emails := make([]string, 0, len(users)+len(directoryRows)+len(request.ExternalIDs))
	for _, user := range users {
		usernames = append(usernames, user.Username)
		emails = append(emails, user.Email)
	}
	for _, row := range directoryRows {
		usernames = append(usernames, row.Username)
		emails = append(emails, row.Email)
	}
	seen := make(map[string]bool, len(request.ExternalIDs))
	for _, rawID := range request.ExternalIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_external_ids", "External IDs must be nonempty and unique"))
			return
		}
		seen[id] = true
	}
	previews := make([]directoryProvisionPreview, 0, len(request.ExternalIDs))
	for _, rawID := range request.ExternalIDs {
		id := strings.TrimSpace(rawID)
		var employee DirectoryEmployee
		if err := store.db.WithContext(r.Context()).Where("source = ? AND external_id = ?", directorySourceFeishu, id).First(&employee).Error; err != nil {
			writeError(w, r, notFound(err, "directory_employee_not_found", "Directory employee not found"))
			return
		}
		if employee.AdminUserID != "" {
			writeError(w, r, NewHTTPError(http.StatusConflict, "directory_employee_already_bound", "Directory employee already has an account"))
			return
		}
		identity := directoryIdentityForName(employee.Name, employee.EmployeeNo, employee.ExternalID)
		identifier := assignDirectoryIdentifiers(identity, s.config.FeishuEmailDomain, usernames, emailLocalParts(emails, s.config.FeishuEmailDomain))
		previews = append(previews, directoryProvisionPreview{ExternalID: id, Name: employee.Name, Username: identifier.Username, Email: identifier.Email, Password: identity.Password})
		usernames = append(usernames, identifier.Username)
		emails = append(emails, identifier.Email)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"data": previews})
}
