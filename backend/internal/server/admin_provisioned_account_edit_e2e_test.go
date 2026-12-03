package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// An operator provisions a directory employee, then fixes the generated
// username, email, and password through the normal account editor. The edited
// credentials must work for a real login and the directory snapshot must follow.
func TestProvisionedAccountEditRoundTripsToLogin(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team_e2e", Name: "E2E team", Status: StatusActive})
	project := store.CreateProject(Project{ID: "project_e2e", Name: "E2E project", TeamID: "team_e2e", Status: StatusActive})
	if err := store.db.Create(&DirectoryEmployee{
		ID: "dir_e2e", Source: directorySourceFeishu, ExternalID: "union_e2e",
		Name: "端到端员工", EmployeeNo: "00099",
	}).Error; err != nil {
		t.Fatal(err)
	}
	app := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	// The bare AdminToken path resolves to the first stored user, and this test
	// provisions ordinary accounts, so log in as a real platform admin instead.
	const adminPassword = "e2e-admin-password"
	if _, err := store.CreateAdminUser(AdminUser{
		ID: "usr_e2e_admin", Username: "e2e-admin", Name: "E2E admin",
		Email: "e2e-admin@suijin.com", Role: "admin", Status: StatusActive,
	}, adminPassword); err != nil {
		t.Fatal(err)
	}
	var adminToken string
	{
		login := doJSON(t, app, http.MethodPost, "/api/admin/auth/login", map[string]any{
			"identity": "e2e-admin", "password": adminPassword,
		}, "")
		var payload struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal([]byte(login.Body), &payload); err != nil || payload.Token == "" {
			t.Fatalf("admin login failed: status=%d body=%s", login.Code, login.Body)
		}
		adminToken = payload.Token
	}

	provision := doJSON(t, app, http.MethodPost, "/api/admin/contact-sync/provision", map[string]any{
		"external_ids": []string{"union_e2e"},
		"project_id":   project.ID,
	}, adminToken)
	if provision.Code != http.StatusOK {
		t.Fatalf("provision status = %d: %s", provision.Code, provision.Body)
	}
	var provisioned struct {
		Success int `json:"success"`
		Results []struct {
			ExternalID      string `json:"external_id"`
			InitialPassword string `json:"initial_password"`
			AdminUser       struct {
				ID       string `json:"id"`
				Username string `json:"username"`
				Email    string `json:"email"`
				TeamID   string `json:"team_id"`
			} `json:"admin_user"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(provision.Body), &provisioned); err != nil {
		t.Fatal(err)
	}
	if provisioned.Success != 1 || len(provisioned.Results) != 1 {
		t.Fatalf("provision response = %s", provision.Body)
	}
	result := provisioned.Results[0]
	if result.AdminUser.ID == "" || result.AdminUser.TeamID != project.TeamID {
		t.Fatalf("provisioned team = %q, want %q: %s", result.AdminUser.TeamID, project.TeamID, provision.Body)
	}

	const (
		newUsername = "e2e-edited-account"
		newEmail    = "e2e-edited@suijin.com"
		newPassword = "E2eEdited@2026"
	)
	patch := doJSON(t, app, http.MethodPatch, "/api/admin/users/"+result.AdminUser.ID, map[string]any{
		"username": newUsername,
		"email":    newEmail,
		"password": newPassword,
	}, adminToken)
	if patch.Code != http.StatusOK {
		t.Fatalf("account edit status = %d: %s", patch.Code, patch.Body)
	}
	var edited AdminUser
	if err := json.Unmarshal([]byte(patch.Body), &edited); err != nil {
		t.Fatal(err)
	}
	if edited.Username != newUsername || edited.Email != newEmail {
		t.Fatalf("edited identity = %q/%q, want the request values", edited.Username, edited.Email)
	}
	// The edit only sent identity fields, so the team must survive.
	if edited.TeamID != project.TeamID {
		t.Fatalf("edited team = %q, want %q", edited.TeamID, project.TeamID)
	}

	var directory DirectoryEmployee
	if err := store.db.First(&directory, "id = ?", "dir_e2e").Error; err != nil {
		t.Fatal(err)
	}
	if directory.Username != newUsername || directory.Email != newEmail {
		t.Fatalf("directory identity = %q/%q, want the edited values", directory.Username, directory.Email)
	}
	if directory.InitialPassword != "" {
		t.Fatalf("temporary password survived the reset: %q", directory.InitialPassword)
	}
	if directory.AdminUserID != result.AdminUser.ID || directory.ProjectID != project.ID {
		t.Fatalf("directory mapping = %q/%q, want the original binding", directory.AdminUserID, directory.ProjectID)
	}

	// The temporary password must be dead and the edited one must authenticate.
	stale := doJSON(t, app, http.MethodPost, "/api/admin/auth/login", map[string]any{
		"identity": newUsername, "password": result.InitialPassword,
	}, "")
	if stale.Code == http.StatusOK {
		t.Fatalf("the temporary password still authenticates: %s", stale.Body)
	}
	login := doJSON(t, app, http.MethodPost, "/api/admin/auth/login", map[string]any{
		"identity": newUsername, "password": newPassword,
	}, "")
	if login.Code != http.StatusOK || !strings.Contains(login.Body, `"token"`) {
		t.Fatalf("edited credentials failed to log in: status=%d body=%s", login.Code, login.Body)
	}

	// Audit records the edit but never the plaintext password.
	for _, event := range store.ListAuditEvents() {
		for _, snapshot := range []string{event.AfterSnapshot, event.BeforeSnapshot, event.Message} {
			if strings.Contains(snapshot, newPassword) || strings.Contains(snapshot, result.InitialPassword) {
				t.Fatalf("audit event leaked a plaintext password: %#v", event)
			}
		}
	}
	var edits int
	for _, event := range store.ListAuditEvents() {
		if event.Action == "update" && event.ResourceID == result.AdminUser.ID {
			edits++
		}
	}
	if edits != 1 {
		t.Fatalf("account edit audit events = %d, want 1", edits)
	}
}
