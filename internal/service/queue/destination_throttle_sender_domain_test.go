package queue

import (
	"context"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sender domain caps ride the same throttle the integration's own limits do: these
// tests hold a domain to its daily cap on the sliding window, beside whatever else the
// integration asks of its sends.

// domainPolicyOf is policyOf with domain caps, for a provider that may have no throttle
// of its own at all.
func domainPolicyOf(t *testing.T, provider *domain.EmailProvider, rate int, caps map[string]int, now time.Time) *destinationPolicy {
	t.Helper()
	policy := destinationPolicyFor(provider, rate, caps, now)
	require.NotNil(t, policy)
	return policy
}

func TestDestinationPolicyForSenderDomains(t *testing.T) {
	now := time.Now()
	caps := map[string]int{"mail.example.com": 480}

	t.Run("a capped domain draws from a bucket of its own, on top of the throttle's", func(t *testing.T) {
		policy := domainPolicyOf(t, providerWithThrottle(enabledThrottle(true, 5, 300, false)), 60, caps, now)
		require.Len(t, policy.chain(domain.DestinationGroupGmail, "mail.example.com"), 3,
			"the total, the group's own and the domain's")
		assert.Equal(t, bucketSpec{limit: 480, window: domain.SenderDomainCapWindow},
			policy.domains["mail.example.com"], "a day-long window, no spread of its own")
	})

	t.Run("a send of another domain, or of none, draws from no domain bucket", func(t *testing.T) {
		policy := domainPolicyOf(t, providerWithThrottle(enabledThrottle(true, 5, 300, false)), 60, caps, now)
		assert.Len(t, policy.chain(domain.DestinationGroupGmail, "other.example.net"), 2)
		assert.Len(t, policy.chain(domain.DestinationGroupGmail, ""), 2)
	})

	t.Run("caps alone make a policy, with no throttle and no slowdown", func(t *testing.T) {
		assert.Nil(t, destinationPolicyFor(&domain.EmailProvider{}, 60, nil, now))
		policy := domainPolicyOf(t, &domain.EmailProvider{}, 60, caps, now)
		assert.Nil(t, policy.total)
		assert.Empty(t, policy.groups)
		require.Len(t, policy.chain(domain.DestinationGroupGmail, "mail.example.com"), 1,
			"only the domain's bucket")
		assert.Empty(t, policy.chain(domain.DestinationGroupGmail, "other.example.net"))
	})
}

func TestDestinationThrottleSenderDomainCap(t *testing.T) {
	const (
		workspace    = "ws-1"
		intg         = "ws-1/intg-1"
		senderDomain = "mail.example.com"
	)
	th, clock := clockedThrottle(0)
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000, map[string]int{senderDomain: 2}, clock.Now())
	far := clock.Now().Add(domain.SenderDomainCapWindow)

	// The day holds two sends, to whichever groups they go.
	for _, address := range []string{"a@gmail.com", "b@outlook.com"} {
		group := domain.DestinationGroupOf(address)
		slot, ok := th.Reserve(intg, workspace, policy, group, senderDomain, far)
		require.True(t, ok, address)
		require.True(t, th.Handoff(context.Background(), slot))
	}

	// The third waits for the first of the two to leave the day.
	_, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, senderDomain, clock.Now().Add(time.Minute))
	assert.False(t, ok, "the day is full")

	clock.Advance(domain.SenderDomainCapWindow + time.Second)
	slot, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, senderDomain, far.Add(domain.SenderDomainCapWindow))
	assert.True(t, ok, "the first send has left the day")
	require.True(t, th.Handoff(context.Background(), slot))
}

func TestDestinationThrottleSenderDomainCapOfZeroNeverFrees(t *testing.T) {
	th, clock := clockedThrottle(0)
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000, map[string]int{"parked.example.com": 0}, clock.Now())

	for i := 0; i < 3; i++ {
		_, ok := th.Reserve("ws-1/intg-1", "ws-1", policy, domain.DestinationGroupOther, "parked.example.com",
			clock.Now().Add(domain.SenderDomainCapWindow*2))
		assert.False(t, ok, "a cap of zero leaves the domain's mail in the queue")
	}
}

// A domain's senders can sit on several integrations; its cap is one number for all of
// them, so its bucket is keyed by the workspace the sends leave from, not the integration.
func TestDestinationThrottleSenderDomainCapIsSharedByIntegrations(t *testing.T) {
	th, clock := clockedThrottle(0)
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000, map[string]int{"mail.example.com": 2}, clock.Now())
	far := clock.Now().Add(domain.SenderDomainCapWindow)

	slot, ok := th.Reserve("ws-1/intg-1", "ws-1", policy, domain.DestinationGroupGmail, "mail.example.com", far)
	require.True(t, ok)
	require.True(t, th.Handoff(context.Background(), slot))
	slot, ok = th.Reserve("ws-1/intg-2", "ws-1", policy, domain.DestinationGroupGmail, "mail.example.com", far)
	require.True(t, ok)
	require.True(t, th.Handoff(context.Background(), slot))

	_, ok = th.Reserve("ws-1/intg-2", "ws-1", policy, domain.DestinationGroupGmail, "mail.example.com", clock.Now().Add(time.Hour))
	assert.False(t, ok, "the second integration's send is the domain's third of the day")

	// Another workspace's senders on the same domain have a day of their own.
	_, ok = th.Reserve("ws-2/intg-1", "ws-2", policy, domain.DestinationGroupGmail, "mail.example.com", far)
	assert.True(t, ok)
}

// The integration's own limit stays the provider's hard limit beside the domain's: a send
// needs room in both, and the stricter one holds it.
func TestDestinationThrottleStricterLimitWins(t *testing.T) {
	th, clock := clockedThrottle(0)
	// The domain would take five a day; the integration's window holds two.
	policy := domainPolicyOf(t, providerWithThrottle(enabledThrottle(false, 2, 300, false)), 6000,
		map[string]int{"mail.example.com": 5}, clock.Now())
	far := clock.Now().Add(domain.SenderDomainCapWindow)

	for i := 0; i < 2; i++ {
		slot, ok := th.Reserve("ws-1/intg-1", "ws-1", policy, domain.DestinationGroupOther, "mail.example.com", far)
		require.True(t, ok)
		require.True(t, th.Handoff(context.Background(), slot))
	}
	_, ok := th.Reserve("ws-1/intg-1", "ws-1", policy, domain.DestinationGroupOther, "mail.example.com", clock.Now().Add(2*time.Second))
	assert.False(t, ok, "the integration's window is the stricter of the two within a round")
}

func TestEntrySenderDomain(t *testing.T) {
	provider := &domain.EmailProvider{Senders: []domain.EmailSender{
		domain.NewEmailSender("default@example.net", "Default"),
	}}
	named := domain.EmailSender{ID: "s2", Email: "news@MAIL.example.com", Name: "News"}
	provider.Senders = append(provider.Senders, named)

	entry := func(payload domain.EmailQueuePayload) *domain.EmailQueueEntry {
		return &domain.EmailQueueEntry{Payload: payload}
	}

	assert.Equal(t, "mail.example.org", entrySenderDomain(provider,
		entry(domain.EmailQueuePayload{FromAddress: "promo@mail.example.org"})),
		"the From address decides")
	assert.Equal(t, "mail.example.com", entrySenderDomain(provider,
		entry(domain.EmailQueuePayload{SenderID: "s2"})),
		"without a From, the sender the row names")
	assert.Equal(t, "example.net", entrySenderDomain(provider,
		entry(domain.EmailQueuePayload{})),
		"with neither, the provider's default sender")
	assert.Equal(t, "", entrySenderDomain(&domain.EmailProvider{},
		entry(domain.EmailQueuePayload{})),
		"a provider with no sender at all names no domain")
}

// A spent domain is known before a send is tried, so the lane can leave its rows out of the
// fetch; and a refused send says which limit it ran into.
func TestDestinationThrottleBlockedDomainsAndRefusals(t *testing.T) {
	const (
		workspace = "ws-1"
		intg      = "ws-1/intg-1"
	)
	th, clock := clockedThrottle(0)
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000,
		map[string]int{"spent.example.com": 1, "live.example.com": 5, "parked.example.com": 0}, clock.Now())
	round := clock.Now().Add(2 * time.Second)

	assert.Equal(t, []string{"parked.example.com"}, th.BlockedDomains(workspace, policy, round),
		"a cap of zero is spent from the start; the others have room")

	slot, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupGmail, "spent.example.com", round)
	require.True(t, ok)
	require.True(t, th.Handoff(context.Background(), slot))

	assert.Equal(t, []string{"parked.example.com", "spent.example.com"}, th.BlockedDomains(workspace, policy, round),
		"the day of the first is now full, in order")
	assert.Nil(t, th.BlockedDomains(workspace, &destinationPolicy{}, round), "a policy with no domain caps blocks none")
	assert.Equal(t, []string{"parked.example.com"}, th.BlockedDomains("ws-2", policy, round),
		"another workspace's day is its own")

	t.Run("a refusal names the domain when its day is what is full", func(t *testing.T) {
		_, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupGmail, "spent.example.com", round)
		require.False(t, ok)
		groupFull, domainFull, classFull := th.RefusedBy(intg, workspace, policy, domain.DestinationGroupGmail, "spent.example.com", round)
		assert.False(t, groupFull)
		assert.True(t, domainFull)
		assert.False(t, classFull, "the domain's day, not a pair, is what is full")
	})

	t.Run("a refusal names the group when the integration's window is what is full", func(t *testing.T) {
		th, clock := clockedThrottle(0)
		provider := providerWithThrottle(enabledThrottle(false, 1, 300, false))
		policy := domainPolicyOf(t, provider, 6000, map[string]int{"live.example.com": 5}, clock.Now())
		round := clock.Now().Add(2 * time.Second)
		slot, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, "live.example.com", round)
		require.True(t, ok)
		require.True(t, th.Handoff(context.Background(), slot))

		_, ok = th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, "live.example.com", round)
		require.False(t, ok)
		groupFull, domainFull, classFull := th.RefusedBy(intg, workspace, policy, domain.DestinationGroupOther, "live.example.com", round)
		assert.True(t, groupFull, "the window of one holds the second send")
		assert.False(t, domainFull, "the domain's day of five has room")
		assert.False(t, classFull, "no pair is what is full")
	})

	t.Run("a send that would be taken is refused by nothing", func(t *testing.T) {
		groupFull, domainFull, classFull := th.RefusedBy(intg, workspace, policy, domain.DestinationGroupGmail, "live.example.com", round)
		assert.False(t, groupFull)
		assert.False(t, domainFull)
		assert.False(t, classFull, "nothing is full: the send would be taken")
	})
}

// Day one: the migration seeds every domain at 480 a day, "today's effective per-domain pace"
// of the Kanga integration (5 an hour-quarter, 480 a day in all). For that setup the seeded cap
// binds nowhere: over two days of attempts every minute the throttle lets exactly as many
// sends through with the seeded rows as without them. The seed is the literal 480 here, not the
// constant the code seeds with: the day-one claim is about the number, and a change of the
// constant must fail it.
func TestSeededSenderDomainCapChangesNoPaceOfTheExistingSetup(t *testing.T) {
	const (
		workspace = "ws-1"
		intg      = "ws-1/intg-1"
		name      = "mail.example.com"
	)
	// The throttle of 10 Dec 2026: 5 per 15 minutes in all, with the group limits that add up
	// to more than that, which is what the total's cap of PR #34 holds to 480 a day.
	provider := &domain.EmailProvider{Throttle: throttleJSON(t, `{"enabled": true, "per_destination": true, "max_per_window": 5,
		"window_seconds": 900, "group_limits": {"gmail": 4, "microsoft": 2, "yahoo": 1, "apple": 1, "other": 1}}`)}
	groups := domain.DestinationGroups

	run := func(caps map[string]int) (sent int, perDay [2]int) {
		th, clock := clockedThrottle(0)
		policy := destinationPolicyFor(provider, 6000, caps, clock.Now())
		require.NotNil(t, policy)
		start := clock.Now()
		for minute := 0; minute < 2*24*60; minute++ {
			for attempt := 0; attempt < 12; attempt++ {
				group := groups[(minute+attempt)%len(groups)]
				slot, ok := th.Reserve(intg, workspace, policy, group, name, clock.Now())
				if !ok {
					continue
				}
				require.True(t, th.Handoff(context.Background(), slot))
				sent++
				perDay[int(clock.Now().Sub(start)/(24*time.Hour))]++
			}
			clock.Advance(time.Minute)
		}
		return sent, perDay
	}

	without, withoutPerDay := run(nil)
	with, withPerDay := run(map[string]int{name: 480})

	assert.Equal(t, 480, withoutPerDay[0], "the integration alone lets 480 through in the first day")
	assert.Equal(t, without, with, "the seeded cap changes nothing over two days")
	assert.Equal(t, withoutPerDay, withPerDay, "nor on either day")

	// And the harness would see a cap that did bind: the same two days under a cap of 100.
	_, tightPerDay := run(map[string]int{name: 100})
	assert.Equal(t, [2]int{100, 100}, tightPerDay)
}

// A domain's day is started once from the sends made before the process began, with the
// times they were made at.
func TestDestinationThrottleSeedDomain(t *testing.T) {
	const (
		workspace = "ws-1"
		intg      = "ws-1/intg-1"
		name      = "mail.example.com"
	)
	th, clock := clockedThrottle(0)
	policy := domainPolicyOf(t, &domain.EmailProvider{}, 6000, map[string]int{name: 3}, clock.Now())
	far := clock.Now().Add(domain.SenderDomainCapWindow)

	assert.False(t, th.DomainSeeded(workspace, name))
	th.SeedDomain(workspace, name, []time.Time{clock.Now().Add(-time.Hour), clock.Now().Add(-5 * time.Hour)})
	assert.True(t, th.DomainSeeded(workspace, name))
	assert.False(t, th.DomainSeeded("ws-2", name), "the workspace's own")

	// Two of the three are spent: one place, then none until the older of the two leaves the day.
	slot, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, name, far)
	require.True(t, ok)
	assert.Zero(t, slot.Delay, "a place is free now")
	require.True(t, th.Handoff(context.Background(), slot))

	next, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, name, far)
	require.True(t, ok)
	assert.Equal(t, domain.SenderDomainCapWindow-5*time.Hour, next.Delay,
		"the next place is the day after the oldest send, five hours back")

	t.Run("a second seeding changes nothing", func(t *testing.T) {
		th.SeedDomain(workspace, name, []time.Time{clock.Now().Add(-time.Minute), clock.Now().Add(-time.Minute), clock.Now().Add(-time.Minute)})
		_, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupOther, name, clock.Now().Add(time.Minute))
		assert.False(t, ok, "still waiting on the oldest send's day, not on a count that grew")
	})

	t.Run("a domain with no send behind it is seeded empty, once", func(t *testing.T) {
		th.SeedDomain(workspace, "quiet.example.com", nil)
		assert.True(t, th.DomainSeeded(workspace, "quiet.example.com"))
	})
}

// Only a sender domain's bucket keeps the sends of a day: an integration's buckets keep the
// longest window an integration can have, as they always did, and are not made twenty-four
// times larger by the daily caps.
func TestDestinationThrottleKeepsADayOnlyForSenderDomains(t *testing.T) {
	const (
		workspace = "ws-1"
		intg      = "ws-1/intg-1"
		name      = "mail.example.com"
	)
	th, clock := clockedThrottle(0)
	provider := providerWithThrottle(enabledThrottle(true, 100, 60, false))
	policy := domainPolicyOf(t, provider, 6000, map[string]int{name: 100}, clock.Now())
	far := clock.Now().Add(2 * domain.SenderDomainCapWindow)

	send := func() {
		slot, ok := th.Reserve(intg, workspace, policy, domain.DestinationGroupGmail, name, far)
		require.True(t, ok)
		require.True(t, th.Handoff(context.Background(), slot))
	}
	slotsOf := func(id destBucketID) int {
		th.mu.Lock()
		defer th.mu.Unlock()
		if bucket, ok := th.buckets[id]; ok {
			return len(bucket.slots)
		}
		return 0
	}
	total := destBucketID{intg, totalBucketKey}
	group := destBucketID{intg, string(domain.DestinationGroupGmail)}
	day := destBucketID{workspace, senderDomainBucketPrefix + name}

	send()
	clock.Advance(retainedHistory + time.Minute)
	send()

	assert.Equal(t, 1, slotsOf(total), "the integration's total forgot the send older than its longest window")
	assert.Equal(t, 1, slotsOf(group), "so did the group's")
	assert.Equal(t, 2, slotsOf(day), "the domain's day still counts it")

	clock.Advance(domain.SenderDomainCapWindow)
	th.Sweep()
	assert.Zero(t, slotsOf(day), "a day on, nothing is left of either")
	assert.Zero(t, slotsOf(total))
}

// The seeded marker of a domain lives as long as its bucket: once Sweep forgets a bucket whose
// day is over, the marker goes with it, so the markers of domains removed from the workspace do
// not stay in memory as long as the process runs. A bucket that still holds a send keeps its
// marker, and a domain still capped is started again from the day behind it.
func TestDestinationThrottleSweepForgetsTheSeededMarkerWithTheExpiredBucket(t *testing.T) {
	const workspace = "ws-1"
	th, clock := clockedThrottle(0)
	seededMarkers := func() int {
		th.mu.Lock()
		defer th.mu.Unlock()
		return len(th.seeded)
	}

	th.SeedDomain(workspace, "gone.example.com", []time.Time{clock.Now().Add(-time.Hour)})
	th.SeedDomain(workspace, "live.example.com", []time.Time{clock.Now()})
	require.Equal(t, 2, seededMarkers())

	// 23 hours and a minute on: the first domain's only send is more than a day old, the second's
	// is still inside the day.
	clock.Advance(23*time.Hour + time.Minute)
	th.Sweep()

	assert.False(t, th.DomainSeeded(workspace, "gone.example.com"), "its bucket expired and took the marker with it")
	assert.True(t, th.DomainSeeded(workspace, "live.example.com"), "a bucket that still holds a send keeps its marker")
	assert.Equal(t, 1, seededMarkers(), "nothing of the expired domain is left in memory")

	// A domain still capped is started from the day behind it again, and only once.
	th.SeedDomain(workspace, "gone.example.com", []time.Time{clock.Now().Add(-time.Minute)})
	assert.True(t, th.DomainSeeded(workspace, "gone.example.com"))

	// And once a day has gone by with nothing of the domain's own sent, both are forgotten.
	clock.Advance(domain.SenderDomainCapWindow + time.Minute)
	th.Sweep()
	assert.Zero(t, seededMarkers())
}
