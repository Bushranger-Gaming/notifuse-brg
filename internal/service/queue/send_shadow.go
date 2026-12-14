package queue

import (
	"encoding/json"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The comparison of the send decision, beside the live sending (docs/send-decision-shadow.md). The old checks send, as they
// always did; the new function, domain.DecideSend, is asked the same questions at the same moments and every disagreement
// is counted. It cannot send, hold or delay an email: what it is asked it answers into memory, and nothing it does is read
// by the sending. Everything the send's path calls is wrapped in a recover, and a panic is counted as shadow_failed.
//
// It makes no read of its own. The worker's round hands it the reads it made (roundReads) and the facts are made from
// them and from a copy of the workspace's own buckets of the throttle (send_facts.go); the only thing it reads itself is
// the groups of the waiting emails, once a minute, in a goroutine beside the round with a limit of two seconds. The counts
// are kept in memory and written once a minute, in one statement. With the sending rule decision_shadow off (the default)
// nothing is asked, kept or written.

// shadowKeepCounts is how many different counts are kept in memory when the writes keep failing; beyond it new kinds are dropped, and
// the number of counts dropped is written as the one count counts_dropped.
const shadowKeepCounts = 20000

// shadowMaxDay is the most a sender domain's day can hold for the comparison to run for its workspace: a daily limit over it, or more places than it in
// the day bucket, and the copies of the buckets the comparison makes cost the sending more than the comparison is worth (measured: the changelog). A
// domain with no limit has no number to look at. A variable so that the tests that measure the cost can lift it.
var shadowMaxDay = 2000

// shadowCountsDropped is the new code of the row that says how many counts the comparison had to drop (a shadow_failed row).
const shadowCountsDropped = "counts_dropped"

// How long the comparison's own database work may take, and how often its step runs: the whole minute's step gets five seconds, of which
// the groups read gets two (the minute is skipped and counted) and the write of the counts and the delete of the old hours what is left
// (the counts are kept for the next minute); the delete of the old hours of a workspace with the rule off gets two, and so does the last
// write at the server's stop. Variables so that the tests can make a slow database a short wait.
var (
	shadowStepTimeout   = 5 * time.Second
	shadowGroupsTimeout = 2 * time.Second
	shadowFlushTimeout  = 5 * time.Second
	shadowKeepTimeout   = 2 * time.Second
	shadowStepInterval  = time.Minute
	shadowKeepInterval  = 24 * time.Hour
)

// shadowHooks are the knobs of the tests that prove the comparison honest: a function with a check taken out, a function
// that panics, and a moment 1 that asks with the buckets as they are after the email's own place was taken.
type shadowHooks struct {
	drop          domain.SendCode
	panicInDecide bool
	// add is a reason the function invents: one that is too strict.
	add domain.SendCode
	// addOnce is a reason the function invents for the next question a pool asks, and for no other.
	addOnce       *atomic.Pointer[domain.SendCode]
	askAfterPlace bool
	// loseHandles makes the lanes forget their emails: a comparison that has silently stopped.
	loseHandles bool
	// spent, when set, adds up the time the comparison takes inside the round.
	spent *atomic.Int64
	// copyHeld, when set, keeps the longest time one copy of the throttle's buckets held its mutex, and copies how many were made.
	copyHeld *atomic.Int64
	copies   *atomic.Int64
	// passLongest, when set, keeps the longest time one pass of a lane took (the copy of the buckets, the facts made from it and the rules the throttle
	// refuses by), which is the time a lane's first reservation is later by with the comparison on.
	passLongest *atomic.Int64
	// poolHolds, when set, is called by a pool's question once it holds the round and before it asks for the round's facts: a test publishes a newer round and
	// stops the comparison there.
	poolHolds func()
}

func noTimer() {}

// raiseTo makes the counter at least n.
func raiseTo(counter *atomic.Int64, n int64) {
	for {
		seen := counter.Load()
		if n <= seen || counter.CompareAndSwap(seen, n) {
			return
		}
	}
}

// timed is deferred at the top of what the round calls; it measures only for the test of the cost.
func (s *sendShadow) timed() func() {
	hooks := s.hooks.Load()
	if hooks == nil || hooks.spent == nil {
		return noTimer
	}
	began := time.Now()
	return func() { hooks.spent.Add(int64(time.Since(began))) }
}

type diffKey struct {
	hour   time.Time
	moment int
	old    string
	new    string
	name   string
}

type diffCount struct {
	count     int64
	lastAt    time.Time
	exampleID string
	facts     json.RawMessage
}

type askKey struct {
	hour   time.Time
	moment int
}

// shadowSpace is what the comparison keeps for one workspace while its rule is on.
type shadowSpace struct {
	mu          sync.Mutex
	onSince     time.Time
	dead        bool
	diffs       map[diffKey]*diffCount
	asked       map[askKey]int64
	sent        map[time.Time]int64
	round       *roundShadow
	roundSeq    uint64        // the number of the last round made, under mu
	haltedSeq   atomic.Uint64 // every round up to this number is halted
	lanes       map[string]*laneRecord
	stepRunning bool
	stepLast    time.Time
	purgeLast   time.Time
	oneClock    map[string]time.Time
	// dropped is how many counts were dropped for want of room, and not yet written.
	dropped int64
	// notRun says the comparison does not run for the workspace this round (shadowTooMany): nothing is asked of its emails, and the emails it sends
	// are not counted, so that no hour of it reads as an hour in which emails left and none was asked about.
	notRun bool
	// notRunWhy is why it did not run (the reason of the last round that judged), kept for the rounds that could not judge.
	notRunWhy string
	alerts    shadowAlerts
	// totals of the hours seen, for the alert on a silent hour (kept after a flush, pruned)
	hours map[time.Time]*shadowHourTotals
}

type shadowHourTotals struct{ asked, sent int64 }

// sendShadow is the comparison of one worker.
type sendShadow struct {
	w      *EmailQueueWorker
	mu     sync.Mutex
	store  domain.SendDecisionStore
	spaces map[string]*shadowSpace
	// sends are the emails of the lanes that are being compared, by queue id, so that the places where a claim is given back
	// (which know the email and not the round) find the round's facts.
	sends sync.Map
	steps sync.WaitGroup
	// keeps are the deletes of the old hours that are running (send_shadow_keep.go), which the worker waits for when it stops, and keptAt is
	// when each workspace's was started last.
	keeps        sync.WaitGroup
	keptAt       map[string]time.Time
	keptPrunedAt time.Time
	hooks        atomic.Pointer[shadowHooks]
}

func newSendShadow(w *EmailQueueWorker) *sendShadow {
	return &sendShadow{w: w, spaces: map[string]*shadowSpace{}}
}

// SetSendDecisionStore gives the worker what the comparison reads the waiting groups through and writes its counts to.
// Without it the comparison does nothing, whatever the rule says (a test harness).
func (w *EmailQueueWorker) SetSendDecisionStore(store domain.SendDecisionStore) {
	w.shadow.mu.Lock()
	defer w.shadow.mu.Unlock()
	w.shadow.store = store
}

// SendDecisionPools is what a flow's pool and a broadcast's pool are given to tell the comparison which senders they asked about.
func (w *EmailQueueWorker) SendDecisionPools() domain.SendDecisionPoolShadow { return w.shadow }

func (s *sendShadow) newSpace(now time.Time) *shadowSpace {
	return &shadowSpace{onSince: now, diffs: map[diffKey]*diffCount{}, asked: map[askKey]int64{}, sent: map[time.Time]int64{},
		lanes: map[string]*laneRecord{}, oneClock: map[string]time.Time{}, hours: map[time.Time]*shadowHourTotals{}}
}

// spaceOf is the workspace's space while its comparison is on, nil otherwise.
func (s *sendShadow) spaceOf(workspaceID string) *shadowSpace {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spaces[workspaceID]
}

func hourOf(at time.Time) time.Time { return at.UTC().Truncate(time.Hour) }

// recoverIn counts a panic of the comparison and swallows it: the email it was asked about goes as it would have. Deferred at
// the top of everything the send's path calls.
func (s *sendShadow) recoverIn(workspaceID string, moment int, where string) {
	if recovered := recover(); recovered != nil {
		s.failed(workspaceID, moment, where)
		s.w.logger.WithFields(map[string]interface{}{
			"event":        "send_decision_shadow_failed",
			"workspace_id": workspaceID,
			"where":        where,
			"panic":        recovered,
		}).Warn("The comparison of the send decision failed; the sending is not touched")
	}
}

// failed counts one failure of the comparison itself.
func (s *sendShadow) failed(workspaceID string, moment int, where string) {
	if space := s.spaceOf(workspaceID); space != nil {
		space.record(hourOf(s.w.clock()), moment, "-", where, domain.SendDiffShadowFailed, "", nil, s.w.clock())
	}
}

// record adds one to a kind of difference of an hour, with the example of the newest.
func (sp *shadowSpace) record(hour time.Time, moment int, old, new, name, exampleID string, facts json.RawMessage, at time.Time) {
	sp.recordN(hour, moment, old, new, name, 1, exampleID, facts, at)
}

func (sp *shadowSpace) recordN(hour time.Time, moment int, old, new, name string, n int64, exampleID string, facts json.RawMessage, at time.Time) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	key := diffKey{hour, moment, old, new, name}
	entry := sp.diffs[key]
	if entry == nil {
		if len(sp.diffs) >= shadowKeepCounts {
			sp.dropped += n
			return
		}
		entry = &diffCount{}
		sp.diffs[key] = entry
	}
	entry.count += n
	if !at.Before(entry.lastAt) {
		entry.lastAt = at
		if exampleID != "" || facts != nil {
			entry.exampleID, entry.facts = exampleID, facts
		}
	}
}

// askedOnce counts one question at a moment.
func (sp *shadowSpace) askedOnce(hour time.Time, moment int) {
	sp.mu.Lock()
	sp.asked[askKey{hour, moment}]++
	sp.mu.Unlock()
}

// beginRound is what a round does for the comparison once it has made its reads: it reads the rule, and when it is on keeps the
// reads and a copy of the workspace's own buckets for the pool and the fifth number. It answers the round's handle, nil when
// the comparison is off (every method of the handle is then a call of nothing). A workspace whose rule is off loses what it
// had not written: nothing is written while it is off.
func (w *EmailQueueWorker) shadowBeginRound(workspace *domain.Workspace, reads roundReads) *roundShadow {
	s := w.shadow
	defer s.timed()()
	defer s.recoverIn(workspace.ID, domain.SendMomentShadow, "begin round")
	on := workspace.Settings.EffectiveSendingRules().DecisionShadowOn()
	s.mu.Lock()
	if s.store == nil || !on {
		if space, ok := s.spaces[workspace.ID]; ok {
			space.mu.Lock()
			space.dead = true
			space.halt()
			space.mu.Unlock()
			delete(s.spaces, workspace.ID)
		}
		s.mu.Unlock()
		return nil
	}
	space := s.spaces[workspace.ID]
	if space == nil {
		space = s.newSpace(w.clock())
		s.spaces[workspace.ID] = space
	}
	s.mu.Unlock()

	reason, detail, known := w.shadowTooMany(workspace, reads)
	switch {
	case known && reason != "":
		s.stopFor(space, workspace.ID, reason, detail, true)
		return nil
	case !known && space.stopped():
		// The limits could not be read this round: the gate keeps the state it had. A workspace that was stopped stays stopped, with no line in the log,
		// and one that was running goes on running; neither changes without a successful read.
		s.stopFor(space, workspace.ID, "", "", false)
		return nil
	case known:
		s.runAgain(space, workspace.ID)
	}
	round := &roundShadow{s: s, space: space, workspace: workspace, reads: reads}
	space.mu.Lock()
	space.roundSeq++
	round.seq = space.roundSeq
	space.round = round
	space.mu.Unlock()
	return round
}

// shadowTooMany says why the comparison does not run for the workspace this round, and which domain made it so: a sender domain whose daily limit is
// over shadowMaxDay, or whose day bucket holds more places than that within the last 24 hours (the places that have gone out of the day and are not trimmed
// yet do not count). It is looked at once a round, from what the round has read (the daily limits) and the buckets in memory; a domain with no limit has no
// number to look at. known is false when the round could not read the limits, and when it has only the last good read standing in for one that failed (the
// limits may have changed since): there is nothing to judge by, and the caller keeps the state it had. A stale read that does show a reason still stops the
// comparison, which is the safe way to be wrong; it never lets a stopped one resume.
func (w *EmailQueueWorker) shadowTooMany(workspace *domain.Workspace, reads roundReads) (reason, detail string, known bool) {
	if !reads.capsOK {
		return "", "", false
	}
	names := make([]string, 0, len(reads.caps))
	for name := range reads.caps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if reads.caps[name] > shadowMaxDay {
			return "daily_limit", name, true
		}
	}
	for _, name := range names {
		if w.destThrottle.dayPlaces(workspace.ID, name) > shadowMaxDay {
			return "places_in_day", name, true
		}
	}
	return "", "", reads.capsFresh
}

// stopped says the comparison did not run the round before.
func (sp *shadowSpace) stopped() bool {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	return sp.notRun
}

// halt takes the comparison's rounds away from whatever still holds them: every round made so far is marked halted (the number of the last is remembered),
// which stops it from copying anything (a step, or a pool's question, that captured it before the stop, the round before the current one included, must
// not take a copy of the live buckets after it), and the lanes the round left are forgotten, so that
// a comparison that runs again waits for lanes of its own and does not compare groups with the answers of the round before the stop. The caller holds
// sp.mu.
func (sp *shadowSpace) halt() {
	sp.haltedSeq.Store(sp.roundSeq)
	sp.round = nil
	sp.lanes = map[string]*laneRecord{}
}

// stopFor says the comparison does not run this round: one counted row for the round, a log line when it stops (and none while it stays stopped), and
// no handle for the round, so that nothing is asked, copied or counted of its emails. The step of the minute only writes what is in memory. fresh says the
// round judged the limits and found them too large (reason and detail are theirs); not fresh, it keeps the state of the round before and its reason.
func (s *sendShadow) stopFor(space *shadowSpace, workspaceID, reason, detail string, fresh bool) {
	now := s.w.clock()
	space.mu.Lock()
	first := !space.notRun
	if fresh {
		space.notRunWhy = reason
	} else {
		reason = space.notRunWhy
	}
	space.notRun = true
	space.halt()
	space.mu.Unlock()
	space.record(hourOf(now), domain.SendMomentShadow, "-", reason, domain.SendDiffNotRunTooMany, "", nil, now)
	if first {
		s.w.logger.WithFields(map[string]interface{}{
			"event":         "send_decision_not_run",
			"workspace_id":  workspaceID,
			"reason":        reason,
			"sender_domain": detail,
			"largest_day":   shadowMaxDay,
		}).Warn("The comparison of the send decision does not run for this workspace: a sender domain's day is too large to copy at every round. It runs again when none is")
	}
}

// runAgain says the comparison runs this round, and says so in the log when it did not run the round before.
func (s *sendShadow) runAgain(space *shadowSpace, workspaceID string) {
	space.mu.Lock()
	was := space.notRun
	space.notRun = false
	space.mu.Unlock()
	if was {
		s.w.logger.WithFields(map[string]interface{}{"event": "send_decision_not_run_back", "workspace_id": workspaceID}).
			Info("The comparison of the send decision runs again for this workspace")
	}
}

// decide is DecideSend as the comparison asks it, with the knobs of the tests.
func (s *sendShadow) decide(facts domain.SendFacts, q domain.SendQuestion) []domain.Wait {
	hooks := s.hooks.Load()
	if hooks != nil && hooks.panicInDecide {
		panic("the function was made to panic by a test")
	}
	waits := domain.DecideSend(facts, q)
	if hooks != nil && hooks.add != "" {
		waits = append(waits[:len(waits):len(waits)], domain.Wait{Code: hooks.add})
	}
	if hooks != nil && hooks.addOnce != nil && q.Scope == domain.ScopeSender {
		if code := hooks.addOnce.Swap(nil); code != nil {
			waits = append(waits[:len(waits):len(waits)], domain.Wait{Code: *code})
		}
	}
	if hooks != nil && hooks.drop != "" {
		kept := waits[:0:0]
		for _, wait := range waits {
			if wait.Code != hooks.drop {
				kept = append(kept, wait)
			}
		}
		waits = kept
	}
	return waits
}

func answerHas(waits []domain.Wait, code domain.SendCode) bool {
	for _, wait := range waits {
		if wait.Code == code {
			return true
		}
	}
	return false
}

func answerCodes(waits []domain.Wait) []domain.SendCode {
	codes := make([]domain.SendCode, len(waits))
	for i, wait := range waits {
		codes[i] = wait.Code
	}
	return codes
}
