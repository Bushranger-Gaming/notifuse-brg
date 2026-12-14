package queue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The facts are made from the reads the round made and from a copy of its own workspace's buckets: they start
// no day bucket, change no snapshot and mark no log, so the live sending is what it was.

func TestBuildSendFacts_ChangesNothingTheLiveSendingKeeps(t *testing.T) {
	world := newTableWorld(t)
	world.sent("plain.example.com", domain.DestinationGroupOther, 3, true, time.Hour)
	world.sent("free.example.com", domain.DestinationGroupOther, 1, true, time.Hour)
	worker, reads := world.reads()
	require.True(t, reads.recordsOK && reads.nightOK && reads.capsOK)

	before := worker.LiveState()
	asked := []askedLane{
		{integrationID: tableIntegration, senderDomain: "warm.example.com", group: domain.DestinationGroupGmail, unchecked: true},
		{integrationID: tableIntegration, senderDomain: "plain.example.com", group: domain.DestinationGroupOther},
		{integrationID: tableIntegration, senderDomain: "free.example.com", group: domain.DestinationGroupMicrosoft, unchecked: true},
		{integrationID: tableIntegration, senderDomain: "never-seen.example.net", group: domain.DestinationGroupYahoo, unchecked: true},
	}
	facts := worker.buildSendFacts(world.workspace, reads, asked)
	assert.Equal(t, before, worker.LiveState(), "asking the facts changes nothing the live sending keeps")
	assert.NotEmpty(t, facts.Lanes)

	// The throttle's own reads of a bucket trim it: the live one is not asked at all.
	again := worker.buildSendFacts(world.workspace, reads, asked)
	assert.Equal(t, facts, again)
	assert.Equal(t, before, worker.LiveState())
}

func TestViewOf_CopiesOnlyTheWorkspaceAndItsIntegrations(t *testing.T) {
	throttle := NewDestinationThrottle()
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	throttle.now = now2(now)
	slot := func(at time.Time) []destSlot { return []destSlot{{seq: 1, at: at, sent: true}} }
	throttle.buckets = map[destBucketID]*destBucket{
		{"ws-1", senderDomainBucketPrefix + "a.example.com"}: {slots: slot(now)},
		{"ws-1/intg-1", "gmail"}:                             {slots: slot(now)},
		{"ws-1/intg-2", "gmail"}:                             {slots: slot(now)},
		{"ws-2", senderDomainBucketPrefix + "a.example.com"}: {slots: slot(now)},
		{"ws-2/intg-1", "gmail"}:                             {slots: slot(now)},
		{"ws-10/intg-1", "gmail"}:                            {slots: slot(now)},
		{"ws-1", senderDomainWindowPrefix + "a.example.com"}: {slots: slot(now)},
	}
	throttle.seeded = map[destBucketID]struct{}{
		{"ws-1", senderDomainBucketPrefix + "a.example.com"}: {},
		{"ws-2", senderDomainBucketPrefix + "a.example.com"}: {},
	}

	view := throttle.viewOf("ws-1", []string{"intg-1"})
	assert.Len(t, view.buckets, 3, "the workspace's own buckets and the named integration's, and no other")
	assert.Contains(t, view.buckets, destBucketID{"ws-1/intg-1", "gmail"})
	assert.NotContains(t, view.buckets, destBucketID{"ws-1/intg-2", "gmail"})
	assert.NotContains(t, view.buckets, destBucketID{"ws-2/intg-1", "gmail"})
	assert.NotContains(t, view.buckets, destBucketID{"ws-10/intg-1", "gmail"}, "a workspace whose id starts with this one's is another")
	assert.True(t, view.DomainSeeded("ws-1", "a.example.com"))
	assert.False(t, view.DomainSeeded("ws-2", "a.example.com"))

	// The copy is a copy: what is done to it is not done to the live buckets.
	view.buckets[destBucketID{"ws-1/intg-1", "gmail"}].slots[0].sent = false
	assert.True(t, throttle.buckets[destBucketID{"ws-1/intg-1", "gmail"}].slots[0].sent)
}

func now2(at time.Time) func() time.Time { return func() time.Time { return at } }

func TestBlockOf_SaysWhenAPlaceComesFreeInsideTheWindow(t *testing.T) {
	throttle := NewDestinationThrottle()
	now := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	throttle.now = now2(now)
	spec := bucketSpec{limit: 1, window: 15 * time.Minute}
	chain := []bucketRef{{key: "gmail", spec: spec}}
	id := destBucketID{"ws-1/intg-1", "gmail"}
	deadline := now.Add(2 * time.Second)

	assert.Equal(t, domain.Block{}, throttle.blockOf("ws-1/intg-1", "ws-1", chain, deadline), "an empty bucket has room now")

	// The only send of the window leaves it a second from now: no room now, a place inside the round's window.
	throttle.buckets[id] = &destBucket{slots: []destSlot{{seq: 1, at: now.Add(-15*time.Minute + time.Second), sent: true}}}
	block := throttle.blockOf("ws-1/intg-1", "ws-1", chain, deadline)
	assert.False(t, block.Full)
	assert.True(t, block.FreeInWindow)

	// Ten seconds from now: full, with the moment.
	throttle.buckets[id] = &destBucket{slots: []destSlot{{seq: 1, at: now.Add(-15*time.Minute + 10*time.Second), sent: true}}}
	block = throttle.blockOf("ws-1/intg-1", "ws-1", chain, deadline)
	assert.True(t, block.Full)
	assert.False(t, block.FreeInWindow)
	require.NotNil(t, block.Until)
	assert.Equal(t, now.Add(10*time.Second), *block.Until)
}
