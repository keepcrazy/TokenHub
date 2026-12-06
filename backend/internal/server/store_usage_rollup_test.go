package server

import (
	"path/filepath"
	"testing"
	"time"
)

func TestUsageRollupMigrationUpgradesVersion11(t *testing.T) {
	path := "sqlite://" + filepath.Join(t.TempDir(), "rollup-v11.db")
	store, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.db.Exec("DELETE FROM schema_migrations WHERE version = 12").Error; err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"usage_rollup_days", "usage_daily_rollups", "request_daily_rollups"} {
		if err := store.db.Exec("DROP TABLE " + table).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := NewSQLiteStore(path)
	if err != nil {
		t.Fatalf("upgrade version 11 database: %v", err)
	}
	defer func() {
		if err := upgraded.Close(); err != nil {
			t.Errorf("close upgraded store: %v", err)
		}
	}()
	var applied int64
	if err := upgraded.db.Raw("SELECT COUNT(*) FROM schema_migrations WHERE version = 12 AND name = ? AND dirty = 0", "add-usage-rollup-tables").Scan(&applied).Error; err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("clean rollup migration rows = %d, want 1", applied)
	}
	if err := VerifySchemaSemantics(t.Context(), path); err != nil {
		t.Fatalf("verify upgraded rollup schema: %v", err)
	}
}

func TestRollupDayBoundsUsesCalendarDayAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	for _, tc := range []struct {
		name  string
		day   time.Time
		hours int
	}{
		{name: "spring forward", day: time.Date(2026, 3, 8, 12, 0, 0, 0, loc), hours: 23},
		{name: "fall back", day: time.Date(2026, 11, 1, 12, 0, 0, 0, loc), hours: 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from, before, err := rollupDayBounds(tc.day, loc.String())
			if err != nil {
				t.Fatal(err)
			}
			if got := before.Sub(from); got != time.Duration(tc.hours)*time.Hour {
				t.Fatalf("day duration = %s, want %dh", got, tc.hours)
			}
		})
	}
}

func TestUsageRollupTargetUsesPreviousLocalCalendarDay(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skipf("timezone data unavailable: %v", err)
	}
	for _, now := range []time.Time{
		time.Date(2026, 3, 8, 12, 0, 0, 0, loc),
		time.Date(2026, 11, 1, 12, 0, 0, 0, loc),
	} {
		target, err := usageRollupTarget(now, loc.String())
		if err != nil {
			t.Fatal(err)
		}
		if got := target.In(loc).Format("2006-01-02"); got != now.In(loc).AddDate(0, 0, -1).Format("2006-01-02") {
			t.Fatalf("target day = %s, want previous local day", got)
		}
	}
}

func TestUsageRollupTargetRejectsUnknownTimezone(t *testing.T) {
	if _, err := usageRollupTarget(time.Now(), "Not/A_Timezone"); err == nil {
		t.Fatal("expected unknown timezone to fail")
	}
}
