package queue

import (
	"context"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
)

// What the tests outside the package (the weeks on a real PostgreSQL, which need the real repositories and import this package) may
// do with the comparison of the send decision: turn its knobs, wait for it, write what it holds now, and look at it.

// SetShadowDrop makes the comparison's function lose one code from every answer: a function with one check taken out.
func (w *EmailQueueWorker) SetShadowDrop(code domain.SendCode) {
	hooks := w.shadowHooksCopy()
	hooks.drop = code
	w.shadow.hooks.Store(hooks)
}

// SetShadowAddOnce makes the comparison's function invent a reason for the next question a pool asks of it, and no other: one real difference.
func (w *EmailQueueWorker) SetShadowAddOnce(code domain.SendCode) {
	hooks := w.shadowHooksCopy()
	if hooks.addOnce == nil {
		hooks.addOnce = &atomic.Pointer[domain.SendCode]{}
		w.shadow.hooks.Store(hooks)
	}
	hooks.addOnce.Store(&code)
}

// SetShadowPanic makes the comparison's function panic whenever it is asked.
func (w *EmailQueueWorker) SetShadowPanic(on bool) {
	hooks := w.shadowHooksCopy()
	hooks.panicInDecide = on
	w.shadow.hooks.Store(hooks)
}

// SetShadowAskAfterPlace makes the first moment ask with a copy of the buckets made after the email took its place: the way it must not be done.
func (w *EmailQueueWorker) SetShadowAskAfterPlace(on bool) {
	hooks := w.shadowHooksCopy()
	hooks.askAfterPlace = on
	w.shadow.hooks.Store(hooks)
}

// SetShadowLoseHandles makes the lanes forget their emails: the comparison asks nothing about a send any more, and nothing says so.
func (w *EmailQueueWorker) SetShadowLoseHandles(on bool) {
	hooks := w.shadowHooksCopy()
	hooks.loseHandles = on
	w.shadow.hooks.Store(hooks)
}

// ShadowSpent answers how long the comparison took inside the rounds since it was last asked, added up over the goroutines of the
// round, and measures from now on.
func (w *EmailQueueWorker) ShadowSpent() time.Duration {
	hooks := w.shadowHooksCopy()
	if hooks.spent == nil {
		hooks.spent = &atomic.Int64{}
		w.shadow.hooks.Store(hooks)
	}
	return time.Duration(hooks.spent.Swap(0))
}

func (w *EmailQueueWorker) shadowHooksCopy() *shadowHooks {
	hooks := &shadowHooks{}
	if current := w.shadow.hooks.Load(); current != nil {
		*hooks = *current
	}
	return hooks
}

// SeedDayForTests starts a sender domain's day in the live throttle from sends made at the moments given, as the worker's first read of a domain
// does (its day, and the days of its classes, each send in the class of the group groupOf says): the buckets of a day with sends in them, with no
// message_history of that size to write.
func (w *EmailQueueWorker) SeedDayForTests(workspaceID, name string, sentAt []time.Time, groupOf func(i int) domain.DestinationGroup) {
	byClass := map[domain.ShareClass][]time.Time{domain.ShareClassUncheckedFirst: nil}
	for i, at := range sentAt {
		class := domain.ShareClassOf(groupOf(i))
		byClass[class] = append(byClass[class], at)
	}
	w.destThrottle.SeedDomain(workspaceID, name, sentAt)
	w.destThrottle.SeedDomainClasses(workspaceID, name, shareClasses, byClass)
}

// ShadowLongestPass answers the longest time one pass of a lane took since it was last asked (the first call sets the measure up, and must come before the
// rounds it is to measure), and measures from now on.
func (w *EmailQueueWorker) ShadowLongestPass() time.Duration {
	hooks := w.shadowHooksCopy()
	if hooks.passLongest == nil {
		hooks.passLongest = &atomic.Int64{}
		w.shadow.hooks.Store(hooks)
	}
	return time.Duration(hooks.passLongest.Swap(0))
}

// ShadowMaxDayForTests sets the largest day the comparison runs for (shadowMaxDay), and answers what puts it back.
func ShadowMaxDayForTests(n int) func() {
	old := shadowMaxDay
	shadowMaxDay = n
	return func() { shadowMaxDay = old }
}

// ShadowCopyCount answers how many copies of the throttle's buckets were made since the measure was set up (the first call of this or of ShadowCopyHeld,
// which must come before the rounds it is to count).
func (w *EmailQueueWorker) ShadowCopyCount() int64 {
	w.ShadowCopyHeld()
	return w.shadowHooksCopy().copies.Load()
}

// ShadowCopyHeld answers the longest time one copy of the throttle's buckets held the throttle's mutex since it was last asked, and measures from
// now on. The first call sets the measure up, and must come before the rounds it is to measure.
func (w *EmailQueueWorker) ShadowCopyHeld() time.Duration {
	hooks := w.shadowHooksCopy()
	if hooks.copyHeld == nil {
		longest := &atomic.Int64{}
		hooks.copyHeld = longest
		hooks.copies = &atomic.Int64{}
		counted := hooks.copies
		w.shadow.hooks.Store(hooks)
		w.destThrottle.copyHeld = func(held time.Duration) {
			counted.Add(1)
			for {
				seen := longest.Load()
				if int64(held) <= seen || longest.CompareAndSwap(seen, int64(held)) {
					return
				}
			}
		}
	}
	return time.Duration(hooks.copyHeld.Swap(0))
}

// ShadowWait waits for the minute's step and the delete of the old hours to be done, if they are running.
func (w *EmailQueueWorker) ShadowWait() {
	w.shadow.steps.Wait()
	w.shadow.keeps.Wait()
}

// ShadowFlushNow writes what the comparison holds in memory, now, as the minute's step would.
func (w *EmailQueueWorker) ShadowFlushNow(workspaceID string) {
	w.shadow.steps.Wait()
	if space := w.shadow.spaceOf(workspaceID); space != nil {
		w.shadow.flush(context.Background(), context.Background(), space, workspaceID, w.clock())
	}
}

// ShadowStepNow runs the whole minute's step synchronously: the groups, the comparison, the fifth number and the write.
func (w *EmailQueueWorker) ShadowStepNow(workspaceID string) {
	w.shadow.steps.Wait()
	if space := w.shadow.spaceOf(workspaceID); space != nil {
		w.shadow.runStep(context.Background(), space, workspaceID)
	}
}

// ShadowCounts is what the comparison holds in memory, by kind: for the tests that look at what a write that failed kept.
func (w *EmailQueueWorker) ShadowCounts(workspaceID string) map[string]int64 {
	out := map[string]int64{}
	space := w.shadow.spaceOf(workspaceID)
	if space == nil {
		return out
	}
	space.mu.Lock()
	defer space.mu.Unlock()
	for key, entry := range space.diffs {
		out[key.name] += entry.count
	}
	for key, n := range space.asked {
		out["asked:"+strconv.Itoa(key.moment)] += n
	}
	if space.dropped > 0 {
		out[shadowCountsDropped] = space.dropped
	}
	return out
}

// ShadowOn says whether the comparison of the workspace is on, as the last round saw its rule.
func (w *EmailQueueWorker) ShadowOn(workspaceID string) bool {
	return w.shadow.spaceOf(workspaceID) != nil
}

// DomainSentToday is what the last look counts of a sender domain's day.
func (w *EmailQueueWorker) DomainSentToday(workspaceID, name string) int {
	return w.destThrottle.DomainSentToday(workspaceID, name)
}

// ShadowKinds is the kinds of difference the comparison holds, sorted, for a message.
func (w *EmailQueueWorker) ShadowKinds(workspaceID string) []string {
	space := w.shadow.spaceOf(workspaceID)
	if space == nil {
		return nil
	}
	space.mu.Lock()
	defer space.mu.Unlock()
	var kinds []string
	for key := range space.diffs {
		kinds = append(kinds, key.name+" "+key.old+" -> "+key.new)
	}
	sort.Strings(kinds)
	return kinds
}

// ShadowClockNow is the worker's clock, for the tests that put the comparison's hours beside it.
func (w *EmailQueueWorker) ShadowClockNow() time.Time { return w.clock() }

// OpenBreaker records provider failures until the integration's circuit opens.
func (w *EmailQueueWorker) OpenBreaker(integrationID string) {
	for i := 0; i < 10; i++ {
		ticket, _ := w.circuitBreaker.Allow(integrationID)
		w.circuitBreaker.RecordFailure(integrationID, ticket, &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider, Retryable: true})
	}
}

// ShadowSyntheticPutBack is the second moment for an email the test made by hand: the round's reads are made and its facts copied, then
// atLook runs (the test moves the clock to the moment of the last look), and the email is put back with the reason given.
func (w *EmailQueueWorker) ShadowSyntheticPutBack(workspace *domain.Workspace, entry *domain.EmailQueueEntry, reason string, atLook func()) {
	var reads roundReads
	reads.records, reads.recordsReadAt, reads.recordsOK = w.senderDomainRecords(workspace)
	reads.night, reads.nightOK = w.nightPauseRound(workspace, reads.records, reads.recordsReadAt)
	reads.caps, reads.capsOK, reads.capsFresh = w.senderDomainCaps(workspace)
	round := w.shadowBeginRound(workspace, reads)
	if round == nil {
		return
	}
	lane := round.lane(workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)[0])
	lane.pass([]*domain.EmailQueueEntry{entry})
	lane.attach(entry, false)
	atLook()
	w.shadow.putBack(entry, reason)
	lane.detach(entry)
}

// ShadowGroupsTimeoutForTests sets how long the groups' read may take, and answers what it was.
func ShadowGroupsTimeoutForTests(to time.Duration) time.Duration {
	old := shadowGroupsTimeout
	shadowGroupsTimeout = to
	return old
}
