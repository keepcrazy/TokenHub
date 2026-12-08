package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContactSyncRequiresExistingPlatformAdminPrivileges(t *testing.T) {
	store := NewMemoryStore()
	app := NewWithConfig(store, Config{}).Handler()
	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/admin/contact-sync/run"},
		{http.MethodGet, "/api/admin/contact-sync/status"},
		{http.MethodGet, "/api/admin/contact-sync/candidates"},
		{http.MethodPost, "/api/admin/contact-sync/provision-preview"},
		{http.MethodPost, "/api/admin/contact-sync/provision"},
		{http.MethodPost, "/api/admin/contact-sync/issue-key"},
		{http.MethodPost, "/api/admin/contact-sync/link"},
		{http.MethodPost, "/api/admin/contact-sync/reconcile"},
		{http.MethodPost, "/api/admin/contact-sync/bind-project"},
		{http.MethodPost, "/api/admin/contact-sync/deactivate"},
	}
	for _, role := range []string{"admin", "system_admin", "team_leader", "project_admin", "security_admin", "security", "user", "viewer"} {
		user, err := store.CreateAdminUser(AdminUser{ID: "cs-role-" + role, Username: "cs-role-" + role, Name: role, Email: role + "@example.test", Role: role, Status: StatusActive}, "role-test-password")
		if err != nil {
			t.Fatal(err)
		}
		_, session, err := store.CreateAdminSession(user.ID, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		for _, route := range routes {
			t.Run(role+"/"+route.path, func(t *testing.T) {
				for _, wrongMethod := range []bool{false, true} {
					method := route.method
					if wrongMethod {
						if method == http.MethodGet {
							method = http.MethodPost
						} else {
							method = http.MethodGet
						}
					}
					request := httptest.NewRequest(method, route.path, strings.NewReader("{}"))
					request.Header.Set("Authorization", "Bearer "+session.Token)
					request.Header.Set("Content-Type", "application/json")
					response := httptest.NewRecorder()
					app.ServeHTTP(response, request)
					if isPlatformAdminRole(role) {
						if response.Code == http.StatusForbidden || response.Code == http.StatusUnauthorized {
							t.Fatalf("existing administrator rejected: status=%d body=%s", response.Code, response.Body.String())
						}
						if wrongMethod && response.Code != http.StatusMethodNotAllowed {
							t.Fatalf("wrong-method status=%d", response.Code)
						}
					} else if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "admin_forbidden") {
						t.Fatalf("role %q accessed route: status=%d body=%s", role, response.Code, response.Body.String())
					}
				}
			})
		}
	}
	request := httptest.NewRequest(http.MethodGet, "/api/admin/contact-sync/candidates", nil)
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous candidates status=%d", response.Code)
	}
}
