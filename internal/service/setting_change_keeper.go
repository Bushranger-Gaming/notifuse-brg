package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// The record of changes keeps itself (docs/setting-changes.md): the keeper deletes rows older than the days they are kept, and it looks at the
// count of changes the record could not write. A change of an engine part or a migration goes through when its record fails, so the failure is
// counted in a small table, and the keeper turns that count into one error line when it grew and one line when it has been quiet for an hour.
const (
	// SettingChangeRecordFailedEvent is the event of the error line when the count of failures grew.
	SettingChangeRecordFailedEvent = "setting_change_record_failed"
	// SettingChangeRecordQuietEvent is the event of the line when no failure has been counted for an hour.
	SettingChangeRecordQuietEvent = "setting_change_record_quiet"

	settingChangeCheckEvery = 5 * time.Minute
	settingChangeCleanEvery = 24 * time.Hour
	settingChangeQuietAfter = time.Hour
	// A failure counted before the server started is told once, at its first look, when it is this recent.
	settingChangeRecentFailure = 24 * time.Hour
)

// SettingChangeKeeper is the background job of the record of changes.
type SettingChangeKeeper struct {
	repo     domain.SettingChangeRepository
	logger   logger.Logger
	keepDays int
	now      func() time.Time

	mu        sync.Mutex
	counts    map[string]int64
	looked    bool
	failing   bool
	lastGrown time.Time
}

// NewSettingChangeKeeper creates the keeper. keepDays is how long rows are kept.
func NewSettingChangeKeeper(repo domain.SettingChangeRepository, keepDays int, log logger.Logger) *SettingChangeKeeper {
	return &SettingChangeKeeper{repo: repo, logger: log, keepDays: keepDays, now: time.Now, counts: map[string]int64{}}
}

// Start runs the keeper until ctx ends: the secret names written again once, a look at the failures every five minutes, and the cleaning once a
// day, the first of both a little after the server started so it stays off the boot path.
func (k *SettingChangeKeeper) Start(ctx context.Context) {
	// The function that holds the secret names is written again at every start, so a name added to the Go list is in force with the version
	// that brings it.
	if err := k.repo.RewriteSecretNames(ctx); err != nil {
		k.logger.WithField("error", err.Error()).Error("Failed to write the secret names of the record of changes again")
	}
	look := time.NewTicker(settingChangeCheckEvery)
	clean := time.NewTicker(settingChangeCleanEvery)
	defer look.Stop()
	defer clean.Stop()
	first := time.NewTimer(2 * time.Minute)
	defer first.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			k.Check(ctx)
			k.Clean(ctx)
		case <-look.C:
			k.Check(ctx)
		case <-clean.C:
			k.Clean(ctx)
		}
	}
}

// Clean deletes the rows older than the days they are kept.
func (k *SettingChangeKeeper) Clean(ctx context.Context) {
	deleted, err := k.repo.Clean(ctx, k.keepDays)
	if err != nil {
		k.logger.WithField("error", err.Error()).Error("Failed to clean the record of changes")
		return
	}
	if deleted > 0 {
		k.logger.WithField("rows", deleted).WithField("keep_days", k.keepDays).Info("Cleaned the record of changes")
	}
}

// Check looks at the count of changes the record could not write. It writes one error line when a count grew since the last look, and one line
// when none has grown for an hour after that.
func (k *SettingChangeKeeper) Check(ctx context.Context) {
	failures, err := k.repo.Failures(ctx)
	if err != nil {
		k.logger.WithField("error", err.Error()).Error("Failed to read the failures of the record of changes")
		return
	}
	now := k.now()

	k.mu.Lock()
	defer k.mu.Unlock()
	var grown []domain.SettingChangeFailure
	for _, failure := range failures {
		key := fmt.Sprintf("%s/%s/%s", failure.Source, failure.WorkspaceID, failure.Table)
		before, seen := k.counts[key]
		k.counts[key] = failure.Failures
		switch {
		case seen && failure.Failures > before:
			grown = append(grown, failure)
		case !seen && k.looked:
			// A table that had no failure at the last look has one now.
			grown = append(grown, failure)
		case !seen && !k.looked && now.Sub(failure.LastFailedAt) < settingChangeRecentFailure:
			grown = append(grown, failure)
		}
	}
	k.looked = true

	if len(grown) > 0 {
		k.failing = true
		k.lastGrown = now
		for _, failure := range grown {
			k.logger.
				WithField("event", SettingChangeRecordFailedEvent).
				WithField("database", failure.Source).
				WithField("workspace_id", failure.WorkspaceID).
				WithField("table", failure.Table).
				WithField("failures", failure.Failures).
				WithField("last_failed_at", failure.LastFailedAt).
				WithField("sqlstate", failure.LastSQLState).
				Error("A change went through without its record: the record of changes could not write it")
		}
		return
	}
	if k.failing && now.Sub(k.lastGrown) >= settingChangeQuietAfter {
		k.failing = false
		k.logger.WithField("event", SettingChangeRecordQuietEvent).Info("The record of changes has written every change for an hour")
	}
}
