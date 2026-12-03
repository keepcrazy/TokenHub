package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContactSyncLinkAndBindProjectEndpoints(t *testing.T) {
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team-bind-test", Name: "Binding team", Status: StatusActive})
	store.CreateProject(Project{ID: "project-bind-test", Name: "Binding project", TeamID: "team-bind-test", Status: StatusActive})
	if _, err := store.CreateAdminUser(AdminUser{ID: "user-bind-admin", Username: "bind-admin", Name: "Bind Admin", Email: "bind-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateAdminUser(AdminUser{ID: "user-bind-test", Username: "bound-user", Name: "Bound User", Email: "bound@example.test", Role: "user", Status: StatusActive, TeamID: "team-bind-test"}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	assigned := time.Now().UTC().Add(-time.Hour)
	if err := store.db.Create(&[]DirectoryEmployee{
		{ID: "dir-old-link-test", Source: directorySourceFeishu, ExternalID: "union-old-link-test", Name: "Old", AssignedAt: &assigned},
		{ID: "dir-new-link-test", Source: directorySourceFeishu, ExternalID: "union-new-link-test", Name: "New"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	handler := NewWithConfig(store, Config{AdminToken: "dev_admin_token"}).Handler()
	doRequest := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer dev_admin_token")
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	link := doRequest("/api/admin/contact-sync/link", `{"external_id":"union-new-link-test","user_id":"`+user.ID+`"}`)
	if link.Code != http.StatusOK {
		t.Fatalf("link status=%d body=%s", link.Code, link.Body.String())
	}
	bind := doRequest("/api/admin/contact-sync/bind-project", `{"external_id":"union-new-link-test","project_id":"project-bind-test"}`)
	if bind.Code != http.StatusOK {
		t.Fatalf("bind-project status=%d body=%s", bind.Code, bind.Body.String())
	}
	var oldRow, newRow DirectoryEmployee
	if err := store.db.First(&oldRow, "id = ?", "dir-old-link-test").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.First(&newRow, "id = ?", "dir-new-link-test").Error; err != nil {
		t.Fatal(err)
	}
	if oldRow.AdminUserID != "" || oldRow.AssignedAt == nil || !oldRow.AssignedAt.Equal(assigned) || newRow.AdminUserID != user.ID || newRow.ProjectID != "project-bind-test" {
		t.Fatalf("unexpected link/bind result: old=%+v new=%+v", oldRow, newRow)
	}
	var count int64
	if err := store.db.Model(&DirectoryEmployee{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("link changed row count to %d, error=%v", count, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(link.Body.Bytes(), &payload); err != nil || payload["success"] != true {
		t.Fatalf("link response = %s err=%v", link.Body.String(), err)
	}
}
