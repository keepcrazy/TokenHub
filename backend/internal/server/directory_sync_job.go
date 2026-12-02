package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

type contactSyncJob struct {
	mu                sync.RWMutex
	ID                string    `json:"job_id"`
	Status            string    `json:"status"`
	Departments       int       `json:"departments"`
	Employees         int       `json:"employees"`
	FailedDepartments int       `json:"failed_departments"`
	Error             string    `json:"error,omitempty"`
	StartedAt         time.Time `json:"started_at"`
	FinishedAt        time.Time `json:"finished_at,omitempty"`
}

var (
	contactSyncJobs          sync.Map // *Server -> *contactSyncJob
	contactSyncSuccessfulJob sync.Map // *Server -> last successful *contactSyncJob in this process
	contactSyncJobMu         sync.Mutex
)

func (s *Server) handleAdminContactSyncRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "identity", r.Method); !ok {
		return
	}
	contactSyncJobMu.Lock()
	defer contactSyncJobMu.Unlock()
	if value, loaded := contactSyncJobs.Load(s); loaded {
		previous := value.(*contactSyncJob)
		previous.mu.RLock()
		running := previous.Status == "running"
		previous.mu.RUnlock()
		if running {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "contact sync is already running"})
			return
		}
		contactSyncJobs.Delete(s)
	}
	job := &contactSyncJob{ID: NewID("contact-sync"), Status: "running", StartedAt: time.Now().UTC()}
	contactSyncJobs.Store(s, job)
	writeJSON(w, http.StatusAccepted, job)
	go s.runContactSync(job)
}

func (s *Server) handleAdminContactSyncStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "identity", r.Method); !ok {
		return
	}
	value, ok := contactSyncJobs.Load(s)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"status": "idle"})
		return
	}
	job := value.(*contactSyncJob)
	job.mu.RLock()
	defer job.mu.RUnlock()
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) runContactSync(job *contactSyncJob) {
	if strings.TrimSpace(s.config.FeishuAppID) == "" || strings.TrimSpace(s.config.FeishuAppSecret) == "" {
		job.mu.Lock()
		job.Status, job.Error = "failed", "Feishu app credentials are not configured"
		job.FinishedAt = time.Now().UTC()
		job.mu.Unlock()
		return
	}
	client := newFeishuClient(s.config.FeishuAppID, s.config.FeishuAppSecret)
	snapshot := client.fetchSnapshot(context.Background())
	job.mu.Lock()
	job.Departments = len(snapshot.Departments)
	job.Employees = len(snapshot.Employees)
	job.FailedDepartments = snapshot.FailedDepartments
	job.mu.Unlock()
	store, ok := s.store.(*GormStore)
	if !ok {
		job.mu.Lock()
		job.Status, job.Error = "failed", "contact sync requires GormStore"
		job.FinishedAt = time.Now().UTC()
		job.mu.Unlock()
		return
	}
	if err := store.upsertDirectorySnapshot(context.Background(), snapshot); err != nil {
		job.mu.Lock()
		job.Status, job.Error = "failed", err.Error()
		job.FinishedAt = time.Now().UTC()
		job.mu.Unlock()
		return
	}
	job.mu.Lock()
	job.Status = "succeeded"
	job.FinishedAt = time.Now().UTC()
	job.mu.Unlock()
	contactSyncSuccessfulJob.Store(s, job)
}
