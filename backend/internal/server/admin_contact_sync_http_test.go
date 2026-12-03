package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestContactSyncCandidatesAreEmptyUntilSuccessfulSync(t *testing.T) {
	db, store := newDirectoryTestStore(t)
	if _, err := store.CreateAdminUser(AdminUser{ID: "candidate-admin", Username: "candidate-admin", Name: "Test admin", Email: "candidate-admin@example.test", Role: "admin", Status: StatusActive}, "test-password"); err != nil {
		t.Fatal(err)
	}
	employee := DirectoryEmployee{ID: "candidate-stale", Source: directorySourceFeishu, ExternalID: "candidate-stale", Name: "Stale row"}
	if err := db.Create(&employee).Error; err != nil {
		t.Fatal(err)
	}
	server := NewWithConfig(store, Config{AdminToken: "candidate-test-token"})
	t.Cleanup(func() {
		contactSyncJobs.Delete(server)
		contactSyncSuccessfulJob.Delete(server)
	})
	requestCandidates := func() []contactSyncCandidate {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/admin/contact-sync/candidates", nil)
		req.Header.Set("Authorization", "Bearer candidate-test-token")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("candidates status=%d body=%s", response.Code, response.Body.String())
		}
		var payload struct {
			Data []contactSyncCandidate `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.Data
	}
	if rows := requestCandidates(); len(rows) != 0 {
		t.Fatalf("pre-sync candidates = %+v, want empty", rows)
	}
	var retained DirectoryEmployee
	if err := db.First(&retained, "id = ?", employee.ID).Error; err != nil {
		t.Fatalf("pre-sync row was deleted: %v", err)
	}
	started := time.Now().UTC()
	if err := db.Model(&employee).Update("last_seen_at", started.Add(time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	contactSyncSuccessfulJob.Store(server, &contactSyncJob{Status: "succeeded", StartedAt: started})
	rows := requestCandidates()
	states := make(map[string]int)
	for _, row := range rows {
		states[row.State]++
	}
	if len(rows) != 2 || states["new"] != 1 || states["unseen"] != 1 {
		t.Fatalf("post-sync candidates = %+v, want new employee and unseen admin", rows)
	}
}

func TestBuildContactSyncCandidatesDerivesFourStatesAndSuggestions(t *testing.T) {
	started := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	users := []AdminUser{
		{ID: "mapped", Name: "Mapped", Status: StatusActive},
		{ID: "suggested", Name: "Same Name", Status: StatusActive},
		{ID: "unseen", Name: "Never Seen", Status: StatusActive},
		{ID: "disabled", Name: "Disabled", Status: StatusDisabled},
	}
	employees := []DirectoryEmployee{
		{ExternalID: "id-matched", Name: "Mapped", AdminUserID: "mapped", LastSeenAt: started.Add(time.Second)},
		{ExternalID: "id-departed", Name: "Mapped", AdminUserID: "mapped", LastSeenAt: started.Add(-time.Hour)},
		{ExternalID: "id-suggested", Name: "Same Name", LastSeenAt: started.Add(time.Second)},
		{ExternalID: "id-new", Name: "New Person", LastSeenAt: started.Add(time.Second)},
	}
	rows := buildContactSyncCandidates(employees, users, map[string]int{"mapped": 3}, started, 0, true)
	states := make(map[string]string)
	for _, row := range rows {
		if row.Employee != nil {
			states[row.Employee.ExternalID] = row.State
		} else if row.AdminUser != nil {
			states[row.AdminUser.ID] = row.State
		}
	}
	for id, want := range map[string]string{
		"id-matched": "matched", "id-departed": "departed", "id-suggested": "suggested", "id-new": "new",
		"unseen": "unseen",
	} {
		if states[id] != want {
			t.Errorf("state[%s] = %q, want %q", id, states[id], want)
		}
	}
	for _, row := range rows {
		if row.Employee != nil && row.Employee.ExternalID == "id-suggested" {
			if len(row.MatchCandidates) != 1 || row.MatchCandidates[0].ID != "suggested" {
				t.Fatalf("match candidates = %+v", row.MatchCandidates)
			}
		}
		if row.AdminUser != nil && row.AdminUser.ID == "mapped" && row.KeyCount != 3 {
			t.Fatalf("mapped key count = %d, want 3", row.KeyCount)
		}
	}
}

func TestBuildContactSyncCandidatesSuppressesAbsenceAfterPartialOrUnknownSync(t *testing.T) {
	started := time.Now().UTC()
	users := []AdminUser{{ID: "mapped", Name: "Mapped", Status: StatusActive}, {ID: "unseen", Name: "Unseen", Status: StatusActive}}
	employees := []DirectoryEmployee{{ExternalID: "stale-mapped", Name: "Mapped", AdminUserID: "mapped", LastSeenAt: started.Add(-time.Hour)}}
	for _, tc := range []struct {
		name   string
		failed int
		syncOK bool
	}{
		{name: "partial", failed: 1, syncOK: true},
		{name: "not-run", syncOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := buildContactSyncCandidates(employees, users, nil, started, tc.failed, tc.syncOK)
			for _, row := range rows {
				if row.State == "departed" || row.State == "unseen" {
					t.Fatalf("absence judgment emitted during %s sync: %+v", tc.name, row)
				}
			}
		})
	}
}
