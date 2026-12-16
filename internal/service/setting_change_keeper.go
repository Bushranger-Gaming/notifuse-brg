package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// The record of changes keeps itself (docs/setting-changes.md): the keeper deletes rows older than the days they are kept, and it looks at the
// count of changes the record could not write. A change of an engine part, a migration or one that only stops something goes through when its
// record fails, so the failure is counted in a small table, and the keeper turns that count into one error line when a failure begins and one
// line when it has been quiet for an hour. Nothing is written back later for the changes that were missed.
const (
	// SettingChangeRecordFailedEvent is the event of the error line when a failure begins.
	SettingChangeRecordFailedEvent = "setting_change_record_failed"
	// SettingChangeSaveRefusedEvent is the event of the error line when saves begin to be refused: a person, a key or a direct change was
	// turned back because the record could not write its row (nothing was changed, and the person was told).
	SettingChangeSaveRefusedEvent = "setting_change_save_refused"
	// SettingChangeRecordQuietEvent is the event of the line when no failure has been counted for an hour.
	SettingChangeRecordQuietEvent = "setting_change_record_quiet"
	// SettingChangeRecordUnreadableEvent is the event of the line when the set of databases whose count cannot be read changes.
	SettingChangeRecordUnreadableEvent = "setting_change_record_unreadable"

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

	mu         sync.Mutex
	seen       map[string]*settingChangeFailState
	unreadable map[string]bool
}

// settingChangeFailState is what the keeper knows of one table of one database: the last count it saw, whether the failure has been told, and
// when the count last grew.
type settingChangeFailState struct {
	// database is the source and the workspace the count is read from: "system/" or "workspace/<id>".
	database  string
	count     int64
	failing   bool
	lastGrown time.Time
}

// NewSettingChangeKeeper creates the keeper. keepDays is how long rows are kept.
func NewSettingChangeKeeper(repo domain.SettingChangeRepository, keepDays int, log logger.Logger) *SettingChangeKeeper {
	return &SettingChangeKeeper{repo: repo, logger: log, keepDays: keepDays, now: time.Now, seen: map[string]*settingChangeFailState{}, unreadable: map[string]bool{}}
}

// Start runs the keeper until ctx ends: a look at the failures every five minutes, and the cleaning once a day, the first of both a little
// after the server started so it stays off the boot path.
func (k *SettingChangeKeeper) Start(ctx context.Context) {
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

// Check looks at the count of changes the record could not write, in every database. For each table it writes one error line when a failure
// begins, none while it goes on, and one line when no count has grown for an hour. A database whose count cannot be read gets one line when
// the set of such databases changes, and does not hide the counts of the others.
func (k *SettingChangeKeeper) Check(ctx context.Context) {
	look, err := k.repo.Failures(ctx)
	if err != nil {
		k.logger.WithField("error", err.Error()).Error("Failed to read the failures of the record of changes")
	}
	if look == nil {
		return
	}
	now := k.now()

	k.mu.Lock()
	defer k.mu.Unlock()
	for _, failure := range look.Failures {
		key := fmt.Sprintf("%s/%s/%s", failure.Source, failure.WorkspaceID, failure.Table)
		if failure.Refused {
			key = fmt.Sprintf("%s/%s/refused:%s", failure.Source, failure.WorkspaceID, failure.Table)
		}
		state, known := k.seen[key]
		if !known {
			state = &settingChangeFailState{database: failure.Source + "/" + failure.WorkspaceID}
			k.seen[key] = state
		}
		grown := false
		switch {
		case known && failure.Failures > state.count:
			grown = true
		case !known && now.Sub(failure.LastFailedAt) < settingChangeRecentFailure:
			// A table that had no failure at the last look has one now, or one counted before the server started is told once at the first
			// look: both are told when they are this recent, and an old one is not told again every start.
			grown = true
		}
		state.count = failure.Failures
		if grown {
			state.lastGrown = now
			if !state.failing && failure.Refused {
				state.failing = true
				k.logger.
					WithField("event", SettingChangeSaveRefusedEvent).
					WithField("database", failure.Source).
					WithField("workspace_id", failure.WorkspaceID).
					WithField("table", failure.Table).
					WithField("who_kind", failure.LastWhoKind).
					WithField("who", failure.LastWho).
					WithField("refused", failure.Failures).
					WithField("last_refused_at", failure.LastFailedAt).
					WithField("sqlstate", failure.LastSQLState).
					Error("A save was refused: the record of changes could not write its row, and nothing was changed")
			} else if !state.failing {
				state.failing = true
				k.logger.
					WithField("event", SettingChangeRecordFailedEvent).
					WithField("database", failure.Source).
					WithField("workspace_id", failure.WorkspaceID).
					WithField("table", failure.Table).
					WithField("which", failure.LastWhich).
					WithField("who_kind", failure.LastWhoKind).
					WithField("who", failure.LastWho).
					WithField("failures", failure.Failures).
					WithField("last_failed_at", failure.LastFailedAt).
					WithField("sqlstate", failure.LastSQLState).
					Error("A change went through without its record: the record of changes could not write it")
			}
		}
	}
	// A database that could not be read this time is not quiet: nobody knows. Its timer stays where it was, and when it is read again the hour
	// it has been quiet since its last failure is counted from then.
	cannotRead := map[string]bool{}
	for _, db := range look.Unreadable {
		cannotRead[db.Source+"/"+db.WorkspaceID] = true
	}
	for key, state := range k.seen {
		// When the list of workspaces itself could not be read, none of the workspaces was.
		if cannotRead[state.database] || (err != nil && !strings.HasPrefix(state.database, "system/")) {
			continue
		}
		if state.failing && now.Sub(state.lastGrown) >= settingChangeQuietAfter {
			state.failing = false
			k.logger.WithField("event", SettingChangeRecordQuietEvent).WithField("key", key).Info("The record of changes has written every change for an hour")
		}
	}

	k.tellUnreadable(look.Unreadable)
}

// tellUnreadable writes one line when the set of databases that could not be read is not the one of the last look. Callers hold k.mu.
func (k *SettingChangeKeeper) tellUnreadable(unreadable []domain.SettingChangeUnreadable) {
	now := map[string]bool{}
	var names []string
	for _, db := range unreadable {
		key := db.Source + "/" + db.WorkspaceID
		now[key] = true
		names = append(names, key)
	}
	same := len(now) == len(k.unreadable)
	for key := range now {
		if !k.unreadable[key] {
			same = false
		}
	}
	if same {
		return
	}
	k.unreadable = now
	if len(unreadable) == 0 {
		k.logger.WithField("event", SettingChangeRecordUnreadableEvent).Info("The failures of the record of changes can be read in every database again")
		return
	}
	sort.Strings(names)
	k.logger.
		WithField("event", SettingChangeRecordUnreadableEvent).
		WithField("databases", names).
		WithField("first_error", unreadable[0].Reason).
		Error("The failures of the record of changes could not be read in these databases")
}
