//go:build integration

package server

import "testing"

func TestPostgresDirectorySchemaMigration(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	schema := createPostgresSchema(t, admin, "tokenhub_pg_directory_")
	dsn, err := withSearchPath(pgURL, schema)
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewStoreWithDialect(dsn, Config{})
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

func TestPostgresSubscriptionOAuthRegistrationMigration(t *testing.T) {
	admin, pgURL := openPostgresAdmin(t)
	schema := createPostgresSchema(t, admin, "tokenhub_pg_subscription_oauth_")
	dsn, err := withSearchPath(pgURL, schema)
	if err != nil {
		t.Fatal(err)
	}
	testSubscriptionOAuthRegistrationMigration(t, dsn)
}
