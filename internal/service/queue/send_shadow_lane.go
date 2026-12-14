package queue

import (
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// shadowFacts are the facts of one copy of the buckets, made once and extended with the lanes a later fetch of the round
// brings. A question reads a value that no later ask changes (factsBuilder.facts copies its maps).
type shadowFacts struct {
	mu      sync.Mutex
	builder *factsBuilder
	cur     domain.SendFacts
}

func newShadowFacts(w *EmailQueueWorker, workspace *domain.Workspace, reads roundReads, asked []askedLane) *shadowFacts {
	return newShadowFactsIn(w, workspace, reads, asked, copyScope{})
}

// newShadowFactsIn is newShadowFacts from a copy of the scope given: a lane's copy holds what the lane can ask about, and no more. It answers nil when the
// scope's stop said the copy is not wanted any more.
func newShadowFactsIn(w *EmailQueueWorker, workspace *domain.Workspace, reads roundReads, asked []askedLane, scope copyScope) *shadowFacts {
	b := w.newFactsBuilderIn(workspace, reads, asked, scope)
	if b == nil {
		return nil
	}
	return &shadowFacts{builder: b, cur: b.facts()}
}

// covers says whether the copy the facts are made from holds the buckets of the sender domain (see copyScope). What a copy holds is
// fixed when it is made, so no lock is taken.
func (f *shadowFacts) covers(name string) bool { return f.builder.covers(name) }

func (f *shadowFacts) get() domain.SendFacts {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

// ask adds lanes to the facts, from the copy they were first made from.
func (f *shadowFacts) ask(asked []askedLane) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.builder.ask(asked) {
		f.cur = f.builder.facts()
	}
}

// refusedBy asks the throttle, of the copy the facts are made from, which limit would refuse a place to a row of the lane (the throttle's own
// RefusedByFor), and writes the rules it names into the lane's record. The sender domain's day and window are one rule, as in the fetch.
func (f *shadowFacts) refusedBy(rec *laneRecord, lane askedLane) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.builder
	policy, ok := b.policies[lane.integrationID]
	if !ok {
		return
	}
	name := domain.NormalizeSenderDomain(lane.senderDomain)
	if !b.covers(name) {
		return
	}
	groupFull, domainFull, classFull, uncheckedFull := b.view.RefusedByFor(b.workspace.ID+"/"+lane.integrationID, b.workspace.ID, policy, lane.group, name, lane.unchecked, b.deadline)
	var rules []string
	if groupFull {
		rules = append(rules, ruleGroupFull)
	}
	if domainFull {
		rules = append(rules, ruleDomainSpent)
	}
	if !domainFull && !groupFull {
		if classFull {
			rules = append(rules, rulePairShare)
		}
		if uncheckedFull {
			rules = append(rules, rulePairUnchecked)
		}
	}
	rec.refused[reachKey{domain: name, group: lane.group, unchecked: lane.unchecked}] = rules
}

// poolEdges is how far the flow's pool can be behind the limit's own count of the sender domain's day, for a count read at readAt (edgesAt).
func (f *shadowFacts) poolEdges(name string, readAt time.Time) (booked, left int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builder.edgesAt(name, readAt)
}

// oneClockOf counts a sender domain's day both ways from the copy (see factsBuilder.oneClockOf), under the lock the asks take.
func (f *shadowFacts) oneClockOf(name string) (oneClockCount, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.builder.oneClockOf(name)
}

// at is the facts as they were read, with the clock of another moment: what the function says at the moment of a last look
// when the pause or the day it asks about changed since the round's reads. The warming domains whose day is not judged yet
// are counted again for that moment, as the last look counts them.
func (f *shadowFacts) at(now time.Time) domain.SendFacts {
	facts := f.get()
	b := f.builder
	facts.Now = now
	facts.NextReset = b.workspace.Settings.EffectiveSendingRules().SendingDay().NextDayStart(now)
	if facts.Records.OK {
		records := domain.SenderRecordsFacts{ByDomain: facts.Records.Value.ByDomain, Unjudged: map[string]bool{}}
		if b.reads.night != nil {
			for name := range b.reads.records {
				if b.reads.night.warmupHold(name, now) {
					records.Unjudged[name] = true
				}
			}
		}
		facts.Records = domain.Got(records)
	}
	return facts
}

// roundShadow is what one round hands the comparison: the workspace, the reads it made and a copy of its own buckets
// made right after them. It is nil while the rule is off, and a nil handle does nothing.
type roundShadow struct {
	s         *sendShadow
	space     *shadowSpace
	workspace *domain.Workspace
	reads     roundReads

	// seq is the number of the round in its space. The space remembers the last round it had when the comparison stopped (the gate of its cost, or the
	// rule switched off), so that every round up to it is halted, the ones that are not the space's current round any more as well: whatever still holds a
	// round (a step, a pool's question) takes no copy of the live buckets from it once it is halted.
	seq uint64

	// factsMu guards the two facts below, which are made when somebody first asks for them and not before: a round whose lanes make their own
	// copy (processLane, pass) and that no pool asks about makes no other.
	factsMu sync.Mutex
	// start are the workspace's own facts, with no lane asked, made from a copy taken at the first use in the round: the integrations the round
	// did not run a lane for are answered from them, and the fifth number reads them.
	start *shadowFacts
	// finished says the round's lanes are done. poolFacts are made from a copy taken at the first use of a pool after that: a pool that asks
	// between two rounds, as a flow or a broadcast does, asks the buckets as the round's own sends left them, with the round's own reads; while
	// the round runs it asks the start's.
	finished  bool
	poolFacts *shadowFacts
}

// isHalted says the comparison stopped after the round was made: it is asked before a copy is taken and again, inside the copy, once the live throttle's
// mutex is held.
func (r *roundShadow) isHalted() bool {
	return r.space != nil && r.space.haltedSeq.Load() >= r.seq
}

// copyOf is a copy of the whole workspace's buckets for the round, nil when the round is halted.
func (r *roundShadow) copyOf() *shadowFacts {
	return newShadowFactsIn(r.s.w, r.workspace, r.reads, nil, copyScope{stop: r.isHalted})
}

// startFacts is the facts of the start of the round, made once.
func (r *roundShadow) startFacts() *shadowFacts {
	r.factsMu.Lock()
	defer r.factsMu.Unlock()
	if r.start == nil && r.isHalted() {
		return nil
	}
	if r.start == nil {
		r.start = r.copyOf()
	}
	return r.start
}

// finish is called when the round's lanes are done.
func (r *roundShadow) finish() {
	if r == nil {
		return
	}
	r.factsMu.Lock()
	r.finished = true
	r.factsMu.Unlock()
}

// forPool is the facts a pool asks: the buckets after the round's sends when the round is done, else the start's.
func (r *roundShadow) forPool() *shadowFacts {
	r.factsMu.Lock()
	done, made := r.finished, r.poolFacts
	r.factsMu.Unlock()
	if !done {
		return r.startFacts()
	}
	if made != nil {
		return made
	}
	if r.isHalted() {
		return nil
	}
	facts := r.copyOf()
	if facts == nil {
		return nil
	}
	r.factsMu.Lock()
	defer r.factsMu.Unlock()
	if r.poolFacts == nil {
		r.poolFacts = facts
	}
	return r.poolFacts
}

// unreadable says the round's reads failed and no lane runs: every integration's emails are left out for one reason, which is
// that nobody could know.
func (r *roundShadow) unreadable() {
	if r == nil {
		return
	}
	defer r.s.recoverIn(r.workspace.ID, domain.SendMomentGroups, "round unreadable")
	for _, integration := range r.workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		r.publishAllOut(integration, ruleReadFailed)
	}
}

// off says the integration is switched off: it has no lane, and its emails are left where they are.
func (r *roundShadow) off(integration *domain.Integration) {
	if r == nil {
		return
	}
	defer r.s.recoverIn(r.workspace.ID, domain.SendMomentGroups, "integration off")
	r.publishAllOut(integration, ruleIntegrationOff)
}

func (r *roundShadow) publishAllOut(integration *domain.Integration, rule string) {
	if r.isHalted() {
		return // the comparison stopped: a lane of the round before the stop is not what a later run compares with
	}
	rec := &laneRecord{at: r.s.w.clock(), facts: r.startFacts(), allOut: rule}
	r.space.mu.Lock()
	r.space.lanes[integration.ID] = rec
	r.space.mu.Unlock()
}

// lane is the comparison's handle on one integration's lane of the round.
func (r *roundShadow) lane(integration *domain.Integration) *laneShadow {
	if r == nil {
		return nil
	}
	return &laneShadow{r: r, integration: integration, rec: &laneRecord{
		at: r.s.w.clock(), domains: map[string]map[string]bool{}, pairs: map[domain.FullClassPair]string{}, groups: map[domain.DestinationGroup]bool{},
		reached: map[reachKey]struct{}{}, refused: map[reachKey][]string{}}}
}

// scopeOf is what the copy of a lane is made for: its own integration, and the sender domains it can ask about, which are the ones its senders
// are on and the ones its fetch left out for a rule of their own (the day spent, held, not judged, a share used up). The domains of the
// rows it fetches are added by the copy itself.
func (r *roundShadow) scopeOf(integration *domain.Integration, rec *laneRecord) copyScope {
	names := map[string]struct{}{}
	for _, sender := range integration.EmailProvider.Senders {
		if name := domain.SenderDomainOfEmail(sender.Email); name != "" {
			names[name] = struct{}{}
		}
	}
	for name := range rec.domains {
		names[name] = struct{}{}
	}
	for pair := range rec.pairs {
		names[pair.Domain] = struct{}{}
	}
	scope := copyScope{integration: integration, domains: make([]string, 0, len(names)), stop: r.isHalted}
	for name := range names {
		scope.domains = append(scope.domains, name)
	}
	return scope
}

// reachKey is a group of rows the lane's fetch brought: the domain, the destination group, the campaign and the mark.
type reachKey struct {
	domain    string
	group     domain.DestinationGroup
	source    domain.EmailQueueSourceType
	sourceID  string
	unchecked bool
}

// laneRecord is what one lane left out of its fetch in a round, and by which rule: the third moment's old answer, made from
// the lane's own excluded groups, domains, pairs and night filter, not worked out again. It is published when the lane is done
// and not changed after.
type laneRecord struct {
	at    time.Time
	facts *shadowFacts
	// allOut is the one rule that left every group of the integration out: the lane did not run.
	allOut string
	// notAsked says the lane did not get as far as a fetch (its next token was not due): nothing is known of its groups.
	notAsked bool
	// partial says the lane wrote down the rules it stopped at and no others: a reason more in the function's answer proves nothing.
	partial bool
	groups  map[domain.DestinationGroup]bool
	// domains are the sender domains left out, each by the rules that name it.
	domains map[string]map[string]bool
	pairs   map[domain.FullClassPair]string
	night   *domain.NightPauseFetchFilter
	reached map[reachKey]struct{}
	// refused are the rules the throttle's own questions (RefusedByFor) name for each group of rows the fetch brought, asked of the copy
	// the facts are made from: the limits that the fetch could not leave out before it had the rows (the integration's total and group
	// limits while a warming domain sends from it) and that each row meets when it asks for its place. Asked at the start of the round, as
	// the exclusions are, so that the two answers are of one moment.
	refused map[reachKey][]string
}

// laneShadow is the lane's own handle, used by its goroutine and by the sends it starts.
type laneShadow struct {
	r           *roundShadow
	integration *domain.Integration
	rec         *laneRecord
	facts       *shadowFacts
	published   bool
}

// notFetched says the lane returned before it fetched anything.
func (l *laneShadow) notFetched() {
	if l == nil {
		return
	}
	l.rec.notAsked = true
}

// leftOut records what the lane leaves out of its fetch before it fetches, at the start of the round, which is the moment its facts are
// copied at too (pass): what a place taken later in the round refuses is a consequence of the round's own sends and is not part of the
// old answer, so the two answers are of one moment. The record: the groups with no place, the sender domains whose day
// is spent (or whose pace window is full), the ones held by their state, the warming ones whose day is not judged, the (domain,
// class) pairs, and the night pause's filter of the round.
func (l *laneShadow) leftOut(groups []domain.DestinationGroup, spent, held, unjudged []string, pairs []domain.FullClassPair, night *roundNight) {
	if l == nil {
		return
	}
	defer l.r.s.timed()()
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentGroups, "left out")
	for _, group := range groups {
		l.rec.groups[group] = true
	}
	for _, name := range spent {
		l.leaveDomain(name, ruleDomainSpent)
	}
	for _, name := range held {
		l.leaveDomain(name, ruleDomainHeld)
	}
	for _, name := range unjudged {
		l.leaveDomain(name, ruleDomainUnjudged)
	}
	for _, pair := range pairs {
		l.leavePair(pair)
	}
	if night != nil && !night.filter.Empty() {
		l.rec.night = night.filter
	}
}

// everyGroupFull is leftOut for a lane that stopped because no group has a place: it never worked out what else holds its emails.
func (l *laneShadow) everyGroupFull(groups []domain.DestinationGroup) {
	if l == nil {
		return
	}
	l.rec.partial = true
	l.leftOut(groups, nil, nil, nil, nil, nil)
}

func (l *laneShadow) leaveDomain(name, rule string) {
	name = domain.NormalizeSenderDomain(name)
	if l.rec.domains[name] == nil {
		l.rec.domains[name] = map[string]bool{}
	}
	l.rec.domains[name][rule] = true
}

func (l *laneShadow) leavePair(pair domain.FullClassPair) {
	pair.Domain = domain.NormalizeSenderDomain(pair.Domain)
	rule := rulePairShare
	if pair.Class == domain.ShareClassUncheckedFirst {
		rule = rulePairUnchecked
	}
	l.rec.pairs[pair] = rule
}

// allOut ends the lane's record with one rule that left every group out (the circuit is open), and publishes it.
func (l *laneShadow) allOut(rule string) {
	if l == nil {
		return
	}
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentGroups, "all out")
	l.rec.allOut = rule
	// The facts are the lane's own moment: the breaker's answer is the one the lane has just been given.
	if !l.r.isHalted() {
		l.rec.facts = newShadowFactsIn(l.r.s.w, l.r.workspace, l.r.reads, nil, l.r.scopeOf(l.integration, l.rec))
	}
	l.publish()
}

// pass is called before each fetch's rows are reserved, after the lane has made its domains ready: the first time it takes the
// lane's copy of the buckets (before the lane takes a single place of the round, so that no email's own place is in it) and
// makes the lane's facts; later it adds the lanes the rows of a later fetch bring. The rows are the groups the round reached.
func (l *laneShadow) pass(entries []*domain.EmailQueueEntry) {
	if l == nil {
		return
	}
	defer l.r.s.timed()()
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentLeaves, "pass")
	if hooks := l.r.s.hooks.Load(); hooks != nil && hooks.passLongest != nil {
		began := time.Now()
		defer func() { raiseTo(hooks.passLongest, int64(time.Since(began))) }()
	}
	provider := &l.integration.EmailProvider
	var asked []askedLane
	seen := map[askedLane]struct{}{}
	for _, entry := range entries {
		lane := askedLane{integrationID: l.integration.ID, senderDomain: entrySenderDomain(provider, entry),
			group: domain.DestinationGroupOf(entry.ContactEmail), unchecked: entry.UncheckedFirst}
		if _, done := seen[lane]; !done {
			seen[lane] = struct{}{}
			asked = append(asked, lane)
		}
		l.rec.reached[reachKey{domain.NormalizeSenderDomain(lane.senderDomain), lane.group, entry.SourceType, entry.SourceID, entry.UncheckedFirst}] = struct{}{}
	}
	if l.r.isHalted() {
		return // the comparison stopped: no copy of the live buckets, and the lane's emails are not asked about
	}
	if l.facts == nil {
		l.facts = newShadowFactsIn(l.r.s.w, l.r.workspace, l.r.reads, asked, l.r.scopeOf(l.integration, l.rec))
		if l.facts == nil {
			return // it stopped while the copy was being made
		}
		l.rec.facts = l.facts
	} else {
		l.facts.ask(asked)
	}
	for _, lane := range asked {
		l.facts.refusedBy(l.rec, lane)
	}
}

// publish hands the lane's record to the workspace's space: the step of the minute compares the groups with it.
func (l *laneShadow) publish() {
	if l == nil || l.published {
		return
	}
	defer l.r.s.timed()()
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentGroups, "publish")
	l.published = true
	if l.rec.facts == nil && !l.rec.notAsked && !l.r.isHalted() {
		// No row was reached, so no copy was made: what the lane left out is still an answer, and is asked of facts made from a copy of what
		// the lane can ask about.
		l.rec.facts = newShadowFactsIn(l.r.s.w, l.r.workspace, l.r.reads, nil, l.r.scopeOf(l.integration, l.rec))
	}
	if l.r.isHalted() {
		return // the comparison stopped: a lane of the round before the stop is not what a later run compares with
	}
	l.r.space.mu.Lock()
	defer l.r.space.mu.Unlock()
	// A round whose next token was not due says nothing of the groups. An integration that sends one email a minute has one round in
	// sixty that does: that one stays until the next, or the groups of a slow sender would never be compared (it gets old by itself,
	// groupRecordFreshness).
	if before := l.r.space.lanes[l.integration.ID]; l.rec.notAsked && before != nil {
		return
	}
	l.r.space.lanes[l.integration.ID] = l.rec
}

// shadowSend is a send of the lane being compared, found by the queue id.
type shadowSend struct {
	lane  *laneShadow
	probe bool
}

// attach tells the places that give a claim back which lane the email belongs to. The lane calls it before it starts the email's
// goroutine, and the goroutine calls detach when the email is done.
func (l *laneShadow) attach(entry *domain.EmailQueueEntry, probe bool) {
	if l == nil || l.facts == nil {
		return
	}
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentLeaves, "attach")
	if hooks := l.r.s.hooks.Load(); hooks != nil && hooks.loseHandles {
		return
	}
	l.r.s.sends.Store(entry.ID, &shadowSend{lane: l, probe: probe})
}

func (l *laneShadow) detach(entry *domain.EmailQueueEntry) {
	if l == nil {
		return
	}
	defer l.r.s.recoverIn(l.r.workspace.ID, domain.SendMomentLeaves, "detach")
	l.r.s.sends.Delete(entry.ID)
}
