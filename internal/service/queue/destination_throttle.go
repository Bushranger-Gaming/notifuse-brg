package queue

import (
	"context"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// totalBucketKey names the bucket an integration's sends share when its throttle is not
// per destination. A group's bucket is named by the group. A sender domain's bucket is
// named by its domain, in its own scope: a domain's senders can sit on several
// integrations and its cap is one number for all of them.
const totalBucketKey = "*"

// senderDomainBucketPrefix tells a sender domain's bucket key apart from a destination
// group's, however a group is ever named.
const senderDomainBucketPrefix = "sender-domain:"

// senderDomainWindowPrefix tells the bucket of a warming domain's own pacing window apart: the
// domain's pace of the warm-up (ceil(cap / 96) sends in any 15 minutes), in the same scope as
// the domain's day bucket, because a domain's senders sit on several integrations and the
// pace is one number for all of them.
const senderDomainWindowPrefix = "sender-domain-window:"

// senderDomainClassWindowPrefix and senderDomainClassPrefix tell the buckets of a warming
// domain's shares apart: the domain's share of its day and of its pacing window for one
// class (the destination groups are the first). Keyed in the domain's own scope (the
// workspace), because a domain's senders sit on several integrations and its day for one
// class is one number for all of them: counted once, whichever integration sends.
const (
	senderDomainClassPrefix       = "sender-domain-class:"
	senderDomainClassWindowPrefix = "sender-domain-class-window:"
)

// classDayKey and classWindowKey name a (domain, class) pair's day and pacing-window
// buckets. A domain name holds no "/" and no class name holds one, so no two pairs fold
// into one key.
func classDayKey(name string, class domain.ShareClass) string {
	return senderDomainClassPrefix + name + "/" + string(class)
}

func classWindowKey(name string, class domain.ShareClass) string {
	return senderDomainClassWindowPrefix + name + "/" + string(class)
}

// domainScopedKey reports whether the bucket key is a sender domain's own, counted across
// every integration the domain sends from, not within one integration.
func domainScopedKey(key string) bool {
	return strings.HasPrefix(key, senderDomainBucketPrefix) || strings.HasPrefix(key, senderDomainWindowPrefix) ||
		strings.HasPrefix(key, senderDomainClassPrefix) || strings.HasPrefix(key, senderDomainClassWindowPrefix)
}

// retainedHistory is how long the sends of an integration's bucket are kept: the longest
// window an integration can be given. The window can be raised at any time, and the sends of
// the whole new window count the moment it is, so a send is not forgotten when the window it
// was made under is over, only when no window can have it any more.
var retainedHistory = longestThrottleWindow()

func longestThrottleWindow() time.Duration {
	longest := 0
	for _, seconds := range domain.ThrottleWindowSeconds {
		if seconds > longest {
			longest = seconds
		}
	}
	return time.Duration(longest) * time.Second
}

// domainDayWindow is the window a sender domain's day is counted over, exactly: every place that counts what the day holds (the limit's
// own answer, the count the eligibility asks, the comparison's counts) counts the sends inside it, and no send outside it.
const domainDayWindow = domain.SenderDomainCapWindow

// retainedDomainHistory is how long the sends of a sender domain's day bucket are kept: the day its cap is counted over, which no setting
// changes, and one minute more. The minute is kept for the reading of the comparison, which looks at the sends that left the day in the half
// minute before a question; nothing that counts looks at it (domainDayWindow is the edge of the count, and a send older than that is
// before every place that decides: see earliestLocked). Only these buckets keep a day, so a busy integration's buckets do not hold
// twenty-four times the sends they need.
const retainedDomainHistory = domainDayWindow + time.Minute

// retention is how long the sends of the bucket are kept in this throttle: the day buckets of a sender domain (its own and each pair's)
// keep a day and a minute (dayKeep, a test's, when it is set), the others the longest window an integration can have.
func (t *DestinationThrottle) retention(id destBucketID) time.Duration {
	if strings.HasPrefix(id.key, senderDomainBucketPrefix) || strings.HasPrefix(id.key, senderDomainClassPrefix) {
		if t.dayKeep > 0 {
			return t.dayKeep
		}
		return retainedDomainHistory
	}
	return retainedHistory
}

// neverFree is a time so far away a send due then is left for no round: the earliest of
// a bucket with no limit at all, a domain whose cap is zero.
func neverFree(now time.Time) time.Time { return now.AddDate(1000, 0, 0) }

// bucketSpec is the limit of one bucket: at most limit sends in any window.
type bucketSpec struct {
	limit  int
	window time.Duration
	// spread spaces the sends of a window with random jitter.
	spread bool
}

// bucketRef is one bucket a send to a group draws from.
type bucketRef struct {
	key  string
	spec bucketSpec
}

// unlimitedBucket is the limit of a bucket that only counts: a class whose share is the whole day.
const unlimitedBucket = 1 << 30

// destinationPolicy is what an integration asks of its sends right now: the buckets they
// draw from, derived from its throttle settings, its slowdowns in force and the caps of
// its sender domains. A send to a group draws from the integration's total bucket, from
// the group's own if it has one, and from the bucket of the domain it leaves from if the
// workspace gave that domain a cap, and waits for the latest of them.
type destinationPolicy struct {
	total  *bucketSpec
	groups map[domain.DestinationGroup]bucketSpec
	// domains holds a bucket per sender domain the workspace capped, keyed by the
	// lower-cased mail domain. A domain absent from it sends uncapped by this policy.
	domains map[string]bucketSpec
	// warming holds, for each sender domain whose warm-up is on, the domain's own pacing
	// window: ceil(today's cap / 96) sends in any 15 minutes (domain.WarmupWindowLimit). A
	// send from such a domain draws from this window and from the domain's day, and from
	// neither the integration's hand-set per-window total nor its per-destination limits: the
	// warm-up owns the pace of its domain, and the hand-set numbers of a throttle written for
	// the old warm-up controller must not hold a growing domain below its curve. The
	// provider's rate limit per minute (the rate limiter, outside the policy) always binds,
	// and so does a slowdown (a provider's own request to slow down), which stays in force.
	warming map[string]bucketSpec
	// providerShares holds, for each warming domain whose record names its own shares,
	// the share in percent per destination group (sender_domains.provider_shares): the most
	// of the domain's day one receiving provider may take. A domain that names none stays
	// out of it, and every group it does not name takes the integration's own ratio.
	providerShares map[string]map[domain.DestinationGroup]int
	// groupRatios is the integration's own ratio per destination group, its
	// per-destination limit over the window's total (LimitFor(group) / MaxPerWindow),
	// the share a warming domain's send to the group takes when the domain's record names
	// none of its own. Present only when the throttle is enabled, valid and per
	// destination; absent, or a ratio of one or more, no share at all.
	groupRatios map[domain.DestinationGroup]float64
	// slowdownGroups is the part of groups a slowdown made, which a warming domain's sends
	// still draw from.
	slowdownGroups map[domain.DestinationGroup]bucketSpec
	// unchecked holds, for each sender domain, its share of the day for first emails to people
	// without a good check (domain.ShareClassUncheckedFirst). It holds every sender domain the
	// round knows, warming or not, capped or not. A domain that is not in it takes no place in the class.
	unchecked map[string]uncheckedShare
	// uncheckedBase is, for a sender domain with no daily cap, what it sent in the last 24 hours:
	// its day, which the unchecked share is a part of. Read by the worker when the domain has
	// marked emails waiting, and kept for a minute.
	uncheckedBase map[string]int
}

// uncheckedShare is a domain's share for first emails to people without a good check: the
// percent (0 to 100), and held, which says the sends the class has already made could not be
// read after a restart: the class takes no place until they can be.
type uncheckedShare struct {
	pct  float64
	held bool
}

// destinationPolicyFor derives the policy of an email provider at now. It returns nil when
// nothing limits the integration beyond its rate limit, which is what an integration
// without a throttle, without a slowdown in force and without a capped sender domain
// always gets: the worker then does not touch the throttle at all.
//
// An enabled throttle always caps the whole integration at max_per_window a window (the
// total bucket); per destination, every group gets a bucket of its own on top, with the
// limit the throttle gives that group, which is max_per_window unless group_limits names a
// limit for it. With the throttle not per destination, group_limits are not read. A slowdown
// lowers the limit of its group to ceil(limit * factor), never the total: in per-destination
// mode that is the group's own limit; in total mode the slowed group gets a bucket of its own
// on top of the shared one, so the slowdown only ever holds sends back. With no throttle
// enabled, a slowdown scales the integration's rate per minute and limits the group to that
// per minute.
//
// domainCaps adds a bucket of domain.SenderDomainCapWindow for every domain it names, the
// integration's provider's own limits unchanged beside it: the two apply at once and the
// stricter wins, as the provider's hard limit stays the provider's. A cap of zero leaves
// the domain's mail in the queue until the cap is raised.
//
// A throttle that fails validation is ignored rather than guessed at: it cannot be saved
// that way, so one stored like that has been edited around the API.
func destinationPolicyFor(provider *domain.EmailProvider, ratePerMinute int, domainCaps map[string]int, now time.Time) *destinationPolicy {
	throttle := provider.Throttle
	enabled := throttle != nil && throttle.Enabled && throttle.Validate() == nil
	slowdowns := domain.ActiveDestinationSlowdowns(provider.DestinationSlowdowns, now)
	if !enabled && len(slowdowns) == 0 && len(domainCaps) == 0 {
		return nil
	}

	policy := &destinationPolicy{
		groups:         map[domain.DestinationGroup]bucketSpec{},
		domains:        make(map[string]bucketSpec, len(domainCaps)),
		warming:        map[string]bucketSpec{},
		providerShares: map[string]map[domain.DestinationGroup]int{},
		slowdownGroups: map[domain.DestinationGroup]bucketSpec{},
		unchecked:      map[string]uncheckedShare{},
		uncheckedBase:  map[string]int{},
	}
	if enabled {
		base := bucketSpec{limit: throttle.MaxPerWindow, window: throttle.Window(), spread: throttle.SpreadRandomly}
		total := base
		policy.total = &total
		if throttle.PerDestination {
			for _, group := range domain.DestinationGroups {
				spec := base
				spec.limit = throttle.LimitFor(group)
				policy.groups[group] = spec
			}
			// The integration's own ratios: the share a warming domain's send to a group
			// takes when the domain's record names none of its own. A ratio of one or more
			// is no share at all, and is left out.
			policy.groupRatios = make(map[domain.DestinationGroup]float64, len(domain.DestinationGroups))
			for _, group := range domain.DestinationGroups {
				if ratio, ok := throttle.GroupRatio(group); ok {
					policy.groupRatios[group] = ratio
				}
			}
		}
		for _, slowdown := range slowdowns {
			// The slowdown scales what the group is held to without it.
			spec := base
			spec.limit = slowdown.ScaledLimit(throttle.LimitFor(slowdown.Group))
			policy.groups[slowdown.Group] = spec
			policy.slowdownGroups[slowdown.Group] = spec
		}
	} else {
		for _, slowdown := range slowdowns {
			spec := bucketSpec{limit: slowdown.ScaledLimit(ratePerMinute), window: time.Minute}
			policy.groups[slowdown.Group] = spec
			policy.slowdownGroups[slowdown.Group] = spec
		}
	}
	for name, cap := range domainCaps {
		policy.domains[name] = bucketSpec{limit: cap, window: domain.SenderDomainCapWindow}
	}
	return policy
}

// emptyDestinationPolicy is a policy that limits nothing by itself: what a lane with no throttle,
// no slowdown and no capped domain asks the unchecked share through.
func emptyDestinationPolicy() *destinationPolicy {
	return &destinationPolicy{
		groups:         map[domain.DestinationGroup]bucketSpec{},
		domains:        map[string]bucketSpec{},
		warming:        map[string]bucketSpec{},
		providerShares: map[string]map[domain.DestinationGroup]int{},
		slowdownGroups: map[domain.DestinationGroup]bucketSpec{},
		unchecked:      map[string]uncheckedShare{},
		uncheckedBase:  map[string]int{},
	}
}

// uncheckedShare puts a sender domain's share for first emails to people without a good check
// in the policy, as a percent: 0 is none at all, 100 and more no limit.
func (p *destinationPolicy) uncheckedShare(name string, pct int, held bool) {
	if name == "" {
		return
	}
	p.unchecked[name] = uncheckedShare{pct: float64(pct), held: held}
}

// uncheckedRefs are the buckets a first email to somebody without a good check draws from
// beside its provider's: the share of the domain's day and, where the domain has a window of
// its own (it is warming), the share of that window. The day is floor(share of the domain's
// cap), at least 1 unless the share is 0, and the window ceil(share of its window limit). A
// domain with no cap has no fixed day: its day is what it has sent in the last 24 hours
// (uncheckedBase), unknown it is nothing, which still leaves the one send the share has at
// least. A share of 100 or more only counts. A domain the policy does not
// know has the default share; an email with no sender domain has none.
func (p *destinationPolicy) uncheckedRefs(name string) []bucketRef {
	if name == "" {
		return nil
	}
	share, ok := p.unchecked[name]
	if !ok {
		share = uncheckedShare{pct: domain.UncheckedFirstSharePctDefault}
	}
	pct := share.pct
	if share.held {
		pct = 0
	}
	var refs []bucketRef
	if pacing, warming := p.warming[name]; warming {
		limit := unlimitedBucket
		if pct < 100 {
			limit = shareCeil(pacing.limit, pct)
		}
		refs = append(refs, bucketRef{key: classWindowKey(name, domain.ShareClassUncheckedFirst),
			spec: bucketSpec{limit: limit, window: domain.SenderWarmupWindow}})
	}
	day := bucketRef{key: classDayKey(name, domain.ShareClassUncheckedFirst), spec: bucketSpec{window: domain.SenderDomainCapWindow}}
	switch dayCap, capped := p.domains[name]; {
	case pct >= 100:
		day.spec.limit = unlimitedBucket
	case pct <= 0:
		day.spec.limit = 0
	case capped:
		day.spec.limit = shareFloor(dayCap.limit, pct)
	default:
		day.spec.limit = shareFloor(p.uncheckedBase[name], pct)
	}
	return append(refs, day)
}

// warm puts a sender domain's warm-up pacing in the policy: its window is
// domain.WarmupWindowLimitIn(dailyCap, windows) sends in any domain.SenderWarmupWindow,
// where windows is how many of the day's 15-minute windows the domain may send in — 96,
// or fewer when its night pause closes part of the day (68 for 01:00-08:00). The domain's
// day (its cap) is the bucket domainCaps already carries; this is the pace inside it. A
// domain with no cap to pace by is left as it is.
func (p *destinationPolicy) warm(name string, dailyCap, windows int) {
	if name == "" || dailyCap < 1 {
		return
	}
	p.warming[name] = bucketSpec{limit: domain.WarmupWindowLimitIn(dailyCap, windows), window: domain.SenderWarmupWindow}
}

// providerShare puts a warming domain's own shares in the policy: the percent its record
// names per destination group (sender_domains.provider_shares). A domain that names none
// stays unnamed, and every group it names takes that percent; the groups it does not
// name take the integration's own ratio.
func (p *destinationPolicy) providerShare(name string, own map[domain.DestinationGroup]int) {
	if name == "" || len(own) == 0 {
		return
	}
	shares := make(map[domain.DestinationGroup]int, len(own))
	for group, pct := range own {
		shares[group] = pct
	}
	p.providerShares[name] = shares
}

// providerSharePct answers the share a send of the domain to the group takes, in percent,
// and whether it takes one at all. The domain's own percent for the group wins; a group
// its record does not name takes the integration's own ratio (its per-destination limit
// over the window total), but only when the throttle is enabled, valid and per
// destination - otherwise, and for a ratio of one or more, there is no share.
func (p *destinationPolicy) providerSharePct(name string, group domain.DestinationGroup) (float64, bool) {
	if own, has := p.providerShares[name]; has {
		if pct, named := own[group]; named {
			return float64(pct), true
		}
	}
	ratio, has := p.groupRatios[group]
	if !has || ratio >= 1 {
		return 0, false
	}
	return ratio * 100, true
}

// classSpecs answers the two buckets a send of the domain in the class draws from, beside
// the domain's own window and day: its share of the domain's day and of the domain's
// pacing window, and whether the share limits it. Every send of a warming domain is counted
// in them, limited or not (limited false: the limits are the domain's own), so that a share
// lowered in the middle of a day, or another integration's, finds what was already sent.
// 0 is nothing at all (two buckets of no place). The day's limit is
// floor(today's cap * share), at least 1 unless the share is 0; the window's is
// ceil(window limit * share), the window limit being the domain's own pace, the night
// pause's open windows included. Both buckets are the domain's, keyed by (domain,
// class), so the share is one number across every integration the domain sends from.
// The classes there are today are the destination groups, whose share is the provider
// share (providerSharePct).
func (p *destinationPolicy) classSpecs(name string, class domain.ShareClass) (day, window bucketSpec, limited, ok bool) {
	pacing, warming := p.warming[name]
	if !warming || name == "" {
		return bucketSpec{}, bucketSpec{}, false, false
	}
	dayCap, capped := p.domains[name]
	if !capped {
		return bucketSpec{}, bucketSpec{}, false, false
	}
	pct, has := p.providerSharePct(name, domain.DestinationGroup(class))
	if !has || pct >= 100 {
		return dayCap, pacing, false, true
	}
	window = bucketSpec{limit: shareCeil(pacing.limit, pct), window: domain.SenderWarmupWindow}
	day = bucketSpec{limit: shareFloor(dayCap.limit, pct), window: domain.SenderDomainCapWindow}
	return day, window, true, true
}

// shareFloor is the day's share of the limit: floor(limit * pct/100), the product
// rounded to nine decimals first so a float just above a whole number (20 * 0.35 =
// 7.000000000000001) does not lose a place. At least 1 unless the share is 0, which is
// nothing at all.
func shareFloor(limit int, pct float64) int {
	return domain.ShareDayLimit(limit, pct)
}

// shareCeil is the window's share of the limit: ceil(limit * pct/100), rounded the same
// way, so 20 at 35% is 7 and not 8.
func shareCeil(limit int, pct float64) int {
	return domain.ShareWindowLimit(limit, pct)
}

// fetchChain is the chain the lane asks about a group before it knows whose rows it will
// fetch: when a warming domain sends from the integration, the integration's total and its
// per-destination limits are not the limits of that domain's rows, so a full total is not a
// reason to leave the group's rows out of the fetch, only a slowdown is; each row meets its
// own limits when it is reserved.
func (p *destinationPolicy) fetchChain(group domain.DestinationGroup) []bucketRef {
	if len(p.warming) == 0 {
		return p.chain(group, "")
	}
	if spec, ok := p.slowdownGroups[group]; ok {
		return []bucketRef{{key: string(group), spec: spec}}
	}
	return nil
}

// chain lists the buckets a send to the group, from the domain senderDomain, draws from.
func (p *destinationPolicy) chain(group domain.DestinationGroup, senderDomain string) []bucketRef {
	return p.chainFor(group, senderDomain, false)
}

// chainFor is chain for a send that may be a first email to somebody without a good check
// (unchecked): it draws from the domain's share of the class beside its provider's, and both
// must have room.
func (p *destinationPolicy) chainFor(group domain.DestinationGroup, senderDomain string, unchecked bool) []bucketRef {
	refs := p.groupChain(group, senderDomain)
	if unchecked {
		refs = append(refs, p.uncheckedRefs(senderDomain)...)
	}
	return refs
}

// groupChain is the chain of the group and the domain's own limits, without the unchecked share.
func (p *destinationPolicy) groupChain(group domain.DestinationGroup, senderDomain string) []bucketRef {
	var refs []bucketRef
	if window, ok := p.warming[senderDomain]; ok && senderDomain != "" {
		// A warming domain: its own pace and its day, its provider share of each for this
		// group, and a slowdown of the group.
		if spec, slowed := p.slowdownGroups[group]; slowed {
			refs = append(refs, bucketRef{key: string(group), spec: spec})
		}
		refs = append(refs, bucketRef{key: senderDomainWindowPrefix + senderDomain, spec: window})
		if spec, ok := p.domains[senderDomain]; ok {
			refs = append(refs, bucketRef{key: senderDomainBucketPrefix + senderDomain, spec: spec})
		}
		class := domain.ShareClassOf(group)
		if day, classWindow, _, ok := p.classSpecs(senderDomain, class); ok {
			refs = append(refs,
				bucketRef{key: classWindowKey(senderDomain, class), spec: classWindow},
				bucketRef{key: classDayKey(senderDomain, class), spec: day})
		}
		return refs
	}
	if p.total != nil {
		refs = append(refs, bucketRef{key: totalBucketKey, spec: *p.total})
	}
	if spec, ok := p.groups[group]; ok {
		refs = append(refs, bucketRef{key: string(group), spec: spec})
	}
	if spec, ok := p.domains[senderDomain]; ok && senderDomain != "" {
		refs = append(refs, bucketRef{key: senderDomainBucketPrefix + senderDomain, spec: spec})
	}
	return refs
}

// destSlot is one send reserved in a bucket: when it goes, and how long the next one waits
// after it in a bucket that spreads its sends.
type destSlot struct {
	seq uint64
	at  time.Time
	gap time.Duration
	// sent is set once the send was handed to the provider, and at is then the time it was.
	// Only such sends hold the next ones back at the last step: a place not yet used is a
	// plan, and the send that has it may well come after the ones planned behind it.
	sent bool
}

// nextAt is the first time the next send may follow this one in a bucket that spreads.
func (s destSlot) nextAt() time.Time { return s.at.Add(s.gap) }

type destBucketID struct {
	integrationID string
	key           string
}

// destBucket holds the sends reserved in the last window, oldest first. Reservations are
// appended in time order: a send never takes a time before one already reserved.
type destBucket struct {
	slots []destSlot
}

// settle puts the slot at i back in time order after its time was moved later.
func (b *destBucket) settle(i int) {
	for i+1 < len(b.slots) && b.slots[i+1].at.Before(b.slots[i].at) {
		b.slots[i], b.slots[i+1] = b.slots[i+1], b.slots[i]
		i++
	}
}

// earliestAfterSent is the first time the send of seq may be made, given the sends already
// made in the bucket: no sooner than the gap its latest one asks for, and no sooner than the
// oldest of the last limit sends has left the window. The places that are only planned count
// for nothing: it is the sends that reached the provider that a window is made of.
func (b *destBucket) earliestAfterSent(spec bucketSpec, seq uint64) time.Time {
	var earliest time.Time
	counted := 0
	for i := len(b.slots) - 1; i >= 0; i-- {
		slot := b.slots[i]
		if !slot.sent || slot.seq == seq {
			continue
		}
		if counted == 0 && spec.spread {
			earliest = slot.nextAt()
		}
		counted++
		if counted == spec.limit {
			if free := slot.at.Add(spec.window); free.After(earliest) {
				earliest = free
			}
			break
		}
	}
	return earliest
}

// markSent records that the send of seq reached the provider at now. A send is never dated
// before the place it was given.
func (b *destBucket) markSent(seq uint64, now time.Time) {
	for i := range b.slots {
		if b.slots[i].seq != seq {
			continue
		}
		b.slots[i].sent = true
		if now.After(b.slots[i].at) {
			b.slots[i].at = now
			b.settle(i)
		}
		return
	}
}

// DestinationSlot is a send's reservation in the buckets it draws from. Delay is how long
// to wait for it to fall due. The zero value reserves nothing.
type DestinationSlot struct {
	Delay time.Duration
	at    time.Time
	seq   uint64
	ids   []destBucketID
	// specs are the limits of the buckets in ids, as they were when the place was taken.
	specs []bucketSpec
}

// DestinationThrottle limits the sends of each email integration per window, in total or
// per destination group, with a sliding window: no window of the configured length holds
// more than the limit. It is in-process, which the app's single instance makes enough.
//
// A reservation is for a time up to a deadline, the way a rate limiter's token is: the
// lane reserves what falls due within its round, and a send that would fall due later is
// left in the queue untouched for a later round.
type DestinationThrottle struct {
	mu      sync.Mutex
	buckets map[destBucketID]*destBucket
	seq     uint64
	// seeded names the sender domain buckets that were started from the sends already made
	// (SeedDomain), which is done once for each, however many rounds ask.
	seeded map[destBucketID]struct{}

	// now, jitter and sleep are fixed at construction; tests replace them.
	now    func() time.Time
	jitter func() float64
	// sleep waits for d to pass and reports false when ctx ended first.
	sleep func(ctx context.Context, d time.Duration) bool
	// copyHeld, when a test sets it, is told how long a copy of the buckets (viewOf) held the mutex.
	copyHeld func(time.Duration)
	// dayKeep, when a test sets it, is how long a sender domain's day bucket keeps a send: the old retention, to compare with the new.
	dayKeep time.Duration
}

// sleepFor waits for d, or for ctx to end, and reports whether the wait was served.
func sleepFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	return ctx.Err() == nil
}

// NewDestinationThrottle creates a DestinationThrottle.
func NewDestinationThrottle() *DestinationThrottle {
	return &DestinationThrottle{
		buckets: make(map[destBucketID]*destBucket),
		seeded:  make(map[destBucketID]struct{}),
		now:     time.Now,
		jitter:  rand.Float64,
		sleep:   sleepFor,
	}
}

// earliestLocked is the first time a send may go in the bucket. Callers hold the mutex.
func (t *DestinationThrottle) earliestLocked(id destBucketID, spec bucketSpec, now time.Time) time.Time {
	// A bucket with no limit at all frees never: the domain's cap is zero and its mail
	// waits in the queue until the cap is raised.
	if spec.limit <= 0 {
		return neverFree(now)
	}
	bucket, ok := t.buckets[id]
	if !ok {
		return now
	}

	// A send older than every window the bucket can have cannot be inside one that ends now or
	// later.
	cutoff := now.Add(-t.retention(id))
	drop := 0
	for drop < len(bucket.slots) && !bucket.slots[drop].at.After(cutoff) {
		drop++
	}
	bucket.slots = bucket.slots[drop:]
	if len(bucket.slots) == 0 {
		delete(t.buckets, id)
		return now
	}

	earliest := now
	last := bucket.slots[len(bucket.slots)-1]
	if last.at.After(earliest) {
		earliest = last.at
	}
	// With limit sends already in the window, the next waits for the oldest of them to
	// leave it.
	if n := len(bucket.slots); n >= spec.limit {
		if free := bucket.slots[n-spec.limit].at.Add(spec.window); free.After(earliest) {
			earliest = free
		}
	}
	if spec.spread && last.nextAt().After(earliest) {
		earliest = last.nextAt()
	}
	return earliest
}

// holdsLimitUntilLocked says the bucket is at its limit (limit places or more inside the window) and that the oldest of the
// last limit places leaves the window after now and not after deadline: the one way a place "comes free inside the round's window".
// A place that is only planned ahead (another lane's send of the same round) moves earliestLocked's answer as well, and is no
// proof of that, so a comparison that wants the proof asks this. It reads and trims nothing: a place older than the bucket keeps
// is counted from the end, so one that earliestLocked would have dropped does not change the one asked about. Callers hold the mutex.
func (t *DestinationThrottle) holdsLimitUntilLocked(id destBucketID, spec bucketSpec, now, deadline time.Time) bool {
	if spec.limit <= 0 {
		return false
	}
	bucket, ok := t.buckets[id]
	if !ok {
		return false
	}
	n := len(bucket.slots)
	if n < spec.limit {
		return false
	}
	free := bucket.slots[n-spec.limit].at.Add(spec.window)
	return free.After(now) && !free.After(deadline)
}

// spreadGap draws the wait after a send in a bucket that spreads its sends: the window
// divided by the limit, between half and one and a half times over, and never longer than
// the window.
func (t *DestinationThrottle) spreadGap(spec bucketSpec) time.Duration {
	interval := float64(spec.window) / float64(spec.limit)
	gap := time.Duration(interval * (0.5 + t.jitter()))
	if gap > spec.window {
		gap = spec.window
	}
	return gap
}

// earliestOfChainLocked is the first time a send to the group may go. A sender domain's
// bucket is keyed by the workspace, not the integration (domainScope), exactly as Reserve
// books it.
func (t *DestinationThrottle) earliestOfChainLocked(integrationID, domainScope string, chain []bucketRef, now time.Time) time.Time {
	earliest := now
	for _, ref := range chain {
		id := destBucketID{integrationID, ref.key}
		if domainScopedKey(ref.key) {
			id = destBucketID{domainScope, ref.key}
		}
		if at := t.earliestLocked(id, ref.spec, now); at.After(earliest) {
			earliest = at
		}
	}
	return earliest
}

// Reserve takes the next place for a send to the group, from the domain senderDomain, if
// it falls due by deadline. The slot is returned with how long to wait for it; a place due
// after the deadline is not taken and the caller leaves the send for a later round.
// domainScope names the workspace, which the domain buckets are keyed by: a domain's cap
// counts its sends on every integration it is sent from.
func (t *DestinationThrottle) Reserve(integrationID, domainScope string, policy *destinationPolicy, group domain.DestinationGroup, senderDomain string, deadline time.Time) (DestinationSlot, bool) {
	return t.ReserveFor(integrationID, domainScope, policy, group, senderDomain, false, deadline)
}

// ReserveFor is Reserve for a send that is, or is not, a first email to somebody without a
// good check (unchecked): such a send takes its place in the domain's share of that class too,
// and waits for the latest of all the buckets it draws from.
func (t *DestinationThrottle) ReserveFor(integrationID, domainScope string, policy *destinationPolicy, group domain.DestinationGroup, senderDomain string, unchecked bool, deadline time.Time) (DestinationSlot, bool) {
	chain := policy.chainFor(group, senderDomain, unchecked)
	if len(chain) == 0 {
		return DestinationSlot{}, true
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	at := t.earliestOfChainLocked(integrationID, domainScope, chain, now)
	if at.After(deadline) {
		return DestinationSlot{}, false
	}

	t.seq++
	slot := DestinationSlot{Delay: at.Sub(now), at: at, seq: t.seq}
	for _, ref := range chain {
		id := destBucketID{integrationID, ref.key}
		if domainScopedKey(ref.key) {
			id = destBucketID{domainScope, ref.key}
		}
		bucket := t.buckets[id]
		if bucket == nil {
			bucket = &destBucket{}
			t.buckets[id] = bucket
		}
		reserved := destSlot{seq: t.seq, at: at}
		if ref.spec.spread {
			reserved.gap = t.spreadGap(ref.spec)
		}
		bucket.slots = append(bucket.slots, reserved)
		slot.ids = append(slot.ids, id)
		slot.specs = append(slot.specs, ref.spec)
	}
	return slot, true
}

// NotBefore moves a reservation to at when that is later than the time it holds, and
// returns it with the delay to match. A window counts the times sends reach the provider,
// not the times their places were taken, and the two differ when a send waits after its
// place is taken for the integration's own rate limit. The lane moves the place once the
// send's pace is known, so that the next place is counted from the send that will be made.
// A time that is not later changes nothing. The last step, as the email is handed to the
// provider, is Handoff.
func (t *DestinationThrottle) NotBefore(slot DestinationSlot, at time.Time) DestinationSlot {
	if len(slot.ids) == 0 || !at.After(slot.at) {
		return slot
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	for _, id := range slot.ids {
		bucket, ok := t.buckets[id]
		if !ok {
			continue
		}
		for i := range bucket.slots {
			if bucket.slots[i].seq != slot.seq {
				continue
			}
			bucket.slots[i].at = at
			bucket.settle(i)
			break
		}
	}

	slot.at = at
	slot.Delay = at.Sub(t.now())
	if slot.Delay < 0 {
		slot.Delay = 0
	}
	return slot
}

// Handoff is the last step before an email is handed to the provider: it records the send as
// made now, in every bucket of its place, and reports true; or, when a send made since its
// place was taken leaves it too soon after, it waits as long as that takes, and asks again.
// It reports false when ctx ended while it waited, and nothing was recorded.
//
// The places of a bucket are taken in order, but the emails are not handed over in it: the
// worker of an earlier place can be held up on the way (a slow database) until after the
// emails of the places taken behind it have gone. A window and a gap are about the times
// emails reach the provider, so the send that comes late is held to them against the sends
// that really went, not against the plan it was made under.
func (t *DestinationThrottle) Handoff(ctx context.Context, slot DestinationSlot) bool {
	if len(slot.ids) == 0 {
		return true
	}
	for {
		wait, done := t.tryHandoff(slot)
		if done {
			return true
		}
		if !t.sleep(ctx, wait) {
			return false
		}
	}
}

// tryHandoff records the send when the buckets allow it now, and otherwise says how long to
// wait for them to.
func (t *DestinationThrottle) tryHandoff(slot DestinationSlot) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	earliest := now
	for i, id := range slot.ids {
		bucket, ok := t.buckets[id]
		if !ok {
			continue
		}
		if at := bucket.earliestAfterSent(slot.specs[i], slot.seq); at.After(earliest) {
			earliest = at
		}
	}
	if earliest.After(now) {
		return earliest.Sub(now), false
	}
	for _, id := range slot.ids {
		if bucket, ok := t.buckets[id]; ok {
			bucket.markSent(slot.seq, now)
		}
	}
	return 0, true
}

// Cancel gives a reservation back, for a send that was not made: the place is free for
// the next one.
func (t *DestinationThrottle) Cancel(slot DestinationSlot) {
	if len(slot.ids) == 0 {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	for _, id := range slot.ids {
		bucket, ok := t.buckets[id]
		if !ok {
			continue
		}
		for i, reserved := range bucket.slots {
			if reserved.seq == slot.seq {
				bucket.slots = append(bucket.slots[:i], bucket.slots[i+1:]...)
				break
			}
		}
		if len(bucket.slots) == 0 {
			delete(t.buckets, id)
		}
	}
}

// ReleaseClass gives back the places a reservation holds in one class's buckets (the domain's
// day and window of the class), and keeps the others: the send is no longer of that class (the
// last look found that the address has a good check or a delivery now) and its place in the
// class is free for the next one. It answers the reservation without them.
func (t *DestinationThrottle) ReleaseClass(slot DestinationSlot, class domain.ShareClass) DestinationSlot {
	if len(slot.ids) == 0 {
		return slot
	}
	suffix := "/" + string(class)
	t.mu.Lock()
	defer t.mu.Unlock()

	kept := DestinationSlot{Delay: slot.Delay, at: slot.at, seq: slot.seq}
	for i, id := range slot.ids {
		isClass := (strings.HasPrefix(id.key, senderDomainClassPrefix) || strings.HasPrefix(id.key, senderDomainClassWindowPrefix)) &&
			strings.HasSuffix(id.key, suffix)
		if !isClass {
			kept.ids = append(kept.ids, id)
			kept.specs = append(kept.specs, slot.specs[i])
			continue
		}
		bucket, ok := t.buckets[id]
		if !ok {
			continue
		}
		for j, reserved := range bucket.slots {
			if reserved.seq == slot.seq {
				bucket.slots = append(bucket.slots[:j], bucket.slots[j+1:]...)
				break
			}
		}
		if len(bucket.slots) == 0 {
			delete(t.buckets, id)
		}
	}
	return kept
}

// Blocked reports the groups that cannot take a send by deadline, and whether that is
// every group. The lane leaves the rows of those groups out of its fetch, so that a
// full window of one group never holds up the others behind it in the queue. A full
// sender domain is not a blocked group — which rows it holds back is known only row by
// row — so its rows are simply left unreserved for a later round.
func (t *DestinationThrottle) Blocked(integrationID string, policy *destinationPolicy, deadline time.Time) (blocked []domain.DestinationGroup, all bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	for _, group := range domain.DestinationGroups {
		chain := policy.fetchChain(group)
		if len(chain) == 0 {
			continue
		}
		if t.earliestOfChainLocked(integrationID, integrationID, chain, now).After(deadline) {
			blocked = append(blocked, group)
		}
	}
	return blocked, len(blocked) == len(domain.DestinationGroups)
}

// DomainSeeded reports whether the domain's bucket was already started from the sends made
// before this process began.
func (t *DestinationThrottle) DomainSeeded(domainScope, name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.seeded[destBucketID{domainScope, senderDomainBucketPrefix + name}]
	return ok
}

// SeedDomain starts a sender domain's day from the sends it had made before this process
// began, read from the record of what was sent (message_history): the throttle keeps its
// history in memory, and a daily cap would otherwise give a domain a second day at every
// restart. It does so once for each domain; later calls change nothing. The times are the
// sends' own, so the window slides as it would have had the process never stopped.
func (t *DestinationThrottle) SeedDomain(domainScope, name string, sentAt []time.Time) {
	id := destBucketID{domainScope, senderDomainBucketPrefix + name}

	t.mu.Lock()
	defer t.mu.Unlock()
	if _, done := t.seeded[id]; done {
		return
	}
	t.seeded[id] = struct{}{}
	t.seedSlotsLocked(id, sentAt)
	// The pace inside the day as well: a restart must not give the domain the quarter of an
	// hour it has already used a second time.
	t.seedSlotsLocked(destBucketID{domainScope, senderDomainWindowPrefix + name}, t.ofThisWindow(sentAt))
}

// ofThisWindow are the sends young enough to count in a warming domain's pacing window.
func (t *DestinationThrottle) ofThisWindow(sentAt []time.Time) []time.Time {
	from := t.now().Add(-domain.SenderWarmupWindow)
	var recent []time.Time
	for _, at := range sentAt {
		if at.After(from) {
			recent = append(recent, at)
		}
	}
	return recent
}

// seedSlotsLocked fills a bucket from the sends made before this process began, or leaves
// it absent when there were none. The times are the sends' own, so the window slides as it
// would have had the process never stopped. Callers hold the mutex.
func (t *DestinationThrottle) seedSlotsLocked(id destBucketID, sentAt []time.Time) {
	if len(sentAt) == 0 {
		return
	}

	bucket := t.buckets[id]
	if bucket == nil {
		bucket = &destBucket{}
		t.buckets[id] = bucket
	}
	for _, at := range sentAt {
		t.seq++
		bucket.slots = append(bucket.slots, destSlot{seq: t.seq, at: at, sent: true})
	}
	sort.SliceStable(bucket.slots, func(i, j int) bool { return bucket.slots[i].at.Before(bucket.slots[j].at) })
}

// SeedDomainClasses starts a warming domain's pairs' days from the sends the domain already
// made, per class: a pair's share of the day is spent by the sends its class already took,
// and a restart must not give the class a second share. Once for each of the classes
// given, marked even for the ones the domain sent nothing in, so their pair starts empty
// rather than unread. The times are the sends' own, in the class each belongs to.
func (t *DestinationThrottle) SeedDomainClasses(domainScope, name string, classes []domain.ShareClass, sends map[domain.ShareClass][]time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, class := range classes {
		id := destBucketID{domainScope, classDayKey(name, class)}
		if _, done := t.seeded[id]; done {
			continue
		}
		t.seeded[id] = struct{}{}
		t.seedSlotsLocked(id, sends[class])
		t.seedSlotsLocked(destBucketID{domainScope, classWindowKey(name, class)}, t.ofThisWindow(sends[class]))
	}
}

// ClassSeeded reports whether the (domain, class) pair's day was already started from the
// sends made before this process began.
func (t *DestinationThrottle) ClassSeeded(domainScope, name string, class domain.ShareClass) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	_, ok := t.seeded[destBucketID{domainScope, classDayKey(name, class)}]
	return ok
}

// BlockedDomains reports the capped sender domains of the workspace that cannot take a
// send by deadline: their day is spent (or their cap is zero). The lane leaves their rows
// out of its fetch, as it does the rows of a blocked group, because their rows are the
// oldest in the queue and never go: left in, they fill the batch ahead of every other
// domain's and hold those back for as long as the day lasts.
func (t *DestinationThrottle) BlockedDomains(domainScope string, policy *destinationPolicy, deadline time.Time) []string {
	if len(policy.domains) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	var blocked []string
	for name, spec := range policy.domains {
		id := destBucketID{domainScope, senderDomainBucketPrefix + name}
		if t.earliestLocked(id, spec, now).After(deadline) {
			blocked = append(blocked, name)
			continue
		}
		// A warming domain whose pacing window has no place left is left out of the fetch the
		// same way: its rows would fill the batch and none could go before the window moves.
		if window, ok := policy.warming[name]; ok {
			if t.earliestLocked(destBucketID{domainScope, senderDomainWindowPrefix + name}, window, now).After(deadline) {
				blocked = append(blocked, name)
			}
		}
	}
	sort.Strings(blocked)
	return blocked
}

// BlockedClassPairs reports the (sender domain, class) pairs of the workspace's warming
// domains that cannot take a send by deadline: the pair's share of the domain's day, or of
// its pacing window, is spent. The lane leaves their rows out of its fetch as pairs -
// never the class of every domain, never the whole domain - because a full pair's rows are
// the oldest of the queue's for that class and, left in, they would fill each batch ahead
// of the rows that may go. The classes there are today are the destination groups.
func (t *DestinationThrottle) BlockedClassPairs(domainScope string, policy *destinationPolicy, deadline time.Time) []domain.FullClassPair {
	if len(policy.warming) == 0 && len(policy.unchecked) == 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	names := make([]string, 0, len(policy.warming))
	for name := range policy.warming {
		names = append(names, name)
	}
	sort.Strings(names)
	var blocked []domain.FullClassPair
	for _, name := range names {
		for _, group := range domain.DestinationGroups {
			class := domain.ShareClassOf(group)
			day, window, limited, _ := policy.classSpecs(name, class)
			if !limited {
				continue
			}
			chain := []bucketRef{
				{key: classWindowKey(name, class), spec: window},
				{key: classDayKey(name, class), spec: day},
			}
			if t.earliestOfChainLocked("", domainScope, chain, now).After(deadline) {
				blocked = append(blocked, domain.FullClassPair{Domain: name, Class: class})
			}
		}
	}
	// The unchecked class of every domain, warming or not: its share of the day, or of the
	// domain's window, is spent.
	unchecked := make([]string, 0, len(policy.unchecked))
	for name := range policy.unchecked {
		unchecked = append(unchecked, name)
	}
	sort.Strings(unchecked)
	for _, name := range unchecked {
		refs := policy.uncheckedRefs(name)
		if len(refs) > 0 && t.earliestOfChainLocked("", domainScope, refs, now).After(deadline) {
			blocked = append(blocked, domain.FullClassPair{Domain: name, Class: domain.ShareClassUncheckedFirst})
		}
	}
	return blocked
}

// DomainSentToday counts the sends a sender domain's day holds as made: the places in its
// bucket that reached the provider within the cap window. It is the number the queue
// worker asks the one eligibility question of (domain.CheckSenderEligibility) — how many
// the domain sent today — read from the same bucket that enforces the cap, so no second
// count of the domain's sends is ever made. A place that is only reserved is not a send:
// the row that holds the place is the one being asked about, and it has not gone.
func (t *DestinationThrottle) DomainSentToday(domainScope, name string) int {
	t.mu.Lock()
	defer t.mu.Unlock()

	bucket, ok := t.buckets[destBucketID{domainScope, senderDomainBucketPrefix + name}]
	if !ok {
		return 0
	}
	cutoff := t.now().Add(-domainDayWindow)
	sent := 0
	for _, slot := range bucket.slots {
		if slot.sent && slot.at.After(cutoff) {
			sent++
		}
	}
	return sent
}

// RefusedBy tells which limit a send that Reserve refused ran into: the group's chain (the
// integration's total and the group's own) with no place left by the deadline, the sender
// domain's day, or the (domain, class) pair's share of it. Any of them can be, and none is when
// the send would be taken. The lane leaves out of its next fetch what the answer names:
// the group, the domain, or only the pair.
func (t *DestinationThrottle) RefusedBy(integrationID, domainScope string, policy *destinationPolicy, group domain.DestinationGroup, senderDomain string, deadline time.Time) (groupFull, domainFull, classFull bool) {
	groupFull, domainFull, classFull, _ = t.RefusedByFor(integrationID, domainScope, policy, group, senderDomain, false, deadline)
	return groupFull, domainFull, classFull
}

// RefusedByFor is RefusedBy for a send that is, or is not, a first email to somebody without a
// good check (unchecked): uncheckedFull says the domain's share of that class is what is full,
// of the day or of its window, so that the lane leaves out that pair only.
func (t *DestinationThrottle) RefusedByFor(integrationID, domainScope string, policy *destinationPolicy, group domain.DestinationGroup, senderDomain string, unchecked bool, deadline time.Time) (groupFull, domainFull, classFull, uncheckedFull bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	_, warming := policy.warming[senderDomain]
	warming = warming && senderDomain != ""
	if warming {
		// A warming domain's group chain is a slowdown, if one is in force.
		if spec, slowed := policy.slowdownGroups[group]; slowed {
			slowChain := []bucketRef{{key: string(group), spec: spec}}
			groupFull = t.earliestOfChainLocked(integrationID, domainScope, slowChain, now).After(deadline)
		}
	} else if chain := policy.chain(group, ""); len(chain) > 0 {
		groupFull = t.earliestOfChainLocked(integrationID, domainScope, chain, now).After(deadline)
	}
	if spec, ok := policy.domains[senderDomain]; ok && senderDomain != "" {
		id := destBucketID{domainScope, senderDomainBucketPrefix + senderDomain}
		domainFull = t.earliestLocked(id, spec, now).After(deadline)
	}
	if window, ok := policy.warming[senderDomain]; ok && senderDomain != "" {
		id := destBucketID{domainScope, senderDomainWindowPrefix + senderDomain}
		domainFull = domainFull || t.earliestLocked(id, window, now).After(deadline)
	}
	// The pair: the share of this domain's day and window for the send's class (its
	// group), full only in its own buckets - the lane then leaves out the pair's rows,
	// never the class's of every domain and never the whole domain's.
	class := domain.ShareClassOf(group)
	if day, classWindow, limited, _ := policy.classSpecs(senderDomain, class); limited {
		chain := []bucketRef{
			{key: classWindowKey(senderDomain, class), spec: classWindow},
			{key: classDayKey(senderDomain, class), spec: day},
		}
		classFull = t.earliestOfChainLocked(integrationID, domainScope, chain, now).After(deadline)
	}
	if unchecked {
		if refs := policy.uncheckedRefs(senderDomain); len(refs) > 0 {
			uncheckedFull = t.earliestOfChainLocked(integrationID, domainScope, refs, now).After(deadline)
		}
	}
	return groupFull, domainFull, classFull, uncheckedFull
}

// Sweep forgets the buckets with nothing left that any window can count. A bucket is emptied
// when its integration is asked for a place, which an integration that was deleted, or whose
// throttle was switched off, never is again: left alone they would stay in memory for as long
// as the process runs. They go once their last send is older than the longest window an
// integration can have, which is as soon as nothing about them can matter, whatever window
// the integration has by then.
//
// A sender domain's bucket takes its seeded marker with it: the marker says the bucket was
// started from the sends of before the process, and a bucket that is gone has nothing of them
// left. Left behind, the markers of the domains that were removed from the workspace would stay
// as long as the process runs, as the buckets would. A domain that is still capped is started
// again from the day behind it on the next round, which finds nothing the bucket did not hold:
// every send of the last day this process made was in the bucket until this moment.
func (t *DestinationThrottle) Sweep() {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	for id, bucket := range t.buckets {
		n := len(bucket.slots)
		if n == 0 || !bucket.slots[n-1].at.Add(t.retention(id)).After(now) {
			delete(t.buckets, id)
			delete(t.seeded, id)
		}
	}
}
