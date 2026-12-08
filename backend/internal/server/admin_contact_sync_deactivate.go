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
		if visibleAt.IsZero() {
			return NewHTTPError(http.StatusConflict, "directory_sync_not_complete", "A complete successful sync is required before deactivation")
		}
		if externalID != "" {
			var employee DirectoryEmployee
			if err := tx.Where("source = ? AND external_id = ?", directorySourceFeishu, externalID).First(&employee).Error; err != nil {
				return notFound(err, "directory_employee_not_found", "Directory employee not found")
			}
			if employee.AdminUserID != userID {
				return NewHTTPError(http.StatusConflict, "directory_mapping_changed", "Directory account mapping changed; refresh before deactivation")
			}
			if !employee.LastSeenAt.Before(visibleAt) {
				return NewHTTPError(http.StatusConflict, "directory_employee_not_departed", "Employee was not confirmed departed by a complete sync")
			}
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "id = ?", userID).Error; err != nil {
			return notFound(err, "admin_user_not_found", "Admin user not found")
		}
		if externalID == "" {
			if err := requireUnseenDirectoryAccount(tx, user, visibleAt); err != nil {
				return err
			}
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

// An unseen account must still be active, unbound and not a suggested match.
func requireUnseenDirectoryAccount(tx *gorm.DB, user AdminUser, visibleAt time.Time) error {
	changed := NewHTTPError(http.StatusConflict, "directory_account_not_unseen", "Account is no longer unseen; refresh before deactivation")
	if user.Status != StatusActive {
		return changed
	}
	var employees []DirectoryEmployee
	if err := tx.Select("name", "admin_user_id").Where("source = ?", directorySourceFeishu).
		Where("(admin_user_id = ? OR (admin_user_id = '' AND last_seen_at >= ?))", user.ID, visibleAt).
		Find(&employees).Error; err != nil {
		return err
	}
	for _, employee := range employees {
		if employee.AdminUserID == user.ID || strings.TrimSpace(employee.Name) == strings.TrimSpace(user.Name) {
			return changed
		}
	}
	return nil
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
	if request.UserID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_directory_deactivation", "User ID is required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	// Keep the visibility baseline and the committed directory rows in sync.
	contactSyncJobMu.Lock()
	visibleAt, failed, complete := contactSyncVisibility(s)
	if !complete || failed != 0 {
		contactSyncJobMu.Unlock()
		writeError(w, r, NewHTTPError(http.StatusConflict, "directory_sync_not_complete", "A complete successful sync is required before deactivation"))
		return
	}
	user, count, err := store.deactivateDirectoryAccount(r.Context(), request.ExternalID, request.UserID, visibleAt)
	contactSyncJobMu.Unlock()
	if err != nil {
		writeError(w, r, err)
		return
	}
	resource, resourceID := "directory_employee", request.ExternalID
	if resourceID == "" {
		resource, resourceID = "admin_user", user.ID
	}
	s.recordAdminAudit(r, actor, "deactivate", resource, resourceID, "", map[string]any{"admin_user_id": user.ID, "disabled_keys": count})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "user_id": user.ID, "status": user.Status, "disabled_keys": count})
}
