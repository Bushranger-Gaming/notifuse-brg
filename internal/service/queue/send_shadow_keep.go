package queue

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The comparison's two pieces of housekeeping that no round runs, whatever the sending rule says: the old hours of every workspace are
// deleted once a day (the flush of a workspace whose rule is on does it every hour, and a workspace whose rule was switched off would keep its last
// 14 days for ever otherwise), and what the comparison holds in memory is written once when the server stops. Both run beside the rounds, in
// their own goroutines, and both are held to two seconds for each database they touch; a failure is logged and nothing more comes of it.

// startKeeping begins the daily delete of the old hours: once at the start of the server, then every shadowKeepInterval, until ctx ends.
func (s *sendShadow) startKeeping(ctx context.Context) {
	s.keeps.Add(1)
	go func() {
		defer s.keeps.Done()
		s.keepOnce(ctx)
		ticker := time.NewTicker(shadowKeepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.keepOnce(ctx)
			}
		}
	}()
}

// keepOnce deletes the hours older than 14 days of every workspace, two seconds at most for each. A workspace it cannot delete from is logged and
// the others go on.
func (s *sendShadow) keepOnce(ctx context.Context) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.w.logger.WithFields(map[string]interface{}{"event": "send_decision_purge_failed", "panic": recovered}).
				Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
		}
	}()
	s.mu.Lock()
	store := s.store
	s.mu.Unlock()
	if store == nil || s.w.workspaceRepo == nil {
		return
	}
	workspaces, err := s.w.workspaceRepo.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.w.logger.WithFields(map[string]interface{}{"event": "send_decision_purge_failed", "error": err.Error()}).
				Warn("The workspaces could not be listed to delete the old counts of the send decision; they are tried again tomorrow")
		}
		return
	}
	before := hourOf(s.w.clock()).Add(-domain.SendDecisionKeepDays * 24 * time.Hour)
	for _, workspace := range workspaces {
		if ctx.Err() != nil {
			return
		}
		keepCtx, cancel := context.WithTimeout(ctx, shadowKeepTimeout)
		err := store.DeleteBefore(keepCtx, workspace.ID, before)
		cancel()
		if err != nil && ctx.Err() == nil {
			s.w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_purge_failed",
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Warn("The old counts of the send decision could not be deleted; they are tried again tomorrow")
		}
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
