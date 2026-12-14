package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sticky pool with when_full "wait": a person whose own sender is out only because its domain is
// held or at its day cap waits for it, instead of moving to another sender for the day. Every other
// reason a sender is out, a retry after a rejection, and a pool without the field are as they were.

const (
	waitWarning = "The sender of a sticky pool cannot send now"
	waitInfo    = "The sender of a sticky pool can send again"
)

// stickyWaitWorkspace is a workspace whose marketing integration owns three senders, each on a domain
// of its own, so one of them can be held or full without the others.
func stickyWaitWorkspace() *domain.Workspace {
	workspace := createTestWorkspaceWithEmailProvider()
	workspace.Integrations[0].EmailProvider.Senders = []domain.EmailSender{
		{ID: "sender1", Email: "sender@example.com", Name: "Template sender", IsDefault: true},
		{ID: "sender-a", Email: "a@alpha.example", Name: "A"},
		{ID: "sender-b", Email: "b@bravo.example", Name: "B"},
		{ID: "sender-c", Email: "c@charlie.example", Name: "C"},
	}
	return workspace
}

// stickyWaitDomains are the records of the three domains, every one active with a day cap of 480.
func stickyWaitDomains() []domain.SenderDomain {
	return []domain.SenderDomain{
		{Domain: "alpha.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		{Domain: "bravo.example", DailyCap: 480, State: domain.SenderDomainStateActive},
		{Domain: "charlie.example", DailyCap: 480, State: domain.SenderDomainStateActive},
	}
}

// stickyWaitEntries is the pool of the thousand-address test: 31, 31 and 38 percent.
func stickyWaitEntries() []domain.SenderPoolEntry {
	return []domain.SenderPoolEntry{entry("sender-a", 31), entry("sender-b", 31), entry("sender-c", 38)}
}

// stickyConfig is the email step's config for a sticky pool carrying when_full (none when it is empty).
func stickyConfig(whenFull string, entries ...domain.SenderPoolEntry) map[string]interface{} {
	config := senderPoolConfig(poolOf(domain.SenderPoolModeSticky, entries...), nil)
	if whenFull != "" {
		config["sender_pool"].(map[string]interface{})["when_full"] = whenFull
	}
	return config
}

func probeAddress(i int) string { return fmt.Sprintf("probe%04d@gmail.com", i) }

// pass runs one email step for one person, the way the automation executor does, and says which sender
// it queued the email with ("" when it queued nothing) and what the step answered. previous is the
// output of the step's last logged pass, which the journey's context carries.
func (h *poolExecutorHarness) pass(executor *EmailNodeExecutor, nodeID string, config map[string]interface{}, email string, previous map[string]interface{}) (string, *NodeExecutionResult) {
	h.t.Helper()
	before := len(h.entries)
	var executionContext map[string]interface{}
	if previous != nil {
		executionContext = map[string]interface{}{nodeID: previous}
	}
	result, err := executor.Execute(context.Background(), NodeExecutionParams{
		WorkspaceID:      "ws1",
		Node:             &domain.AutomationNode{ID: nodeID, Type: domain.NodeTypeEmail, NextNodeID: strPtr("next_node"), Config: config},
		Contact:          &domain.ContactAutomation{ID: "ca-" + email, ContactEmail: email},
		ContactData:      &domain.Contact{Email: email},
		Automation:       &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		ExecutionContext: executionContext,
	})
	require.NoError(h.t, err)
	require.NotNil(h.t, result)
	if len(h.entries) == before {
		return "", result
	}
	require.Len(h.t, h.entries, before+1, "one pass queues one email")
	return h.entries[before].Payload.SenderID, result
}

// messagesStarting says how many of the messages the executor logged (as warnings or as infos) start with prefix.
func messagesStarting(messages []string, prefix string) int {
	count := 0
	for _, message := range messages {
		if strings.HasPrefix(message, prefix) {
			count++
		}
	}
	return count
}

// stickyDay is what three steps of one flow did to a thousand people on a day when one sender's domain
// was at its cap for the second step: who each step sent through, and who it held.
type stickyDay struct {
	step1, step2, step3 map[string]string
	// held is the people the second step held, and heldWhy the reasons it gave
	held    []string
	heldWhy map[string]int
	// sent is the emails queued over the three steps
	sent int
}

// changed is how many people were sent through another sender by the later step than by the earlier.
func changed(earlier, later map[string]string) int {
	n := 0
	for email, sender := range later {
		if earlier[email] != sender {
			n++
		}
	}
	return n
}

// runStickyDay sends three email steps carrying the same pool to a thousand addresses. Step 1 finds every
// domain free; at step 2 the domain of sender-a has spent its day; the day then turns, the held people are
// looked at again, and step 3 finds every domain free.
func runStickyDay(t *testing.T, whenFull string) stickyDay {
	t.Helper()
	const people = 1000
	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	clock := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	executor.now = func() time.Time { return clock }
	sends := map[string]int{}
	stateRecord(t, executor, stickyWaitDomains(), sends)
	config := stickyConfig(whenFull, stickyWaitEntries()...)
	day := stickyDay{step1: map[string]string{}, step2: map[string]string{}, step3: map[string]string{}, heldWhy: map[string]int{}}
	outputs := map[string]map[string]interface{}{}

	for i := 0; i < people; i++ {
		sender, result := h.pass(executor, "email_node1", config, probeAddress(i), nil)
		require.NotEmpty(t, sender, "step 1: every domain is free, %s is sent", probeAddress(i))
		require.NotNil(t, result)
		day.step1[probeAddress(i)] = sender
	}

	clock = clock.Add(sendCountsTTL + time.Second)
	sends["alpha.example"] = 480 // the day cap of sender-a's domain is spent
	for i := 0; i < people; i++ {
		email := probeAddress(i)
		sender, result := h.pass(executor, "email_node2", config, email, nil)
		if sender == "" {
			day.held = append(day.held, email)
			reason, _ := result.Output["skip_reason"].(string)
			day.heldWhy[reason]++
			outputs[email] = result.Output
			// the journey is held on the step and looked at again in an hour, never failed
			require.NotNil(t, result.NextNodeID)
			assert.Equal(t, "email_node2", *result.NextNodeID, "%s waits on the step", email)
			require.NotNil(t, result.ScheduledAt)
			assert.WithinDuration(t, time.Now().Add(time.Hour), *result.ScheduledAt, time.Minute, "%s is looked at again in an hour", email)
			continue
		}
		day.step2[email] = sender
	}

	// The day turns: the cap is free again, and the people held come back at their hourly look
	clock = clock.Add(24 * time.Hour)
	sends["alpha.example"] = 0
	for _, email := range day.held {
		sender, result := h.pass(executor, "email_node2", config, email, outputs[email])
		require.NotEmpty(t, sender, "%s: the look after the day turned sends", email)
		assert.Nil(t, result.ScheduledAt, "%s is not held any more", email)
		day.step2[email] = sender
	}

	for i := 0; i < people; i++ {
		sender, _ := h.pass(executor, "email_node3", config, probeAddress(i), nil)
		require.NotEmpty(t, sender, "step 3: every domain is free")
		day.step3[probeAddress(i)] = sender
	}
	day.sent = len(h.entries)
	return day
}

func TestEmailNodeExecutor_StickyWhenFull_ThousandAddressesThroughThreeSteps(t *testing.T) {
	without := runStickyDay(t, "")
	moveSaid := runStickyDay(t, "move")
	waiting := runStickyDay(t, "wait")

	onA := 0
	for _, sender := range waiting.step1 {
		if sender == "sender-a" {
			onA++
		}
	}
	require.InDelta(t, 0.31*1000, float64(onA), 45, "the people of sender-a, by the weight 31")
	// the same people, in any run: the pool and the addresses are the same
	require.Equal(t, without.step1, waiting.step1)
	t.Logf("1000 addresses, 31/31/38, sender-a's domain at its day cap at step 2: %d are on sender-a", onA)
	t.Logf("without when_full: held %d, changed sender step1->step2 %d, step2->step3 %d, emails %d",
		len(without.held), changed(without.step1, without.step2), changed(without.step2, without.step3), without.sent)
	t.Logf("with when_full wait: held %d (%v), changed sender step1->step2 %d, step2->step3 %d, emails %d",
		len(waiting.held), waiting.heldWhy, changed(waiting.step1, waiting.step2), changed(waiting.step2, waiting.step3), waiting.sent)

	t.Run("without the field the people of the full sender move for the day, and move back", func(t *testing.T) {
		assert.Empty(t, without.held, "nobody is held: the people of the full sender are placed among the others")
		assert.Equal(t, onA, changed(without.step1, without.step2), "every person of sender-a changed sender at step 2")
		assert.Equal(t, onA, changed(without.step2, without.step3), "and changed again when the cap was free")
		for email, sender := range without.step2 {
			if without.step1[email] == "sender-a" {
				assert.NotEqual(t, "sender-a", sender, "%s moved off the full sender", email)
			} else {
				assert.Equal(t, without.step1[email], sender, "%s is on a sender that can send, so it stays", email)
			}
		}
		assert.Equal(t, 3000, without.sent)
	})

	t.Run("when_full move is what no field is", func(t *testing.T) {
		assert.Equal(t, without, moveSaid)
	})

	t.Run("with wait nobody changes sender, and the people of the full sender are held", func(t *testing.T) {
		assert.Equal(t, 0, changed(waiting.step1, waiting.step2), "0 change sender at step 2")
		assert.Equal(t, 0, changed(waiting.step2, waiting.step3), "0 change sender at step 3")
		assert.Equal(t, waiting.step1, waiting.step3)
		assert.Len(t, waiting.held, onA, "the held are the people of the full sender, no more and no fewer")
		assert.Equal(t, map[string]int{"sticky_sender_full": onA}, waiting.heldWhy, "a spent day is full, not held")
		for _, email := range waiting.held {
			assert.Equal(t, "sender-a", waiting.step1[email], "%s is on the full sender", email)
		}
		assert.Equal(t, 3000, waiting.sent, "every person had an email at every step: none lost, none sent twice")
	})
}

func TestEmailNodeExecutor_StickyWhenFull_WaitsForDaysAndSendsThroughItsOwnSender(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	records := stickyWaitDomains()
	reason := "Bird refusing logins, 14 Dec"
	records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	records[1].State, records[1].StateReason, records[1].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	stateRecord(t, executor, records, nil)
	config := stickyConfig("wait", stickyWaitEntries()...)
	ownedBy := func(senderID string, n int) []string {
		resolved := domain.ResolveSenderPool(poolOf(domain.SenderPoolModeSticky, stickyWaitEntries()...), func(string) bool { return true })
		var people []string
		for i := 0; len(people) < n; i++ {
			if stickyWaitEntries()[resolved.StickyOwner("ws1", probeAddress(i))].SenderID == senderID {
				people = append(people, probeAddress(i))
			}
		}
		return people
	}
	peopleOfA := ownedBy("sender-a", 6)
	onA, onB, onC := peopleOfA[0], ownedBy("sender-b", 1)[0], ownedBy("sender-c", 1)[0]

	var previousOfA map[string]interface{}
	for look := 1; look <= 72; look++ { // three days of hourly looks
		sender, result := h.pass(executor, "email_node1", config, onA, previousOfA)
		assert.Empty(t, sender, "look %d: held, not moved", look)
		assert.Equal(t, "sticky_sender_held", result.Output["skip_reason"])
		assert.Equal(t, true, result.Output["skipped"])
		require.NotNil(t, result.NextNodeID)
		assert.Equal(t, "email_node1", *result.NextNodeID)
		require.NotNil(t, result.ScheduledAt)
		assert.WithinDuration(t, time.Now().Add(time.Hour), *result.ScheduledAt, time.Minute)
		assert.Equal(t, look > 1, result.SuppressLog, "look %d: only the first pass of the hold is written to the journey's history", look)
		previousOfA = result.Output
	}
	// The other held domain's person waits too, and the domain that is free sends as it always did
	sender, result := h.pass(executor, "email_node1", config, onB, nil)
	assert.Empty(t, sender)
	assert.Equal(t, "sticky_sender_held", result.Output["skip_reason"])
	sender, _ = h.pass(executor, "email_node1", config, onC, nil)
	assert.Equal(t, "sender-c", sender, "a person of a sender that can send is not held for the others")
	assert.Equal(t, 1, len(h.entries), "nothing was sent through another sender in all that time")

	// One warning for each automation, step and sender domain, not one for each look or each person
	assert.Equal(t, 2, messagesStarting(h.warnings, waitWarning), "alpha and bravo, once each")
	domains := map[interface{}]bool{}
	for i, message := range h.warnings {
		if strings.HasPrefix(message, waitWarning) {
			domains[h.warnedFor[i]["sender_domain"]] = true
			assert.Equal(t, "auto1", h.warnedFor[i]["automation_id"])
			assert.Equal(t, "email_node1", h.warnedFor[i]["node_id"])
			assert.Equal(t, "sticky_sender_held", h.warnedFor[i]["skip_reason"])
		}
	}
	assert.Equal(t, map[interface{}]bool{"alpha.example": true, "bravo.example": true}, domains)
	assert.Zero(t, messagesStarting(h.infos, waitInfo), "no end has been said while the hold lasts")

	// The hold ends: the next look sends through their own sender, never another
	records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateActive, nil, ""
	sender, result = h.pass(executor, "email_node1", config, onA, previousOfA)
	assert.Equal(t, "sender-a", sender, "when the hold ends the person is sent through their own sender")
	assert.Nil(t, result.ScheduledAt)
	for _, other := range peopleOfA[1:] {
		sender, _ := h.pass(executor, "email_node1", config, other, nil)
		assert.Equal(t, "sender-a", sender)
	}
	assert.Equal(t, 1, messagesStarting(h.infos, waitInfo), "the end of the wait of alpha is said once, not for each person")
	for i, message := range h.infos {
		if strings.HasPrefix(message, waitInfo) {
			assert.Equal(t, "alpha.example", h.infoFor[i]["sender_domain"])
			assert.Equal(t, "email_node1", h.infoFor[i]["node_id"])
		}
	}

	// And a second hold of the same domain is said again
	records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	_, _ = h.pass(executor, "email_node1", config, onA, nil)
	_, _ = h.pass(executor, "email_node1", config, onA, nil)
	assert.Equal(t, 3, messagesStarting(h.warnings, waitWarning), "a new wait is a new line")
}

func TestEmailNodeExecutor_StickyWhenFull_TheOtherReasonsStillMove(t *testing.T) {
	// The sender the pool lists third is out for each reason below. Its domain is at its day cap too, so a pick
	// that waits for any sender whose domain says no would wait for these people; they must move, as they always did.
	gone := []domain.SenderPoolEntry{entry("sender-a", 31), entry("sender-b", 31), entry("sender-gone", 38)}
	cases := []struct {
		name      string
		workspace func() *domain.Workspace
		entries   []domain.SenderPoolEntry
		outIndex  int
	}{
		{"the sender was removed from the integration", stickyWaitWorkspace, gone, 2},
		{"the sender's integration is switched off", func() *domain.Workspace {
			workspace := stickyWaitWorkspace()
			workspace.Integrations[0].EmailProvider.Senders = workspace.Integrations[0].EmailProvider.Senders[:3]
			off := false
			second := domain.Integration{ID: "integration-2", Name: "Second", Type: domain.IntegrationTypeEmail, Enabled: &off,
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 20,
					Senders: []domain.EmailSender{{ID: "sender-c", Email: "c@charlie.example", Name: "C", IsDefault: true}}}}
			workspace.Integrations = append(workspace.Integrations, second)
			return workspace
		}, stickyWaitEntries(), 2},
		{"the sender cannot send marketing email", func() *domain.Workspace {
			workspace := stickyWaitWorkspace()
			workspace.Integrations[0].EmailProvider.Senders = workspace.Integrations[0].EmailProvider.Senders[:3]
			mailjet := domain.Integration{ID: "mailjet-integration", Name: "Mailjet", Type: domain.IntegrationTypeEmail,
				EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindMailjet,
					Senders: []domain.EmailSender{{ID: "sender-c", Email: "c@charlie.example", Name: "C", IsDefault: true}}}}
			workspace.Integrations = append(workspace.Integrations, mailjet)
			return workspace
		}, stickyWaitEntries(), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := func(whenFull string) (senders map[string]string, held int, h *poolExecutorHarness) {
				h = newPoolExecutorHarness(t)
				h.workspace = tc.workspace()
				executor := h.newExecutor()
				stateRecord(t, executor, stickyWaitDomains(), map[string]int{"charlie.example": 480})
				config := stickyConfig(whenFull, tc.entries...)
				senders = map[string]string{}
				for i := 0; i < 1000; i++ {
					sender, _ := h.pass(executor, "email_node1", config, probeAddress(i), nil)
					if sender == "" {
						held++
					}
					senders[probeAddress(i)] = sender
				}
				return senders, held, h
			}
			moving, heldMoving, _ := run("")
			waiting, heldWaiting, h := run("wait")

			assert.Zero(t, heldMoving)
			assert.Zero(t, heldWaiting, "nobody is held for a sender that is out for this reason")
			assert.Equal(t, moving, waiting, "every person is where they are without the field")
			out := tc.entries[tc.outIndex].SenderID
			owned := 0
			resolved := domain.ResolveSenderPool(poolOf(domain.SenderPoolModeSticky, tc.entries...), func(string) bool { return true })
			for i := 0; i < 1000; i++ {
				if tc.entries[resolved.StickyOwner("ws1", probeAddress(i))].SenderID != out {
					continue
				}
				owned++
				assert.Contains(t, []string{"sender-a", "sender-b"}, waiting[probeAddress(i)], "a person of %s is placed among the senders that can send", out)
			}
			assert.InDelta(t, 380, owned, 50, "the people of the sender that is out")
			assert.Zero(t, messagesStarting(h.warnings, waitWarning), "the wait is not said for a sender that is out for another reason")
		})
	}
}

func TestEmailNodeExecutor_StickyWhenFull_ARetryAfterARejectionMovesAsToday(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	stateRecord(t, executor, stickyWaitDomains(), map[string]int{"alpha.example": 480})
	provider, integrationID, err := h.workspace.GetEmailProviderWithIntegrationID(true)
	require.NoError(t, err)

	pickOf := func(whenFull domain.SenderPoolWhenFull, email, exclude string, preferOtherDomain bool) (string, string) {
		pool := poolOf(domain.SenderPoolModeSticky, stickyWaitEntries()...)
		pool.WhenFull = whenFull
		picked, wait, err := executor.pickPoolSender(context.Background(), NodeExecutionParams{
			WorkspaceID: "ws1",
			Node:        &domain.AutomationNode{ID: "email_node1", Type: domain.NodeTypeEmail},
			Contact:     &domain.ContactAutomation{ID: "ca-" + email, ContactEmail: email},
			ContactData: &domain.Contact{Email: email},
			Automation:  &domain.Automation{ID: "auto1", Name: "Test Automation", ListID: "list1"},
		}, provider, integrationID, h.workspace, pool, exclude, preferOtherDomain)
		require.NoError(t, err)
		return picked, wait
	}

	resolved := domain.ResolveSenderPool(poolOf(domain.SenderPoolModeSticky, stickyWaitEntries()...), func(string) bool { return true })
	checked := 0
	for i := 0; i < 1000; i++ {
		email := probeAddress(i)
		if stickyWaitEntries()[resolved.StickyOwner("ws1", email)].SenderID != "sender-a" {
			continue
		}
		// The person's own sender is full, and the sender that was rejected on the last send is another: a
		// sender-side rejection's retry (an exclusion), a content rejection's (an exclusion, and a preference
		// for another domain), and the preference alone, which no retry makes but the pick guards against
		for _, retry := range []struct {
			exclude           string
			preferOtherDomain bool
		}{{"b@bravo.example", false}, {"b@bravo.example", true}, {"c@charlie.example", false}, {"c@charlie.example", true}, {"", true}} {
			want, wantWait := pickOf("", email, retry.exclude, retry.preferOtherDomain)
			got, gotWait := pickOf(domain.SenderPoolWhenFullWait, email, retry.exclude, retry.preferOtherDomain)
			assert.Equal(t, want, got, "%s: a retry picks as it does without the field", email)
			assert.Equal(t, wantWait, gotWait, "%s: and waits only for what it waited for", email)
			assert.NotEmpty(t, got, "%s: a retry goes to another sender", email)
			assert.NotContains(t, []string{"sticky_sender_full", "sticky_sender_held"}, gotWait)
		}
		checked++
	}
	assert.Greater(t, checked, 250)

	// The same person, not retrying, waits
	for i := 0; i < 1000; i++ {
		email := probeAddress(i)
		if stickyWaitEntries()[resolved.StickyOwner("ws1", email)].SenderID == "sender-a" {
			picked, wait := pickOf(domain.SenderPoolWhenFullWait, email, "", false)
			assert.Empty(t, picked)
			assert.Equal(t, "sticky_sender_full", wait)
			break
		}
	}
}

func TestEmailStepAlreadyHeldForNoSender_KnowsTheStickyWaits(t *testing.T) {
	for _, reason := range []string{"sticky_sender_full", "sticky_sender_held"} {
		assert.True(t, emailStepAlreadyHeldForNoSender(map[string]interface{}{
			"email_node1": map[string]interface{}{"skip_reason": reason},
		}, "email_node1"), "a re-check that finds the step held for %s is not logged again", reason)
	}
	assert.False(t, emailStepAlreadyHeldForNoSender(map[string]interface{}{
		"email_node1": map[string]interface{}{"skip_reason": "something_else"},
	}, "email_node1"))
}

func TestEmailNodeExecutor_StickyWhenFull_WorksOnAPoolNarrowedToTheRecipientsProvider(t *testing.T) {
	// sender-a does not serve Microsoft, so an outlook.com recipient is placed on a pool of sender-b and sender-c
	entries := []domain.SenderPoolEntry{
		{SenderID: "sender-a", Weight: 31, ExceptGroups: []domain.DestinationGroup{domain.DestinationGroupMicrosoft}},
		entry("sender-b", 31), entry("sender-c", 38),
	}
	narrowed := domain.ResolveSenderPool(poolOf(domain.SenderPoolModeSticky, entries[1:]...), func(string) bool { return true })

	pool := poolOf(domain.SenderPoolModeSticky, entries...)
	pool.WhenFull = domain.SenderPoolWhenFullWait
	kept := poolForRecipientGroup(pool, "probe0001@outlook.com")
	require.NotNil(t, kept)
	require.NotSame(t, pool, kept, "the pool is narrowed to a copy")
	assert.Len(t, kept.Senders, 2)
	assert.Equal(t, domain.SenderPoolWhenFullWait, kept.WhenFull, "the copy keeps the switch")

	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	records := stickyWaitDomains()
	reason := "Bird refusing logins, 14 Dec"
	records[1].State, records[1].StateReason, records[1].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	stateRecord(t, executor, records, nil)
	config := stickyConfig("wait", entries...)
	held, sent := 0, 0
	for i := 0; i < 300; i++ {
		email := fmt.Sprintf("probe%04d@outlook.com", i)
		sender, result := h.pass(executor, "email_node1", config, email, nil)
		if narrowed.Entries[narrowed.StickyOwner("ws1", email)].SenderID == "sender-b" {
			assert.Empty(t, sender, "%s is a person of the held sender of the narrowed pool", email)
			assert.Equal(t, "sticky_sender_held", result.Output["skip_reason"])
			held++
			continue
		}
		assert.Equal(t, "sender-c", sender, "%s is a person of the sender that is free", email)
		sent++
	}
	assert.Greater(t, held, 100)
	assert.Greater(t, sent, 100)
}
