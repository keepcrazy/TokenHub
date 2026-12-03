package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const directorySourceFeishu = "feishu"

type directorySourceMetadata struct {
	OpenID string `json:"open_id"`
	UserID string `json:"user_id"`
}

func (s *GormStore) upsertDirectorySnapshot(ctx context.Context, snapshot feishuSnapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if snapshot.FailedDepartments > 0 || snapshot.Error != "" {
		return fmt.Errorf("refuse incomplete directory snapshot: %s", snapshot.Error)
	}
	now := time.Now().UTC()
	rows := make([]DirectoryEmployee, 0, len(snapshot.Employees))
	for _, unionID := range snapshot.sortedEmployeeIDs() {
		employee := snapshot.Employees[unionID]
		metadata, err := json.Marshal(directorySourceMetadata{OpenID: employee.User.OpenID, UserID: employee.User.UserID})
		if err != nil {
			return fmt.Errorf("encode directory metadata: %w", err)
		}
		departmentIDs := append([]string(nil), employee.DepartmentIDs...)
		sort.Strings(departmentIDs)
		departments, err := json.Marshal(departmentIDs)
		if err != nil {
			return fmt.Errorf("encode directory departments: %w", err)
		}
		fullPinyin, initials := directoryPinyin(employee.User.Name)
		rows = append(rows, DirectoryEmployee{
			ID:             NewID("directory"),
			Source:         directorySourceFeishu,
			ExternalID:     unionID,
			SourceMetadata: string(metadata),
			Name:           employee.User.Name,
			EmployeeNo:     employee.User.EmployeeNo,
			JobTitle:       employee.User.JobTitle,
			PinyinFull:     fullPinyin,
			Initials:       initials,
			JoinTime:       employee.User.JoinTime,
			IsActivated:    employee.User.Status.Activated,
			IsResigned:     employee.User.Status.Resigned,
			IsFrozen:       employee.User.Status.Frozen,
			IsUnjoin:       employee.User.Status.Unjoin,
			IsExited:       employee.User.Status.Exited,
			Departments:    string(departments),
			DepartmentPath: departmentPath(snapshot.Departments, employee.DepartmentIDs),
			LastSeenAt:     now,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing []DirectoryEmployee
		if err := tx.Where("source = ?", directorySourceFeishu).Find(&existing).Error; err != nil {
			return err
		}
		existingByID := make(map[string]DirectoryEmployee, len(existing))
		for _, row := range existing {
			existingByID[row.ExternalID] = row
		}
		var changed []DirectoryEmployee
		var unchangedIDs []string
		for _, row := range rows {
			old, ok := existingByID[row.ExternalID]
			if ok && directorySyncFieldsEqual(old, row) {
				unchangedIDs = append(unchangedIDs, old.ID)
			} else {
				changed = append(changed, row)
			}
		}
		if len(unchangedIDs) > 0 {
			if err := tx.Model(&DirectoryEmployee{}).Where("id IN ?", unchangedIDs).Updates(map[string]any{
				"last_seen_at": now,
				"updated_at":   gorm.Expr("updated_at"),
			}).Error; err != nil {
				return err
			}
		}
		if len(changed) == 0 {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "source"}, {Name: "external_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"source_metadata", "name", "employee_no", "job_title", "pinyin_full", "initials", "join_time",
				"is_activated", "is_resigned", "is_frozen", "is_unjoin", "is_exited",
				"departments", "department_path", "last_seen_at",
			}),
		}).Create(&changed).Error
	})
}

func directorySyncFieldsEqual(a, b DirectoryEmployee) bool {
	return a.SourceMetadata == b.SourceMetadata && a.Name == b.Name && a.EmployeeNo == b.EmployeeNo &&
		a.JobTitle == b.JobTitle && a.PinyinFull == b.PinyinFull && a.Initials == b.Initials && a.JoinTime == b.JoinTime && a.IsActivated == b.IsActivated &&
		a.IsResigned == b.IsResigned && a.IsFrozen == b.IsFrozen && a.IsUnjoin == b.IsUnjoin &&
		a.IsExited == b.IsExited && a.Departments == b.Departments && a.DepartmentPath == b.DepartmentPath
}

func departmentPath(departments map[string]feishuDepartment, ids []string) string {
	bestID := ""
	bestDepth := -1
	for _, id := range ids {
		depth := departmentDepth(departments, id)
		if depth > bestDepth || (depth == bestDepth && (bestID == "" || id < bestID)) {
			bestID, bestDepth = id, depth
		}
	}
	if bestID == "" {
		return ""
	}
	path := make([]string, 0, bestDepth)
	for id := bestID; id != "" && id != "0"; id = departments[id].ParentID {
		department, ok := departments[id]
		if !ok {
			break
		}
		path = append(path, department.Name)
	}
	for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
		path[left], path[right] = path[right], path[left]
	}
	return strings.Join(path, " / ")
}

func departmentDepth(departments map[string]feishuDepartment, id string) int {
	depth := 0
	for id != "" && id != "0" {
		department, ok := departments[id]
		if !ok {
			return depth
		}
		depth++
		id = department.ParentID
	}
	return depth
}
