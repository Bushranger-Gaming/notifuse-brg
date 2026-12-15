package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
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

// stickyExpected is the sender the sticky pool must give a person, worked out here from the hash alone
// (domain.StickyPositions and domain.PickSticky), without the executor: their own sender while it can
// send (canSend), else the one their second position places them with among the senders that can. It says
// what the pick must answer whether or not the picker reads when_full, so a test that holds the pick to
// it cannot pass by comparing the picker with itself. "" when no sender can send.
func stickyExpected(entries []domain.SenderPoolEntry, canSend map[string]bool, email string) string {
	weights := make([]int, len(entries))
	live := make([]bool, len(entries))
	for i, one := range entries {
		weights[i], live[i] = one.Weight, canSend[one.SenderID]
	}
	first, second := domain.StickyPositions("ws1", email, poolOf(domain.SenderPoolModeSticky, entries...).ID())
	if picked := domain.PickSticky(weights, live, first, second); picked >= 0 {
		return entries[picked].SenderID
	}
	return ""
}

// everySender is canSend for a pool whose every sender can send.
func everySender(entries []domain.SenderPoolEntry) map[string]bool {
	can := make(map[string]bool, len(entries))
	for _, one := range entries {
		can[one.SenderID] = true
	}
	return can
}

// stickyOwnedBy is the first n of the probe addresses whose own sender is senderID.
func stickyOwnedBy(entries []domain.SenderPoolEntry, senderID string, n int) []string {
	var people []string
	for i := 0; len(people) < n; i++ {
		if stickyExpected(entries, everySender(entries), probeAddress(i)) == senderID {
			people = append(people, probeAddress(i))
		}
	}
	return people
}

// makeUnavailable takes a sender out of the workspace's marketing integration in the way given: it is
// "removed" (on no integration), its integration is "off", or it is on an integration that cannot send
// "blocked" marketing email.
func makeUnavailable(workspace *domain.Workspace, senderID, how string) {
	provider := &workspace.Integrations[0].EmailProvider
	var out domain.EmailSender
	kept := make([]domain.EmailSender, 0, len(provider.Senders))
	for _, one := range provider.Senders {
		if one.ID == senderID {
			out = one
			continue
		}
		kept = append(kept, one)
	}
	provider.Senders = kept
	out.IsDefault = true
	switch how {
	case "off":
		off := false
		workspace.Integrations = append(workspace.Integrations, domain.Integration{ID: "integration-2", Name: "Second", Type: domain.IntegrationTypeEmail, Enabled: &off,
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 20, Senders: []domain.EmailSender{out}}})
	case "blocked":
		workspace.Integrations = append(workspace.Integrations, domain.Integration{ID: "mailjet-integration", Name: "Mailjet", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindMailjet, Senders: []domain.EmailSender{out}}})
	}
}

// stickyDay is what three steps of one flow did to a thousand people on a day when one sender's domain
// was at its cap for the second step: who each step sent through, and who it held.
type stickyDay struct {
	// step2First is who the second step sent through the first time it looked: "" for the people it held
	step1, step2First, step2, step3 map[string]string
	// held is the people the second step held, and heldWhy the reasons it gave
	held    []string
	heldWhy map[string]int
	// sent is the emails queued over the three steps
	sent int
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
	day := stickyDay{step1: map[string]string{}, step2First: map[string]string{}, step2: map[string]string{}, step3: map[string]string{}, heldWhy: map[string]int{}}
	outputs := map[string]map[string]interface{}{}

	for i := 0; i < people; i++ {
		sender, _ := h.pass(executor, "email_node1", config, probeAddress(i), nil)
		require.NotEmpty(t, sender, "step 1: every domain is free, %s is sent", probeAddress(i))
		day.step1[probeAddress(i)] = sender
	}

	clock = clock.Add(sendCountsTTL + time.Second)
	sends["alpha.example"] = 480 // the day cap of sender-a's domain is spent
	for i := 0; i < people; i++ {
		email := probeAddress(i)
		sender, result := h.pass(executor, "email_node2", config, email, nil)
		day.step2First[email] = sender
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

func TestEmailNodeExecutor_StickyWhenFull_ThousandAddressesThroughThreeSteps(t *testing.T) {
	entries := stickyWaitEntries()
	everyone := everySender(entries)
	withoutA := map[string]bool{"sender-a": false, "sender-b": true, "sender-c": true}
	without := runStickyDay(t, "")
	moveSaid := runStickyDay(t, "move")
	waiting := runStickyDay(t, "wait")

	// What the hash gives, worked out outside this code (SHA-256 over the workspace, the lower-cased address and
	// the pool, as domain.StickyPositions documents): 304 of the thousand are on sender-a, 325 on sender-b and
	// 371 on sender-c; while sender-a is out its 304 are placed 137 on sender-b and 167 on sender-c.
	owners, placed := map[string]int{}, map[string]int{}
	for i := 0; i < 1000; i++ {
		email := probeAddress(i)
		owner := stickyExpected(entries, everyone, email)
		owners[owner]++
		if owner == "sender-a" {
			placed[stickyExpected(entries, withoutA, email)]++
		}
	}
	require.Equal(t, map[string]int{"sender-a": 304, "sender-b": 325, "sender-c": 371}, owners)
	require.Equal(t, map[string]int{"sender-b": 137, "sender-c": 167}, placed)
	t.Logf("1000 addresses, 31/31/38, sender-a's domain at its day cap at step 2: %d are on sender-a", owners["sender-a"])
	t.Logf("without when_full: held %d, changed sender step1->step2 %d, step2->step3 %d, emails %d",
		len(without.held), changed(without.step1, without.step2First), changed(without.step2First, without.step3), without.sent)
	t.Logf("with when_full wait: held %d (%v), changed sender step1->step2 %d, step2->step3 %d, emails %d",
		len(waiting.held), waiting.heldWhy, changed(waiting.step1, waiting.step2), changed(waiting.step2, waiting.step3), waiting.sent)

	for name, day := range map[string]stickyDay{"without the field": without, "when_full move": moveSaid} {
		t.Run(name+": the people of the full sender move for the day, to the senders the hash gives them, and move back", func(t *testing.T) {
			assert.Empty(t, day.held, "nobody is held: the people of the full sender are placed among the others")
			movedTo := map[string]int{}
			for i := 0; i < 1000; i++ {
				email := probeAddress(i)
				owner := stickyExpected(entries, everyone, email)
				require.Equal(t, owner, day.step1[email], "%s at step 1", email)
				require.Equal(t, stickyExpected(entries, withoutA, email), day.step2First[email], "%s at step 2, sender-a being full", email)
				require.Equal(t, owner, day.step3[email], "%s at step 3", email)
				if owner == "sender-a" {
					movedTo[day.step2First[email]]++
				}
			}
			assert.Equal(t, map[string]int{"sender-b": 137, "sender-c": 167}, movedTo, "the 304 people of the full sender moved, 137 to sender-b and 167 to sender-c")
			assert.Equal(t, 3000, day.sent)
		})
	}

	t.Run("when_full wait: nobody changes sender, and the 304 people of the full sender are held", func(t *testing.T) {
		held := map[string]bool{}
		for _, email := range waiting.held {
			held[email] = true
		}
		for i := 0; i < 1000; i++ {
			email := probeAddress(i)
			owner := stickyExpected(entries, everyone, email)
			require.Equal(t, owner, waiting.step1[email], "%s at step 1", email)
			if owner == "sender-a" {
				require.Equal(t, "", waiting.step2First[email], "%s is held at step 2, not moved", email)
				require.True(t, held[email])
			} else {
				require.Equal(t, owner, waiting.step2First[email], "%s is on a sender that can send, so it stays", email)
			}
			require.Equal(t, owner, waiting.step2[email], "%s is sent through their own sender at step 2 once it can", email)
			require.Equal(t, owner, waiting.step3[email], "%s at step 3", email)
		}
		assert.Len(t, waiting.held, 304)
		assert.Equal(t, map[string]int{"sticky_sender_full": 304}, waiting.heldWhy, "a spent day is full, not held")
		assert.Equal(t, 0, changed(waiting.step1, waiting.step2))
		assert.Equal(t, 0, changed(waiting.step2, waiting.step3))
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
	ownedBy := func(senderID string, n int) []string { return stickyOwnedBy(stickyWaitEntries(), senderID, n) }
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
	// The pool does not carry on around the held sender, its people wait for it: the line that says it shares the volume of a
	// skipped sender among the others is not logged for a held domain, though people of sender-c passed the step all along
	assert.Zero(t, messagesStarting(h.warnings, "Sender of the sender pool cannot send now"), "no sharing of the volume is claimed")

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
	entries := stickyWaitEntries()
	everyone := everySender(entries)
	// sender-c is out for each reason below, and its domain is at its day cap too, so a pick that waits for any sender
	// whose domain says no would wait for its people; they must move, as they always did.
	for _, how := range []struct{ name, how string }{
		{"the sender was removed from the integration", "removed"},
		{"the sender's integration is switched off", "off"},
		{"the sender cannot send marketing email", "blocked"},
	} {
		for _, aFull := range []bool{false, true} {
			name := how.name
			if aFull {
				name += ", and sender-a is full"
			}
			t.Run(name, func(t *testing.T) {
				h := newPoolExecutorHarness(t)
				h.workspace = stickyWaitWorkspace()
				makeUnavailable(h.workspace, "sender-c", how.how)
				executor := h.newExecutor()
				sends := map[string]int{"charlie.example": 480}
				canSend := map[string]bool{"sender-a": true, "sender-b": true, "sender-c": false}
				if aFull {
					sends["alpha.example"] = 480
					canSend["sender-a"] = false
				}
				stateRecord(t, executor, stickyWaitDomains(), sends)
				config := stickyConfig("wait", entries...)

				held, movedTo := 0, map[string]int{}
				for i := 0; i < 1000; i++ {
					email := probeAddress(i)
					owner := stickyExpected(entries, everyone, email)
					sender, result := h.pass(executor, "email_node1", config, email, nil)
					switch {
					case owner == "sender-a" && aFull:
						// the wait is honoured for the sender that is only full: this fails for a pick that ignores when_full
						require.Equal(t, "", sender, "%s waits for sender-a, which is only full", email)
						require.Equal(t, "sticky_sender_full", result.Output["skip_reason"])
						held++
					case owner == "sender-c":
						require.Equal(t, stickyExpected(entries, canSend, email), sender, "%s is placed among the senders that can send", email)
						movedTo[sender]++
					default:
						require.Equal(t, owner, sender, "%s stays with a sender that can send", email)
					}
				}
				// Worked out outside this code, from the hash: 371 people are on sender-c. With sender-a free 183 go to
				// sender-a and 188 to sender-b; with sender-a full all 371 go to sender-b, and its own 304 are held.
				if aFull {
					assert.Equal(t, 304, held)
					assert.Equal(t, map[string]int{"sender-b": 371}, movedTo)
					assert.Equal(t, 1, messagesStarting(h.warnings, waitWarning), "the wait of sender-a is said once")
					for i, message := range h.warnings {
						if strings.HasPrefix(message, waitWarning) {
							assert.Equal(t, "alpha.example", h.warnedFor[i]["sender_domain"], "and it names sender-a's domain, not the one that is out for another reason")
						}
					}
				} else {
					assert.Equal(t, 0, held, "nobody is held for a sender that is out for this reason")
					assert.Equal(t, map[string]int{"sender-a": 183, "sender-b": 188}, movedTo)
					assert.Zero(t, messagesStarting(h.warnings, waitWarning), "the wait is not said for a sender that is out for another reason")
				}
			})
		}
	}
}

func TestEmailNodeExecutor_StickyWhenFull_ARetryAfterARejectionMovesAsToday(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	stateRecord(t, executor, stickyWaitDomains(), map[string]int{"alpha.example": 480})
	provider, integrationID, err := h.workspace.GetEmailProviderWithIntegrationID(true)
	require.NoError(t, err)
	entries := stickyWaitEntries()

	pickOf := func(whenFull *domain.SenderPoolWhenFull, email, exclude string, preferOtherDomain bool) (string, string) {
		pool := poolOf(domain.SenderPoolModeSticky, entries...)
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
	wait := domain.SenderPoolWhenFullWait
	canSend := map[string]bool{"sender-a": false, "sender-b": true, "sender-c": true}

	checked := 0
	for i := 0; i < 1000; i++ {
		email := probeAddress(i)
		if stickyExpected(entries, everySender(entries), email) != "sender-a" {
			continue
		}
		// The person's own sender is full, and the sender that was rejected on the last send is another: a
		// sender-side rejection's retry (an exclusion), a content rejection's (an exclusion, and a preference
		// for another domain), and the preference alone, which no retry makes but the pick guards against.
		// The sender the retry must go to is fixed: the only one left that can send, or the one the hash gives.
		for _, retry := range []struct {
			exclude           string
			preferOtherDomain bool
			want              string
		}{
			{"b@bravo.example", false, "sender-c"},
			{"b@bravo.example", true, "sender-c"},
			{"c@charlie.example", false, "sender-b"},
			{"c@charlie.example", true, "sender-b"},
			{"", true, stickyExpected(entries, canSend, email)},
		} {
			got, gotWait := pickOf(&wait, email, retry.exclude, retry.preferOtherDomain)
			assert.Equal(t, retry.want, got, "%s excluding %q: a retry goes to another sender", email, retry.exclude)
			assert.Empty(t, gotWait, "%s: and does not wait for the full one", email)
		}
		checked++
	}
	assert.Equal(t, 304, checked)

	// The same people, not retrying, wait
	for i := 0; i < 1000; i++ {
		email := probeAddress(i)
		if stickyExpected(entries, everySender(entries), email) == "sender-a" {
			picked, gotWait := pickOf(&wait, email, "", false)
			assert.Empty(t, picked)
			assert.Equal(t, "sticky_sender_full", gotWait)
			move := domain.SenderPoolWhenFullMove
			picked, gotWait = pickOf(&move, email, "", false)
			assert.Equal(t, stickyExpected(entries, canSend, email), picked, "when_full move places them among the others")
			assert.Empty(t, gotWait)
			break
		}
	}
}

func TestEmailNodeExecutor_StickyWhenFull_WorksOnAPoolNarrowedToTheRecipientsProvider(t *testing.T) {
	// sender-a does not serve Microsoft, so an outlook.com recipient is placed on a pool of sender-b and sender-c
	entries := []domain.SenderPoolEntry{
		{SenderID: "sender-a", Weight: 31, ExceptGroups: []domain.DestinationGroup{domain.DestinationGroupMicrosoft}},
		entry("sender-b", 31), entry("sender-c", 38),
	}
	narrowedEntries := entries[1:]

	pool := poolOf(domain.SenderPoolModeSticky, entries...)
	wait := domain.SenderPoolWhenFullWait
	pool.WhenFull = &wait
	kept := poolForRecipientGroup(pool, "probe0001@outlook.com")
	require.NotNil(t, kept)
	require.NotSame(t, pool, kept, "the pool is narrowed to a copy")
	assert.Len(t, kept.Senders, 2)
	assert.True(t, kept.WaitsWhenFull(), "the copy keeps the switch")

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
		if stickyExpected(narrowedEntries, everySender(narrowedEntries), email) == "sender-b" {
			require.Equal(t, "", sender, "%s is a person of the held sender of the narrowed pool", email)
			require.Equal(t, "sticky_sender_held", result.Output["skip_reason"])
			held++
			continue
		}
		require.Equal(t, "sender-c", sender, "%s is a person of the sender that is free", email)
		sent++
	}
	// worked out outside this code, from the hash of the narrowed pool: 140 of the 300 are on sender-b, 160 on sender-c
	assert.Equal(t, 140, held)
	assert.Equal(t, 160, sent)
}

// emailStepAlreadyHeldFor suppresses a re-check only when the step is held for the reason it was held for.
func TestEmailStepAlreadyHeldFor_ComparesTheReason(t *testing.T) {
	held := func(reason string) map[string]interface{} {
		return map[string]interface{}{"email_node1": map[string]interface{}{"skip_reason": reason}}
	}
	reasons := []string{"sticky_sender_full", "sticky_sender_held", "sender_domain_not_eligible", "integration_off", "sender_reject_no_other_sender", "sender_pool_none_can_send"}
	for _, before := range reasons {
		for _, now := range reasons {
			assert.Equal(t, before == now, emailStepAlreadyHeldFor(held(before), "email_node1", now),
				"held for %s, found held for %s: written to the history again when it changed", before, now)
		}
	}
	assert.False(t, emailStepAlreadyHeldFor(nil, "email_node1", "sticky_sender_full"), "no pass before")
	assert.False(t, emailStepAlreadyHeldFor(held("something_else"), "email_node1", "sticky_sender_full"))
	assert.False(t, emailStepAlreadyHeldFor(held("sticky_sender_full"), "email_node1", ""))
	assert.False(t, emailStepAlreadyHeldFor(held("sticky_sender_full"), "email_node2", "sticky_sender_full"), "another step's pass says nothing")
}

func TestEmailNodeExecutor_StickyWhenFull_TheStoredReasonFollowsTheRealOne(t *testing.T) {
	h := newPoolExecutorHarness(t)
	h.workspace = stickyWaitWorkspace()
	executor := h.newExecutor()
	records := stickyWaitDomains()
	sends := map[string]int{}
	stateRecord(t, executor, records, sends)
	clock := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
	executor.now = func() time.Time { return clock }
	config := stickyConfig("wait", stickyWaitEntries()...)
	onA := stickyOwnedBy(stickyWaitEntries(), "sender-a", 1)[0]
	look := func(previous map[string]interface{}) *NodeExecutionResult {
		clock = clock.Add(sendCountsTTL + time.Second)
		sender, result := h.pass(executor, "email_node1", config, onA, previous)
		assert.Empty(t, sender)
		return result
	}
	held := func() {
		reason := "Bird refusing logins, 14 Dec"
		records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	}

	sends["alpha.example"] = 480
	first := look(nil)
	assert.Equal(t, "sticky_sender_full", first.Output["skip_reason"])
	assert.False(t, first.SuppressLog, "the first pass of a wait is written to the history")
	again := look(first.Output)
	assert.Equal(t, "sticky_sender_full", again.Output["skip_reason"])
	assert.True(t, again.SuppressLog, "a look that finds the same reason is not")

	// The domain, still at its cap, is now held by a person: the real reason is another, and the stored output follows it
	held()
	becameHeld := look(again.Output)
	assert.Equal(t, "sticky_sender_held", becameHeld.Output["skip_reason"])
	assert.False(t, becameHeld.SuppressLog, "a look that finds another reason is written, so the stored output and the count are the real ones")
	assert.True(t, look(becameHeld.Output).SuppressLog, "and the next look at the new reason is not")

	// The hold is lifted but the cap is still spent: back to full, written again
	records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateActive, nil, ""
	backToFull := look(becameHeld.Output)
	assert.Equal(t, "sticky_sender_full", backToFull.Output["skip_reason"])
	assert.False(t, backToFull.SuppressLog)
}

// The end of a wait is said when the people of its sender no longer wait for it, however that came about,
// and a read that failed is not an end.
func TestEmailNodeExecutor_StickyWhenFull_TheEndOfAWaitIsSaid(t *testing.T) {
	heldRecord := func(records []domain.SenderDomain) {
		reason := "Bird refusing logins, 14 Dec"
		records[0].State, records[0].StateReason, records[0].StateBy = domain.SenderDomainStateHeldManual, &reason, "user-7"
	}
	ends := func(h *poolExecutorHarness) (count int, domains []interface{}) {
		for i, message := range h.infos {
			if strings.HasPrefix(message, waitInfo) {
				count++
				domains = append(domains, h.infoFor[i]["sender_domain"])
			}
		}
		return count, domains
	}

	for _, how := range []string{"removed", "off", "blocked"} {
		t.Run("the sender "+how+" while its people wait: they move, the end is said once, and the next wait is said again", func(t *testing.T) {
			h := newPoolExecutorHarness(t)
			h.workspace = stickyWaitWorkspace()
			executor := h.newExecutor()
			records := stickyWaitDomains()
			heldRecord(records)
			stateRecord(t, executor, records, nil)
			config := stickyConfig("wait", stickyWaitEntries()...)
			people := stickyOwnedBy(stickyWaitEntries(), "sender-a", 4)

			sender, result := h.pass(executor, "email_node1", config, people[0], nil)
			require.Empty(t, sender)
			require.Equal(t, "sticky_sender_held", result.Output["skip_reason"])
			require.Equal(t, 1, messagesStarting(h.warnings, waitWarning))
			count, _ := ends(h)
			require.Zero(t, count)

			// sender-a leaves: its people go to another sender, as ever, and the wait that was said is over
			makeUnavailable(h.workspace, "sender-a", how)
			for _, email := range people[:2] {
				moved, _ := h.pass(executor, "email_node1", config, email, nil)
				assert.Contains(t, []string{"sender-b", "sender-c"}, moved, "%s moves to another sender", email)
			}
			count, domains := ends(h)
			assert.Equal(t, 1, count, "the end is said once, not for each person")
			assert.Equal(t, []interface{}{"alpha.example"}, domains, "and names the domain the wait was said for, which the sender no longer names")
			assert.Equal(t, 1, messagesStarting(h.warnings, waitWarning))

			// The sender comes back and its domain is held again: a new wait is a new line
			*h.workspace = *stickyWaitWorkspace()
			sender, _ = h.pass(executor, "email_node1", config, people[2], nil)
			assert.Empty(t, sender)
			assert.Equal(t, 2, messagesStarting(h.warnings, waitWarning), "the key was re-armed by the end")
		})
	}

	t.Run("a person of a sender that never waited moves without an end being said", func(t *testing.T) {
		h := newPoolExecutorHarness(t)
		h.workspace = stickyWaitWorkspace()
		makeUnavailable(h.workspace, "sender-a", "removed")
		executor := h.newExecutor()
		stateRecord(t, executor, stickyWaitDomains(), nil)
		config := stickyConfig("wait", stickyWaitEntries()...)
		for _, email := range stickyOwnedBy(stickyWaitEntries(), "sender-a", 3) {
			moved, _ := h.pass(executor, "email_node1", config, email, nil)
			assert.NotEmpty(t, moved)
		}
		count, _ := ends(h)
		assert.Zero(t, count)
	})

	flaky := func(t *testing.T, executor *EmailNodeExecutor, records []domain.SenderDomain, sends map[string]int, failRecords, failCounts *bool) {
		ctrl := gomock.NewController(t)
		repo := mocks.NewMockSenderDomainRepository(ctrl)
		repo.EXPECT().List(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) ([]domain.SenderDomain, error) {
			if *failRecords {
				return nil, errors.New("connection lost")
			}
			return records, nil
		}).AnyTimes()
		repo.EXPECT().SendCountsSince(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, names []string, _ time.Time) (map[string]int, error) {
				if *failCounts {
					return nil, errors.New("connection lost")
				}
				read := map[string]int{}
				for _, name := range names {
					read[name] = sends[name]
				}
				return read, nil
			}).AnyTimes()
		executor.SetSenderDomainRepo(repo)
	}
	for _, tc := range []struct {
		name  string
		fail  string
		begin func(records []domain.SenderDomain, sends map[string]int)
		end   func(records []domain.SenderDomain, sends map[string]int)
	}{
		{"the domain records cannot be read", "records",
			func(records []domain.SenderDomain, _ map[string]int) { heldRecord(records) },
			func(records []domain.SenderDomain, _ map[string]int) {
				records[0].State, records[0].StateReason = domain.SenderDomainStateActive, nil
			}},
		{"the day's sends cannot be read", "counts",
			func(_ []domain.SenderDomain, sends map[string]int) { sends["alpha.example"] = 480 },
			func(_ []domain.SenderDomain, sends map[string]int) { sends["alpha.example"] = 0 }},
	} {
		t.Run(tc.name+": that is not a recovery, no end is said and the wait stays said", func(t *testing.T) {
			h := newPoolExecutorHarness(t)
			h.workspace = stickyWaitWorkspace()
			executor := h.newExecutor()
			clock := time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC)
			executor.now = func() time.Time { return clock }
			records, sends := stickyWaitDomains(), map[string]int{}
			var failRecords, failCounts bool
			flaky(t, executor, records, sends, &failRecords, &failCounts)
			config := stickyConfig("wait", stickyWaitEntries()...)
			onA := stickyOwnedBy(stickyWaitEntries(), "sender-a", 1)[0]
			look := func() string {
				clock = clock.Add(sendCountsTTL + time.Second)
				sender, _ := h.pass(executor, "email_node1", config, onA, nil)
				return sender
			}

			// the domain is held, or its day is spent, and its person waits: the wait is said
			tc.begin(records, sends)
			assert.Equal(t, "", look(), "the wait begins")
			require.Equal(t, 1, messagesStarting(h.warnings, waitWarning))

			// the next look cannot read what it needs: nothing is held back (a read that fails is not a hold) but nothing is said
			failRecords, failCounts = tc.fail == "records", tc.fail == "counts"
			assert.Equal(t, "sender-a", look(), "a pick that cannot read holds no sender back")
			count, _ := ends(h)
			assert.Zero(t, count, "a read that failed is not a recovery, so no end is said")

			// the reads work again and the domain is still held, or still full: the wait goes on, and is not said twice
			failRecords, failCounts = false, false
			assert.Equal(t, "", look())
			assert.Equal(t, 1, messagesStarting(h.warnings, waitWarning), "the key was kept through the failed look")
			count, _ = ends(h)
			assert.Zero(t, count)

			// a look that could read the domain finds it free: the end is said, once
			tc.end(records, sends)
			assert.Equal(t, "sender-a", look())
			count, domains := ends(h)
			assert.Equal(t, 1, count)
			assert.Equal(t, []interface{}{"alpha.example"}, domains)
		})
	}
}

// A step's config keeps whatever was saved and is validated on every execution: a stored empty when_full is
// move, with any mode, and never fails a journey.
func TestEmailNodeExecutor_StickyWhenFull_AStoredEmptyValueIsMove(t *testing.T) {
	entries := stickyWaitEntries()
	canSend := map[string]bool{"sender-a": false, "sender-b": true, "sender-c": true}
	for _, mode := range []domain.SenderPoolMode{domain.SenderPoolModeSticky, domain.SenderPoolModeSequential, domain.SenderPoolModeRandom} {
		t.Run(string(mode), func(t *testing.T) {
			h := newPoolExecutorHarness(t)
			h.workspace = stickyWaitWorkspace()
			executor := h.newExecutor()
			stateRecord(t, executor, stickyWaitDomains(), map[string]int{"alpha.example": 480})
			config := senderPoolConfig(poolOf(mode, entries...), nil)
			config["sender_pool"].(map[string]interface{})["when_full"] = ""

			for _, email := range stickyOwnedBy(entries, "sender-a", 20) {
				sender, result := h.pass(executor, "email_node1", config, email, nil)
				require.NotEmpty(t, sender, "%s: a stored empty value does not hold the person", email)
				assert.Nil(t, result.ScheduledAt)
				assert.NotEqual(t, "sender-a", sender, "sender-a is full, so the person is placed among the others")
				if mode == domain.SenderPoolModeSticky {
					assert.Equal(t, stickyExpected(entries, canSend, email), sender, "%s is placed as with no field", email)
				}
			}
			assert.Zero(t, messagesStarting(h.warnings, waitWarning))
		})
	}
}

func TestStickyWaitMemory_IsBoundedAndForgetsWhenTheWaitEnds(t *testing.T) {
	var memory stickyWaitMemory

	memory.remember("ws/auto/step/sticky-owner/sender-a", "alpha.example")
	senderDomain, ok := memory.forget("ws/auto/step/sticky-owner/sender-a")
	assert.True(t, ok)
	assert.Equal(t, "alpha.example", senderDomain)
	_, ok = memory.forget("ws/auto/step/sticky-owner/sender-a")
	assert.False(t, ok, "the entry went when the wait ended")
	assert.Empty(t, memory.domains)

	// the same key said again does not grow it
	for i := 0; i < 3*maxStickyWaits; i++ {
		memory.remember("one-key", "alpha.example")
	}
	assert.Len(t, memory.domains, 1)

	// filling it to the bound keeps every entry; one more past the bound starts it afresh, so a stream of
	// distinct waits never grows it without limit
	memory = stickyWaitMemory{}
	for i := 0; i < maxStickyWaits; i++ {
		memory.remember(fmt.Sprintf("key-%d", i), "alpha.example")
	}
	require.Len(t, memory.domains, maxStickyWaits)
	memory.remember("one-more", "bravo.example")
	assert.Len(t, memory.domains, 1)
	senderDomain, ok = memory.forget("one-more")
	assert.True(t, ok)
	assert.Equal(t, "bravo.example", senderDomain)
	for i := 0; i < 5*maxStickyWaits; i++ {
		memory.remember(fmt.Sprintf("later-%d", i), "alpha.example")
		require.LessOrEqual(t, len(memory.domains), maxStickyWaits)
	}
}
