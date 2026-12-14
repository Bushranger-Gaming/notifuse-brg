package queue

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The comparison's two pieces of housekeeping that no round of the comparison does, whatever the sending rule says: the old hours of a workspace are
// deleted once a day (the flush of a workspace whose rule is on does it every hour, and a workspace whose rule was switched off would keep its last
// 14 days for ever otherwise), and what the comparison holds in memory is written once when the server stops. Both run beside the rounds, in goroutines
// of their own, both are held to two seconds for each database they touch, and a failure is logged and nothing more comes of it.

// shadowKeep deletes the hours older than 14 days of the workspace, at most once in 24 hours, when a round of the workspace has ended. It must never delay
// the live sending, so it makes nothing the sending would wait for: it uses a pool of the workspace's database that is ALREADY open and has a connection
// idle (the store's DeleteBeforeIfIdle, which opens no pool), and when there is none it does nothing and tries again after the next round. Everything it
// does is held to shadowKeepTimeout, there being no pool to create in it. It starts in a goroutine of its own and returns at once; the round does not
// wait for it, and the worker's stop waits for it for that time and no longer.
func (w *EmailQueueWorker) shadowKeep(workspace *domain.Workspace) {
	s := w.shadow
	s.mu.Lock()
	store := s.store
	now := w.clock()
	s.pruneKept(now)
	if last, kept := s.keptAt[workspace.ID]; store == nil || kept && now.Sub(last) < shadowKeepInterval {
		s.mu.Unlock()
		return
	}
	if s.keptAt == nil {
		s.keptAt = map[string]time.Time{}
	}
	s.keptAt[workspace.ID] = now
	s.keeps.Add(1)
	s.mu.Unlock()

	ctx := w.ctx
	go func() {
		defer s.keeps.Done()
		done := false
		defer func() {
			if recovered := recover(); recovered != nil {
				w.logger.WithFields(map[string]interface{}{"event": "send_decision_purge_failed", "workspace_id": workspace.ID, "panic": recovered}).
					Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
				done = true
			}
			if !done {
				// No pool was open, or none had a connection idle: nothing was deleted, and the next round of the workspace asks again.
				s.mu.Lock()
				if s.keptAt[workspace.ID].Equal(now) {
					delete(s.keptAt, workspace.ID)
				}
				s.mu.Unlock()
			}
		}()
		keepCtx, cancel := context.WithTimeout(ctx, shadowKeepTimeout)
		defer cancel()
		before := hourOf(now).Add(-domain.SendDecisionKeepDays * 24 * time.Hour)
		deleted, err := store.DeleteBeforeIfIdle(keepCtx, workspace.ID, before)
		if err != nil {
			done = true // tried again tomorrow
			if ctx.Err() == nil {
				w.logger.WithFields(map[string]interface{}{
					"event":        "send_decision_purge_failed",
					"workspace_id": workspace.ID,
					"error":        err.Error(),
				}).Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
			}
			return
		}
		done = deleted
	}()
}

// shadowKeptForget is how long a workspace's mark of its last delete is kept after it: a workspace that no round has asked about for that long is
// gone from the worker's sight, and its mark with it, so the map holds the workspaces of the last two days and no more.
const shadowKeptForget = 48 * time.Hour

// pruneKept removes the marks of the workspaces the worker has not seen for shadowKeptForget, at most once an hour. The caller holds s.mu.
func (s *sendShadow) pruneKept(now time.Time) {
	if !s.keptPrunedAt.IsZero() && now.Sub(s.keptPrunedAt) < time.Hour {
		return
	}
	s.keptPrunedAt = now
	for id, at := range s.keptAt {
		if now.Sub(at) > shadowKeptForget {
			delete(s.keptAt, id)
		}
	}
}

// waitKeeps waits for the daily deletes that are running, for shadowKeepTimeout at most: they are held to that time themselves, and the stop of the worker
// waits for no more than that for them whatever the database does with the cancel.
func (s *sendShadow) waitKeeps() {
	done := make(chan struct{})
	go func() {
		s.keeps.Wait()
		close(done)
	}()
	timer := time.NewTimer(shadowKeepTimeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

// writeAll writes what every workspace's comparison holds in memory, once, as the worker stops: after the sends in flight are done (their counts
// are in memory by then), and all of it held to two seconds, which no stop waits longer for. It deletes nothing.
func (s *sendShadow) writeAll() {
	s.mu.Lock()
	store := s.store
	spaces := make(map[string]*shadowSpace, len(s.spaces))
	for id, space := range s.spaces {
		spaces[id] = space
	}
	s.mu.Unlock()
	if store == nil || len(spaces) == 0 {
		return
	}
	limit, cancel := context.WithTimeout(context.Background(), shadowKeepTimeout)
	defer cancel()
	for id, space := range spaces {
		func() {
			defer s.recoverIn(id, domain.SendMomentShadow, "last write")
			s.write(context.Background(), limit, space, id, s.w.clock())
		}()
	}
}
