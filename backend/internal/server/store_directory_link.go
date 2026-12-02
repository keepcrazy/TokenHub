package server

import (
	"context"
	"fmt"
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
		if err := tx.Model(&DirectoryEmployee{}).
			Where("admin_user_id = ? AND id <> ?", user.ID, employee.ID).
			Updates(map[string]any{"admin_user_id": "", "assigned_at": nil}).Error; err != nil {
			return fmt.Errorf("clear previous directory mapping: %w", err)
		}
		now := time.Now().UTC()
		result := tx.Model(&DirectoryEmployee{}).
			Where("id = ?", employee.ID).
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
