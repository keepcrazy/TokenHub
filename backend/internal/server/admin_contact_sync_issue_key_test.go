package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContactSyncIssueKeyReturnsPlaintextOnceAndUsesBoundProject(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "issue-admin", Username: "issue-admin", Name: "Issue Admin", Email: "issue-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	store.CreateProject(Project{ID: "issue-project", Name: "Issue project", Status: StatusActive})
	owner, err := store.CreateAdminUser(AdminUser{ID: "issue-owner", Username: "issue-owner", Name: "王瑞东", Email: "wrd@suijin.com", Role: "user", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&DirectoryEmployee{ID: "issue-directory", Source: directorySourceFeishu, ExternalID: "union-issue", Name: "王瑞东", ProjectID: "issue-project", AdminUserID: owner.ID}).Error; err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/issue-key", strings.NewReader(`{"external_id":"union-issue"}`))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	NewWithConfig(store, Config{AdminToken: "dev_admin_token"}).Handler().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("issue-key status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		APIKey               string `json:"api_key"`
		ProjectID            string `json:"project_id"`
		OwnerUserID          string `json:"owner_user_id"`
		Name                 string `json:"name"`
		PlainTextVisibleOnce bool   `json:"plain_text_visible_once"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.APIKey == "" || payload.ProjectID != "issue-project" || payload.OwnerUserID != owner.ID || payload.Name != "王瑞东" || !payload.PlainTextVisibleOnce {
		t.Fatalf("issue-key payload = %+v", payload)
	}
	keys := store.ListProjectKeys("issue-project")
	if len(keys) != 1 || keys[0].Name != "王瑞东" || keys[0].OwnerUserID != owner.ID {
		t.Fatalf("stored keys = %+v", keys)
	}
	if keys[0].KeyHash == payload.APIKey {
		t.Fatal("stored key must not contain plaintext")
	}
	if got, want := keys[0].Limits, (QuotaLimits{DailyTokens: 100_000_000, MaxConcurrency: 20}); got != want {
		t.Fatalf("issued key limits = %+v, want %+v", got, want)
	}
}

func TestContactSyncIssueKeyAddsNameSuffixAndAcceptsProjectOverride(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "issue-admin-2", Username: "issue-admin-2", Name: "Issue Admin", Email: "issue-admin-2@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	store.CreateProject(Project{ID: "issue-project-default", Name: "Default", Status: StatusActive})
	store.CreateProject(Project{ID: "issue-project-override", Name: "Override", Status: StatusActive})
	owner, err := store.CreateAdminUser(AdminUser{ID: "issue-owner-2", Username: "issue-owner-2", Name: "王瑞东", Email: "wrd2@suijin.com", Role: "user", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CreateAPIKey("issue-project-override", APIKey{Name: "王瑞东", OwnerUserID: owner.ID, Status: StatusActive}, "existing-secret"); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&DirectoryEmployee{ID: "issue-directory-2", Source: directorySourceFeishu, ExternalID: "union-issue-2", Name: "王瑞东", ProjectID: "issue-project-default", AdminUserID: owner.ID}).Error; err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/issue-key", strings.NewReader(`{"external_id":"union-issue-2","project_id":"issue-project-override"}`))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	NewWithConfig(store, Config{AdminToken: "dev_admin_token"}).Handler().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("issue-key status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Name      string `json:"name"`
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Name != "王瑞东2" || payload.ProjectID != "issue-project-override" {
		t.Fatalf("override payload = %+v", payload)
	}
}

func TestContactSyncIssueKeyApprovalDoesNotReturnPlaintext(t *testing.T) {
	store := NewMemoryStore()
	if _, err := store.CreateAdminUser(AdminUser{ID: "issue-admin-approval", Username: "issue-admin-approval", Name: "Issue Admin", Email: "issue-admin-approval@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	store.CreateProject(Project{ID: "issue-project-approval", Name: "Issue project", Status: StatusActive})
	owner, err := store.CreateAdminUser(AdminUser{ID: "issue-owner-approval", Username: "issue-owner-approval", Name: "合成员工", Email: "synthetic@suijin.com", Role: "user", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&DirectoryEmployee{ID: "issue-directory-approval", Source: directorySourceFeishu, ExternalID: "union-issue-approval", Name: "合成员工", ProjectID: "issue-project-approval", AdminUserID: owner.ID}).Error; err != nil {
		t.Fatal(err)
	}
	store.CreateResource("approval-flows", AdminResource{
		Name: "Contact sync Key approval", Status: StatusActive,
		Fields: map[string]any{"trigger": "api_key_create", "approver_role": "admin"},
	})
	response := doJSON(t, New(store).Handler(), http.MethodPost, "/api/admin/contact-sync/issue-key", map[string]any{"external_id": "union-issue-approval"}, "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("issue-key status=%d body=%s", response.Code, response.Body)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(response.Body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["approval_required"] != true || payload["api_key"] != nil || payload["plain_text_visible_once"] != nil || strings.Contains(response.Body, "thk_") {
		t.Fatalf("approval response leaked or omitted state: %s", response.Body)
	}
	if keys := store.ListProjectKeys("issue-project-approval"); len(keys) != 0 {
		t.Fatalf("approval created API keys: %+v", keys)
	}
	approvals := store.ListApprovalRequests()
	if len(approvals) != 1 || approvals[0].Trigger != "api_key_create" {
		t.Fatalf("approval requests = %+v", approvals)
	}
}
