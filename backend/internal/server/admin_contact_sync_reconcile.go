package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gorm.io/gorm"
)

func (s *GormStore) reconcileDirectoryEmployee(ctx context.Context, externalID, userID, previousExternalID string, syncStartedAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var employee DirectoryEmployee
		if err := tx.Where("source = ? AND external_id = ?", directorySourceFeishu, externalID).First(&employee).Error; err != nil {
			return notFound(err, "directory_employee_not_found", "Directory employee not found")
		}
		var user AdminUser
		if err := tx.First(&user, "id = ?", userID).Error; err != nil {
			return notFound(err, "admin_user_not_found", "Admin user not found")
		}
		if employee.AdminUserID != "" && employee.AdminUserID != user.ID {
			return NewHTTPError(http.StatusConflict, "directory_employee_already_bound", "Directory employee is already bound to another account")
		}
		var previousRows []DirectoryEmployee
		if err := tx.Where("source = ? AND admin_user_id = ? AND id <> ?", directorySourceFeishu, user.ID, employee.ID).Order("id").Find(&previousRows).Error; err != nil {
			return err
		}
		if len(previousRows) > 1 {
			return NewHTTPError(http.StatusConflict, "directory_account_multiple_mappings", "Account has multiple existing mappings; resolve them before reconciliation")
		}
		if len(previousRows) == 1 {
			previous := previousRows[0]
			if previousExternalID == "" || previous.ExternalID != previousExternalID {
				return NewHTTPError(http.StatusConflict, "directory_account_already_bound", "Account is already bound; explicitly confirm its previous mapping before reconciliation")
			}
			if syncStartedAt.IsZero() || !previous.LastSeenAt.Before(syncStartedAt) {
				return NewHTTPError(http.StatusConflict, "directory_previous_mapping_not_departed", "Previous mapping was not confirmed departed by the latest complete sync")
			}
			result := tx.Exec("UPDATE directory_employees SET admin_user_id = '', assigned_at = NULL, updated_at = ? WHERE id = ? AND admin_user_id = ?", time.Now().UTC(), previous.ID, user.ID)
			if result.Error != nil {
				return fmt.Errorf("clear explicitly confirmed previous directory mapping: %w", result.Error)
			}
			if result.RowsAffected != 1 {
				return NewHTTPError(http.StatusConflict, "directory_previous_mapping_changed", "Previous directory mapping changed during reconcile")
			}
		} else if previousExternalID != "" {
			return NewHTTPError(http.StatusConflict, "directory_previous_mapping_changed", "Previous directory mapping no longer matches; refresh and retry")
		}
		if employee.AdminUserID == user.ID {
			return nil
		}
		now := time.Now().UTC()
		result := tx.Model(&DirectoryEmployee{}).Where("id = ? AND admin_user_id = ''", employee.ID).Updates(map[string]any{"admin_user_id": user.ID, "assigned_at": now, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return NewHTTPError(http.StatusConflict, "directory_employee_changed", "Directory employee changed during reconcile")
		}
		return nil
	})
}

func (s *Server) handleAdminContactSyncReconcile(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireAdmin(w, r, "identity", r.Method)
	if !ok {
		return
	}
	var request struct {
		ExternalID         string `json:"external_id"`
		UserID             string `json:"user_id"`
		PreviousExternalID string `json:"previous_external_id"`
	}
	if err := s.decodeJSON(w, r, &request); err != nil {
		writeError(w, r, err)
		return
	}
	request.ExternalID = strings.TrimSpace(request.ExternalID)
	request.UserID = strings.TrimSpace(request.UserID)
	request.PreviousExternalID = strings.TrimSpace(request.PreviousExternalID)
	if request.ExternalID == "" || request.UserID == "" {
		writeError(w, r, NewHTTPError(http.StatusBadRequest, "invalid_directory_reconcile", "External ID and user ID are required"))
		return
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(http.StatusInternalServerError, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	var syncStartedAt time.Time
	if request.PreviousExternalID != "" {
		value, exists := contactSyncJobs.Load(s)
		if exists {
			job := value.(*contactSyncJob)
			job.mu.RLock()
			syncStartedAt = job.StartedAt
			complete := job.Status == "succeeded" && job.FailedDepartments == 0
			job.mu.RUnlock()
			if !complete {
				exists = false
			}
		}
		if !exists {
			writeError(w, r, NewHTTPError(http.StatusConflict, "directory_sync_not_complete", "A complete successful sync is required to move a previous account mapping"))
			return
		}
	}
	if err := store.reconcileDirectoryEmployee(r.Context(), request.ExternalID, request.UserID, request.PreviousExternalID, syncStartedAt); err != nil {
		writeError(w, r, err)
		return
	}
	s.recordAdminAudit(r, actor, "reconcile", "directory_employee", request.ExternalID, "", map[string]any{"admin_user_id": request.UserID, "previous_mapping_replaced": request.PreviousExternalID != ""})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "external_id": request.ExternalID, "admin_user_id": request.UserID})
}
