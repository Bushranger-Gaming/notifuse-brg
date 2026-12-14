package queue

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The minute's step of the comparison: started by the round once a minute for each workspace whose rule is on, running beside
// the round and never before its sends, one at a time for a workspace, waited for when the worker stops (like the refresh of the
// unchecked marks). It reads the groups of the waiting emails (two seconds at most), compares them with what the lanes left
// out (the third moment), samples the fifth number once an hour, writes the counts of the minute in one statement, and says
// the alerts.

// shadowStep starts the minute's step when it is due.
func (w *EmailQueueWorker) shadowStep(workspace *domain.Workspace) {
	s := w.shadow
	space := s.spaceOf(workspace.ID)
	if space == nil {
		return
	}
	now := w.clock()
	space.mu.Lock()
	if space.stepRunning || (!space.stepLast.IsZero() && now.Sub(space.stepLast) < shadowStepInterval) {
		space.mu.Unlock()
		return
	}
	space.stepRunning, space.stepLast = true, now
	space.mu.Unlock()

	ctx := w.ctx
	s.steps.Add(1)
	go func() {
		defer s.steps.Done()
		defer func() {
			space.mu.Lock()
			space.stepRunning = false
			space.mu.Unlock()
		}()
		defer s.recoverIn(workspace.ID, domain.SendMomentShadow, "step")
		s.runStep(ctx, space, workspace.ID)
	}()
}

func (s *sendShadow) runStep(ctx context.Context, space *shadowSpace, workspaceID string) {
	now := s.w.clock()
	s.sampleOneClock(space, workspaceID, now)

	// The whole step holds a connection for five seconds at most, the groups' read two of them.
	stepCtx, cancelStep := context.WithTimeout(ctx, shadowStepTimeout)
	defer cancelStep()
	space.mu.Lock()
	stopped := space.notRun
	space.mu.Unlock()
	if stopped {
		// The comparison does not run for this workspace: there is no round of it to compare the groups with. What is in memory is written.
		s.flush(ctx, stepCtx, space, workspaceID, now)
		return
	}
	groupsCtx, cancel := context.WithTimeout(stepCtx, shadowGroupsTimeout)
	groups, err := s.store.WaitingGroups(groupsCtx, workspaceID)
	tooSlow := groupsCtx.Err() != nil // before cancel, which sets it as well
	cancel()
	switch {
	case err != nil && ctx.Err() != nil:
		return
	case err != nil:
		// The minute is skipped and counted: a database that answers slowly costs the comparison its minute, never the sending.
		reason := "groups_read_failed"
		if tooSlow {
			reason = "groups_read_over_two_seconds"
		}
		space.record(hourOf(now), domain.SendMomentGroups, "-", reason, domain.SendDiffShadowFailed, "", nil, now)
	default:
		func() {
			defer s.recoverIn(workspaceID, domain.SendMomentGroups, "groups")
			s.compareGroups(space, workspaceID, groups, now)
		}()
	}
	s.flush(ctx, stepCtx, space, workspaceID, now)
}

// flush takes the counts of memory and writes them, in one statement. A write that fails (or is not done in time) keeps them for
// the next minute: they are added back, and the failure is counted. Once an hour it also deletes the hours older than 14 days. ctx is
// the worker's (it says the server is stopping), limit the one the step has: the database work is held to it.
func (s *sendShadow) flush(ctx, limit context.Context, space *shadowSpace, workspaceID string, now time.Time) {
	if !s.write(ctx, limit, space, workspaceID, now) {
		return
	}
	space.mu.Lock()
	due := space.purgeLast.IsZero() || now.Sub(space.purgeLast) >= time.Hour
	if due {
		space.purgeLast = now
	}
	dead := space.dead
	space.mu.Unlock()
	if due && !dead {
		purgeCtx, cancelPurge := context.WithTimeout(limit, shadowFlushTimeout)
		before := hourOf(now).Add(-domain.SendDecisionKeepDays * 24 * time.Hour)
		if purgeErr := s.store.DeleteBefore(purgeCtx, workspaceID, before); purgeErr != nil && ctx.Err() == nil {
			s.w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_purge_failed",
				"workspace_id": workspaceID,
				"error":        purgeErr.Error(),
			}).Warn("The old counts of the send decision could not be deleted; they are tried again in an hour")
		}
		cancelPurge()
	}
}

// write takes the counts of memory and writes them in one statement, and says whether it did (a workspace that is dead, or a write that
// failed, did not). The counts that were dropped for want of room go with them as one count, counts_dropped, and are kept when the write fails.
func (s *sendShadow) write(ctx, limit context.Context, space *shadowSpace, workspaceID string, now time.Time) bool {
	space.mu.Lock()
	if space.dead {
		space.mu.Unlock()
		return false
	}
	diffs, asked, sent, dropped := space.diffs, space.asked, space.sent, space.dropped
	space.diffs, space.asked, space.sent, space.dropped = map[diffKey]*diffCount{}, map[askKey]int64{}, map[time.Time]int64{}, 0
	space.mu.Unlock()

	batch := shadowBatchOf(diffs, asked, sent)
	if dropped > 0 {
		batch.Differences = append(batch.Differences, domain.SendDecisionDifference{Hour: hourOf(now), Moment: domain.SendMomentShadow, OldCode: "-",
			NewCode: shadowCountsDropped, Name: domain.SendDiffShadowFailed, Count: dropped, LastAt: now})
	}
	s.alertParts(space, workspaceID, batch, now, alertDifferences)

	writeCtx, cancel := context.WithTimeout(limit, shadowFlushTimeout)
	err := s.store.Flush(writeCtx, workspaceID, batch)
	cancel()
	if err != nil {
		// What was taken out of memory is put back whatever the error is, a write that the stop of the server cancelled as well: the last write of
		// the worker comes after the step that was running has ended, and writes it.
		space.mu.Lock()
		space.restore(diffs, asked, sent)
		space.dropped += dropped
		space.mu.Unlock()
		if ctx.Err() == nil {
			s.w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_flush_failed",
				"workspace_id": workspaceID,
				"error":        err.Error(),
			}).Warn("The counts of the send decision could not be written; they are kept for the next minute")
			space.record(hourOf(now), domain.SendMomentShadow, "-", "flush_failed", domain.SendDiffShadowFailed, "", nil, now)
		}
		return false
	}
	s.alertParts(space, workspaceID, batch, now, alertQuestions)
	return true
}

// restore adds counts that were not written back to the ones of the minute that came after them. A kind there is no room for is dropped, and counted.
func (sp *shadowSpace) restore(diffs map[diffKey]*diffCount, asked map[askKey]int64, sent map[time.Time]int64) {
	for key, back := range diffs {
		entry := sp.diffs[key]
		if entry == nil {
			if len(sp.diffs) >= shadowKeepCounts {
				sp.dropped += back.count
				continue
			}
			sp.diffs[key] = back
			continue
		}
		entry.count += back.count
		if back.lastAt.After(entry.lastAt) {
			entry.lastAt, entry.exampleID, entry.facts = back.lastAt, back.exampleID, back.facts
		}
	}
	for key, n := range asked {
		sp.asked[key] += n
	}
	for hour, n := range sent {
		sp.sent[hour] += n
	}
}

// shadowBatchOf is the counts as the store writes them. The emails sent of an hour are kept on the row of the first moment, so that a
// sent hour with no question has a row to say so.
func shadowBatchOf(diffs map[diffKey]*diffCount, asked map[askKey]int64, sent map[time.Time]int64) domain.SendDecisionBatch {
	batch := domain.SendDecisionBatch{}
	keys := make([]diffKey, 0, len(diffs))
	for key := range diffs {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		switch {
		case !a.hour.Equal(b.hour):
			return a.hour.Before(b.hour)
		case a.moment != b.moment:
			return a.moment < b.moment
		case a.old != b.old:
			return a.old < b.old
		case a.new != b.new:
			return a.new < b.new
		}
		return a.name < b.name
	})
	for _, key := range keys {
		entry := diffs[key]
		batch.Differences = append(batch.Differences, domain.SendDecisionDifference{Hour: key.hour, Moment: key.moment, OldCode: key.old,
			NewCode: key.new, Name: key.name, Count: entry.count, LastAt: entry.lastAt, ExampleEntryID: entry.exampleID, ExampleFacts: entry.facts})
	}
	rows := map[askKey]*domain.SendDecisionQuestions{}
	row := func(key askKey) *domain.SendDecisionQuestions {
		if rows[key] == nil {
			rows[key] = &domain.SendDecisionQuestions{Hour: key.hour, Moment: key.moment}
		}
		return rows[key]
	}
	for key, n := range asked {
		row(key).Asked += n
	}
	for hour, n := range sent {
		row(askKey{hour, domain.SendMomentLeaves}).EmailsSent += n
	}
	for _, q := range rows {
		batch.Questions = append(batch.Questions, *q)
	}
	sort.Slice(batch.Questions, func(i, j int) bool {
		a, b := batch.Questions[i], batch.Questions[j]
		if !a.Hour.Equal(b.Hour) {
			return a.Hour.Before(b.Hour)
		}
		return a.Moment < b.Moment
	})
	return batch
}

// shadowAlerts is what the comparison has already said in the log, so that it says it once and not every minute.
type shadowAlerts struct {
	unexplained       map[[3]string]time.Time // the hour each kind of unexplained difference was last seen in
	unexplainedActive bool
	lastUnexplained   time.Time
	silentActive      bool
	silentChecked     time.Time
	// prevWrite is when the write before the one that is being said was made: an hour is checked for silence from the second write after its end.
	prevWrite time.Time
}

// alertOn says, in the log at error level, what a person has to look at, once each:
//
//	send_decision_unexplained: a kind of unexplained difference appears in an hour after an hour without it;
//	send_decision_silent: the comparison is on, emails were sent in a full hour and no question was asked;
//
// and the same event with _back when it is over (a full hour without an unexplained difference; a full hour with questions).
func (s *sendShadow) alertOn(space *shadowSpace, workspaceID string, batch domain.SendDecisionBatch, now time.Time) {
	s.alertParts(space, workspaceID, batch, now, alertDifferences|alertQuestions)
}

// alertParts is alertOn for the part of a batch given. The differences are seen when the counts are taken out of memory, once each however
// often the write is tried again; the questions are added to the hours' totals only when they were written, so that a write that failed and is
// made again does not count them twice.
type alertPart int

const (
	alertDifferences alertPart = 1 << iota
	alertQuestions
)

func (s *sendShadow) alertParts(space *shadowSpace, workspaceID string, batch domain.SendDecisionBatch, now time.Time, parts alertPart) {
	hour := hourOf(now)
	// The lines are written after the lock is given back: the sends of the lanes take it too, and must not wait for a log.
	var say []func()
	defer func() {
		for _, line := range say {
			line()
		}
	}()
	space.mu.Lock()
	defer space.mu.Unlock()
	alerts := &space.alerts
	if alerts.unexplained == nil {
		alerts.unexplained = map[[3]string]time.Time{}
	}

	for _, d := range batch.Differences {
		if parts&alertDifferences == 0 || d.Name != domain.SendDiffUnexplained {
			continue
		}
		kind := [3]string{strconv.Itoa(d.Moment), d.OldCode, d.NewCode}
		seen, was := alerts.unexplained[kind]
		if !was || d.Hour.Sub(seen) > time.Hour {
			line := s.w.logger.WithFields(map[string]interface{}{
				"event":            "send_decision_unexplained",
				"workspace_id":     workspaceID,
				"moment":           d.Moment,
				"old_code":         d.OldCode,
				"new_code":         d.NewCode,
				"count":            d.Count,
				"example_entry_id": d.ExampleEntryID,
			})
			say = append(say, func() {
				line.Error("The send decision's new function and the sending disagree in a way nobody has explained; sendDecision.differences has the example")
			})
		}
		if d.Hour.After(seen) {
			alerts.unexplained[kind] = d.Hour
		}
		alerts.unexplainedActive = true
		if d.Hour.After(alerts.lastUnexplained) {
			alerts.lastUnexplained = d.Hour
		}
	}
	if parts&alertDifferences != 0 && alerts.unexplainedActive && !alerts.lastUnexplained.IsZero() && !hour.Before(alerts.lastUnexplained.Add(2*time.Hour)) {
		alerts.unexplainedActive = false
		line := s.w.logger.WithFields(map[string]interface{}{
			"event":        "send_decision_unexplained_back",
			"workspace_id": workspaceID,
		})
		say = append(say, func() { line.Info("The send decision has had a full hour without an unexplained difference") })
	}

	if parts&alertQuestions == 0 {
		return
	}
	for _, q := range batch.Questions {
		totals := space.hours[q.Hour]
		if totals == nil {
			totals = &shadowHourTotals{}
			space.hours[q.Hour] = totals
		}
		// Every email that leaves is one question of the first moment. The others go on when that one has stopped (the groups are asked
		// every minute), so they say nothing about it.
		if q.Moment == domain.SendMomentLeaves {
			totals.asked += q.Asked
		}
		totals.sent += q.EmailsSent
	}
	// Every hour that has ended since the last look, which the comparison was on for the whole of, and which has no counts in flight: an hour is looked at
	// only when the write before this one was made after the hour ended too, so that the counts the sends were still making for it when the first write
	// after its end took what was in memory have been written by now.
	first := alerts.silentChecked.Add(time.Hour)
	if alerts.silentChecked.IsZero() {
		first = hourOf(space.onSince).Add(time.Hour)
	}
	defer func() { alerts.prevWrite = now }()
	for h := first; h.Before(hour) && !alerts.prevWrite.Before(h.Add(time.Hour)); h = h.Add(time.Hour) {
		alerts.silentChecked = h
		if space.onSince.After(h) {
			continue
		}
		totals := space.hours[h]
		switch {
		case totals != nil && totals.sent > 0 && totals.asked == 0 && !alerts.silentActive:
			alerts.silentActive = true
			line := s.w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_silent",
				"workspace_id": workspaceID,
				"hour":         h.Format(time.RFC3339),
				"emails_sent":  totals.sent,
			})
			say = append(say, func() {
				line.Error("The comparison of the send decision is on, emails were sent in a full hour and no question was asked about one that left: its zero differences prove nothing")
			})
		case alerts.silentActive && totals != nil && totals.asked > 0:
			alerts.silentActive = false
			line := s.w.logger.WithFields(map[string]interface{}{
				"event":        "send_decision_silent_back",
				"workspace_id": workspaceID,
				"hour":         h.Format(time.RFC3339),
			})
			say = append(say, func() { line.Info("The comparison of the send decision asks its questions again") })
		}
	}
	for h := range space.hours {
		if h.Before(hour.Add(-4 * time.Hour)) {
			delete(space.hours, h)
		}
	}
}

// sampleOneClock counts, once an hour for each sender domain with a daily limit, how many emails one clock for the limit would have
// allowed more or fewer in that hour: the limit counted from the last reset of the sending day (22:00 UTC, or what the rules say)
// instead of the last 24 hours, at the same pace. It is read from the copy of the round's buckets, written as moment 5 and never counted
// with the differences. The brief's example is a sender that reached its limit in the afternoon after a slower day before: the
// 24-hour clock holds it until the night pause lets the old sends go, and the reset clock would have let it go on.
func (s *sendShadow) sampleOneClock(space *shadowSpace, workspaceID string, now time.Time) {
	defer s.recoverIn(workspaceID, domain.SendMomentShadow, "one clock")
	space.mu.Lock()
	round := space.round
	space.mu.Unlock()
	if round == nil {
		return
	}
	hour := hourOf(now)
	names := make([]string, 0, len(round.reads.caps))
	space.mu.Lock()
	for name := range round.reads.caps {
		if !space.oneClock[name].Equal(hour) {
			names = append(names, name)
		}
	}
	space.mu.Unlock()
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	facts := round.startFacts()
	if facts == nil {
		return // the round was halted after the step captured it: nothing is copied for it
	}
	for _, name := range names {
		clock, ok := facts.oneClockOf(name)
		if !ok {
			continue
		}
		space.mu.Lock()
		space.oneClock[name] = hour
		space.mu.Unlock()
		more, fewer := clock.difference()
		numbers, _ := json.Marshal(map[string]interface{}{"limit": clock.limit, "sent_24_hours": clock.in24h, "sent_since_reset": clock.sinceReset,
			"pace_per_hour": clock.perHour, "reset_utc": round.workspace.Settings.EffectiveSendingRules().SendingDayResetUTC})
		if more > 0 {
			space.recordN(hour, domain.SendMomentOneClock, name, "more", domain.SendDiffOneClock, int64(more), "", numbers, now)
		}
		if fewer > 0 {
			space.recordN(hour, domain.SendMomentOneClock, name, "fewer", domain.SendDiffOneClock, int64(fewer), "", numbers, now)
		}
	}
}

// oneClockCount is what one clock and the other say of a sender domain's day at one moment.
type oneClockCount struct {
	limit, in24h, sinceReset, perHour int
}

// difference is how many emails of the next hour one clock allows more, and fewer, than the other: each clock's room is what the
// limit has left under its count, and an hour never takes more than the domain's pace.
func (c oneClockCount) difference() (more, fewer int) {
	room := func(spent int) int {
		left := max(c.limit-spent, 0)
		if c.perHour > 0 {
			left = min(left, c.perHour)
		}
		return left
	}
	sliding, reset := room(c.in24h), room(c.sinceReset)
	if reset > sliding {
		return reset - sliding, 0
	}
	return 0, sliding - reset
}

// oneClockOf counts a capped sender domain's day both ways from the copy of the buckets: the sends of the last 24 hours, and the
// sends since the last reset of the sending day. A domain whose day was not started from the sends already made has no count.
func (b *factsBuilder) oneClockOf(name string) (oneClockCount, bool) {
	if !b.capsAnswered || !b.seeded[name] {
		return oneClockCount{}, false
	}
	policy := b.policies[b.scoped[0].ID]
	spec, capped := policy.domains[name]
	if !capped {
		return oneClockCount{}, false
	}
	count := oneClockCount{limit: spec.limit}
	if window, warming := policy.warming[name]; warming {
		count.perHour = window.limit * int(time.Hour/domain.SenderWarmupWindow)
	} else if spec.limit > 0 {
		count.perHour = max(1, spec.limit/24)
	}
	reset := b.workspace.Settings.EffectiveSendingRules().SendingDay().DayStart(b.now)
	b.view.mu.Lock()
	defer b.view.mu.Unlock()
	if bucket, ok := b.view.buckets[destBucketID{b.workspace.ID, senderDomainBucketPrefix + name}]; ok {
		// The slots are in time order: each count is the places after a moment, found by a search.
		after := func(at time.Time) int {
			return len(bucket.slots) - sort.Search(len(bucket.slots), func(i int) bool { return bucket.slots[i].at.After(at) })
		}
		count.in24h = after(b.now.Add(-domain.SenderDomainCapWindow))
		count.sinceReset = after(reset.Add(-time.Nanosecond))
	}
	return count, true
}
