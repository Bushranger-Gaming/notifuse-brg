package queue

import (
	"sort"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// What a lane has at hand in a round, made into the facts domain.DecideSend reads. The rules of the
// limits stay where they are, in the destination policy and the throttle: this file asks them and
// writes down their answers (this bucket has room, that one is full until T), and copies none of
// their arithmetic. Nothing calls it but the tests, and nothing here takes a place in the
// throttle or changes it: the questions are put to a copy of its buckets.

// roundReads is what a round reads before its lanes run, the three reads processWorkspace makes:
// the sender domain records, the daily limits and the night pause. ok false is a read that failed
// and that no read of the last ten minutes stands in for.
type roundReads struct {
	records       map[string]domain.SenderDomain
	recordsReadAt time.Time
	recordsOK     bool
	caps          map[string]int
	capsOK        bool
	night         *roundNight
	nightOK       bool
}

// askedLane is a group the caller is going to ask about: the lane, the mark and how many emails.
// Only the places of asked lanes are counted, because counting them takes a pass over the buckets.
type askedLane struct {
	integrationID string
	senderDomain  string
	group         domain.DestinationGroup
	unchecked     bool
	count         int
}

// view copies the throttle's buckets, so that what is asked of the copy takes no place in the real
// one and trims nothing of it (a read of a bucket drops the sends that are older than any window).
func (t *DestinationThrottle) view() *DestinationThrottle {
	t.mu.Lock()
	defer t.mu.Unlock()

	v := &DestinationThrottle{
		buckets: make(map[destBucketID]*destBucket, len(t.buckets)),
		seeded:  map[destBucketID]struct{}{},
		seq:     t.seq,
		now:     t.now,
		jitter:  t.jitter,
		sleep:   t.sleep,
	}
	for id, bucket := range t.buckets {
		v.buckets[id] = &destBucket{slots: append([]destSlot(nil), bucket.slots...)}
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
func (t *DestinationThrottle) blockOf(integrationID, domainScope string, chain []bucketRef, deadline time.Time) domain.Block {
	if len(chain) == 0 {
		return domain.Block{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	at := t.earliestOfChainLocked(integrationID, domainScope, chain, now)
	if !at.After(deadline) {
		return domain.Block{}
	}
	block := domain.Block{Full: true}
	if at.Before(neverFree(now).Add(-24 * time.Hour)) {
		until := at
		block.Until = &until
	}
	return block
}

// placesOf counts how many more sends the chain takes by deadline, by taking them one after
// another in a copy of the chain's buckets, with the throttle's own Reserve. It stops at limit
// places: more than the emails asked about is as good as no limit.
func (t *DestinationThrottle) placesOf(integrationID, domainScope string, policy *destinationPolicy, group domain.DestinationGroup, senderDomain string, unchecked bool, deadline time.Time, limit int) domain.Room {
	chain := policy.chainFor(group, senderDomain, unchecked)
	if len(chain) == 0 || limit <= 0 {
		return domain.Room{}
	}
	scratch := &DestinationThrottle{
		buckets: map[destBucketID]*destBucket{},
		seeded:  map[destBucketID]struct{}{},
		seq:     t.seq,
		now:     t.now,
		jitter:  t.jitter,
		sleep:   t.sleep,
	}
	t.mu.Lock()
	for _, ref := range chain {
		id := scopedID(integrationID, domainScope, ref)
		if bucket, ok := t.buckets[id]; ok {
			scratch.buckets[id] = &destBucket{slots: append([]destSlot(nil), bucket.slots...)}
		}
	}
	t.mu.Unlock()

	places := 0
	for places < limit {
		if _, ok := scratch.ReserveFor(integrationID, domainScope, policy, group, senderDomain, unchecked, deadline); !ok {
			return domain.Room{Limited: true, Places: places}
		}
		places++
	}
	return domain.Room{}
}

// factsPolicy is the destination policy a lane builds in a round (processLane), from the
// reads the round has made and the base of the unchecked share it has kept. A domain whose
// share cannot be counted yet (its class was not started from the sends already made, or what it
// sent in the last 24 hours was never read) is left held, as the lane holds it.
func (w *EmailQueueWorker) factsPolicy(workspace *domain.Workspace, integration *domain.Integration, reads roundReads, names []string, now time.Time) *destinationPolicy {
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
		pct := domain.UncheckedFirstSharePctDefault
		if record, ok := reads.records[name]; ok {
			pct, _ = record.UncheckedShare()
		}
		held := false
		if _, capped := reads.caps[name]; !capped {
			base, read := w.uncheckedBaseOf(workspace.ID, name)
			held = !read || !w.destThrottle.ClassSeeded(workspace.ID, name, domain.ShareClassUncheckedFirst)
			policy.uncheckedBase[name] = base
		}
		policy.uncheckedShare(name, pct, held)
	}
	return policy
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
// day anybody can count.
func (w *EmailQueueWorker) fullySeeded(workspaceID, name string) bool {
	if !w.destThrottle.DomainSeeded(workspaceID, name) {
		return false
	}
	for _, class := range shareClasses {
		if !w.destThrottle.ClassSeeded(workspaceID, name, class) {
			return false
		}
	}
	return true
}

// buildSendFacts makes the facts of a round: the reads it made, the state of the integrations'
// breakers, the buckets of the sender domains and of every lane asked about. Domains are the sender
// domains the emails asked about leave from, beside those the integrations and the records name.
func (w *EmailQueueWorker) buildSendFacts(workspace *domain.Workspace, reads roundReads, asked []askedLane) domain.SendFacts {
	now := w.clock()
	rules := workspace.Settings.EffectiveSendingRules()
	facts := domain.SendFacts{
		Now:             now,
		NextReset:       rules.SendingDay().NextDayStart(now),
		MarketingPaused: rules.MarketingPaused(),
		Integrations:    map[string]domain.IntegrationFacts{},
		Lanes:           map[domain.LaneKey]domain.LaneFacts{},
	}

	if reads.nightOK {
		// The rule as the pause alone reads it: the switch of all marketing is a fact of its own.
		rule := rules.NightPause
		rule.AllPaused = false
		night := domain.NightFacts{}
		if reads.night != nil {
			night = domain.NightFacts{Asked: true, Rule: rule, Rows: reads.night.own}
		}
		facts.Night = domain.Got(night)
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
		facts.Records = domain.Got(records)
	}

	integrations := workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)
	domainNames := factsDomainNames(integrations, reads, asked)

	view := w.destThrottle.view()
	deadline := now.Add(w.config.RoundWindow)
	policies := make(map[string]*destinationPolicy, len(integrations))
	for _, integration := range integrations {
		held, until := w.circuitBreaker.Holding(integration.ID)
		breaker := domain.Block{Full: held}
		if held && !until.IsZero() {
			breaker.Until = &until
		}
		facts.Integrations[integration.ID] = domain.IntegrationFacts{Enabled: integration.SendingEnabled(), Breaker: breaker}
		if reads.capsOK {
			policies[integration.ID] = w.factsPolicy(workspace, integration, reads, domainNames, now)
		}
	}
	if !reads.capsOK || len(integrations) == 0 {
		return facts
	}

	// The domains' own buckets are the same in every integration's policy: the first one answers.
	domainPolicy := policies[integrations[0].ID]
	domains := make(map[string]domain.DomainFacts, len(domainNames))
	seeded := make(map[string]bool, len(domainNames))
	for _, name := range domainNames {
		domains[name], seeded[name] = w.domainFactsOf(workspace.ID, view, domainPolicy, reads, name, deadline)
	}
	facts.Domains = domain.Got(domains)

	counts := map[domain.LaneKey]*laneAsk{}
	for _, lane := range asked {
		key := domain.LaneKey{Integration: lane.integrationID, Domain: lane.senderDomain, Group: lane.group}
		ask := counts[key]
		if ask == nil {
			ask = &laneAsk{}
			counts[key] = ask
		}
		ask.count = max(ask.count, lane.count)
		if lane.unchecked {
			ask.unchecked = true
		} else {
			ask.plain = true
		}
	}
	for key, ask := range counts {
		policy, ok := policies[key.Integration]
		if !ok {
			continue
		}
		facts.Lanes[key] = w.laneFactsOf(workspace.ID, view, policy, reads, key, ask, seeded[key.Domain] || key.Domain == "", deadline)
	}
	return facts
}

// laneAsk is how a lane is asked about: with the mark, without it, and the most emails of either.
type laneAsk struct {
	plain, unchecked bool
	count            int
}

// domainFactsOf is what the buckets of one sender domain say, and whether they could be counted at all.
func (w *EmailQueueWorker) domainFactsOf(workspaceID string, view *DestinationThrottle, policy *destinationPolicy, reads roundReads, name string, deadline time.Time) (domain.DomainFacts, bool) {
	capped := false
	if _, ok := reads.caps[name]; ok {
		capped = true
	}
	// The unchecked share needs the domain's day: the cap, or what it sent in the last 24 hours.
	uncheckedRefs := policy.uncheckedRefs(name)
	uncheckedOK := w.destThrottle.ClassSeeded(workspaceID, name, domain.ShareClassUncheckedFirst)
	if capped {
		if !w.fullySeeded(workspaceID, name) {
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
// the domain's share for the group, the places the whole chain has in this round and the pace.
func (w *EmailQueueWorker) laneFactsOf(workspaceID string, view *DestinationThrottle, policy *destinationPolicy, reads roundReads, key domain.LaneKey, ask *laneAsk, seeded bool, deadline time.Time) domain.LaneFacts {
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

	if seeded {
		if ask.plain {
			lane.Places = view.placesOf(throttleKey, workspaceID, policy, key.Group, key.Domain, false, deadline, ask.count)
		}
		if ask.unchecked {
			lane.PlacesUnchecked = view.placesOf(throttleKey, workspaceID, policy, key.Group, key.Domain, true, deadline, ask.count)
		}
	}
	if window, ok := policy.warming[key.Domain]; ok && key.Domain != "" {
		lane.PerHour = window.limit * int(time.Hour/domain.SenderWarmupWindow)
	} else if spec, ok := policy.domains[key.Domain]; ok && key.Domain != "" && spec.limit > 0 {
		lane.PerHour = max(1, spec.limit/24)
	}
	return lane
}

// sendQuestionOf is the question about one waiting email of an integration's lane. ahead is how
// many emails of the same sender domain that may go stand before it; the caller knows the order.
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
