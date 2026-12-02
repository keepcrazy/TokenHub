package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProvisionEndpointCreatesAccountWithoutIssuingKey(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team_provision_test", Name: "Provision team", Status: StatusActive})
	project := store.CreateProject(Project{ID: "project_provision_test", Name: "Provision project", TeamID: "team_provision_test", Status: StatusActive})
	if err := store.db.Create(&DirectoryEmployee{ID: "directory_provision_test", Source: directorySourceFeishu, ExternalID: "union_provision_test", Name: "王瑞东", EmployeeNo: "00001"}).Error; err != nil {
		t.Fatal(err)
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token", FeishuEmailDomain: "suijin.com"}).Handler()
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision", strings.NewReader(`{"external_ids":["union_provision_test"],"project_id":"`+project.ID+`"}`))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("provision status = %d: %s", response.Code, response.Body.String())
	}
	var payload struct {
		Success int                        `json:"success"`
		Failed  int                        `json:"failed"`
		Results []directoryProvisionResult `json:"results"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success != 1 || payload.Failed != 0 || len(payload.Results) != 1 || payload.Results[0].AdminUser.ID == "" {
		t.Fatalf("provision response = %+v", payload)
	}
	if strings.Contains(response.Body.String(), `"api_key"`) || strings.Contains(response.Body.String(), "sk_") {
		t.Fatalf("provision unexpectedly issued a key: %s", response.Body.String())
	}
	if keys := store.ListAPIKeys(); len(keys) != 0 {
		t.Fatalf("provision created %d API keys", len(keys))
	}
	if got := payload.Results[0].AdminUser.TeamID; got != project.TeamID {
		t.Fatalf("provision team = %q, want the project team %q", got, project.TeamID)
	}
}

func TestProvisionEndpointRejectsProjectOutsideActorScope(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team_scope_a", Name: "Team A", Status: StatusActive})
	store.CreateResource("teams", AdminResource{ID: "team_scope_b", Name: "Team B", Status: StatusActive})
	own := store.CreateProject(Project{ID: "project_scope_a", Name: "Own", TeamID: "team_scope_a", Status: StatusActive})
	foreign := store.CreateProject(Project{ID: "project_scope_b", Name: "Foreign", TeamID: "team_scope_b", Status: StatusActive})
	for _, externalID := range []string{"union_scope_a", "union_scope_b"} {
		if err := store.db.Create(&DirectoryEmployee{ID: "dir_" + externalID, Source: directorySourceFeishu, ExternalID: externalID, Name: "员工 " + externalID}).Error; err != nil {
			t.Fatal(err)
		}
	}
	leader, err := store.CreateAdminUser(AdminUser{ID: "usr_scope_leader", Username: "team_leader_scope", Name: "Leader", Email: "leader-scope@suijin.com", Role: "team_leader", TeamID: "team_scope_a", Status: StatusActive}, "scope-leader-password")
	if err != nil {
		t.Fatal(err)
	}
	_, session, err := store.CreateAdminSession(leader.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app := NewWithConfig(store, Config{FeishuEmailDomain: "suijin.com"}).Handler()
	provision := func(project Project, externalID string) int {
		t.Helper()
		body := strings.NewReader(`{"external_ids":["` + externalID + `"],"project_id":"` + project.ID + `"}`)
		request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/provision", body)
		request.Header.Set("Authorization", "Bearer "+session.Token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		app.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("provision status = %d: %s", response.Code, response.Body.String())
		}
		var payload struct {
			Success int                        `json:"success"`
			Failed  int                        `json:"failed"`
			Results []directoryProvisionResult `json:"results"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Failed > 0 && !strings.Contains(payload.Results[0].Error, "Project is not available for this user") {
			t.Fatalf("foreign project error = %q", payload.Results[0].Error)
		}
		return payload.Success
	}
	if got := provision(foreign, "union_scope_b"); got != 0 {
		t.Fatalf("team leader provisioned %d accounts into a foreign project", got)
	}
	if got := provision(own, "union_scope_a"); got != 1 {
		t.Fatalf("team leader provisioned %d accounts into its own project", got)
	}
}
