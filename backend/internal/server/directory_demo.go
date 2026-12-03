package server

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// seedContactSyncDemo is opt-in, additive, and restricted to reserved cs-demo IDs.
// It never resets existing account bindings, disabled accounts, or manual test edits.
func seedContactSyncDemo(store *GormStore) error {
	return store.db.Transaction(func(tx *gorm.DB) error {
		var realRows int64
		if err := tx.Model(&DirectoryEmployee{}).Where("external_id NOT LIKE ?", "cs-demo-%").Count(&realRows).Error; err != nil {
			return err
		}
		if realRows != 0 {
			return fmt.Errorf("contact sync demo requires a separate database without real directory records")
		}
		team := AdminResource{ID: "team_cs_demo", Kind: "teams", Name: "Contact Sync Demo Team", Status: StatusActive}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&team).Error; err != nil {
			return err
		}
		project := Project{ID: "prj_cs_demo", Name: "Contact Sync Demo Project", TeamID: team.ID, Status: StatusActive, ModelAccessMode: "all"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&project).Error; err != nil {
			return err
		}
		for _, kind := range []string{"matched", "departed", "suggested", "unseen"} {
			id := "cs-demo-" + kind
			var count int64
			if err := tx.Model(&AdminUser{}).Where("id = ?", id).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				// Random passwords prevent shared, published fixture credentials from
				// becoming a login backdoor. Testers use the existing platform admin.
				password, err := randomHex(24)
				if err != nil {
					return err
				}
				if _, err := createAdminUser(tx, AdminUser{ID: id, Username: id, Name: "Demo " + kind, Email: id + "@example.test", Role: "user", TeamID: team.ID, Status: StatusActive}, password); err != nil {
					return err
				}
			}
			if kind == "matched" || kind == "departed" || kind == "unseen" {
				raw := GenerateAPIKeyWithOptions("thk_", 32)
				prefix, suffix := PrefixSuffix(raw)
				key := APIKey{ID: id + "-key", ProjectID: project.ID, OwnerUserID: id, Name: "Demo " + kind + " Key", KeyHash: HashSecret(raw), KeyPrefix: prefix, KeySuffix: suffix, Status: StatusActive, ModelAccessMode: "all", Group: "demo"}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&key).Error; err != nil {
					return err
				}
			}
		}
		now := time.Now().UTC()
		for i := 1; i <= 26; i++ {
			id := fmt.Sprintf("cs-demo-new-%02d", i)
			full, initials := directoryPinyin(fmt.Sprintf("Demo Employee %02d", i))
			row := DirectoryEmployee{ID: id, Source: directorySourceFeishu, ExternalID: id, Name: fmt.Sprintf("Demo Employee %02d", i), EmployeeNo: fmt.Sprintf("SYN-%03d", i), PinyinFull: full, Initials: initials, DepartmentPath: "Demo Company / Engineering", Departments: "[]", IsActivated: true, LastSeenAt: now, JoinTime: now.Unix() - int64(i)*86400}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		for _, kind := range []string{"matched", "departed", "suggested", "claim"} {
			id := "cs-demo-" + kind
			row := DirectoryEmployee{ID: id, Source: directorySourceFeishu, ExternalID: id, Name: "Demo " + kind, EmployeeNo: "SYN-" + kind, DepartmentPath: "Demo Company / Operations", Departments: "[]", IsActivated: true, LastSeenAt: now, ProjectID: project.ID}
			if kind == "matched" || kind == "departed" {
				row.AdminUserID = id
				row.Username = id
				row.Email = id + "@example.test"
				row.AssignedAt = &now
			}
			if kind == "departed" {
				row.LastSeenAt = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Server) runContactSyncDemo(job *contactSyncJob) {
	store, ok := s.store.(*GormStore)
	var err error
	if !ok {
		err = fmt.Errorf("contact sync demo requires GormStore")
	} else {
		err = store.db.WithContext(context.Background()).Model(&DirectoryEmployee{}).Where("external_id LIKE ? AND external_id <> ?", "cs-demo-%", "cs-demo-departed").Update("last_seen_at", time.Now().UTC()).Error
	}
	job.mu.Lock()
	if err != nil {
		job.Status = "failed"
		job.Error = err.Error()
	} else {
		job.Status = "succeeded"
		job.Departments = 2
		job.Employees = 29
	}
	job.FinishedAt = time.Now().UTC()
	job.mu.Unlock()
	if err == nil {
		contactSyncSuccessfulJob.Store(s, job)
	}
}
