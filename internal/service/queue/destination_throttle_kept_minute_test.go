package queue

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The limiter keeps a send of a sender domain's day for 24 hours and one minute, and counts the 24 hours and not a second more. The minute is kept for
// the comparison's reading of the sends that have just left the day; nothing the limiter answers may change by it. These tests are the proof: the edge,
// and a long run of random sequences against a limiter that keeps the old 24 hours.

const keptMinuteWS = "ws-1"

// keptMinuteWorld is two limiters on one clock that stands still until the test moves it: the one that keeps the minute, and the one that keeps what it
// kept before (dayKeep).
type keptMinuteWorld struct {
	now      time.Time
	new, old *DestinationThrottle
	policy   *destinationPolicy
}

func newKeptMinuteWorld(limit int, warming bool) *keptMinuteWorld {
	w := &keptMinuteWorld{now: time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)}
	w.new, w.old = NewDestinationThrottle(), NewDestinationThrottle()
	for _, t := range []*DestinationThrottle{w.new, w.old} {
		t.now = func() time.Time { return w.now }
		t.jitter = func() float64 { return 0.5 }
	}
	w.old.dayKeep = domain.SenderDomainCapWindow
	provider := domain.EmailProvider{Kind: domain.EmailProviderKindSMTP}
	caps := map[string]int{"a.example.com": limit, "b.example.com": limit + 2}
	w.policy = destinationPolicyFor(&provider, 60000, caps, w.now)
	if warming {
		w.policy.warm("a.example.com", limit, 96)
		w.policy.providerShare("a.example.com", map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 30})
	}
	w.policy.uncheckedShare("a.example.com", 50, false)
	w.policy.uncheckedShare("b.example.com", 50, false)
	return w
}

func (w *keptMinuteWorld) both(do func(t *DestinationThrottle)) {
	do(w.new)
	do(w.old)
}

// seed starts a domain's day in both limiters from sends at the moments given, as the worker's first read of the domain does.
func (w *keptMinuteWorld) seed(name string, ago ...time.Duration) {
	var sends []time.Time
	byClass := map[domain.ShareClass][]time.Time{domain.ShareClassUncheckedFirst: nil}
	for i, d := range ago {
		at := w.now.Add(-d)
		sends = append(sends, at)
		class := domain.ShareClassOf(domain.DestinationGroups[i%len(domain.DestinationGroups)])
		byClass[class] = append(byClass[class], at)
	}
	w.both(func(t *DestinationThrottle) {
		t.SeedDomain(keptMinuteWS, name, sends)
		t.SeedDomainClasses(keptMinuteWS, name, shareClasses, byClass)
	})
}

// answers is everything the limiter says about the day of the two sender domains right now: what it would give, what refuses, what is blocked, what is
// counted, and what the comparison's copy says. Reading it trims the buckets, as the round's own reads do.
func (w *keptMinuteWorld) answers(t *DestinationThrottle) []string {
	var out []string
	say := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	deadline := w.now.Add(2 * time.Second)
	scope := keptMinuteWS + "/intg-1"
	for _, name := range []string{"a.example.com", "b.example.com"} {
		say("sent today %s: %d", name, t.DomainSentToday(keptMinuteWS, name))
		for _, group := range domain.DestinationGroups {
			for _, unchecked := range []bool{false, true} {
				g, d, c, u := t.RefusedByFor(scope, keptMinuteWS, w.policy, group, name, unchecked, deadline)
				say("refused %s %s %v: %v %v %v %v", name, group, unchecked, g, d, c, u)
				t.mu.Lock()
				at := t.earliestOfChainLocked(scope, keptMinuteWS, w.policy.chainFor(group, name, unchecked), w.now)
				t.mu.Unlock()
				say("earliest %s %s %v: %v", name, group, unchecked, at.Sub(w.now))
			}
		}
	}
	say("blocked domains: %v", t.BlockedDomains(keptMinuteWS, w.policy, deadline))
	say("blocked pairs: %v", t.BlockedClassPairs(keptMinuteWS, w.policy, deadline))
	groups, all := t.Blocked(scope, w.policy, deadline)
	say("blocked groups: %v %v", groups, all)
	view := t.viewOf(keptMinuteWS, []string{"intg-1"})
	for _, name := range []string{"a.example.com", "b.example.com"} {
		spec := w.policy.domains[name]
		block := view.blockOf(scope, keptMinuteWS, []bucketRef{{key: senderDomainBucketPrefix + name, spec: spec}}, deadline)
		say("block of the day of %s: %+v", name, block)
		view.mu.Lock()
		held := view.holdsLimitUntilLocked(destBucketID{keptMinuteWS, senderDomainBucketPrefix + name}, spec, w.now, deadline)
		view.mu.Unlock()
		say("holds its limit until %s: %v", name, held)
	}
	return out
}

func (w *keptMinuteWorld) sameAnswers(t *testing.T, step string) bool {
	t.Helper()
	got, was := w.answers(w.new), w.answers(w.old)
	return assert.Equal(t, was, got, step)
}

// slotsOf are the places a sender domain's day bucket holds in a limiter.
func slotsOf(t *DestinationThrottle, name string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if bucket, ok := t.buckets[destBucketID{keptMinuteWS, senderDomainBucketPrefix + name}]; ok {
		return len(bucket.slots)
	}
	return 0
}

func TestKeptMinute_ASendThatLeftTheDayHalfAMinuteAgoIsKeptAndNotCounted(t *testing.T) {
	const limit = 5
	for _, warming := range []bool{false, true} {
		for _, full := range []bool{false, true} {
			t.Run(fmt.Sprintf("warming %v, day full %v", warming, full), func(t *testing.T) {
				w := newKeptMinuteWorld(limit, warming)
				real := limit - 1
				if full {
					real = limit
				}
				ago := []time.Duration{domain.SenderDomainCapWindow + 30*time.Second} // the send that left the day half a minute ago
				for i := 0; i < real; i++ {
					ago = append(ago, time.Duration(i+1)*time.Hour)
				}
				w.seed("a.example.com", ago...)
				w.seed("b.example.com")

				w.sameAnswers(t, "at the edge")
				assert.Equal(t, real+1, slotsOf(w.new, "a.example.com"), "the send is kept")
				assert.Equal(t, real, slotsOf(w.old, "a.example.com"), "the old retention dropped it")
				assert.Equal(t, real, w.new.DomainSentToday(keptMinuteWS, "a.example.com"), "the count is of the 24 hours, and the send is not in it")

				deadline := w.now.Add(2 * time.Second)
				_, spent, _, _ := w.new.RefusedByFor(keptMinuteWS+"/intg-1", keptMinuteWS, w.policy, domain.DestinationGroupOther, "a.example.com", false, deadline)
				assert.Equal(t, full, spent, "the day is full when its places are, and not by a send that left it")
				assert.Equal(t, full, len(w.new.BlockedDomains(keptMinuteWS, w.policy, deadline)) > 0)
				view := w.new.viewOf(keptMinuteWS, []string{"intg-1"})
				spec := w.policy.domains["a.example.com"]
				view.mu.Lock()
				held := view.holdsLimitUntilLocked(destBucketID{keptMinuteWS, senderDomainBucketPrefix + "a.example.com"}, spec, w.now, deadline)
				view.mu.Unlock()
				assert.False(t, held, "no oldest counting send of the 24 hours leaves inside two seconds: the kept one is not a counting send")

				// A minute and a half later the kept send is dropped by a read, as the old retention does at once.
				w.now = w.now.Add(90 * time.Second)
				w.sameAnswers(t, "a minute and a half on")
				assert.Equal(t, slotsOf(w.old, "a.example.com"), slotsOf(w.new, "a.example.com"))
			})
		}
	}
}

// 2,000 random sequences of places taken, handed over and given back, limits, seeds and moments of time, around the edge of the day in particular: after
// every step the limiter that keeps the minute answers what the one that keeps the old 24 hours answers.
func TestKeptMinute_TheAnswersAreTheSameAsWithTheOldRetention(t *testing.T) {
	jumps := []time.Duration{0, time.Second, 29 * time.Second, 30 * time.Second, 59 * time.Second, 61 * time.Second, 5 * time.Minute, time.Hour, 23*time.Hour + 59*time.Minute,
		domain.SenderDomainCapWindow - time.Second, domain.SenderDomainCapWindow, domain.SenderDomainCapWindow + time.Second, domain.SenderDomainCapWindow + 30*time.Second,
		domain.SenderDomainCapWindow + 59*time.Second, domain.SenderDomainCapWindow + 61*time.Second}
	names := []string{"a.example.com", "b.example.com"}
	var checked, kept int
	for sequence := 0; sequence < 2000; sequence++ {
		rng := rand.New(rand.NewSource(int64(sequence)))
		limit := 1 + rng.Intn(7)
		w := newKeptMinuteWorld(limit, rng.Intn(2) == 0)
		// The places taken in both limiters, as the worker holds them: a place is handed over or given back within seconds of being taken, and
		// never a day later. One that is left behind stays in the buckets, planned, for ever.
		type pair struct {
			new, old DestinationSlot
			at       time.Time
		}
		var taken []pair
		describe := func(step int, what string) string {
			return fmt.Sprintf("sequence %d step %d (%s)", sequence, step, what)
		}
		for _, name := range names {
			var ago []time.Duration
			for i, n := 0, rng.Intn(limit+3); i < n; i++ {
				ago = append(ago, time.Duration(rng.Int63n(int64(26*time.Hour))))
			}
			w.seed(name, ago...)
		}
		for step := 0; step < 25; step++ {
			what := ""
			op := rng.Intn(8)
			switch op {
			case 0, 1:
				w.now = w.now.Add(jumps[rng.Intn(len(jumps))])
				what = "time"
			case 2, 3, 4:
				name := names[rng.Intn(len(names))]
				group := domain.DestinationGroups[rng.Intn(len(domain.DestinationGroups))]
				unchecked := rng.Intn(3) == 0
				deadline := w.now.Add(2 * time.Second)
				scope := keptMinuteWS + "/intg-1"
				a, okA := w.new.ReserveFor(scope, keptMinuteWS, w.policy, group, name, unchecked, deadline)
				b, okB := w.old.ReserveFor(scope, keptMinuteWS, w.policy, group, name, unchecked, deadline)
				what = fmt.Sprintf("reserve %s %s %v", name, group, unchecked)
				require.Equal(t, okB, okA, describe(step, what))
				require.Equal(t, b.Delay, a.Delay, describe(step, what))
				if okA && len(a.ids) > 0 {
					require.Equal(t, b.at, a.at, describe(step, what))
					taken = append(taken, pair{new: a, old: b, at: w.now})
				}
			case 5, 6:
				// Only the places taken in the last ten minutes are still held by anybody.
				held := taken[:0:0]
				for _, p := range taken {
					if w.now.Sub(p.at) <= 10*time.Minute {
						held = append(held, p)
					}
				}
				taken = held
				if len(taken) == 0 {
					break
				}
				i := rng.Intn(len(taken))
				if op == 5 {
					what = "hand over"
					waitA, doneA := w.new.tryHandoff(taken[i].new)
					waitB, doneB := w.old.tryHandoff(taken[i].old)
					require.Equal(t, doneB, doneA, describe(step, what))
					require.Equal(t, waitB, waitA, describe(step, what))
				} else {
					what = "give back"
					w.new.Cancel(taken[i].new)
					w.old.Cancel(taken[i].old)
					taken = append(taken[:i], taken[i+1:]...)
				}
			case 7:
				what = "sweep"
				w.new.Sweep()
				w.old.Sweep()
				// A domain whose day was swept is started again by the worker from the sends of the last 24 hours, which the sweep proved there are none of.
				for _, name := range names {
					w.both(func(t *DestinationThrottle) {
						if !t.DomainSeeded(keptMinuteWS, name) {
							t.SeedDomain(keptMinuteWS, name, nil)
						}
					})
				}
			}
			checked++
			if !w.sameAnswers(t, describe(step, what)) {
				t.FailNow()
			}
			if slotsOf(w.new, "a.example.com") > slotsOf(w.old, "a.example.com") {
				kept++
			}
		}
	}
	t.Logf("%d steps compared; at %d of them the limiter that keeps the minute held a send the other had dropped", checked, kept)
	assert.Positive(t, kept, "the sequences reach the edge: the kept minute is there to be tested")
}

// The one difference there is, and it is in a state nobody reaches: a place that is handed over a day and half a minute after it was taken. The old
// retention has dropped the place by then and the send leaves no mark in the day; the kept minute still holds it and counts the send. The worker hands a
// place over within seconds of taking it, so the sequences above never do it.
func TestKeptMinute_APlaceHandedOverADayAfterItWasTakenIsTheOneDifference(t *testing.T) {
	w := newKeptMinuteWorld(5, false)
	w.seed("a.example.com")
	w.seed("b.example.com")
	scope := keptMinuteWS + "/intg-1"
	deadline := w.now.Add(2 * time.Second)
	a, okA := w.new.ReserveFor(scope, keptMinuteWS, w.policy, domain.DestinationGroupOther, "a.example.com", false, deadline)
	b, okB := w.old.ReserveFor(scope, keptMinuteWS, w.policy, domain.DestinationGroupOther, "a.example.com", false, deadline)
	require.True(t, okA && okB)
	w.now = w.now.Add(domain.SenderDomainCapWindow + 30*time.Second)
	w.new.BlockedDomains(keptMinuteWS, w.policy, w.now) // a round's read trims the day bucket
	w.old.BlockedDomains(keptMinuteWS, w.policy, w.now)
	_, doneA := w.new.tryHandoff(a)
	_, doneB := w.old.tryHandoff(b)
	require.True(t, doneA && doneB)
	assert.Equal(t, 1, w.new.DomainSentToday(keptMinuteWS, "a.example.com"), "the kept minute still holds the place, and the send is counted")
	assert.Equal(t, 0, w.old.DomainSentToday(keptMinuteWS, "a.example.com"), "the old retention had dropped the place: the send leaves no mark")
}
