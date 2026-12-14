package queue

import (
	"sort"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// What a lane has at hand in a round, made into the facts domain.DecideSend reads. The rules of the
// limits stay where they are, in the destination policy and the throttle: this file asks them and
// writes down their answers (this bucket has room, that one is full until T), and copies none of
// their arithmetic. Nothing here takes a place in the throttle or changes it: the questions are put
// to a copy of its buckets. It makes no read of its own: the reads of the round are handed to it
// (roundReads), so it starts no day bucket and changes no snapshot or log mark of the worker.

// roundReads is what a round reads before its lanes run, the three reads processWorkspace makes:
// the sender domain records, the daily limits and the night pause. ok false is a read that failed
// and that no read of the last ten minutes stands in for.
type roundReads struct {
	records       map[string]domain.SenderDomain
	recordsReadAt time.Time
	recordsOK     bool
	caps          map[string]int
	capsOK        bool
	capsFresh     bool // this round's read of the limits succeeded: capsOK alone may be the last good read standing in for one that failed
	night         *roundNight
	nightOK       bool
}

// askedLane is a group the caller is going to ask about: an integration, a sender domain, a destination
// group and the mark. Only the lanes asked about get their limits read.
type askedLane struct {
	integrationID string
	senderDomain  string
	group         domain.DestinationGroup
	unchecked     bool
}

// viewOf copies the buckets of one workspace and its integrations, so that what is asked of the copy
// takes no place in the real one and trims nothing of it (a read of a bucket drops the sends that are
// older than any window). Only these are copied: a sender domain's buckets are in the workspace's scope
// and an integration's in "workspace/integration", and the other workspaces' are none of its business.
// The marks of the buckets that were started from the sends already made are copied with them, so that
// "was it started" is answered at the moment of the copy and not at the moment of the question.
func (t *DestinationThrottle) viewOf(workspaceID string, integrationIDs []string) *DestinationThrottle {
	return t.viewWhere(workspaceID, integrationIDs, nil)
}

// copyFilter says which of the buckets of the workspace's scope a copy holds: the sender domains whose buckets are asked about (nil: every
// one), and, of a sender domain's class buckets (its day and its pacing window for each class of destination), those anybody asks (nil: all).
// The buckets of a copy are what the live throttle's mutex is held for, so a copy holds only what its facts will ask about.
//
// stop, when it is set, is asked once the live throttle's mutex is held: a copy that is told to stop takes nothing of the buckets, and is nil. It is how a round
// that the comparison stopped after the copy was started makes no copy at all.
type copyFilter struct {
	domains map[string]struct{}
	classes func(name string) bool
	stop    func() bool
}

// bucketIn says whether the copy holds the bucket of the workspace's scope, and markIn whether it holds the mark that the bucket was started.
func (f *copyFilter) bucketIn(id destBucketID) bool {
	name, class, ok := domainBucketOf(id.key)
	if !ok {
		return true
	}
	if _, in := f.domains[name]; f.domains != nil && !in {
		return false
	}
	// Only the class of the first emails to people without a good check is asked of a domain that has no share by destination.
	return class == "" || domain.ShareClass(class) == domain.ShareClassUncheckedFirst || f.classes == nil || f.classes(name)
}

func (f *copyFilter) markIn(id destBucketID) bool {
	name, _, ok := domainBucketOf(id.key)
	if !ok || f.domains == nil {
		return true
	}
	_, in := f.domains[name]
	return in
}

// domainBucketOf is the sender domain a bucket of the workspace's scope belongs to, and the class when it is one of the class buckets. A
// domain's name holds no "/" and no class name holds one (classDayKey).
func domainBucketOf(key string) (name, class string, ok bool) {
	for _, prefix := range []string{senderDomainClassWindowPrefix, senderDomainClassPrefix} {
		if rest, found := strings.CutPrefix(key, prefix); found {
			name, class, _ = strings.Cut(rest, "/")
			return name, class, true
		}
	}
	for _, prefix := range []string{senderDomainWindowPrefix, senderDomainBucketPrefix} {
		if rest, found := strings.CutPrefix(key, prefix); found {
			return rest, "", true
		}
	}
	return "", "", false
}

// viewWhere is viewOf with the buckets of the workspace's scope that the filter holds: nil holds all of them.
func (t *DestinationThrottle) viewWhere(workspaceID string, integrationIDs []string, only *copyFilter) *DestinationThrottle {
	scopes := make(map[string]struct{}, len(integrationIDs)+1)
	scopes[workspaceID] = struct{}{}
	for _, id := range integrationIDs {
		scopes[workspaceID+"/"+id] = struct{}{}
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if only != nil && only.stop != nil && only.stop() {
		return nil
	}
	if t.copyHeld != nil {
		began := time.Now()
		defer func() { t.copyHeld(time.Since(began)) }()
	}

	v := &DestinationThrottle{
		buckets: map[destBucketID]*destBucket{},
		seeded:  map[destBucketID]struct{}{},
		seq:     t.seq,
		now:     t.now,
		jitter:  t.jitter,
		sleep:   t.sleep,
	}
	for id, bucket := range t.buckets {
		if _, ours := scopes[id.integrationID]; !ours || (only != nil && id.integrationID == workspaceID && !only.bucketIn(id)) {
			continue
		}
		v.buckets[id] = &destBucket{slots: append([]destSlot(nil), bucket.slots...)}
	}
	for id := range t.seeded {
		if _, ours := scopes[id.integrationID]; !ours || (only != nil && id.integrationID == workspaceID && !only.markIn(id)) {
			continue
		}
		v.seeded[id] = struct{}{}
	}
	return v
}

// scopedID is the bucket a reference names: a sender domain's own bucket is in the workspace's
// scope, the others in the integration's (see earliestOfChainLocked).
func scopedID(integrationID, domainScope string, ref bucketRef) destBucketID {
	if domainScopedKey(ref.key) {
		return destBucketID{domainScope, ref.key}
	}
	return destBucketID{integrationID, ref.key}
}

// blockOf says whether the chain of buckets has no place by deadline, and when it has one. A chain
// with a bucket of no limit at all is full with no end. It is asked of a view.
//
// FreeInWindow is true only with a proof: a bucket of the chain holds its limit and its oldest counting send leaves inside the window
// (holdsLimitUntilLocked). A place that comes later than now only because another send of the round has it planned ahead is a plan
// and not a limit, and is not that.
func (t *DestinationThrottle) blockOf(integrationID, domainScope string, chain []bucketRef, deadline time.Time) domain.Block {
	if len(chain) == 0 {
		return domain.Block{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	at := t.earliestOfChainLocked(integrationID, domainScope, chain, now)
	if !at.After(deadline) {
		block := domain.Block{}
		for _, ref := range chain {
			if t.holdsLimitUntilLocked(scopedID(integrationID, domainScope, ref), ref.spec, now, deadline) {
				block.FreeInWindow = true
				break
			}
		}
		return block
	}
	block := domain.Block{Full: true}
	if at.Before(neverFree(now).Add(-24 * time.Hour)) {
		until := at
		block.Until = &until
	}
	return block
}

// factsPolicy is the destination policy a lane builds in a round (processLane), from the
// reads the round has made and the base of the unchecked share it has kept. A domain whose
// share cannot be counted yet (its class was not started from the sends already made, or what it
// sent in the last 24 hours was never read) is left held, as the lane holds it.
func (w *EmailQueueWorker) factsPolicy(workspace *domain.Workspace, integration *domain.Integration, reads roundReads, names []string, now time.Time) *destinationPolicy {
	return w.factsPolicyOf(w.destThrottle, workspace, integration, reads, names, now)
}

// factsPolicyOf is factsPolicy with the marks of the started buckets read from throttle: the copy of a round
// when the facts are made from one.
func (w *EmailQueueWorker) factsPolicyOf(throttle *DestinationThrottle, workspace *domain.Workspace, integration *domain.Integration, reads roundReads, names []string, now time.Time) *destinationPolicy {
	policy := destinationPolicyFor(&integration.EmailProvider, integrationRate(integration), reads.caps, now)
	if policy == nil {
		policy = emptyDestinationPolicy()
	}
	rules := workspace.Settings.EffectiveSendingRules()
	for name, record := range reads.records {
		if !record.WarmupEnabled {
			continue
		}
		var own *domain.NightPauseRow
		if reads.night != nil {
			if row, ok := reads.night.own[domain.NightPauseKey{Kind: domain.NightPauseKindSender, Ref: name}]; ok {
				own = &row
			}
		}
		policy.warm(name, reads.caps[name], domain.NightPauseRowOpenWindows(own, rules.NightPause))
		policy.providerShare(name, record.ProviderShares)
	}
	for _, name := range names {
		w.factsUncheckedShare(throttle, policy, workspace.ID, reads, name)
	}
	return policy
}

// factsUncheckedShare puts one sender domain's share of first emails to people without a good check in the
// policy, as the lane does: the domain's own percent, else the default, held while it cannot be counted.
func (w *EmailQueueWorker) factsUncheckedShare(throttle *DestinationThrottle, policy *destinationPolicy, workspaceID string, reads roundReads, name string) {
	pct := domain.UncheckedFirstSharePctDefault
	if record, ok := reads.records[name]; ok {
		pct, _ = record.UncheckedShare()
	}
	held := false
	if _, capped := reads.caps[name]; !capped {
		base, read := w.uncheckedBaseOf(workspaceID, name)
		held = !read || !throttle.ClassSeeded(workspaceID, name, domain.ShareClassUncheckedFirst)
		policy.uncheckedBase[name] = base
	}
	policy.uncheckedShare(name, pct, held)
}

// uncheckedBaseOf is what a sender domain with no cap sent in the last 24 hours, as the worker last
// read it, and whether it ever has.
func (w *EmailQueueWorker) uncheckedBaseOf(workspaceID, name string) (int, bool) {
	w.uncheckedMu.Lock()
	defer w.uncheckedMu.Unlock()
	entry, ok := w.uncheckedBase[workspaceID][name]
	return entry.n, ok
}

// fullySeeded says whether a capped domain's day, and the day of each of its classes, were started
// from the sends already made (senderDomainCaps does it once): a domain it could not start has no
// day anybody can count. It is asked of the throttle given, a copy when the facts are made from one.
func fullySeeded(throttle *DestinationThrottle, workspaceID, name string) bool {
	if !throttle.DomainSeeded(workspaceID, name) {
		return false
	}
	for _, class := range shareClasses {
		if !throttle.ClassSeeded(workspaceID, name, class) {
			return false
		}
	}
	return true
}

// buildSendFacts makes the facts of a round: the reads it made, the state of the integrations'
// breakers, the buckets of the sender domains and of every lane asked about. Domains are the sender
// domains the emails asked about leave from, beside those the integrations and the records name.
func (w *EmailQueueWorker) buildSendFacts(workspace *domain.Workspace, reads roundReads, asked []askedLane) domain.SendFacts {
	return w.newFactsBuilder(workspace, reads, asked).facts()
}

// factsBuilder makes the facts of one round from one copy of the throttle's buckets, and makes them
// again, with more lanes in them, from the same copy: the lanes of a later fetch of the round are
// answered as of the moment the copy was made, before any place of the round was taken.
type factsBuilder struct {
	w            *EmailQueueWorker
	workspace    *domain.Workspace
	reads        roundReads
	view         *DestinationThrottle
	now          time.Time
	deadline     time.Time
	integrations []*domain.Integration
	// scoped are the integrations the facts are made for: all of them, or the one lane's the copy was made for.
	scoped []*domain.Integration
	// copied are the sender domains whose buckets the copy holds, nil when it holds them all: a domain it does not hold is asked of nobody.
	copied       map[string]struct{}
	policies     map[string]*destinationPolicy
	base         domain.SendFacts
	domains      map[string]domain.DomainFacts
	seeded       map[string]bool
	lanes        map[domain.LaneKey]domain.LaneFacts
	capsAnswered bool
	// edges are the sends that left each capped sender domain's day just before the copy (dayEdgesOf), which the facts' own reads of the
	// bucket trim away.
	edges map[string]dayEdge
}

// poolCountWindow is how far before the copy a pool's count can have been read and still be bounded by it: the half minute the pool keeps a count for
// (domain.SenderPoolCountsTTL), and as much again for the time between the pool's check of its cache and its question. It is the window of the sends that
// left the day which a copy keeps (dayEdgesOf), and the age past which a pool's count is not compared at all (PoolSenderAsked).
const poolCountWindow = 2 * domain.SenderPoolCountsTTL

// dayEdge is what the facts' own reads of a capped sender domain's day bucket would trim away from the copy, kept: the moments of the sends that left the
// 24 hours in the minute before the copy (twice domain.SenderPoolCountsTTL, which is the half minute the pool keeps a count for and as much again for the
// time between the pool's check of its cache and its question), which the flow's pool, that counted the day up to that long before its question, can
// still hold and the copy no longer does. A read of a bucket drops the sends that are older than the retention (retentionOf: 24 hours for
// a sender domain's day), and the copy is read as soon as it is made, so they are taken at the moment of the copy, or never. The live bucket itself
// is trimmed at every round (BlockedDomains reads it), so the ones that left only since its last read are what is there to take.
type dayEdge struct {
	left []time.Time
}

// dayEdgesOf takes, for each capped sender domain of the copy, the sends that left the 24 hours in the half minute before the copy. The slots of a bucket
// are in time order, so the two ends of what is taken are found by a search.
func dayEdgesOf(view *DestinationThrottle, workspaceID string, caps map[string]int, now time.Time) map[string]dayEdge {
	edges := make(map[string]dayEdge, len(caps))
	view.mu.Lock()
	defer view.mu.Unlock()
	for name := range caps {
		bucket, ok := view.buckets[destBucketID{workspaceID, senderDomainBucketPrefix + name}]
		if !ok {
			continue
		}
		after := func(at time.Time) int {
			return sort.Search(len(bucket.slots), func(i int) bool { return bucket.slots[i].at.After(at) })
		}
		dayStart := now.Add(-domain.SenderDomainCapWindow)
		from, to := after(dayStart.Add(-poolCountWindow)), after(dayStart)
		if to > from {
			edge := dayEdge{left: make([]time.Time, 0, to-from)}
			for _, slot := range bucket.slots[from:to] {
				edge.left = append(edge.left, slot.at)
			}
			edges[name] = edge
		}
	}
	return edges
}

// edgesAt says how far the flow's pool can be behind the limit's own count of the sender domain's day: the pool read its count at readAt, which it says
// itself when it asked (and which is half a minute before the question at the oldest). booked are the places of the copy dated after readAt, which that
// count lacks; left are the sends whose 24 hours ended between readAt and the moment of the copy, which the same count still holds.
func (b *factsBuilder) edgesAt(name string, readAt time.Time) (booked, left int) {
	b.view.mu.Lock()
	defer b.view.mu.Unlock()
	if bucket, ok := b.view.buckets[destBucketID{b.workspace.ID, senderDomainBucketPrefix + name}]; ok {
		booked = len(bucket.slots) - sort.Search(len(bucket.slots), func(i int) bool { return bucket.slots[i].at.After(readAt) })
	}
	for _, at := range b.edges[name].left {
		if at.After(readAt.Add(-domain.SenderDomainCapWindow)) {
			left++
		}
	}
	return booked, left
}

// copyScope says what a copy of the buckets is made for. The zero value is the whole workspace: every integration, every sender domain.
// A lane's copy holds its own integration's buckets, and the sender domains it can ask about: the ones its senders are on, the ones its
// fetch left out, and the ones its first rows leave from. The buckets of the others are none of its business, and are what makes a copy
// long when many sender domains have a day's sends in them.
type copyScope struct {
	integration *domain.Integration
	domains     []string
	// stop says the copy is not wanted any more: it is asked again once the live throttle's mutex is held (copyFilter.stop), and the copy is not made.
	stop func() bool
}

// newFactsBuilder takes the copy and makes the facts of the lanes asked about, for the whole workspace. It reads nothing but the
// worker's own memory (the clock, the breakers, the buckets): the reads are the round's.
func (w *EmailQueueWorker) newFactsBuilder(workspace *domain.Workspace, reads roundReads, asked []askedLane) *factsBuilder {
	return w.newFactsBuilderIn(workspace, reads, asked, copyScope{})
}

// newFactsBuilderIn is newFactsBuilder for the scope given. It answers nil when the scope's stop said the copy is not wanted any more.
func (w *EmailQueueWorker) newFactsBuilderIn(workspace *domain.Workspace, reads roundReads, asked []askedLane, scope copyScope) *factsBuilder {
	now := w.clock()
	rules := workspace.Settings.EffectiveSendingRules()
	b := &factsBuilder{
		w:         w,
		workspace: workspace,
		reads:     reads,
		now:       now,
		// A place that falls due inside the round's window counts as a place, as the throttle's reservation
		// counts it: the worker waits for it (the token's delay) before its last look.
		deadline: now.Add(w.config.RoundWindow),
		policies: map[string]*destinationPolicy{},
		domains:  map[string]domain.DomainFacts{},
		seeded:   map[string]bool{},
		lanes:    map[domain.LaneKey]domain.LaneFacts{},
		base: domain.SendFacts{
			Now:             now,
			NextReset:       rules.SendingDay().NextDayStart(now),
			MarketingPaused: rules.MarketingPaused(),
			Integrations:    map[string]domain.IntegrationFacts{},
		},
	}

	if reads.nightOK {
		// The rule as the pause alone reads it: the switch of all marketing is a fact of its own.
		rule := rules.NightPause
		rule.AllPaused = false
		night := domain.NightFacts{}
		if reads.night != nil {
			night = domain.NightFacts{Asked: true, Rule: rule, Rows: reads.night.own}
		}
		b.base.Night = domain.Got(night)
	}
	if reads.recordsOK {
		records := domain.SenderRecordsFacts{ByDomain: reads.records, Unjudged: map[string]bool{}}
		if reads.night != nil {
			for name := range reads.records {
				if reads.night.warmupHold(name, now) {
					records.Unjudged[name] = true
				}
			}
		}
		b.base.Records = domain.Got(records)
	}

	b.integrations = workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)
	b.scoped = b.integrations
	// Of a sender domain's class buckets only those of a domain that has a share by destination (a warming one) are asked, and the class of the
	// first emails to people without a check: a copy holds no others, for the whole workspace as for a lane.
	only := &copyFilter{classes: func(name string) bool { return reads.records[name].WarmupEnabled }, stop: scope.stop}
	if scope.integration != nil {
		b.scoped = []*domain.Integration{scope.integration}
		b.copied = map[string]struct{}{}
		for _, name := range scope.domains {
			b.copied[name] = struct{}{}
		}
		for _, lane := range asked {
			if lane.senderDomain != "" {
				b.copied[lane.senderDomain] = struct{}{}
			}
		}
		only.domains = b.copied
	}
	ids := make([]string, len(b.scoped))
	for i, integration := range b.scoped {
		ids[i] = integration.ID
	}
	b.view = w.destThrottle.viewWhere(workspace.ID, ids, only)
	if b.view == nil {
		return nil // the copy was told to stop: there are no facts to make
	}
	b.edges = dayEdgesOf(b.view, workspace.ID, reads.caps, now)
	domainNames := b.domainNames(asked)
	for _, integration := range b.integrations {
		held, until := w.circuitBreaker.Holding(integration.ID)
		breaker := domain.Block{Full: held}
		if held && !until.IsZero() {
			breaker.Until = &until
		}
		b.base.Integrations[integration.ID] = domain.IntegrationFacts{Enabled: integration.SendingEnabled(), Breaker: breaker}
	}
	if reads.capsOK {
		for _, integration := range b.scoped {
			b.policies[integration.ID] = w.factsPolicyOf(b.view, workspace, integration, reads, domainNames, now)
		}
	}
	b.capsAnswered = reads.capsOK && len(b.scoped) > 0
	b.ask(asked)
	return b
}

// domainNames are the sender domains the facts speak of: for the whole workspace, factsDomainNames; for a lane, the ones its copy holds.
func (b *factsBuilder) domainNames(asked []askedLane) []string {
	if b.copied == nil {
		return factsDomainNames(b.integrations, b.reads, asked)
	}
	names := make([]string, 0, len(b.copied))
	for name := range b.copied {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// covers says whether the copy holds what the sender domain's facts are made from: a domain it does not hold would read as a day with
// nothing in it, and is not asked about.
func (b *factsBuilder) covers(name string) bool {
	if name == "" || b.copied == nil {
		return true
	}
	_, held := b.copied[name]
	return held
}

// ask adds the domains and lanes given to the facts, from the copy the builder holds, and says whether anything was added.
func (b *factsBuilder) ask(asked []askedLane) bool {
	if !b.capsAnswered {
		return false
	}
	changed := false
	// The domains' own buckets are the same in every integration's policy: the first one answers.
	domainPolicy := b.policies[b.scoped[0].ID]
	for _, name := range b.domainNames(asked) {
		if _, done := b.domains[name]; done {
			continue
		}
		changed = true
		for _, policy := range b.policies {
			if _, known := policy.unchecked[name]; !known {
				b.w.factsUncheckedShare(b.view, policy, b.workspace.ID, b.reads, name)
			}
		}
		b.domains[name], b.seeded[name] = b.w.domainFactsOf(b.view, b.workspace.ID, domainPolicy, b.reads, name, b.deadline)
	}
	for _, lane := range asked {
		key := domain.LaneKey{Integration: lane.integrationID, Domain: lane.senderDomain, Group: lane.group}
		if _, done := b.lanes[key]; done || !b.covers(lane.senderDomain) {
			continue
		}
		if policy, ok := b.policies[key.Integration]; ok {
			changed = true
			b.lanes[key] = b.w.laneFactsOf(b.workspace.ID, b.view, policy, key, b.seeded[key.Domain] || key.Domain == "", b.deadline)
		}
	}
	return changed
}

// facts is the facts as they stand: a value that shares no map with the builder, so that a later ask
// changes nothing a question in flight is reading.
func (b *factsBuilder) facts() domain.SendFacts {
	facts := b.base
	facts.Integrations = make(map[string]domain.IntegrationFacts, len(b.base.Integrations))
	for id, integration := range b.base.Integrations {
		facts.Integrations[id] = integration
	}
	facts.Lanes = make(map[domain.LaneKey]domain.LaneFacts, len(b.lanes))
	for key, lane := range b.lanes {
		facts.Lanes[key] = lane
	}
	if b.capsAnswered {
		domains := make(map[string]domain.DomainFacts, len(b.domains))
		for name, known := range b.domains {
			domains[name] = known
		}
		facts.Domains = domain.Got(domains)
	}
	return facts
}

// domainFactsOf is what the buckets of one sender domain say, and whether they could be counted at all.
func (w *EmailQueueWorker) domainFactsOf(view *DestinationThrottle, workspaceID string, policy *destinationPolicy, reads roundReads, name string, deadline time.Time) (domain.DomainFacts, bool) {
	capped := false
	if _, ok := reads.caps[name]; ok {
		capped = true
	}
	// The unchecked share needs the domain's day: the cap, or what it sent in the last 24 hours.
	uncheckedRefs := policy.uncheckedRefs(name)
	uncheckedOK := view.ClassSeeded(workspaceID, name, domain.ShareClassUncheckedFirst)
	if capped {
		if !fullySeeded(view, workspaceID, name) {
			return domain.DomainFacts{}, false
		}
	} else if _, read := w.uncheckedBaseOf(workspaceID, name); !read {
		uncheckedOK = false
	}

	var facts domain.DomainFacts
	facts.Day, facts.Window = domain.Got(domain.Block{}), domain.Got(domain.Block{})
	if spec, ok := policy.domains[name]; ok {
		day := []bucketRef{{key: senderDomainBucketPrefix + name, spec: spec}}
		block := view.blockOf(workspaceID, workspaceID, day, deadline)
		block.DayFull = block.Full
		facts.Day = domain.Got(block)
		if window, warming := policy.warming[name]; warming {
			facts.Window = domain.Got(view.blockOf(workspaceID, workspaceID, []bucketRef{{key: senderDomainWindowPrefix + name, spec: window}}, deadline))
		}
	}
	if uncheckedOK {
		block := view.blockOf(workspaceID, workspaceID, uncheckedRefs, deadline)
		if block.Full && len(uncheckedRefs) > 0 {
			// The class's day is the last of its references: whether it alone is full says which
			// of the two the text names.
			dayRef := uncheckedRefs[len(uncheckedRefs)-1:]
			block.DayFull = view.blockOf(workspaceID, workspaceID, dayRef, deadline).Full
		}
		facts.Unchecked = domain.Got(block)
	}
	return facts, true
}

// laneFactsOf is what the limits of one lane say: the integration's slowdown and its own limits,
// the domain's share for the group and the pace of the domain.
func (w *EmailQueueWorker) laneFactsOf(workspaceID string, view *DestinationThrottle, policy *destinationPolicy, key domain.LaneKey, seeded bool, deadline time.Time) domain.LaneFacts {
	var lane domain.LaneFacts
	// The integration's buckets are named by the workspace and the integration, as processLane names them.
	throttleKey := workspaceID + "/" + key.Integration
	_, warming := policy.warming[key.Domain]
	warming = warming && key.Domain != ""

	// A slowdown holds every group's mail, warming or not.
	if spec, slowed := policy.slowdownGroups[key.Group]; slowed {
		lane.Slowdown = view.blockOf(throttleKey, workspaceID, []bucketRef{{key: string(key.Group), spec: spec}}, deadline)
	}
	// The integration's own limit per window is not a warming domain's: it paces itself.
	if !warming {
		var own []bucketRef
		if policy.total != nil {
			own = append(own, bucketRef{key: totalBucketKey, spec: *policy.total})
		}
		if spec, ok := policy.groups[key.Group]; ok {
			if _, slowed := policy.slowdownGroups[key.Group]; !slowed {
				own = append(own, bucketRef{key: string(key.Group), spec: spec})
			}
		}
		lane.Room = view.blockOf(throttleKey, workspaceID, own, deadline)
	}

	lane.Share = domain.Got(domain.Block{})
	if key.Domain != "" {
		if !seeded {
			lane.Share = domain.Read[domain.Block]{}
		} else if day, window, limited, _ := policy.classSpecs(key.Domain, domain.ShareClassOf(key.Group)); limited {
			class := domain.ShareClassOf(key.Group)
			pair := []bucketRef{
				{key: classWindowKey(key.Domain, class), spec: window},
				{key: classDayKey(key.Domain, class), spec: day},
			}
			block := view.blockOf(workspaceID, workspaceID, pair, deadline)
			if block.Full {
				block.DayFull = view.blockOf(workspaceID, workspaceID, pair[1:], deadline).Full
			}
			lane.Share = domain.Got(block)
		}
	}

	if window, ok := policy.warming[key.Domain]; ok && key.Domain != "" {
		lane.PerHour = window.limit * int(time.Hour/domain.SenderWarmupWindow)
	} else if spec, ok := policy.domains[key.Domain]; ok && key.Domain != "" && spec.limit > 0 {
		lane.PerHour = max(1, spec.limit/24)
	}
	return lane
}

// sendQuestionOf is the question about one waiting email of an integration's lane. ahead is what the
// walk of the queue found (see decideRound), 0 when its places do not run out.
func sendQuestionOf(integration *domain.Integration, entry *domain.EmailQueueEntry, ahead int) domain.SendQuestion {
	q := domain.SendQuestion{
		Scope:          domain.ScopeEmail,
		Integration:    integration.ID,
		SenderDomain:   entrySenderDomain(&integration.EmailProvider, entry),
		Group:          domain.DestinationGroupOf(entry.ContactEmail),
		SourceType:     entry.SourceType,
		SourceID:       entry.SourceID,
		UncheckedFirst: entry.UncheckedFirst,
		Ahead:          ahead,
	}
	if entry.NextRetryAt != nil {
		q.DueAt = *entry.NextRetryAt
	}
	return q
}

// roundDecision is what one round knows of its waiting emails: the reads it made, the facts built from
// them, the destination policy of each integration, and the answer of DecideSend for every email.
type roundDecision struct {
	reads    roundReads
	facts    domain.SendFacts
	policies map[string]*destinationPolicy
	waits    [][]domain.Wait
}

// decideRound reads what processWorkspace reads, builds the facts, and asks DecideSend about every
// waiting email in the queue's order (the order of the fetch). An email that nothing holds is then
// walked through a copy of the throttle as the round walks it, with the throttle's own reservation: when
// its places run out it is asked again with the emails before it that took places of the limits it draws
// from, and its answer has others_ahead. Nothing it does touches the real throttle.
func (w *EmailQueueWorker) decideRound(workspace *domain.Workspace, waiting []*domain.EmailQueueEntry) roundDecision {
	var reads roundReads
	reads.records, reads.recordsReadAt, reads.recordsOK = w.senderDomainRecords(workspace)
	reads.night, reads.nightOK = w.nightPauseRound(workspace, reads.records, reads.recordsReadAt)
	reads.caps, reads.capsOK, reads.capsFresh = w.senderDomainCaps(workspace)

	integrations := map[string]*domain.Integration{}
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		integrations[integration.ID] = integration
	}

	// The lane reads what a sender domain with no cap sent in the last 24 hours before it asks the
	// unchecked share about it, when the domain has marked emails in hand (processLane).
	if reads.capsOK {
		var uncapped []string
		seen := map[string]bool{}
		pcts := map[string]int{}
		for _, entry := range waiting {
			integration := integrations[entry.IntegrationID]
			if integration == nil || !entry.UncheckedFirst {
				continue
			}
			name := entrySenderDomain(&integration.EmailProvider, entry)
			if _, capped := reads.caps[name]; capped || name == "" || seen[name] {
				continue
			}
			seen[name] = true
			uncapped = append(uncapped, name)
			pct := domain.UncheckedFirstSharePctDefault
			if record, ok := reads.records[name]; ok {
				pct, _ = record.UncheckedShare()
			}
			pcts[name] = pct
		}
		sort.Strings(uncapped)
		w.readyUncheckedDomains(workspace, emptyDestinationPolicy(), uncapped, pcts)
	}

	questions := make([]domain.SendQuestion, len(waiting))
	lanes := map[askedLane]struct{}{}
	var asked []askedLane
	for i, entry := range waiting {
		integration := integrations[entry.IntegrationID]
		if integration == nil {
			// An integration that is gone is no reason to send: the answer is that nobody knows it.
			questions[i] = domain.SendQuestion{Scope: domain.ScopeEmail, Integration: entry.IntegrationID, SenderDomain: domain.SenderDomainOfEmail(entry.Payload.FromAddress), Group: domain.DestinationGroupOf(entry.ContactEmail)}
			continue
		}
		questions[i] = sendQuestionOf(integration, entry, 0)
		lane := askedLane{integrationID: questions[i].Integration, senderDomain: questions[i].SenderDomain, group: questions[i].Group, unchecked: questions[i].UncheckedFirst}
		if _, done := lanes[lane]; !done {
			lanes[lane] = struct{}{}
			asked = append(asked, lane)
		}
	}
	round := roundDecision{reads: reads, facts: w.buildSendFacts(workspace, reads, asked), waits: make([][]domain.Wait, len(waiting))}
	if reads.capsOK {
		round.policies = map[string]*destinationPolicy{}
		names := factsDomainNames(workspace.GetIntegrationsByType(domain.IntegrationTypeEmail), reads, asked)
		for id, integration := range integrations {
			round.policies[id] = w.factsPolicy(workspace, integration, reads, names, w.clock())
		}
	}

	// The walk: the places the emails before one have taken are in the copy, as the round reserves them.
	ids := make([]string, 0, len(integrations))
	for id := range integrations {
		ids = append(ids, id)
	}
	view := w.destThrottle.viewOf(workspace.ID, ids)
	deadline := w.clock().Add(w.config.RoundWindow)
	took := map[destBucketID][]int{}
	for i := range waiting {
		q := questions[i]
		round.waits[i] = domain.DecideSend(round.facts, q)
		policy := round.policies[q.Integration]
		if len(round.waits[i]) > 0 || policy == nil {
			continue
		}
		slot, ok := view.ReserveFor(workspace.ID+"/"+q.Integration, workspace.ID, policy, q.Group, q.SenderDomain, q.UncheckedFirst, deadline)
		if ok {
			for _, id := range slot.ids {
				took[id] = append(took[id], i)
			}
			continue
		}
		// Refused: those that took a place of a limit it draws from stand ahead of it.
		ahead := map[int]struct{}{}
		for _, ref := range policy.chainFor(q.Group, q.SenderDomain, q.UncheckedFirst) {
			for _, other := range took[scopedID(workspace.ID+"/"+q.Integration, workspace.ID, ref)] {
				ahead[other] = struct{}{}
			}
		}
		q.Ahead = max(1, len(ahead))
		round.waits[i] = domain.DecideSend(round.facts, q)
	}
	return round
}

// factsDomainNames are the sender domains the facts speak of: the ones with a limit or a record, the
// ones the integrations' senders are on, and the ones the emails asked about leave from.
func factsDomainNames(integrations []*domain.Integration, reads roundReads, asked []askedLane) []string {
	names := map[string]struct{}{}
	for name := range reads.caps {
		names[name] = struct{}{}
	}
	for name := range reads.records {
		names[name] = struct{}{}
	}
	for _, integration := range integrations {
		for _, name := range laneSenderDomains(integration, reads.caps) {
			names[name] = struct{}{}
		}
	}
	for _, lane := range asked {
		if lane.senderDomain != "" {
			names[lane.senderDomain] = struct{}{}
		}
	}
	sorted := make([]string, 0, len(names))
	for name := range names {
		sorted = append(sorted, name)
	}
	sort.Strings(sorted)
	return sorted
}
