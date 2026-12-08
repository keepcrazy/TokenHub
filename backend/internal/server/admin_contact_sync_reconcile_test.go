package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newReconcileTestServer(t *testing.T) (*MemoryStore, *Server, AdminUser) {
	t.Helper()
	store := NewMemoryStore()
	store.CreateResource("teams", AdminResource{ID: "team-reconcile-test", Name: "Reconcile team", Status: StatusActive})
	if _, err := store.CreateAdminUser(AdminUser{ID: "user-reconcile-admin", Username: "reconcile-admin", Name: "Reconcile Admin", Email: "reconcile-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateAdminUser(AdminUser{ID: "user-reconcile-target", Username: "unseen-user", Name: "黄蓉", Email: "unseen@example.test", Role: "user", Status: StatusActive, TeamID: "team-reconcile-test"}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(store, Config{AdminToken: "dev_admin_token"})
	t.Cleanup(func() { contactSyncJobs.Delete(server) })
	return store, server, user
}

func requestReconcile(t *testing.T, handler http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/reconcile", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer dev_admin_token")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestContactSyncReconcileClaimsUnseenAccount(t *testing.T) {
	store, server, user := newReconcileTestServer(t)
	if err := store.db.Create(&DirectoryEmployee{ID: "dir-reconcile-new", Source: directorySourceFeishu, ExternalID: "union-huang-rong", Name: "黄容"}).Error; err != nil {
		t.Fatal(err)
	}
	response := requestReconcile(t, server.Handler(), `{"external_id":"union-huang-rong","user_id":"`+user.ID+`"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("reconcile status=%d body=%s", response.Code, response.Body.String())
	}
	var employee DirectoryEmployee
	if err := store.db.First(&employee, "id = ?", "dir-reconcile-new").Error; err != nil {
		t.Fatal(err)
	}
	if employee.AdminUserID != user.ID || employee.Name != "黄容" {
		t.Fatalf("reconcile result = %+v", employee)
	}
}

func TestContactSyncReconcileRequiresExplicitOldMappingConfirmation(t *testing.T) {
	store, server, user := newReconcileTestServer(t)
	assigned := time.Now().UTC().Add(-time.Hour)
	if err := store.db.Create(&[]DirectoryEmployee{
		{ID: "dir-reconcile-old", Source: directorySourceFeishu, ExternalID: "union-old", Name: "黄蓉", AdminUserID: user.ID, AssignedAt: &assigned},
		{ID: "dir-reconcile-new", Source: directorySourceFeishu, ExternalID: "union-new", Name: "黄容"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	response := requestReconcile(t, server.Handler(), `{"external_id":"union-new","user_id":"`+user.ID+`"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "directory_account_already_bound") {
		t.Fatalf("missing confirmation status=%d body=%s", response.Code, response.Body.String())
	}
	var oldRow, newRow DirectoryEmployee
	if err := store.db.First(&oldRow, "id = ?", "dir-reconcile-old").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.First(&newRow, "id = ?", "dir-reconcile-new").Error; err != nil {
		t.Fatal(err)
	}
	if oldRow.AdminUserID != user.ID || newRow.AdminUserID != "" {
		t.Fatalf("conflict changed mapping: old=%+v new=%+v", oldRow, newRow)
	}
	response = requestReconcile(t, server.Handler(), `{"external_id":"union-new","user_id":"`+user.ID+`","previous_external_id":"union-old"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "directory_sync_not_complete") {
		t.Fatalf("unverified move status=%d body=%s", response.Code, response.Body.String())
	}
	contactSyncJobs.Store(server, &contactSyncJob{Status: "succeeded", FailedDepartments: 0, StartedAt: time.Now().UTC()})
	response = requestReconcile(t, server.Handler(), `{"external_id":"union-new","user_id":"`+user.ID+`","previous_external_id":"union-old"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("confirmed reconcile status=%d body=%s", response.Code, response.Body.String())
	}
	oldRow = DirectoryEmployee{}
	newRow = DirectoryEmployee{}
	if err := store.db.First(&oldRow, "id = ?", "dir-reconcile-old").Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.First(&newRow, "id = ?", "dir-reconcile-new").Error; err != nil {
		t.Fatal(err)
	}
	if oldRow.AdminUserID != "" || oldRow.AssignedAt != nil || newRow.AdminUserID != user.ID {
		t.Fatalf("confirmed reconcile result: old=%+v new=%+v", oldRow, newRow)
	}
}

func TestContactSyncReconcileRejectsTargetBoundToOtherAccount(t *testing.T) {
	store, server, user := newReconcileTestServer(t)
	other, err := store.CreateAdminUser(AdminUser{ID: "user-reconcile-other", Username: "other-user", Name: "Other", Email: "other@example.test", Role: "user", Status: StatusActive, TeamID: "team-reconcile-test"}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&DirectoryEmployee{ID: "dir-reconcile-target", Source: directorySourceFeishu, ExternalID: "union-target", Name: "Target", AdminUserID: other.ID}).Error; err != nil {
		t.Fatal(err)
	}
	response := requestReconcile(t, server.Handler(), `{"external_id":"union-target","user_id":"`+user.ID+`"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "directory_employee_already_bound") {
		t.Fatalf("target conflict status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestContactSyncReconcileRejectsPreviouslySeenMapping(t *testing.T) {
	store, server, user := newReconcileTestServer(t)
	seenAt := time.Now().UTC()
	if err := store.db.Create(&[]DirectoryEmployee{
		{ID: "dir-reconcile-active-old", Source: directorySourceFeishu, ExternalID: "union-active-old", Name: "Still Present", AdminUserID: user.ID, LastSeenAt: seenAt},
		{ID: "dir-reconcile-new", Source: directorySourceFeishu, ExternalID: "union-new", Name: "New Person"},
	}).Error; err != nil {
		t.Fatal(err)
	}
	contactSyncJobs.Store(server, &contactSyncJob{Status: "succeeded", StartedAt: seenAt.Add(-time.Minute)})
	response := requestReconcile(t, server.Handler(), `{"external_id":"union-new","user_id":"`+user.ID+`","previous_external_id":"union-active-old"}`)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "directory_previous_mapping_not_departed") {
		t.Fatalf("active previous mapping status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestContactSyncReconcileIdempotentForExistingMapping(t *testing.T) {
	store, server, user := newReconcileTestServer(t)
	if err := store.db.Create(&DirectoryEmployee{ID: "dir-reconcile-same", Source: directorySourceFeishu, ExternalID: "union-same", Name: "Same", AdminUserID: user.ID}).Error; err != nil {
		t.Fatal(err)
	}
	response := requestReconcile(t, server.Handler(), `{"external_id":"union-same","user_id":"`+user.ID+`"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("same mapping should be idempotent: status=%d body=%s", response.Code, response.Body.String())
	}
}
