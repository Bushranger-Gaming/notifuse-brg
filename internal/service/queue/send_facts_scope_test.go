package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// What a copy of the throttle's buckets holds. The copy is made under the live throttle's mutex, and its length is what the mutex is held for, so a
// lane's copy holds the buckets its facts will ask about and no others: its own integration's, the sender domains it can ask about, and, of a sender
// domain's class buckets, those of a domain that has a share by destination (a warming one) and the class of the first emails to people without a check.

func TestDomainBucketOf(t *testing.T) {
	gmail := domain.ShareClassOf(domain.DestinationGroupGmail)
	cases := []struct {
		key, name, class string
		ok               bool
	}{
		{senderDomainBucketPrefix + "a.example.com", "a.example.com", "", true},
		{senderDomainWindowPrefix + "a.example.com", "a.example.com", "", true},
		{classDayKey("a.example.com", gmail), "a.example.com", string(gmail), true},
		{classWindowKey("a.example.com", domain.ShareClassUncheckedFirst), "a.example.com", string(domain.ShareClassUncheckedFirst), true},
		{string(domain.DestinationGroupGmail), "", "", false},
		{totalBucketKey, "", "", false},
	}
	for _, c := range cases {
		name, class, ok := domainBucketOf(c.key)
		assert.Equal(t, c.name, name, c.key)
		assert.Equal(t, c.class, class, c.key)
		assert.Equal(t, c.ok, ok, c.key)
	}
}

func TestViewWhere_HoldsTheBucketsAskedAboutAndNoOthers(t *testing.T) {
	throttle := NewDestinationThrottle()
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	throttle.now = func() time.Time { return now }
	var sends []time.Time
	for i := 0; i < 10; i++ {
		sends = append(sends, now.Add(-time.Duration(i+1)*time.Hour))
	}
	byClass := map[domain.ShareClass][]time.Time{domain.ShareClassOf(domain.DestinationGroupGmail): sends[:5], domain.ShareClassOf(domain.DestinationGroupOther): sends[5:],
		domain.ShareClassUncheckedFirst: sends[:2]}
	for _, name := range []string{"a.example.com", "b.example.com", "c.example.com"} {
		throttle.SeedDomain("ws-1", name, sends)
		throttle.SeedDomainClasses("ws-1", name, shareClasses, byClass)
	}
	// Another workspace's, and an integration's of this one and of another.
	throttle.SeedDomain("ws-2", "a.example.com", sends)
	throttle.mu.Lock()
	throttle.buckets[destBucketID{"ws-1/intg-1", "*"}] = &destBucket{slots: []destSlot{{seq: 1, at: now}}}
	throttle.buckets[destBucketID{"ws-1/intg-2", "*"}] = &destBucket{slots: []destSlot{{seq: 2, at: now}}}
	throttle.mu.Unlock()

	has := func(view *DestinationThrottle, id destBucketID) bool {
		view.mu.Lock()
		defer view.mu.Unlock()
		_, ok := view.buckets[id]
		return ok
	}
	day := func(name string) destBucketID { return destBucketID{"ws-1", senderDomainBucketPrefix + name} }
	gmail := func(name string) destBucketID {
		return destBucketID{"ws-1", classDayKey(name, domain.ShareClassOf(domain.DestinationGroupGmail))}
	}
	unchecked := func(name string) destBucketID {
		return destBucketID{"ws-1", classDayKey(name, domain.ShareClassUncheckedFirst)}
	}

	all := throttle.viewOf("ws-1", []string{"intg-1", "intg-2"})
	for _, id := range []destBucketID{day("a.example.com"), gmail("b.example.com"), unchecked("c.example.com"), {"ws-1/intg-1", "*"}, {"ws-1/intg-2", "*"}} {
		assert.True(t, has(all, id), id)
	}
	assert.False(t, has(all, destBucketID{"ws-2", senderDomainBucketPrefix + "a.example.com"}), "another workspace's buckets are none of its business")

	warming := map[string]bool{"b.example.com": true}
	only := throttle.viewWhere("ws-1", []string{"intg-1"}, &copyFilter{domains: map[string]struct{}{"a.example.com": {}, "b.example.com": {}}, classes: func(name string) bool { return warming[name] }})
	assert.True(t, has(only, day("a.example.com")))
	assert.True(t, has(only, day("b.example.com")))
	assert.False(t, has(only, day("c.example.com")), "a sender domain that is not asked about")
	assert.False(t, has(only, unchecked("c.example.com")))
	assert.True(t, has(only, unchecked("a.example.com")), "the class of the first emails to people without a check is asked of every domain")
	assert.False(t, has(only, gmail("a.example.com")), "a domain with no share by destination is asked nothing of its destination classes")
	assert.True(t, has(only, gmail("b.example.com")), "a warming domain's are")
	assert.True(t, has(only, destBucketID{"ws-1/intg-1", "*"}))
	assert.False(t, has(only, destBucketID{"ws-1/intg-2", "*"}), "another integration's own buckets")

	// The marks that a bucket was started from the sends already made go with the domains that are held, whatever their classes.
	assert.True(t, only.DomainSeeded("ws-1", "a.example.com"))
	assert.True(t, only.ClassSeeded("ws-1", "a.example.com", domain.ShareClassOf(domain.DestinationGroupGmail)), "the mark is kept for a class whose bucket is not")
	assert.False(t, only.DomainSeeded("ws-1", "c.example.com"))

	// The copy shares nothing with the live buckets, and what it holds is what the live ones held.
	live := throttle.buckets[day("a.example.com")]
	copied := only.buckets[day("a.example.com")]
	require.Equal(t, live.slots, copied.slots)
	copied.slots[0].at = now.Add(time.Hour)
	assert.NotEqual(t, live.slots[0].at, copied.slots[0].at)
}

// The facts of a lane's copy are the facts of the whole workspace's copy, for every sender domain the lane's copy holds.
func TestShadowFacts_ALanesCopyAnswersAsTheWholeWorkspacesDoes(t *testing.T) {
	world := newTableWorld(t)
	world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = 480 })
	world.sent("plain.example.com", domain.DestinationGroupOther, 480, false, time.Hour)
	world.sent("warm.example.com", domain.DestinationGroupGmail, 11, false, time.Hour)
	world.sent("warm.example.com", domain.DestinationGroupOther, 30, true, 2*time.Hour)
	world.fills = append(world.fills, fillIntegration(domain.DestinationGroupGmail, 5))
	worker, reads := world.reads()
	asked := []askedLane{
		{integrationID: tableIntegration, senderDomain: "plain.example.com", group: domain.DestinationGroupOther},
		{integrationID: tableIntegration, senderDomain: "warm.example.com", group: domain.DestinationGroupGmail},
		{integrationID: tableIntegration, senderDomain: "warm.example.com", group: domain.DestinationGroupOther, unchecked: true},
	}
	whole := newShadowFacts(worker, world.workspace, reads, asked).get()
	scope := copyScope{integration: &world.workspace.Integrations[0], domains: []string{"plain.example.com", "warm.example.com"}}
	lane := newShadowFactsIn(worker, world.workspace, reads, asked, scope)
	got := lane.get()

	require.True(t, whole.Domains.OK && got.Domains.OK)
	for _, name := range scope.domains {
		assert.Equal(t, whole.Domains.Value[name], got.Domains.Value[name], name)
		assert.True(t, lane.covers(name), name)
	}
	assert.NotContains(t, got.Domains.Value, "free.example.com", "a sender domain nobody of the lane asks about is not in its facts")
	assert.False(t, lane.covers("free.example.com"))
	assert.True(t, lane.covers(""), "an email with no sender domain has no bucket to ask")
	assert.Equal(t, whole.Lanes, got.Lanes)
	assert.Equal(t, whole.Integrations, got.Integrations)
	for _, q := range []domain.SendQuestion{
		{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "plain.example.com", Group: domain.DestinationGroupOther, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday"},
		{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "warm.example.com", Group: domain.DestinationGroupGmail, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday"},
		{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "warm.example.com", Group: domain.DestinationGroupOther, UncheckedFirst: true, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday"},
	} {
		assert.Equal(t, domain.DecideSend(whole, q), domain.DecideSend(got, q), q.SenderDomain)
	}
	assert.NotEmpty(t, domain.DecideSend(got, asked0Question()), "the day of plain is spent, which the lane's copy knows")

	// A domain the copy does not hold is added to the asked ones by the copy itself when the first rows come from it.
	more := newShadowFactsIn(worker, world.workspace, reads, []askedLane{{integrationID: tableIntegration, senderDomain: "free.example.com", group: domain.DestinationGroupOther}}, scope)
	assert.True(t, more.covers("free.example.com"))
	assert.Contains(t, more.get().Domains.Value, "free.example.com")
}

func asked0Question() domain.SendQuestion {
	return domain.SendQuestion{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: "plain.example.com", Group: domain.DestinationGroupOther,
		SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday"}
}

// An email that leaves from a sender domain the lane's copy does not hold is not asked about: it would read as a day with nothing in it. It is
// counted, with the reason, and no difference is made of it.
func TestShadow_AnEmailFromADomainTheCopyDoesNotHoldIsNotAsked(t *testing.T) {
	world := newTableWorld(t)
	world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = 3 })
	world.sent("plain.example.com", domain.DestinationGroupOther, 3, false, time.Hour)
	worker, reads := world.reads()
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn

	inCopy := capsRow("who@example.net", "free.example.com")
	inCopy.IntegrationID = tableIntegration
	// plain's day is spent, and nothing of the lane names it: neither its senders (the world's integration has one on it, so it is taken off) nor its rows.
	outside := capsRow("what@example.net", "plain.example.com")
	outside.IntegrationID = tableIntegration
	integration := world.workspace.Integrations[0]
	integration.EmailProvider.Senders = integration.EmailProvider.Senders[2:] // only free.example.com

	lane := worker.shadowBeginRound(world.workspace, reads).lane(&integration)
	lane.pass([]*domain.EmailQueueEntry{inCopy})
	require.True(t, lane.facts.covers("free.example.com"))
	require.False(t, lane.facts.covers("plain.example.com"))
	lane.attach(inCopy, false)
	lane.attach(outside, false)
	worker.shadow.leaving(inCopy)
	worker.shadow.leaving(outside)
	worker.shadow.putBack(outside, "claim released: the person unsubscribed after this email was queued")
	lane.detach(inCopy)
	lane.detach(outside)
	worker.ShadowFlushNow(tableWorkspace)

	assert.Equal(t, int64(1), store.askedAt(domain.SendMomentLeaves), "the one that is in the copy was asked")
	assert.Zero(t, store.askedAt(domain.SendMomentPutBack))
	assert.Equal(t, []string{"1 sender_domain_not_in_the_copy -> - x1", "2 sender_domain_not_in_the_copy -> - x1"}, store.named(domain.SendDiffNotCompared))
	assert.Empty(t, store.named(domain.SendDiffUnexplained))
}
