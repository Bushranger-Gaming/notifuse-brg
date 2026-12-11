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
