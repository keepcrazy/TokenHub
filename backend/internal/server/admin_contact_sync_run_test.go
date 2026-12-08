package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func TestContactSyncRunWithoutCredentialsFailsWithoutFeishuRequest(t *testing.T) {
	app := NewWithConfig(NewMemoryStore(), Config{AdminToken: "dev_admin_token"}).Handler()
	started := doJSON(t, app, http.MethodPost, "/api/admin/contact-sync/run", map[string]any{}, "dev_admin_token")
	if started.Code != http.StatusAccepted {
		t.Fatalf("run status = %d, want %d: %s", started.Code, http.StatusAccepted, started.Body)
	}
	var job contactSyncJob
	if err := json.Unmarshal([]byte(started.Body), &job); err != nil {
		t.Fatal(err)
	}
	if job.Status != "running" || job.ID == "" {
		t.Fatalf("run response status = %q id = %q", job.Status, job.ID)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		status := doJSON(t, app, http.MethodGet, "/api/admin/contact-sync/status", nil, "dev_admin_token")
		if status.Code != http.StatusOK {
			t.Fatalf("status code = %d: %s", status.Code, status.Body)
		}
		if err := json.Unmarshal([]byte(status.Body), &job); err != nil {
			t.Fatal(err)
		}
		if job.Status == "failed" {
			if job.Error != "feishu app credentials are not configured" {
				t.Fatalf("failure reason = %q", job.Error)
			}
			if job.Departments != 0 || job.Employees != 0 {
				t.Fatalf("missing credentials fetched data: departments=%d employees=%d", job.Departments, job.Employees)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("contact sync did not fail promptly without Feishu credentials")
}
