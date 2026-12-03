package server

import (
	"context"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// deactivateDirectoryAccount shares the store mutation lock with key issuance.
// Account and key updates commit together; failed guards leave both unchanged.
func (s *GormStore) deactivateDirectoryAccount(ctx context.Context, externalID, userID string, visibleAt time.Time) (AdminUser, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var user AdminUser
	var disabled int64
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var employee DirectoryEmployee
		if err := tx.Where("source = ? AND external_id = ?", directorySourceFeishu, externalID).First(&employee).Error; err != nil {
			return notFound(err, "directory_employee_not_found", "Directory employee not found")
		}
		if employee.AdminUserID != userID {
			return NewHTTPError(http.StatusConflict, "directory_mapping_changed", "Directory account mapping changed; refresh before deactivation")
		}
		if visibleAt.IsZero() || !employee.LastSeenAt.Before(visibleAt) {
			return NewHTTPError(http.StatusConflict, "directory_employee_not_departed", "Employee was not confirmed departed by a complete sync")
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "id = ?", userID).Error; err != nil {
			return notFound(err, "admin_user_not_found", "Admin user not found")
		}
		var err error
		user, err = updateAdminUser(tx, userID, AdminUser{Status: StatusDisabled, TeamID: user.TeamID, TeamIDs: user.TeamIDs}, "")
		if err != nil {
			return err
		}
		result := tx.Model(&APIKey{}).Where("owner_user_id = ? AND status <> ?", userID, StatusDisabled).Update("status", StatusDisabled)
		if result.Error != nil {
			return result.Error
		}
		disabled = result.RowsAffected
		if err := tx.Where("user_id = ?", userID).Delete(&AdminSession{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ?", userID).Delete(&AdminPasswordResetToken{}).Error
	})
	return user, disabled, err
}

func (s *Server) handleAdminContactSyncDeactivate(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireContactSyncAdmin(w, r)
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
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_directory_deactivation", "External ID and user ID are required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	visibleAt, failed, complete := contactSyncVisibility(s)
	if !complete || failed != 0 {
		writeError(w, r, NewHTTPError(http.StatusConflict, "directory_sync_not_complete", "A complete successful sync is required before deactivation"))
		return
	}
	user, count, err := store.deactivateDirectoryAccount(r.Context(), request.ExternalID, request.UserID, visibleAt)
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, actor, "deactivate", "directory_employee", request.ExternalID, "", map[string]any{"admin_user_id": user.ID, "disabled_keys": count})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "user_id": user.ID, "status": user.Status, "disabled_keys": count})
}
