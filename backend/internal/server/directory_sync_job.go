package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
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
	contactSyncJobs          sync.Map
	contactSyncSuccessfulJob sync.Map
	contactSyncJobMu         sync.Mutex
)

func (s *Server) handleAdminContactSyncRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireContactSyncAdmin(w, r); !ok {
		return
	}
	var request struct {
		ConfirmEmptyJobID string `json:"confirm_empty_job_id"`
	}
	if err := s.decodeJSONLimit(w, r, &request, 4096); err != nil && !errors.Is(err, errEmptyRequestBody) {
		writeError(w, r, err)
		return
	}
	contactSyncJobMu.Lock()
	defer contactSyncJobMu.Unlock()
	store, ok := s.store.(*GormStore)
	if !ok {
		writeError(w, r, NewHTTPError(500, "contact_sync_store_unavailable", "Contact sync store unavailable"))
		return
	}
	if request.ConfirmEmptyJobID != "" {
		job, err := s.confirmEmptyDirectorySync(store, request.ConfirmEmptyJobID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, job)
		return
	}
	if value, loaded := contactSyncJobs.Load(s); loaded {
		previous := value.(*contactSyncJob)
		previous.mu.RLock()
		running := previous.Status == "running"
		previous.mu.RUnlock()
		if running {
			writeError(w, r, NewHTTPError(409, "contact_sync_running", "Contact sync is already running"))
			return
		}
	}
	job := &contactSyncJob{ID: NewID("contact-sync"), Status: "running", StartedAt: time.Now().UTC()}
	if err := saveDirectorySyncJob(store.db, job, false); err != nil {
		writeError(w, r, err)
		return
	}
	contactSyncJobs.Store(s, job)
	writeJSON(w, http.StatusAccepted, job)
	go s.runContactSync(job)
}

func (s *Server) confirmEmptyDirectorySync(store *GormStore, id string) (*contactSyncJob, error) {
	var confirmed contactSyncJob
	err := store.db.Transaction(func(tx *gorm.DB) error {
		var state directorySyncState
		if err := tx.Where("source = ?", directorySourceFeishu).First(&state).Error; err != nil {
			return NewHTTPError(409, "directory_empty_confirmation_stale", "Empty sync confirmation is no longer available")
		}
		if err := json.Unmarshal([]byte(state.LatestJob), &confirmed); err != nil {
			return err
		}
		if state.LatestJobID != id || confirmed.Status != "awaiting_empty_confirmation" {
			return NewHTTPError(409, "directory_empty_confirmation_stale", "Confirm the latest pending empty sync only")
		}
		confirmed.Status = "succeeded"
		confirmed.FinishedAt = time.Now().UTC()
		payload, err := json.Marshal(&confirmed)
		if err != nil {
			return err
		}
		result := tx.Model(&directorySyncState{}).Where("source = ? AND latest_job_id = ? AND latest_job = ?", directorySourceFeishu, id, state.LatestJob).Updates(map[string]any{"latest_job": string(payload), "successful_job": string(payload)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return NewHTTPError(409, "directory_empty_confirmation_stale", "Empty sync changed during confirmation")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	contactSyncJobs.Store(s, &confirmed)
	contactSyncSuccessfulJob.Store(s, &confirmed)
	return &confirmed, nil
}

func (s *Server) handleAdminContactSyncStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireContactSyncAdmin(w, r); !ok {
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
	if s.config.ContactSyncDemo {
		s.runContactSyncDemo(job)
		return
	}
	if strings.TrimSpace(s.config.FeishuAppID) == "" || strings.TrimSpace(s.config.FeishuAppSecret) == "" {
		s.finishDirectorySync(job, feishuSnapshot{}, fmt.Errorf("Feishu app credentials are not configured"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	snapshot := newFeishuClient(s.config.FeishuAppID, s.config.FeishuAppSecret).fetchSnapshot(ctx)
	err := ctx.Err()
	if err == nil && (snapshot.FailedDepartments > 0 || snapshot.Error != "") {
		err = fmt.Errorf("Directory snapshot incomplete (%d failures): %s", snapshot.FailedDepartments, snapshot.Error)
	}
	s.finishDirectorySync(job, snapshot, err)
}
