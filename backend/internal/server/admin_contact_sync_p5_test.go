package server

import (
	"testing"
	"time"
)

func TestContactSyncDisabledKeyAndAccountTakeEffectImmediately(t *testing.T) {
	store := NewMemoryStore()
	user, err := store.CreateAdminUser(AdminUser{
		Username: "departed-user",
		Email:    "departed-user@example.test",
		Name:     "Departed User",
		Role:     "user",
		Status:   StatusActive,
	}, "test-password")
	if err != nil {
		t.Fatal(err)
	}
	project := store.CreateProject(Project{Name: "Contact Sync Test"})
	key, secret, err := store.CreateAPIKey(project.ID, APIKey{
		Name:        "Departed User",
		OwnerUserID: user.ID,
		Status:      StatusActive,
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); err != nil {
		t.Fatalf("active key rejected before disposition: %v", err)
	}
	if _, err := store.UpdateAPIKey(key.ID, APIKey{Status: StatusDisabled}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ValidateAPIKey(secret, "127.0.0.1"); err == nil || AsHTTPError(err).Code != "api_key_disabled" {
		t.Fatalf("disabled key remained usable: %v", err)
	}
	if _, err := store.UpdateAdminUser(user.ID, AdminUser{Status: StatusDisabled}, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.AuthenticateAdminUser(user.Username, "test-password", time.Hour); err == nil || AsHTTPError(err).Code != "admin_user_disabled" {
		t.Fatalf("disabled account could still log in: %v", err)
	}
}
