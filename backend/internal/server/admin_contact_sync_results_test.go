package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProvisionThreeEmployeesKeepsProjectTeamAndEmailSequence(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "exit-admin", Username: "exit-admin", Name: "Exit Admin", Email: "exit-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	store.CreateResource("teams", AdminResource{ID: "team-exit-test", Name: "Exit team", Status: StatusActive})
	store.CreateProject(Project{ID: "project-exit-test", Name: "Exit project", TeamID: "team-exit-test", Status: StatusActive})
	names := map[string]string{"union-exit-a": "陈志强", "union-exit-b": "陈周琴", "union-exit-c": "王瑞东"}
	for externalID, name := range names {
		if err := store.db.Create(&DirectoryEmployee{ID: "dir-" + externalID, Source: directorySourceFeishu, ExternalID: externalID, Name: name}).Error; err != nil {
			t.Fatal(err)
		}
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	body := `{"external_ids":["union-exit-a","union-exit-b","union-exit-c"],"project_id":"project-exit-test","team_id":"team-exit-test"}`
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("provision status=%d body=%s", response.Code, response.Body.String())
	}
	emails := map[string]string{}
	for _, result := range func() []directoryProvisionResult {
		var payload struct {
			Results []directoryProvisionResult `json:"results"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.Results
	}() {
		if result.Error != "" || result.AdminUser.ID == "" {
			t.Fatalf("provision failed for %s: %+v", result.ExternalID, result)
		}
		emails[result.ExternalID] = result.Email
		if result.AdminUser.TeamID != "team-exit-test" {
			t.Fatalf("team for %s = %q", result.ExternalID, result.AdminUser.TeamID)
		}
	}
	if emails["union-exit-a"] != "czq@suijin.com" || emails["union-exit-b"] != "czq1@suijin.com" || emails["union-exit-c"] != "wrd@suijin.com" {
		t.Fatalf("email sequence = %#v", emails)
	}
	var rows []DirectoryEmployee
	if err := store.db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("directory rows = %d", len(rows))
	}
	for _, row := range rows {
		if row.AdminUserID == "" || row.ProjectID != "project-exit-test" || row.AssignedAt == nil {
			t.Fatalf("incomplete mapping: %+v", row)
		}
	}
}

func TestProvisionReturnsPerItemResultsAndKeepsPlaintextOutOfAudit(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "provision-admin", Username: "provision-admin", Name: "Provision Admin", Email: "provision-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	store.CreateResource("teams", AdminResource{ID: "team-partial-test", Name: "Partial team", Status: StatusActive})
	store.CreateProject(Project{ID: "project-partial-test", Name: "Partial project", TeamID: "team-partial-test", Status: StatusActive})
	if err := store.db.Create(&DirectoryEmployee{ID: "dir-partial-ok", Source: directorySourceFeishu, ExternalID: "union-partial-ok", Name: "王瑞东", EmployeeNo: "00001"}).Error; err != nil {
		t.Fatal(err)
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	body := `{"external_ids":["union-partial-ok","union-partial-missing"],"project_id":"project-partial-test","team_id":"team-partial-test"}`
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("provision status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Success int                        `json:"success"`
		Failed  int                        `json:"failed"`
		Results []directoryProvisionResult `json:"results"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success != 1 || payload.Failed != 1 || len(payload.Results) != 2 {
		t.Fatalf("per-item result = %+v", payload)
	}
	first, second := payload.Results[0], payload.Results[1]
	if first.ExternalID != "union-partial-ok" || first.Error != "" || first.Username != "wangruidong" || first.Email != "wrd@suijin.com" || first.InitialPassword != "Wrd@123" {
		t.Fatalf("successful item = %+v", first)
	}
	if second.ExternalID != "union-partial-missing" || second.Error == "" || second.AdminUser.ID != "" {
		t.Fatalf("failed item = %+v", second)
	}
	for _, event := range store.ListAuditEvents() {
		if event.Action != "provision" {
			continue
		}
		snapshot := event.BeforeSnapshot + event.AfterSnapshot + event.Message
		if strings.Contains(snapshot, "Wrd@123") || strings.Contains(snapshot, "initial_password") {
			t.Fatalf("audit event leaked plaintext credentials: %+v", event)
		}
	}
}
