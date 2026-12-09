package queue

import (
	"math/rand/v2"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// totalBucketKey names the bucket an integration's sends share when its throttle is not
// per destination. A group's bucket is named by the group.
const totalBucketKey = "*"

// retainedHistory is how long the sends of a bucket are kept: the longest window an
// integration can be given. The window can be raised at any time, and the sends of the whole
// new window count the moment it is, so a send is not forgotten when the window it was made
// under is over, only when no window can have it any more.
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

// destinationPolicy is what an integration asks of its sends right now: the buckets they
// draw from, derived from its throttle settings and its slowdowns in force. A send to a
// group draws from the integration's total bucket, if it has one, and from the group's
// own, if it has one, and waits for the later of the two.
type destinationPolicy struct {
	total  *bucketSpec
	groups map[domain.DestinationGroup]bucketSpec
}

// destinationPolicyFor derives the policy of an email provider at now. It returns nil when
// nothing limits the integration beyond its rate limit, which is what an integration
// without a throttle and without a slowdown in force always gets: the worker then does not
// touch the throttle at all.
//
// An enabled throttle gives every group its own bucket (per destination) or one shared
// bucket (total). A slowdown lowers the limit of its group to ceil(limit * factor): in
// per-destination mode that is the group's own bucket; in total mode the slowed group gets
// a bucket of its own on top of the shared one, so the slowdown only ever holds sends back.
// With no throttle enabled, a slowdown scales the integration's rate per minute and
// limits the group to that per minute.
//
// A throttle that fails validation is ignored rather than guessed at: it cannot be saved
// that way, so one stored like that has been edited around the API.
func destinationPolicyFor(provider *domain.EmailProvider, ratePerMinute int, now time.Time) *destinationPolicy {
	throttle := provider.Throttle
	enabled := throttle != nil && throttle.Enabled && throttle.Validate() == nil
	slowdowns := domain.ActiveDestinationSlowdowns(provider.DestinationSlowdowns, now)
	if !enabled && len(slowdowns) == 0 {
		return nil
	}

	policy := &destinationPolicy{groups: map[domain.DestinationGroup]bucketSpec{}}
	if enabled {
		base := bucketSpec{limit: throttle.MaxPerWindow, window: throttle.Window(), spread: throttle.SpreadRandomly}
		if throttle.PerDestination {
			for _, group := range domain.DestinationGroups {
				policy.groups[group] = base
			}
		} else {
			total := base
			policy.total = &total
		}
		for _, slowdown := range slowdowns {
			spec := base
			spec.limit = slowdown.ScaledLimit(base.limit)
			policy.groups[slowdown.Group] = spec
		}
		return policy
	}

	for _, slowdown := range slowdowns {
		policy.groups[slowdown.Group] = bucketSpec{limit: slowdown.ScaledLimit(ratePerMinute), window: time.Minute}
	}
	return policy
}

// chain lists the buckets a send to the group draws from.
func (p *destinationPolicy) chain(group domain.DestinationGroup) []bucketRef {
	var refs []bucketRef
	if p.total != nil {
		refs = append(refs, bucketRef{key: totalBucketKey, spec: *p.total})
	}
	if spec, ok := p.groups[group]; ok {
		refs = append(refs, bucketRef{key: string(group), spec: spec})
	}
	return refs
}

// destSlot is one send reserved in a bucket: when it goes, and when the next one may follow
// it in a bucket that spreads its sends.
type destSlot struct {
	seq    uint64
	at     time.Time
	nextAt time.Time
}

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

// DestinationSlot is a send's reservation in the buckets it draws from. Delay is how long
// to wait for it to fall due. The zero value reserves nothing.
type DestinationSlot struct {
	Delay time.Duration
	at    time.Time
	seq   uint64
	ids   []destBucketID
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

	// now and jitter are fixed at construction; tests replace them.
	now    func() time.Time
	jitter func() float64
}

// NewDestinationThrottle creates a DestinationThrottle.
func NewDestinationThrottle() *DestinationThrottle {
	return &DestinationThrottle{
		buckets: make(map[destBucketID]*destBucket),
		now:     time.Now,
		jitter:  rand.Float64,
	}
}

// earliestLocked is the first time a send may go in the bucket. Callers hold the mutex.
func (t *DestinationThrottle) earliestLocked(id destBucketID, spec bucketSpec, now time.Time) time.Time {
	bucket, ok := t.buckets[id]
	if !ok {
		return now
	}

	// A send older than every window an integration can have cannot be inside one that ends
	// now or later.
	cutoff := now.Add(-retainedHistory)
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
	if spec.spread && last.nextAt.After(earliest) {
		earliest = last.nextAt
	}
	return earliest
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

// earliestOfChainLocked is the first time a send to the group may go.
func (t *DestinationThrottle) earliestOfChainLocked(integrationID string, chain []bucketRef, now time.Time) time.Time {
	earliest := now
	for _, ref := range chain {
		if at := t.earliestLocked(destBucketID{integrationID, ref.key}, ref.spec, now); at.After(earliest) {
			earliest = at
		}
	}
	return earliest
}

// Reserve takes the next place for a send to the group, if it falls due by deadline. The
// slot is returned with how long to wait for it; a place due after the deadline is not
// taken and the caller leaves the send for a later round.
func (t *DestinationThrottle) Reserve(integrationID string, policy *destinationPolicy, group domain.DestinationGroup, deadline time.Time) (DestinationSlot, bool) {
	chain := policy.chain(group)
	if len(chain) == 0 {
		return DestinationSlot{}, true
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	at := t.earliestOfChainLocked(integrationID, chain, now)
	if at.After(deadline) {
		return DestinationSlot{}, false
	}

	t.seq++
	slot := DestinationSlot{Delay: at.Sub(now), at: at, seq: t.seq}
	for _, ref := range chain {
		id := destBucketID{integrationID, ref.key}
		bucket := t.buckets[id]
		if bucket == nil {
			bucket = &destBucket{}
			t.buckets[id] = bucket
		}
		reserved := destSlot{seq: t.seq, at: at}
		if ref.spec.spread {
			reserved.nextAt = at.Add(t.spreadGap(ref.spec))
		}
		bucket.slots = append(bucket.slots, reserved)
		slot.ids = append(slot.ids, id)
	}
	return slot, true
}

// NotBefore moves a reservation to at when that is later than the time it holds, and
// returns it with the delay to match. A window counts the times sends reach the provider,
// not the times their places were taken, and the two differ when a send waits after its
// place is taken: for the integration's own rate limit, or for the time its worker needs to
// get to the provider. The lane moves the place once the send's pace is known, and again as
// the email is handed over, so that the next place is counted from the send that was made.
// A time that is not later changes nothing.
func (t *DestinationThrottle) NotBefore(slot DestinationSlot, at time.Time) DestinationSlot {
	if len(slot.ids) == 0 || !at.After(slot.at) {
		return slot
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	shift := at.Sub(slot.at)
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
			if !bucket.slots[i].nextAt.IsZero() {
				bucket.slots[i].nextAt = bucket.slots[i].nextAt.Add(shift)
			}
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

// Blocked reports the groups that cannot take a send by deadline, and whether that is
// every group. The lane leaves the rows of those groups out of its fetch, so that a
// full window of one group never holds up the others behind it in the queue.
func (t *DestinationThrottle) Blocked(integrationID string, policy *destinationPolicy, deadline time.Time) (blocked []domain.DestinationGroup, all bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	for _, group := range domain.DestinationGroups {
		chain := policy.chain(group)
		if len(chain) == 0 {
			continue
		}
		if t.earliestOfChainLocked(integrationID, chain, now).After(deadline) {
			blocked = append(blocked, group)
		}
	}
	return blocked, len(blocked) == len(domain.DestinationGroups)
}

// Sweep forgets the buckets with nothing left that any window can count. A bucket is emptied
// when its integration is asked for a place, which an integration that was deleted, or whose
// throttle was switched off, never is again: left alone they would stay in memory for as long
// as the process runs. They go once their last send is older than the longest window an
// integration can have, which is as soon as nothing about them can matter, whatever window
// the integration has by then.
func (t *DestinationThrottle) Sweep() {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	for id, bucket := range t.buckets {
		n := len(bucket.slots)
		if n == 0 || !bucket.slots[n-1].at.Add(retainedHistory).After(now) {
			delete(t.buckets, id)
		}
	}
}
