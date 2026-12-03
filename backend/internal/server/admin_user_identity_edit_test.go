package server

import (
	"testing"
)

// An edit that says nothing about teams must not silently move the account out
// of its team; the contact-sync credential editor sends only identity fields.
func TestUpdateAdminUserKeepsTeamWhenOmitted(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	user, err := store.CreateAdminUser(AdminUser{
		Username: "keep-team", Name: "Keep Team", Email: "keep-team@example.test",
		Role: "user", Status: StatusActive, TeamID: "team-1",
	}, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.UpdateAdminUser(user.ID, AdminUser{Username: "keep-team-2"}, "new-password")
	if err != nil {
		t.Fatal(err)
	}
	if updated.TeamID != "team-1" {
		t.Fatalf("team = %q, want team-1", updated.TeamID)
	}
	if len(updated.TeamIDs) != 1 || updated.TeamIDs[0] != "team-1" {
		t.Fatalf("teams = %v, want [team-1]", updated.TeamIDs)
	}
}

// An explicit empty list is still a request to clear the assignment.
func TestUpdateAdminUserClearsTeamOnExplicitEmptyList(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	user, err := store.CreateAdminUser(AdminUser{
		Username: "clear-team", Name: "Clear Team", Email: "clear-team@example.test",
		Role: "user", Status: StatusActive, TeamID: "team-1",
	}, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.UpdateAdminUser(user.ID, AdminUser{TeamIDs: []string{}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if updated.TeamID != "" || len(updated.TeamIDs) != 0 {
		t.Fatalf("team=%q teams=%v, want both cleared", updated.TeamID, updated.TeamIDs)
	}
}

// Editing the identity of a provisioned account must keep the directory
// snapshot in step, and a password reset must retire the temporary one.
func TestUpdateAdminUserSyncsDirectoryIdentityAndClearsInitialPassword(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	user, err := store.CreateAdminUser(AdminUser{
		Username: "dir-identity", Name: "Dir Identity", Email: "dir-identity@example.test",
		Role: "user", Status: StatusActive, TeamID: "team-1",
	}, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	employee := DirectoryEmployee{
		ID: "dir-identity-row", Source: directorySourceFeishu, ExternalID: "union-identity",
		Name: "Dir Identity", Username: "dir-identity", Email: "dir-identity@example.test",
		InitialPassword: "initial-password", AdminUserID: user.ID, ProjectID: "project-1",
	}
	if err := db.Create(&employee).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateAdminUser(user.ID, AdminUser{
		Username: "dir-identity-2", Email: "dir-identity-2@example.test",
	}, "rotated-password"); err != nil {
		t.Fatal(err)
	}
	var got DirectoryEmployee
	if err := db.First(&got, "id = ?", employee.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Username != "dir-identity-2" || got.Email != "dir-identity-2@example.test" {
		t.Fatalf("directory identity = %q/%q, want the edited values", got.Username, got.Email)
	}
	if got.InitialPassword != "" {
		t.Fatalf("temporary password survived the reset: %q", got.InitialPassword)
	}
}

// Editing the username alone must not discard the temporary password, because
// the operator may still need to hand it over.
func TestUpdateAdminUserWithoutPasswordKeepsInitialPassword(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	user, err := store.CreateAdminUser(AdminUser{
		Username: "dir-keep-pw", Name: "Dir Keep", Email: "dir-keep@example.test",
		Role: "user", Status: StatusActive, TeamID: "team-1",
	}, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	employee := DirectoryEmployee{
		ID: "dir-keep-row", Source: directorySourceFeishu, ExternalID: "union-keep",
		Name: "Dir Keep", Username: "dir-keep-pw", Email: "dir-keep@example.test",
		InitialPassword: "initial-password", AdminUserID: user.ID, ProjectID: "project-1",
	}
	if err := db.Create(&employee).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateAdminUser(user.ID, AdminUser{Username: "dir-keep-pw-2"}, ""); err != nil {
		t.Fatal(err)
	}
	var got DirectoryEmployee
	if err := db.First(&got, "id = ?", employee.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Username != "dir-keep-pw-2" || got.InitialPassword != "initial-password" {
		t.Fatalf("directory = %q/%q, want renamed and password kept", got.Username, got.InitialPassword)
	}
}

// A plain account has no directory row, so the sync is a no-op rather than an
// error.
func TestUpdateAdminUserWithoutDirectoryRowSucceeds(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	seedDirectoryProvision(t, db)
	user, err := store.CreateAdminUser(AdminUser{
		Username: "plain-user", Name: "Plain", Email: "plain@example.test",
		Role: "user", Status: StatusActive, TeamID: "team-1",
	}, "initial-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateAdminUser(user.ID, AdminUser{Role: "user", Status: StatusDisabled}, ""); err != nil {
		t.Fatalf("plain account edit failed: %v", err)
	}
	var count int64
	if err := db.Model(&DirectoryEmployee{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("directory rows = %d, want 0", count)
	}
}
