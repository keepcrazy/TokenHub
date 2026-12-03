package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

func (s *GormStore) linkDirectoryEmployee(ctx context.Context, externalID, userID string) error {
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
		if employee.AdminUserID == user.ID {
			return nil
		}
		if employee.AdminUserID != "" {
			return NewHTTPError(409, "directory_employee_already_bound", "Directory employee is already bound to another account")
		}
		var mappings int64
		if err := tx.Model(&DirectoryEmployee{}).Where("admin_user_id = ? AND id <> ?", user.ID, employee.ID).Count(&mappings).Error; err != nil {
			return err
		}
		if mappings != 0 {
			return NewHTTPError(409, "directory_account_already_bound", "Account is already bound; explicitly confirm its previous mapping through reconciliation")
		}
		now := time.Now().UTC()
		result := tx.Model(&DirectoryEmployee{}).
			Where("id = ? AND admin_user_id = ''", employee.ID).
			Updates(map[string]any{"admin_user_id": user.ID, "assigned_at": now, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return NewHTTPError(409, "directory_employee_changed", "Directory employee changed during link")
		}
		return nil
	})
}
