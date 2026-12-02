package server

import (
	"context"
	"time"

	"gorm.io/gorm"
)

func (s *GormStore) bindDirectoryProject(ctx context.Context, externalID, projectID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var employee DirectoryEmployee
		if err := tx.Where("source = ? AND external_id = ?", directorySourceFeishu, externalID).First(&employee).Error; err != nil {
			return notFound(err, "directory_employee_not_found", "Directory employee not found")
		}
		if employee.AdminUserID == "" {
			return NewHTTPError(409, "directory_employee_unbound", "Directory employee must be linked before binding a project")
		}
		var project Project
		if err := tx.First(&project, "id = ?", projectID).Error; err != nil {
			return notFound(err, "project_not_found", "Project not found")
		}
		if project.Status != "" && project.Status != StatusActive {
			return NewHTTPError(400, "project_inactive", "Only an active project can be assigned")
		}
		now := time.Now().UTC()
		result := tx.Model(&DirectoryEmployee{}).
			Where("id = ? AND admin_user_id <> ''", employee.ID).
			Updates(map[string]any{"project_id": project.ID, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return NewHTTPError(409, "directory_employee_unbound", "Directory employee changed during project binding")
		}
		return nil
	})
}
