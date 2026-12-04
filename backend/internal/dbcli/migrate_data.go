package dbcli

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"tokenhub/backend/internal/server"
)

// ledgerTables hold database state rather than business rows: their rows are
// never copied, the target release rebuilds them on its own first start.
//
// analytics_sequences belongs with them for a sharper reason. The target schema
// build seeds its own request_logs sequence row, so copying the source row
// collides, and renumbering the migrated commit_sequence values would reorder
// history. So instead of copying it the move marks the target sequence row as
// history-migrated, and the existing boot backfill then rebases the offset
// above the copied values without touching a single row.
var ledgerTables = []string{
	"analytics_sequences",
	"cluster_task_states",
	"data_backfills",
	"instance_heartbeats",
	"migration_attempts",
	"schema_migrations",
}

// migrateDataFlags is the parsed `migrate-data` invocation.
type migrateDataFlags struct {
	source          string
	target          string
	backupReference string
	expectRows      int64
	dryRun          bool
}

// runMigrateData streams every business table from the SQLite source into an
// empty PostgreSQL target, then compares per-table row counts and content
// digests.
func runMigrateData(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var parsed migrateDataFlags
	flags := flag.NewFlagSet("migrate-data", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&parsed.source, "source", "", "SQLite source database URL or path")
	flags.StringVar(&parsed.target, "target", "", "PostgreSQL target database URL (must be empty)")
	flags.StringVar(&parsed.backupReference, "backup-reference", "", "verified external backup reference; the command refuses to start without one")
	flags.Int64Var(&parsed.expectRows, "expect-rows", 0, "expected total business rows; 0 skips the count assertion")
	flags.BoolVar(&parsed.dryRun, "dry-run", false, "list tables and source row counts without writing")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(parsed.backupReference) == "" {
		return errors.New("migrate-data requires --backup-reference <verified external backup>")
	}
	source := strings.TrimSpace(parsed.source)
	target := strings.TrimSpace(parsed.target)
	if source == "" || target == "" {
		return errors.New("migrate-data requires both --source and --target")
	}
	// The SQLite driver always opens with SQLITE_OPEN_CREATE, so a mistyped
	// source path silently becomes an empty database and the move reports
	// "status: ok" after relocating nothing. Refuse before opening.
	if err := requireSourceDatabaseFile(source); err != nil {
		return err
	}
	sourceDriver, sourceDB, err := server.OpenRawDatabase(source)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer func() { _ = sourceDB.Close() }()
	if sourceDriver != "sqlite" {
		return fmt.Errorf("source must be SQLite, got driver %q", sourceDriver)
	}
	targetDriver, targetDB, err := server.OpenRawDatabase(target)
	if err != nil {
		return fmt.Errorf("open target: %w", err)
	}
	defer func() { _ = targetDB.Close() }()
	if targetDriver != "postgres" {
		return fmt.Errorf("target must be PostgreSQL, got driver %q", targetDriver)
	}
	// Emptiness is checked before the schema build, because the build itself
	// seeds a row into analytics_sequences on every release.
	if err := requireEmptyTarget(ctx, targetDB); err != nil {
		return err
	}
	if err := ensureTargetSchema(target, stderr); err != nil {
		return err
	}
	tables, err := businessTables(ctx, sourceDB, targetDB)
	if err != nil {
		return err
	}
	if parsed.dryRun {
		return reportPlan(ctx, sourceDB, tables, parsed.expectRows, stdout)
	}
	suspended, err := suspendRequestLogSequence(ctx, targetDB)
	if err != nil {
		return err
	}
	moved, copyErr := copyBusinessTables(ctx, sourceDB, targetDB, tables, stdout)
	if suspended {
		if err := resumeRequestLogSequence(ctx, targetDB); err != nil {
			return err
		}
	}
	if copyErr != nil {
		return copyErr
	}
	if err := markRequestLogHistoryMigrated(ctx, targetDB); err != nil {
		return err
	}
	if parsed.expectRows > 0 && moved != parsed.expectRows {
		return fmt.Errorf("moved %d rows but --expect-rows is %d", moved, parsed.expectRows)
	}
	if err := verifyTables(ctx, sourceDB, targetDB, tables, stdout); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "backup reference:    %s\n", parsed.backupReference)
	_, _ = fmt.Fprintln(stdout, "status:              ok")
	return nil
}

// copyBusinessTables streams every planned table and reports the row total.
func copyBusinessTables(ctx context.Context, sourceDB, targetDB *sql.DB, tables []string, stdout io.Writer) (int64, error) {
	moved := int64(0)
	started := time.Now()
	for _, table := range tables {
		copied, err := copyTable(ctx, sourceDB, targetDB, table, stdout)
		if err != nil {
			return moved, fmt.Errorf("copy %s: %w", table, err)
		}
		moved += copied
	}
	_, _ = fmt.Fprintf(stdout, "moved:               %d rows in %.1fs\n", moved, time.Since(started).Seconds())
	return moved, nil
}

// requestLogSequenceTrigger stamps commit_sequence from analytics_sequences on
// every insert to request_logs.
const requestLogSequenceTrigger = "tokenhub_request_log_commit_sequence"

// suspendRequestLogSequence switches that trigger off for the duration of the
// copy. Without this every copied row would be rewritten with the same
// transaction id, destroying the historical ordering and colliding on the
// unique sequence index.
func suspendRequestLogSequence(ctx context.Context, targetDB *sql.DB) (bool, error) {
	var present bool
	err := targetDB.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = $1 AND NOT tgisinternal)`,
		requestLogSequenceTrigger).Scan(&present)
	if err != nil {
		return false, fmt.Errorf("probe request log sequence trigger: %w", err)
	}
	if !present {
		return false, nil
	}
	if _, err := targetDB.ExecContext(ctx,
		`ALTER TABLE `+quoteIdent("request_logs")+` DISABLE TRIGGER `+quoteIdent(requestLogSequenceTrigger)); err != nil {
		return false, fmt.Errorf("suspend request log sequence trigger: %w", err)
	}
	return true, nil
}

func resumeRequestLogSequence(ctx context.Context, targetDB *sql.DB) error {
	if _, err := targetDB.ExecContext(ctx,
		`ALTER TABLE `+quoteIdent("request_logs")+` ENABLE TRIGGER `+quoteIdent(requestLogSequenceTrigger)); err != nil {
		return fmt.Errorf("resume request log sequence trigger: %w", err)
	}
	return nil
}

// markRequestLogHistoryMigrated tells the release's boot backfill that the
// copied commit_sequence values are already the historical order. Without it the
// backfill would renumber every migrated row by created_at, silently replacing
// values the operator just verified.
func markRequestLogHistoryMigrated(ctx context.Context, targetDB *sql.DB) error {
	if _, err := targetDB.ExecContext(ctx,
		`UPDATE `+quoteIdent("analytics_sequences")+` SET history_migrated = true WHERE name = $1`,
		"request_logs"); err != nil {
		return fmt.Errorf("mark request log history migrated: %w", err)
	}
	return nil
}

// ensureTargetSchema builds the target schema with the release's own migration
// flow. The move only copies rows, so the operator never has to hand-build
// tables and a stale target schema fails loudly before any copy starts.
func ensureTargetSchema(target string, stderr io.Writer) error {
	_, _ = fmt.Fprintf(stderr, "building target schema: %s\n", target)
	store, err := server.OpenStoreForMaintenance(target, server.ConfigFromEnv())
	if err != nil {
		return fmt.Errorf("build target schema: %w", err)
	}
	if err := store.Close(); err != nil {
		return fmt.Errorf("close target schema handle: %w", err)
	}
	return nil
}

// requireEmptyTarget rejects a target that already carries business rows so a
// half-finished move can never be silently topped up.
func requireEmptyTarget(ctx context.Context, targetDB *sql.DB) error {
	names, err := targetTableNames(ctx, targetDB)
	if err != nil {
		return err
	}
	for _, name := range names {
		if isLedgerTable(name) {
			continue
		}
		var count int64
		if err := targetDB.QueryRowContext(ctx, `SELECT count(*) FROM `+quoteIdent(name)).Scan(&count); err != nil {
			return fmt.Errorf("count target table %s: %w", name, err)
		}
		if count > 0 {
			return fmt.Errorf("target table %s already holds %d rows; migrate-data requires an empty target", name, count)
		}
	}
	return nil
}

func targetTableNames(ctx context.Context, targetDB *sql.DB) ([]string, error) {
	rows, err := targetDB.QueryContext(ctx,
		`SELECT table_name FROM information_schema.tables
		 WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'
		 ORDER BY table_name`)
	if err != nil {
		return nil, fmt.Errorf("list target tables: %w", err)
	}
	return scanStrings(rows)
}

// businessTables intersects the source tables with the target schema. A stale
// target can never make the move skip a source table, and a target built by a
// newer release simply keeps its extra empty tables.
func businessTables(ctx context.Context, sourceDB, targetDB *sql.DB) ([]string, error) {
	rows, err := sourceDB.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list source tables: %w", err)
	}
	names, err := scanStrings(rows)
	if err != nil {
		return nil, err
	}
	targetNames, err := targetTableNames(ctx, targetDB)
	if err != nil {
		return nil, err
	}
	known := make(map[string]struct{}, len(targetNames))
	for _, name := range targetNames {
		known[name] = struct{}{}
	}
	var tables []string
	for _, name := range names {
		if isLedgerTable(name) {
			continue
		}
		if _, ok := known[name]; !ok {
			return nil, fmt.Errorf("source table %s has no counterpart in the target schema; build the target with the current release first", name)
		}
		tables = append(tables, name)
	}
	sort.Strings(tables)
	parents, err := targetForeignKeys(ctx, targetDB)
	if err != nil {
		return nil, err
	}
	// Foreign keys are enforced row by row during COPY, so a referencing table
	// has to wait for the table it points at. Ordering is the whole fix; no
	// constraint has to be dropped or deferred, which keeps a failed move
	// detectable in the target instead of scrubbing half-written rows.
	return orderByDependencies(tables, parents)
}

// targetForeignKeys reports child -> parent table edges for the plain foreign
// keys the target schema enforces.
func targetForeignKeys(ctx context.Context, targetDB *sql.DB) (map[string][]string, error) {
	rows, err := targetDB.QueryContext(ctx, `
		SELECT conrelid::regclass::text, confrelid::regclass::text
		  FROM pg_constraint
		 WHERE contype = 'f'`)
	if err != nil {
		return nil, fmt.Errorf("list target foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	parents := make(map[string][]string)
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, err
		}
		child = strings.Trim(child, `"`)
		parent = strings.Trim(parent, `"`)
		if child == parent {
			continue
		}
		parents[child] = append(parents[child], parent)
	}
	return parents, rows.Err()
}

// orderByDependencies sorts tables so every parent precedes its children, while
// keeping the alphabetical order for tables with no relation to each other.
func orderByDependencies(tables []string, parents map[string][]string) ([]string, error) {
	planned := make(map[string]struct{}, len(tables))
	for _, table := range tables {
		planned[table] = struct{}{}
	}
	remaining := make(map[string][]string, len(tables))
	for _, table := range tables {
		for _, parent := range parents[table] {
			if _, ok := planned[parent]; !ok {
				continue
			}
			remaining[table] = append(remaining[table], parent)
		}
	}
	var ordered []string
	for len(ordered) < len(tables) {
		progress := false
		for _, table := range tables {
			if _, done := planned[table]; !done {
				continue
			}
			if len(remaining[table]) > 0 {
				continue
			}
			ordered = append(ordered, table)
			delete(planned, table)
			progress = true
			break
		}
		if !progress {
			return nil, fmt.Errorf("table dependencies form a cycle: %s", strings.Join(sortedKeys(planned), ", "))
		}
		for child, waiting := range remaining {
			kept := waiting[:0]
			for _, parent := range waiting {
				if _, still := planned[parent]; still {
					kept = append(kept, parent)
				}
			}
			remaining[child] = kept
		}
	}
	return ordered, nil
}

func sortedKeys(values map[string]struct{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func reportPlan(ctx context.Context, sourceDB *sql.DB, tables []string, expect int64, stdout io.Writer) error {
	var total int64
	_, _ = fmt.Fprintf(stdout, "%-40s %8s\n", "table", "rows")
	for _, table := range tables {
		count, err := countSourceRows(ctx, sourceDB, table)
		if err != nil {
			return err
		}
		total += count
		_, _ = fmt.Fprintf(stdout, "%-40s %8d\n", table, count)
	}
	_, _ = fmt.Fprintf(stdout, "%-40s %8d\n", "total", total)
	if expect > 0 && total != expect {
		return fmt.Errorf("source holds %d rows but --expect-rows is %d", total, expect)
	}
	return nil
}

func countSourceRows(ctx context.Context, db *sql.DB, table string) (int64, error) {
	var count int64
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+quoteIdent(table)).Scan(&count); err != nil {
		return 0, fmt.Errorf("count source table %s: %w", table, err)
	}
	return count, nil
}

func scanStrings(rows *sql.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// requireSourceDatabaseFile rejects a source that is not an existing file.
// server.OpenRawDatabase hands the path to a driver that always opens with
// SQLITE_OPEN_CREATE, so without this check a typo produces an empty database
// and a migration that truthfully reports moving zero rows.
func requireSourceDatabaseFile(source string) error {
	path, ok := sqliteSourcePath(source)
	if !ok {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("source database %s does not exist; refusing to relocate an empty database", path)
		}
		return fmt.Errorf("stat source database %s: %w", path, err)
	}
	if info.IsDir() {
		return fmt.Errorf("source database %s is a directory", path)
	}
	return nil
}

// sqliteSourcePath mirrors sqliteDSN's path handling without creating the
// parent directory, and reports false for DSNs whose target it cannot resolve.
func sqliteSourcePath(source string) (string, bool) {
	source = strings.TrimSpace(source)
	if source == "" || source == ":memory:" || strings.HasPrefix(source, "file:") {
		return "", false
	}
	var path string
	if strings.HasPrefix(source, "sqlite://") {
		parsed, err := url.Parse(source)
		if err != nil {
			return "", false
		}
		path = parsed.Path
		if parsed.Host != "" {
			path = filepath.Join(parsed.Host, strings.TrimPrefix(parsed.Path, "/"))
		} else if !strings.HasPrefix(source, "sqlite:///") {
			path = strings.TrimPrefix(parsed.Path, "/")
		}
	} else {
		path = strings.TrimPrefix(source, "sqlite:")
	}
	if idx := strings.Index(path, "?"); idx >= 0 {
		path = path[:idx]
	}
	if path == "" {
		return "", false
	}
	return path, true
}

func isLedgerTable(name string) bool {
	for _, ledger := range ledgerTables {
		if name == ledger {
			return true
		}
	}
	return false
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
