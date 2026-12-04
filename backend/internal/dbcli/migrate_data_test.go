package dbcli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCopyFieldRendersPostgresTextFormat(t *testing.T) {
	cases := []struct {
		name   string
		plan   columnPlan
		value  any
		want   string
		isNull bool
	}{
		{name: "null", plan: columnPlan{pgType: "text"}, value: nil, isNull: true},
		{name: "text passthrough", plan: columnPlan{pgType: "text"}, value: "hello", want: "hello"},
		{name: "empty string is not null", plan: columnPlan{pgType: "text"}, value: "", want: ""},
		{name: "integer", plan: columnPlan{pgType: "bigint"}, value: int64(42), want: "42"},
		{name: "numeric", plan: columnPlan{pgType: "numeric"}, value: 0.00001, want: "1e-05"},
		{name: "double precision", plan: columnPlan{pgType: "double precision"}, value: 1.5, want: "1.5"},
		{
			name:  "timestamp truncates to the microsecond postgres stores",
			plan:  columnPlan{pgType: "timestamp with time zone"},
			value: "2026-11-20 08:30:00.123456789+00:00",
			want:  "2026-11-20 08:30:00.123456+00",
		},
		{
			name:  "timestamp sub-microsecond rounds down rather than up",
			plan:  columnPlan{pgType: "timestamp with time zone"},
			value: "2026-11-20 08:30:00.123456999+00:00",
			want:  "2026-11-20 08:30:00.123456+00",
		},
		{
			name:  "timestamp bare format",
			plan:  columnPlan{pgType: "timestamp with time zone"},
			value: "2026-11-20 08:30:00",
			want:  "2026-11-20 08:30:00+00",
		},
		{
			name:  "timestamp normalizes offset to utc",
			plan:  columnPlan{pgType: "timestamp with time zone"},
			value: "2026-11-20T16:30:00+08:00",
			want:  "2026-11-20 08:30:00+00",
		},
		{name: "empty timestamp is null", plan: columnPlan{pgType: "timestamp with time zone"}, value: "", isNull: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := copyField(testCase.value, testCase.plan)
			if err != nil {
				t.Fatalf("copyField returned error: %v", err)
			}
			if testCase.isNull {
				if got != nil {
					t.Fatalf("expected NULL, got %q", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("expected %q, got NULL", testCase.want)
			}
			if *got != testCase.want {
				t.Fatalf("expected %q, got %q", testCase.want, *got)
			}
		})
	}
}

func TestCopyFieldRejectsUnparseableTimestamp(t *testing.T) {
	_, err := copyField("not-a-timestamp", columnPlan{pgType: "timestamp with time zone"})
	if err == nil || !strings.Contains(err.Error(), "unrecognized timestamp") {
		t.Fatalf("expected unrecognized-timestamp error, got %v", err)
	}
}

func TestAppendCopyTextEscapesControlCharacters(t *testing.T) {
	got := string(appendCopyText(nil, "a\\b\tc\nd\re"))
	want := `a\\b\tc\nd\re`
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestSourceSelectCastsTimestampColumnsToText(t *testing.T) {
	plans := []columnPlan{
		{name: "id", sqliteType: "text"},
		{name: "observed_at", sqliteType: "datetime"},
		{name: "count", sqliteType: "integer"},
	}
	got := sourceSelect("provider_observations", plans)
	want := `SELECT "id", CAST("observed_at" AS TEXT) AS "observed_at", "count" FROM "provider_observations"`
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestCanonicalFieldTreatsEquivalentValuesAsEqual(t *testing.T) {
	timePlan := columnPlan{name: "at", pgType: "timestamp with time zone"}
	numericPlan := columnPlan{name: "cost", pgType: "numeric"}
	integerPlan := columnPlan{name: "count", pgType: "bigint"}

	pairs := []struct {
		name  string
		plan  columnPlan
		left  any
		right any
	}{
		{
			name:  "timestamp shapes collapse",
			plan:  timePlan,
			left:  "2026-11-20 08:30:00+00:00",
			right: "2026-11-20T16:30:00+08:00",
		},
		{
			name:  "timestamp microsecond equality",
			plan:  timePlan,
			left:  "2026-11-20 08:30:00.123456+00:00",
			right: "2026-11-20 08:30:00.1234567+00:00",
		},
		{
			name:  "numeric text formatting collapses",
			plan:  numericPlan,
			left:  "0.00001",
			right: "1e-05",
		},
		{
			name:  "integer string versus int64",
			plan:  integerPlan,
			left:  "42",
			right: int64(42),
		},
		{
			name:  "empty timestamp is sqlite null",
			plan:  timePlan,
			left:  "",
			right: nil,
		},
	}
	for _, pair := range pairs {
		t.Run(pair.name, func(t *testing.T) {
			left, err := canonicalField(pair.left, pair.plan)
			if err != nil {
				t.Fatalf("left: %v", err)
			}
			right, err := canonicalField(pair.right, pair.plan)
			if err != nil {
				t.Fatalf("right: %v", err)
			}
			if left != right {
				t.Fatalf("expected equal canonicals, got %q and %q", left, right)
			}
		})
	}
}

func TestCanonicalFieldKeepsNullAndEmptyDistinct(t *testing.T) {
	textPlan := columnPlan{name: "project_id", pgType: "text"}
	nullValue, err := canonicalField(nil, textPlan)
	if err != nil {
		t.Fatal(err)
	}
	emptyValue, err := canonicalField("", textPlan)
	if err != nil {
		t.Fatal(err)
	}
	if nullValue == emptyValue {
		t.Fatalf("NULL and empty string must not collapse to %q", nullValue)
	}
}

func TestParseTimestampAcceptsEveryStoredShape(t *testing.T) {
	want := time.Date(2026, 11, 20, 8, 30, 0, 0, time.UTC)
	shapes := []string{
		"2026-11-20 08:30:00+00:00",
		"2026-11-20T08:30:00Z",
		"2026-11-20 08:30:00",
		"2026-11-20T08:30:00.000000000Z",
		"2026-11-20 08:30:00.000000000+00:00",
	}
	for _, shape := range shapes {
		t.Run(shape, func(t *testing.T) {
			got, err := parseTimestamp(shape)
			if err != nil {
				t.Fatalf("parseTimestamp(%q): %v", shape, err)
			}
			if !got.Equal(want) {
				t.Fatalf("expected %s, got %s", want, got.UTC())
			}
		})
	}
}

func TestMigrationLedgerTablesAreExcludedFromTheMove(t *testing.T) {
	for _, ledger := range []string{
		"analytics_sequences",
		"cluster_task_states",
		"data_backfills",
		"instance_heartbeats",
		"migration_attempts",
		"schema_migrations",
	} {
		if !isLedgerTable(ledger) {
			t.Fatalf("%s must be treated as a ledger table", ledger)
		}
	}
	for _, business := range []string{"usage_records", "request_logs", "metering_entries"} {
		if isLedgerTable(business) {
			t.Fatalf("%s must not be treated as a ledger table", business)
		}
	}
}

func TestOrderByDependenciesPutsParentsFirst(t *testing.T) {
	parents := map[string][]string{
		"projects":                  nil,
		"project_teams":             {"projects"},
		"guardrail_policies":        nil,
		"guardrail_policy_bindings": {"guardrail_policies"},
		"usage_records":             nil,
	}
	ordered, err := orderByDependencies([]string{
		"usage_records",
		"project_teams",
		"guardrail_policy_bindings",
		"projects",
		"guardrail_policies",
	}, parents)
	if err != nil {
		t.Fatalf("order tables: %v", err)
	}
	position := map[string]int{}
	for index, table := range ordered {
		position[table] = index
	}
	for child, tableParents := range parents {
		for _, parent := range tableParents {
			if position[parent] > position[child] {
				t.Fatalf("parent %s must be copied before child %s: %v", parent, child, ordered)
			}
		}
	}
}

func TestOrderByDependenciesRejectsCycles(t *testing.T) {
	parents := map[string][]string{"a": {"b"}, "b": {"a"}}
	if _, err := orderByDependencies([]string{"a", "b"}, parents); err == nil {
		t.Fatal("expected a cycle error")
	}
}

func TestCopyFieldRendersBooleanColumnsAsPostgresLiterals(t *testing.T) {
	plan := columnPlan{name: "healthy", sqliteType: "numeric", pgType: "boolean"}
	cases := []struct {
		value any
		want  string
	}{
		{int64(1), "true"},
		{int64(0), "false"},
		{true, "true"},
		{[]byte("f"), "false"},
		{"yes", "true"},
	}
	for _, testCase := range cases {
		rendered, err := copyField(testCase.value, plan)
		if err != nil {
			t.Fatalf("copyField(%v): %v", testCase.value, err)
		}
		if rendered == nil || *rendered != testCase.want {
			t.Fatalf("copyField(%v): want %q, got %v", testCase.value, testCase.want, rendered)
		}
	}
	if _, err := copyField("maybe", plan); err == nil {
		t.Fatal("expected an error for an unrecognized boolean")
	}
}

func TestCanonicalFieldTreatsBooleanSpellingsAsEqual(t *testing.T) {
	plan := columnPlan{name: "healthy", sqliteType: "numeric", pgType: "boolean"}
	left, err := canonicalField(int64(1), plan)
	if err != nil {
		t.Fatalf("canonicalField integer: %v", err)
	}
	right, err := canonicalField("true", plan)
	if err != nil {
		t.Fatalf("canonicalField text: %v", err)
	}
	if left != right {
		t.Fatalf("boolean spellings must canonicalize equally: %q vs %q", left, right)
	}
}

func TestMigrateDataRequiresBackupReference(t *testing.T) {
	err := runMigrateData(t.Context(), []string{"--source", "sqlite:///tmp/a.db", "--target", "postgres://x"}, newTestWriter(t), newTestWriter(t))
	if err == nil || !strings.Contains(err.Error(), "--backup-reference") {
		t.Fatalf("expected backup-reference requirement, got %v", err)
	}
}

func TestMigrateDataRefusesMissingSourceDatabase(t *testing.T) {
	mistyped := filepath.Join(t.TempDir(), "does-not-exist.db")
	err := runMigrateData(t.Context(), []string{
		"--source", "sqlite:" + mistyped,
		"--target", "postgres://x",
		"--backup-reference", "sha256:abc",
	}, newTestWriter(t), newTestWriter(t))
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("expected a missing-source refusal, got %v", err)
	}
	// The refusal must not hand the mistyped path to the driver, which opens
	// with SQLITE_OPEN_CREATE and would leave an empty database behind.
	if _, statErr := os.Stat(mistyped); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refusal must not create %s; stat err = %v", mistyped, statErr)
	}
}

func TestSQLiteSourcePathResolvesEveryDSNShape(t *testing.T) {
	cases := []struct {
		source string
		want   string
		ok     bool
	}{
		{"sqlite:/tmp/a.db", "/tmp/a.db", true},
		{"sqlite:///tmp/a.db", "/tmp/a.db", true},
		{"sqlite:relative/a.db", "relative/a.db", true},
		{"/tmp/a.db", "/tmp/a.db", true},
		{"sqlite:/tmp/a.db?mode=ro", "/tmp/a.db", true},
		{":memory:", "", false},
		{"file:/tmp/a.db?mode=ro", "", false},
	}
	for _, testCase := range cases {
		path, ok := sqliteSourcePath(testCase.source)
		if ok != testCase.ok || path != testCase.want {
			t.Fatalf("sqliteSourcePath(%q) = (%q, %t); want (%q, %t)", testCase.source, path, ok, testCase.want, testCase.ok)
		}
	}
}

func TestMigrateDataRequiresBothEndpoints(t *testing.T) {
	err := runMigrateData(t.Context(), []string{"--backup-reference", "sha256:abc"}, newTestWriter(t), newTestWriter(t))
	if err == nil || !strings.Contains(err.Error(), "requires both --source and --target") {
		t.Fatalf("expected endpoint requirement, got %v", err)
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func newTestWriter(*testing.T) discardWriter { return discardWriter{} }
