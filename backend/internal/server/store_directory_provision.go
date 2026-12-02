package server

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

type directoryProvisionInput struct {
	ExternalID string
	ProjectID  string
	Username   string
	Email      string
	Password   string
}

type directoryProvisionResult struct {
	ExternalID      string    `json:"external_id"`
	AdminUser       AdminUser `json:"admin_user,omitempty"`
	Username        string    `json:"username,omitempty"`
	Email           string    `json:"email,omitempty"`
	InitialPassword string    `json:"initial_password,omitempty"`
	Error           string    `json:"error,omitempty"`
}

type directoryProvisionOutcome struct {
	User     AdminUser
	Username string
	Email    string
	Password string
}

func (s *GormStore) provisionDirectoryEmployee(ctx context.Context, input directoryProvisionInput, emailDomain string) (directoryProvisionOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var created AdminUser
	var outcome directoryProvisionOutcome
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var employee DirectoryEmployee
		if err := tx.Where("source = ? AND external_id = ?", directorySourceFeishu, input.ExternalID).First(&employee).Error; err != nil {
			return notFound(err, "directory_employee_not_found", "Directory employee not found")
		}
		if employee.AdminUserID != "" {
			return NewHTTPError(409, "directory_employee_already_bound", "Directory employee already has an account")
		}
		var project Project
		if err := tx.First(&project, "id = ?", input.ProjectID).Error; err != nil {
			return notFound(err, "project_not_found", "Project not found")
		}
		if project.Status != "" && project.Status != StatusActive {
			return NewHTTPError(400, "project_inactive", "Only an active project can be assigned")
		}
		// The team always comes from the project: a caller may only choose a
		// project, never a team inside it.
		teamID := strings.TrimSpace(project.TeamID)
		if teamID == "" {
			return NewHTTPError(400, "team_required", "Team ID is required")
		}
		if _, err := lockTeamForMutation(tx, teamID); err != nil {
			return err
		}
		var users []AdminUser
		if err := tx.Select("username", "email").Find(&users).Error; err != nil {
			return err
		}
		var directoryRows []DirectoryEmployee
		if err := tx.Select("username", "email").Where("username <> '' OR email <> ''").Find(&directoryRows).Error; err != nil {
			return err
		}
		usedUsernames := make([]string, 0, len(users)+len(directoryRows))
		usedEmails := make([]string, 0, len(users)+len(directoryRows))
		for _, user := range users {
			usedUsernames = append(usedUsernames, user.Username)
			usedEmails = append(usedEmails, user.Email)
		}
		for _, row := range directoryRows {
			usedUsernames = append(usedUsernames, row.Username)
			usedEmails = append(usedEmails, row.Email)
		}
		identity := directoryIdentityForName(employee.Name, employee.EmployeeNo, employee.ExternalID)
		identifiers := assignDirectoryIdentifiers(identity, emailDomain, usedUsernames, emailLocalParts(usedEmails, emailDomain))
		username, email, password := identifiers.Username, identifiers.Email, identity.Password
		if input.Username != "" {
			username = strings.TrimSpace(input.Username)
		}
		if input.Email != "" {
			email = strings.TrimSpace(input.Email)
		}
		if input.Password != "" {
			password = input.Password
		}
		if username == "" || email == "" || password == "" {
			return NewHTTPError(400, "invalid_directory_identity", "Username, email and password are required")
		}
		var createErr error
		created, createErr = createAdminUser(tx, AdminUser{
			Username: username, Name: employee.Name, Email: email, Role: "user", Status: StatusActive, TeamID: teamID,
		}, password)
		if createErr != nil {
			return createErr
		}
		now := time.Now().UTC()
		updates := map[string]any{
			"pinyin_full": identity.FullPinyin, "initials": identity.Initials,
			"username": username, "email": email, "initial_password": password,
			"project_id": project.ID, "admin_user_id": created.ID,
			"assigned_at": now, "updated_at": now,
		}
		result := tx.Model(&DirectoryEmployee{}).
			Where("source = ? AND external_id = ? AND admin_user_id = ''", directorySourceFeishu, input.ExternalID).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return NewHTTPError(409, "directory_employee_already_bound", "Directory employee was bound concurrently")
		}
		outcome = directoryProvisionOutcome{User: created, Username: username, Email: email, Password: password}
		return nil
	})
	return outcome, err
}

func emailLocalParts(emails []string, domain string) []string {
	suffix := "@" + strings.ToLower(strings.TrimSpace(domain))
	locals := make([]string, 0, len(emails))
	for _, email := range emails {
		email = strings.ToLower(strings.TrimSpace(email))
		if strings.HasSuffix(email, suffix) {
			locals = append(locals, strings.TrimSuffix(email, suffix))
		}
	}
	return locals
}

func provisionDirectoryErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprint(err)
}
