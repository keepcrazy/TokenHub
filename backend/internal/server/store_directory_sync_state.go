package server

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"tokenhub/backend/internal/dbschema"
)

type directorySyncState struct {
	Source        string `gorm:"primaryKey"`
	LatestJobID   string
	LatestJob     string
	SuccessfulJob string
}

func addDirectorySyncState(ctx context.Context, db dbschema.MigrationExecer) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS directory_sync_states (source TEXT PRIMARY KEY, latest_job_id TEXT NOT NULL, latest_job TEXT NOT NULL, successful_job TEXT NOT NULL DEFAULT '')`)
	return err
}

func saveDirectorySyncJob(db *gorm.DB, job *contactSyncJob, successful bool) error {
	job.mu.RLock()
	payload, err := json.Marshal(job)
	id := job.ID
	job.mu.RUnlock()
	if err != nil {
		return err
	}
	values := map[string]any{"latest_job_id": id, "latest_job": string(payload)}
	row := directorySyncState{Source: directorySourceFeishu, LatestJobID: id, LatestJob: string(payload)}
	if successful {
		row.SuccessfulJob = string(payload)
		values["successful_job"] = string(payload)
	}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "source"}}, DoUpdates: clause.Assignments(values)}).Create(&row).Error
}

func (s *Server) restoreDirectorySyncState() error {
	store, ok := s.store.(*GormStore)
	if !ok || !store.db.Migrator().HasTable(&directorySyncState{}) {
		return nil
	}
	var state directorySyncState
	result := store.db.Where("source = ?", directorySourceFeishu).Limit(1).Find(&state)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return nil
	}
	var successful *contactSyncJob
	if state.SuccessfulJob != "" {
		successful = &contactSyncJob{}
		if err := json.Unmarshal([]byte(state.SuccessfulJob), successful); err != nil {
			return fmt.Errorf("decode successful directory sync: %w", err)
		}
		if successful.Status != "succeeded" || successful.StartedAt.IsZero() {
			return fmt.Errorf("invalid successful directory sync state")
		}
	}
	var job contactSyncJob
	if err := json.Unmarshal([]byte(state.LatestJob), &job); err != nil {
		return fmt.Errorf("decode latest directory sync: %w", err)
	}
	if job.ID == "" || job.ID != state.LatestJobID || job.StartedAt.IsZero() {
		return fmt.Errorf("invalid latest directory sync state")
	}
	switch job.Status {
	case "running", "failed", "succeeded", "awaiting_empty_confirmation":
	default:
		return fmt.Errorf("invalid latest directory sync status")
	}
	if job.Status == "running" {
		job.Status = "failed"
		job.Error = "Directory sync was interrupted by a service restart"
		job.FinishedAt = time.Now().UTC()
		if err := saveDirectorySyncJob(store.db, &job, false); err != nil {
			return err
		}
	}
	if successful != nil {
		contactSyncSuccessfulJob.Store(s, successful)
	}
	contactSyncJobs.Store(s, &job)
	return nil
}

func (s *Server) finishDirectorySync(job *contactSyncJob, snapshot feishuSnapshot, fetchErr error) {
	// ponytail: single-process coordination; add a shared database lease before deploying multiple replicas.
	contactSyncJobMu.Lock()
	defer contactSyncJobMu.Unlock()
	store, ok := s.store.(*GormStore)
	if !ok {
		job.mu.Lock()
		job.Status = "failed"
		job.Error = "contact sync requires GormStore"
		job.FinishedAt = time.Now().UTC()
		job.mu.Unlock()
		return
	}
	if fetchErr == nil && (snapshot.FailedDepartments > 0 || snapshot.Error != "") {
		fetchErr = fmt.Errorf("directory snapshot incomplete (%d failures): %s", snapshot.FailedDepartments, snapshot.Error)
	}
	ctx, cancel := context.WithDeadline(context.Background(), job.StartedAt.Add(10*time.Minute))
	defer cancel()
	if fetchErr == nil {
		fetchErr = ctx.Err()
	}
	current := job
	job = &contactSyncJob{ID: current.ID, StartedAt: current.StartedAt}
	defer func() {
		current.mu.Lock()
		current.Status, current.Error = job.Status, job.Error
		current.Departments, current.Employees, current.FailedDepartments = job.Departments, job.Employees, job.FailedDepartments
		current.FinishedAt = job.FinishedAt
		current.mu.Unlock()
	}()
	job.mu.Lock()
	job.Departments = len(snapshot.Departments)
	job.Employees = len(snapshot.Employees)
	job.FailedDepartments = snapshot.FailedDepartments
	job.FinishedAt = time.Now().UTC()
	if fetchErr != nil {
		job.Status = "failed"
		job.Error = fetchErr.Error()
	} else if len(snapshot.Employees) == 0 {
		job.Status = "awaiting_empty_confirmation"
	} else {
		job.Status = "succeeded"
	}
	job.mu.Unlock()
	transactionDB := store.db
	if fetchErr == nil {
		transactionDB = transactionDB.WithContext(ctx)
	}
	err := transactionDB.Transaction(func(tx *gorm.DB) error {
		if fetchErr == nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if fetchErr == nil && len(snapshot.Employees) > 0 {
			transactional := &GormStore{db: tx}
			if err := transactional.upsertDirectorySnapshot(ctx, snapshot); err != nil {
				return err
			}
		}
		return saveDirectorySyncJob(tx, job, fetchErr == nil && len(snapshot.Employees) > 0)
	})
	if err != nil {
		job.mu.Lock()
		job.Status = "failed"
		job.Error = err.Error()
		job.mu.Unlock()
		// An unsaved successful marker must never be published after rollback.
		if persistErr := saveDirectorySyncJob(store.db, job, false); persistErr != nil {
			job.mu.Lock()
			job.Error = fmt.Sprintf("%s; persist sync failure: %v", err, persistErr)
			job.mu.Unlock()
		}
		return
	}
	if fetchErr == nil && len(snapshot.Employees) > 0 {
		contactSyncSuccessfulJob.Store(s, job)
	}
}
