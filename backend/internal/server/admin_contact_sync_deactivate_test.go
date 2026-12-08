package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func contactDeactivateFixture(t *testing.T) (*GormStore, AdminUser, Project, time.Time) {
	t.Helper()
	s := NewMemoryStore()
	user, err := s.CreateAdminUser(AdminUser{Username: NewID("departed"), Email: NewID("departed") + "@example.test", Role: "user", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	project := s.CreateProject(Project{Name: "Departure test", Status: StatusActive})
	baseline := time.Now().UTC()
	if err := s.db.Create(&DirectoryEmployee{ID: "departed", Source: directorySourceFeishu, ExternalID: "departed", AdminUserID: user.ID, LastSeenAt: baseline.Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	return s, user, project, baseline
}

func TestContactSyncDeactivateAtomicallyDisablesOwnerKeysAndSessions(t *testing.T) {
	s, user, project, baseline := contactDeactivateFixture(t)
	_, session, err := s.CreateAdminSession(user.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID, Status: StatusActive}, "")
	if err != nil {
		t.Fatal(err)
	}
	got, count, err := s.deactivateDirectoryAccount(context.Background(), "departed", user.ID, baseline)
	if err != nil || got.Status != StatusDisabled || count != 1 {
		t.Fatalf("deactivate user=%+v count=%d err=%v", got, count, err)
	}
	if _, _, err := s.ValidateAPIKey(secret, "127.0.0.1"); err == nil {
		t.Fatal("key usable after deactivation")
	}
	if _, ok := s.ValidateAdminSession(session.Token); ok {
		t.Fatal("session usable after deactivation")
	}
	if _, _, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID}, ""); err == nil {
		t.Fatal("issued to inactive owner")
	}
}

func TestContactSyncDeactivateRejectsChangedMappingAndProtectsLastAdmin(t *testing.T) {
	s, user, project, baseline := contactDeactivateFixture(t)
	key, _, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID, Status: StatusActive}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.deactivateDirectoryAccount(context.Background(), "departed", "different-user", baseline); err == nil {
		t.Fatal("stale mapping accepted")
	}
	if err := s.db.Model(&AdminUser{}).Where("id = ?", user.ID).Update("role", "admin").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.deactivateDirectoryAccount(context.Background(), "departed", user.ID, baseline); err == nil {
		t.Fatal("last admin disabled")
	}
	got, _ := s.GetAPIKey(key.ID)
	if got.Status != StatusActive {
		t.Fatal("failed deactivation changed key")
	}
}

func TestAPIKeyInactiveOwnerGuardsCreateRotateUpdateAndValidate(t *testing.T) {
	s, user, project, _ := contactDeactivateFixture(t)
	key, secret, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID, Status: StatusActive}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAdminUser(user.ID, AdminUser{Status: StatusDisabled}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ValidateAPIKey(secret, "127.0.0.1"); err == nil {
		t.Fatal("active key with inactive owner accepted")
	}
	if _, _, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID}, ""); err == nil {
		t.Fatal("inactive owner accepted for creation")
	}
	if _, _, err := s.RotateAPIKey(key.ID, nil); err == nil {
		t.Fatal("inactive owner accepted for rotation")
	}
	if _, err := s.UpdateAPIKey(key.ID, APIKey{Status: StatusActive}); err == nil {
		t.Fatal("inactive owner accepted for activation")
	}
	unowned, _, err := s.CreateAPIKey(project.ID, APIKey{Status: StatusActive}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAPIKey(unowned.ID, APIKey{OwnerUserID: user.ID}); err == nil {
		t.Fatal("inactive owner accepted for assignment")
	}
}

func TestContactSyncDeactivateHTTPContractAndSyncGuard(t *testing.T) {
	s, user, project, baseline := contactDeactivateFixture(t)
	_, _, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID}, "")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := s.CreateAdminUser(AdminUser{Username: "deactivate-admin", Email: "deactivate-admin@example.test", Role: "admin", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	_, session, err := s.CreateAdminSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(s, Config{})
	t.Cleanup(func() { contactSyncJobs.Delete(server); contactSyncSuccessfulJob.Delete(server) })
	run := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/deactivate", strings.NewReader(`{"external_id":"departed","user_id":"`+user.ID+`"}`))
		request.Header.Set("Authorization", "Bearer "+session.Token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		return response
	}
	if response := run(); response.Code != http.StatusConflict {
		t.Fatalf("missing baseline status=%d body=%s", response.Code, response.Body.String())
	}
	contactSyncSuccessfulJob.Store(server, &contactSyncJob{Status: "succeeded", StartedAt: baseline})
	response := run()
	if response.Code != http.StatusOK {
		t.Fatalf("deactivate status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		UserID       string `json:"user_id"`
		Status       string `json:"status"`
		DisabledKeys int    `json:"disabled_keys"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.UserID != user.ID || payload.Status != StatusDisabled || payload.DisabledKeys != 1 {
		t.Fatalf("unexpected response %+v", payload)
	}
}

func TestContactSyncDeactivateUnseenRequiresCurrentClassification(t *testing.T) {
	s, user, project, baseline := contactDeactivateFixture(t)
	if _, err := s.UpdateAdminUser(user.ID, AdminUser{Name: "Unseen account"}, ""); err != nil {
		t.Fatal(err)
	}
	key, _, err := s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID, Status: StatusActive}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, session, err := s.CreateAdminSession(user.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := s.CreateAdminUser(AdminUser{Username: "unseen-admin", Email: "unseen-admin@example.test", Role: "admin", Status: StatusActive}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	_, adminSession, err := s.CreateAdminSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(s, Config{})
	t.Cleanup(func() { contactSyncJobs.Delete(server); contactSyncSuccessfulJob.Delete(server) })
	run := func(want int, errorCode string) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/admin/contact-sync/deactivate", strings.NewReader(`{"user_id":"`+user.ID+`"}`))
		request.Header.Set("Authorization", "Bearer "+adminSession.Token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != want || !strings.Contains(response.Body.String(), errorCode) {
			t.Fatalf("status=%d body=%s; want %d %s", response.Code, response.Body.String(), want, errorCode)
		}
	}
	run(http.StatusConflict, "directory_sync_not_complete")
	contactSyncSuccessfulJob.Store(server, &contactSyncJob{Status: "succeeded", StartedAt: baseline})
	run(http.StatusConflict, "directory_account_not_unseen") // Still bound.
	if err := s.db.Model(&DirectoryEmployee{}).Where("id = ?", "departed").Updates(map[string]any{"admin_user_id": "", "name": "\u3000Unseen account\u3000", "last_seen_at": baseline}).Error; err != nil {
		t.Fatal(err)
	}
	run(http.StatusConflict, "directory_account_not_unseen") // Suggested by name.
	if got, _ := s.GetAPIKey(key.ID); got.Status != StatusActive {
		t.Fatal("rejected deactivation changed the key")
	}
	if err := s.db.Model(&DirectoryEmployee{}).Where("id = ?", "departed").Update("last_seen_at", baseline.Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	run(http.StatusOK, `"disabled_keys":1`)
	if got, _ := s.GetAPIKey(key.ID); got.Status != StatusDisabled {
		t.Fatal("unseen account key was not disabled")
	}
	if _, ok := s.ValidateAdminSession(session.Token); ok {
		t.Fatal("unseen account session was not revoked")
	}
	run(http.StatusConflict, "directory_account_not_unseen") // No longer active.
}

func TestContactSyncDeactivateSerializesConcurrentKeyIssuance(t *testing.T) {
	s, user, project, baseline := contactDeactivateFixture(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, _, _ = s.CreateAPIKey(project.ID, APIKey{OwnerUserID: user.ID}, "")
	}()
	go func() {
		defer wg.Done()
		<-start
		if _, _, err := s.deactivateDirectoryAccount(context.Background(), "departed", user.ID, baseline); err != nil {
			t.Error(err)
		}
	}()
	close(start)
	wg.Wait()
	for _, key := range s.ListAPIKeys() {
		if key.OwnerUserID == user.ID && key.Status == StatusActive {
			t.Fatal("concurrent issuance left active owned key")
		}
	}
}
