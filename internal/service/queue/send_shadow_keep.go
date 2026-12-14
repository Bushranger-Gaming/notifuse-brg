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

// shadowKeep deletes the hours older than 14 days of the workspace, at most once in 24 hours, when a round of the workspace has ended: the round has
// been through the workspace's database, so its connection is there, and nothing is opened at the start of the server for every workspace at once. It
// starts the delete in a goroutine of its own and returns at once; the round does not wait for it, and the worker's stop does.
func (w *EmailQueueWorker) shadowKeep(workspace *domain.Workspace) {
	s := w.shadow
	s.mu.Lock()
	store := s.store
	now := w.clock()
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
		defer func() {
			if recovered := recover(); recovered != nil {
				w.logger.WithFields(map[string]interface{}{"event": "send_decision_purge_failed", "workspace_id": workspace.ID, "panic": recovered}).
					Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
			}
		}()
		keepCtx, cancel := context.WithTimeout(ctx, shadowKeepTimeout)
		defer cancel()
		before := hourOf(now).Add(-domain.SendDecisionKeepDays * 24 * time.Hour)
		if err := store.DeleteBefore(keepCtx, workspace.ID, before); err != nil && ctx.Err() == nil {
			w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_purge_failed",
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
		}
	}()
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
