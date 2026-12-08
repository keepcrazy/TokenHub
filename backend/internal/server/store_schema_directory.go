package server

import (
	"context"
	"fmt"

	"tokenhub/backend/internal/dbschema"
)

func addDirectorySchema(ctx context.Context, db dbschema.MigrationExecer) error {
	if err := addDirectoryEmployees(ctx, db); err != nil {
		return err
	}
	return addDirectorySyncState(ctx, db)
}

func addDirectoryEmployees(ctx context.Context, db dbschema.MigrationExecer) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS directory_employees (
			id TEXT PRIMARY KEY,
			source TEXT NOT NULL,
			external_id TEXT NOT NULL,
			source_metadata TEXT,
			name TEXT,
			employee_no TEXT,
			job_title TEXT,
			pinyin_full TEXT,
			initials TEXT,
			username TEXT,
			email TEXT,
			initial_password TEXT,
			project_id TEXT,
			join_time BIGINT,
			is_activated BOOLEAN,
			is_resigned BOOLEAN,
			is_frozen BOOLEAN,
			is_unjoin BOOLEAN,
			is_exited BOOLEAN,
			departments TEXT,
			department_path TEXT,
			admin_user_id TEXT,
			assigned_at TIMESTAMP,
			last_seen_at TIMESTAMP,
			created_at TIMESTAMP,
			updated_at TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_directory_source_external ON directory_employees(source, external_id)`,
		`CREATE INDEX IF NOT EXISTS idx_directory_admin_user ON directory_employees(admin_user_id)`,
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("directory employees schema statement: %w", err)
		}
	}
	return nil
}
