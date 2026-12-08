package server

import (
	"errors"
	"path/filepath"
	"testing"

	"tokenhub/backend/internal/dbschema"
)

func TestSchemaLedgerBaselineAdoptedAndVerified(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "schema-ledger.db")
	store, err := NewSQLiteStore("sqlite://" + databasePath)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := store.db.DB()
	if err != nil {
		t.Fatal(err)
	}

	// Opening the store records the adoption baseline exactly once.
	var baselineCount int
	if err := sqlDB.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ? AND dirty = 0", dbschema.BaselineVersion).Scan(&baselineCount); err != nil {
		t.Fatal(err)
	}
	if baselineCount != 1 {
		t.Fatalf("expected one clean adoption baseline row, got %d", baselineCount)
	}

	// A tampered ledger must refuse the next startup instead of booting on an
	// unverified schema state.
	if _, err := sqlDB.Exec("UPDATE schema_migrations SET checksum = 'tampered' WHERE version = ?", dbschema.BaselineVersion); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = NewSQLiteStore("sqlite://" + databasePath)
	if err == nil {
		t.Fatal("expected store open to refuse a tampered schema ledger")
	}
	var schemaErr *dbschema.Error
	if !errors.As(err, &schemaErr) || schemaErr.Code != dbschema.ErrCodeChecksumMismatch {
		t.Fatalf("expected checksum_mismatch refusal, got %v", err)
	}
}

func TestDirectorySchemaUsesOneMigration(t *testing.T) {
	var directoryMigrations int
	for _, migration := range SchemaMigrationRegistry() {
		if migration.Version == 13 {
			if migration.Name != "add-directory-schema" {
				t.Fatalf("migration 13 = %q, want add-directory-schema", migration.Name)
			}
			directoryMigrations++
		}
		if migration.Name == "add-directory-employees" || migration.Name == "add-directory-sync-state" {
			t.Fatalf("directory schema still has a separate migration: %q", migration.Name)
		}
	}
	if directoryMigrations != 1 {
		t.Fatalf("directory migration count = %d, want 1", directoryMigrations)
	}

	store, err := NewSQLiteStore("sqlite://" + filepath.Join(t.TempDir(), "directory-schema.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"directory_employees", "directory_sync_states"} {
		if !store.db.Migrator().HasTable(table) {
			t.Fatalf("migration 13 did not create %s", table)
		}
	}
	var applied int64
	if err := store.db.Raw("SELECT COUNT(*) FROM schema_migrations WHERE version = 13 AND dirty = 0").Scan(&applied).Error; err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("clean migration 13 rows = %d, want 1", applied)
	}
}

func TestSQLiteGranularBillingMigrationBudgetCoversColumnProbes(t *testing.T) {
	const granularBillingColumns = 26
	const minimumOperations = granularBillingColumns * 2 // PRAGMA probe plus ALTER TABLE per column.

	for _, migration := range SchemaMigrationRegistry() {
		if migration.Name != "add-granular-billing-columns-sqlite" {
			continue
		}
		if migration.StatementBudget < minimumOperations {
			t.Fatalf("sqlite granular billing migration statement budget = %d, want at least %d", migration.StatementBudget, minimumOperations)
		}
		return
	}
	t.Fatal("sqlite granular billing migration was not registered")
}
