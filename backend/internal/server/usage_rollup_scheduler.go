package server

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
)

const usageRollupSchedulerInterval = time.Hour

type usageRollupScheduler struct {
	store Store
	run   func(context.Context, time.Time) error

	schedulerMu   sync.Mutex
	schedulerStop context.CancelFunc
	schedulerDone chan struct{}
}

func newUsageRollupScheduler(store Store, run func(context.Context, time.Time) error) *usageRollupScheduler {
	return &usageRollupScheduler{store: store, run: run}
}

func (s *usageRollupScheduler) RunDue(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil || s.run == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.run(ctx, now.UTC())
}

func (s *usageRollupScheduler) StartScheduler(interval time.Duration) {
	if s == nil || interval <= 0 {
		return
	}
	s.schedulerMu.Lock()
	if s.schedulerStop != nil {
		s.schedulerMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.schedulerStop = cancel
	s.schedulerDone = make(chan struct{})
	done := s.schedulerDone
	s.schedulerMu.Unlock()
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if err := s.RunDue(ctx, now); err != nil && ctx.Err() == nil {
					log.Printf("[tokenhub] usage rollup scheduler failed: %v", err)
				}
			}
		}
	}()
}

func (s *usageRollupScheduler) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.schedulerMu.Lock()
	stop, done := s.schedulerStop, s.schedulerDone
	s.schedulerMu.Unlock()
	if stop == nil {
		return nil
	}
	stop()
	select {
	case <-done:
		s.schedulerMu.Lock()
		if s.schedulerDone == done {
			s.schedulerStop, s.schedulerDone = nil, nil
		}
		s.schedulerMu.Unlock()
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func usageRollupTarget(now time.Time, timezone string) (time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, fmt.Errorf("load dashboard timezone %q: %w", timezone, err)
	}
	localNow := now.In(loc)
	return time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -1), nil
}

// usageRollupBackfillBatchPerTick bounds how many historical days one tick
// recomputes, so a long backfill keeps each run short and lets the daily close
// stay ahead of it.
const usageRollupBackfillBatchPerTick = 2

// usageRollupBacklogProbeLimit bounds how many unpublished days the backlog
// gauge counts per tick; a longer backlog is reported as this limit.
const usageRollupBacklogProbeLimit = 90

// usageRollupStartupWarnLimit bounds the startup backlog probe: finding one
// unpublished day is already enough to warn.
const usageRollupStartupWarnLimit = 1

// usageRollupStartupCatchUpBudget bounds how long one boot spends publishing the
// history backlog. Recomputing a closed day costs milliseconds per day of
// records, so a bounded drain turns a fresh install or a migrated database from
// "aggregates time out until the hourly tick catches up" into "ready in
// minutes". Whatever is left keeps draining on the hourly schedule.
const usageRollupStartupCatchUpBudget = 5 * time.Minute

// usageRollupStartupCatchUpBatch bounds one drain step, so the budget is checked
// and progress logged between steps instead of after one unbounded loop.
const usageRollupStartupCatchUpBatch = 30

// catchUpUsageRollupBacklog publishes the unpublished history at startup, within
// a fixed budget, and then reports whatever is still missing. It never blocks
// serving: reads fall back to detail rows until every day in the requested
// window is ready.
func (s *Server) catchUpUsageRollupBacklog(ctx context.Context) {
	store, ok := s.store.(*GormStore)
	if !ok || !store.usageRollupEnabled {
		return
	}
	timezone := s.dashboardTimezone()
	target, err := usageRollupTarget(time.Now().UTC(), timezone)
	if err != nil {
		log.Printf("[tokenhub] usage rollup startup catch-up failed timezone=%s: %v", timezone, err)
		return
	}
	budgetCtx, cancel := context.WithTimeout(ctx, usageRollupStartupCatchUpBudget)
	defer cancel()
	started := time.Now()
	published := 0
	stalled := ""
	for {
		done, err := store.runUsageRollupBacklog(budgetCtx, timezone, target, usageRollupStartupCatchUpBatch)
		if err != nil {
			if budgetCtx.Err() == nil {
				log.Printf("[tokenhub] usage rollup startup catch-up failed timezone=%s: %v", timezone, err)
			}
			break
		}
		published += done
		if done == 0 {
			break
		}
		// Guard against a step that reports work but publishes nothing: without
		// this the drain spins until the budget runs out, which is how a stale
		// cluster task marker used to burn five minutes of writes on every boot.
		remaining, probeErr := store.missingUsageRollupDays(budgetCtx, timezone, target, usageRollupStartupWarnLimit)
		if probeErr != nil {
			break
		}
		if len(remaining) == 0 {
			break
		}
		newest := remaining[0].Format("2006-01-02")
		if newest == stalled {
			log.Printf("[tokenhub] usage rollup startup catch-up stalled timezone=%s newest missing day=%s", timezone, newest)
			break
		}
		stalled = newest
	}
	if published > 0 {
		log.Printf("[tokenhub] usage rollup startup catch-up published %d day(s) in %s timezone=%s",
			published, time.Since(started).Round(time.Millisecond), timezone)
	}
	missing, err := store.missingUsageRollupDays(context.WithoutCancel(ctx), timezone, target, usageRollupStartupWarnLimit)
	if err != nil {
		log.Printf("[tokenhub] usage rollup startup check failed timezone=%s: %v", timezone, err)
		return
	}
	if len(missing) > 0 {
		log.Printf("[tokenhub] usage rollup backfill incomplete timezone=%s newest missing day=%s; reads fall back to detail rows until it is published",
			timezone, missing[0].Format("2006-01-02"))
	}
}

func (s *Server) runUsageRollup(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return nil
	}
	store, ok := s.store.(*GormStore)
	if !ok {
		return fmt.Errorf("usage rollup requires gorm store")
	}
	// The switch governs both writers and readers: with it off nothing publishes
	// buckets, so day closes must not pay for recomputes that no read consumes.
	if !store.usageRollupEnabled {
		return nil
	}
	timezone := s.dashboardTimezone()
	target, err := usageRollupTarget(now, timezone)
	if err != nil {
		return err
	}
	// A dashboard timezone change invalidates every existing bucket: reads only
	// accept the current timezone and fall back to detail rows until the backfill
	// republishes the new boundaries.
	if err := store.pruneUsageRollupsForOtherTimezones(ctx, timezone); err != nil {
		return err
	}
	if err := store.RunClusterTask(ctx, "usage-rollup:"+timezone, target.Unix(), func(taskCtx context.Context) error {
		return store.RecomputeUsageRollupDay(taskCtx, target, timezone)
	}); err != nil {
		return err
	}
	mismatches, err := store.ValidateUsageRollupDay(ctx, target, timezone)
	if err != nil {
		return err
	}
	if len(mismatches) > 0 {
		log.Printf("[tokenhub] usage rollup validation mismatch day=%s timezone=%s mismatches=%d first=%+v",
			target.Format("2006-01-02"), timezone, len(mismatches), mismatches[0])
		s.metrics.ObserveUsageRollupDrift()
		// Late commits into a closed day are the known V1 gap. Invalidate the
		// bucket so reads fall back to detail rows instead of serving stale
		// numbers, and let the next tick republish it.
		from, before, boundsErr := rollupDayBounds(target, timezone)
		if boundsErr != nil {
			return boundsErr
		}
		if err := markUsageRollupDaysDirty(store.db.WithContext(ctx), from, before); err != nil {
			return err
		}
	}
	backfilled, err := store.runUsageRollupBacklog(ctx, timezone, target, usageRollupBackfillBatchPerTick)
	if err != nil {
		return err
	}
	if backfilled > 0 {
		log.Printf("[tokenhub] usage rollup backfilled %d day(s) before %s timezone=%s", backfilled, target.Format("2006-01-02"), timezone)
	}
	// Report the remaining backlog so an operator can see the backfill progressing
	// instead of inferring it from log lines.
	if remaining, probeErr := store.missingUsageRollupDays(ctx, timezone, target, usageRollupBacklogProbeLimit); probeErr == nil {
		s.metrics.SetUsageRollupBacklogDays(int64(len(remaining)))
	}
	return nil
}
