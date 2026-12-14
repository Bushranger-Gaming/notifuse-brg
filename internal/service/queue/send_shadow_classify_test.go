package queue

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// How the comparison names a disagreement. The known differences are decided from the facts (the same facts asked at the moment of
// the last look, the window the round looks ahead by, a read that failed), never from a text; anything else is unexplained.

type putBackWorld struct {
	world  *tableWorld
	worker *EmailQueueWorker
	lane   *laneShadow
	facts  domain.SendFacts
}

func newPutBackWorld(t *testing.T, world *tableWorld) *putBackWorld {
	t.Helper()
	worker, reads := world.reads()
	require.True(t, reads.recordsOK && reads.capsOK && reads.nightOK)
	asked := []askedLane{
		{integrationID: tableIntegration, senderDomain: "plain.example.com", group: domain.DestinationGroupOther},
		{integrationID: tableIntegration, senderDomain: "warm.example.com", group: domain.DestinationGroupOther},
	}
	facts := newShadowFacts(worker, world.workspace, reads, asked)
	round := &roundShadow{s: worker.shadow, workspace: world.workspace, reads: reads, start: facts}
	return &putBackWorld{world: world, worker: worker, facts: facts.get(),
		lane: &laneShadow{r: round, integration: &world.workspace.Integrations[0], facts: facts}}
}

func (p *putBackWorld) classify(name string, campaign domain.CampaignRef, old domain.SendCode, lookedAt time.Time) (string, bool) {
	q := domain.SendQuestion{Scope: domain.ScopeEmail, Integration: tableIntegration, SenderDomain: name, Group: domain.DestinationGroupOther,
		SourceType: domain.EmailQueueSourceBroadcast, SourceID: campaign.ID}
	waits := p.worker.shadow.decide(p.facts, q)
	return p.worker.shadow.classifyPutBack(p.lane, p.facts, q, old, lookedAt, waits, false)
}

var shadowCampaign = domain.CampaignRef{Kind: domain.CampaignKindBroadcast, ID: "friday"}

func TestShadowClassify_PutBack_BeganMeanwhile(t *testing.T) {
	t.Run("a night pause that began between the reads and the last look", func(t *testing.T) {
		// The workspace's pause begins at 01:00 in Brisbane, 15:00 UTC. The round read at 14:59:50.
		world := newTableWorld(t)
		world.now = time.Date(2026, 12, 13, 14, 59, 50, 0, time.UTC)
		p := newPutBackWorld(t, world)

		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeNightPause, time.Date(2026, 12, 13, 15, 0, 5, 0, time.UTC))
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffBeganMeanwhile, name)

		name, differs = p.classify("plain.example.com", shadowCampaign, domain.SendCodeNightPause, time.Date(2026, 12, 13, 14, 59, 55, 0, time.UTC))
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name, "the pause had not begun at the last look either: nothing explains it")
	})

	t.Run("a day that turned: a warming domain's day is not judged yet after the reset", func(t *testing.T) {
		// The sending day turns at 22:00 UTC. The round read at 21:59:50, when the domain's day was judged. The workspace's pause ends at that moment too
		// (08:00 in Brisbane), so the warming domain is one that never pauses: nothing else is in the round's answer.
		world := newTableWorld(t)
		world.now = time.Date(2026, 12, 13, 21, 59, 50, 0, time.UTC)
		world.own(domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "warm.example.com", Mode: domain.NightPauseModeNever})
		p := newPutBackWorld(t, world)
		require.False(t, p.facts.Records.Value.Unjudged["warm.example.com"])

		name, differs := p.classify("warm.example.com", shadowCampaign, domain.SendCodeWarmupNotJudged, time.Date(2026, 12, 13, 22, 0, 5, 0, time.UTC))
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffBeganMeanwhile, name)
	})
}

func TestShadowClassify_PutBack_TwoSeconds(t *testing.T) {
	// The day's limit is 100 and 100 sends are in it; the oldest leaves the 24 hours after the time given.
	oldestLeavesIn := func(wait time.Duration) *putBackWorld {
		world := newTableWorld(t)
		sends := domain.DomainSends{ByGroup: map[domain.DestinationGroup][]time.Time{}}
		for i := 0; i < 100; i++ {
			sends.ByGroup[domain.DestinationGroupOther] = append(sends.ByGroup[domain.DestinationGroupOther],
				world.now.Add(-domain.SenderDomainCapWindow+wait+time.Duration(i)*time.Second))
		}
		world.sends["plain.example.com"] = sends
		return newPutBackWorld(t, world)
	}

	t.Run("a place comes free inside the round's window", func(t *testing.T) {
		p := oldestLeavesIn(time.Second)
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffTwoSeconds, name)
	})
	t.Run("the day is spent for longer: the function says so too", func(t *testing.T) {
		p := oldestLeavesIn(10 * time.Second)
		_, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.False(t, differs)
	})
	t.Run("a day that is not spent at all is unexplained", func(t *testing.T) {
		p := newPutBackWorld(t, newTableWorld(t))
		name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
		assert.True(t, differs)
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
}

func TestShadowClassify_PutBack_NotRead(t *testing.T) {
	world := newTableWorld(t)
	world.failSeed = map[string]bool{"plain.example.com": true}
	p := newPutBackWorld(t, world)
	name, differs := p.classify("plain.example.com", shadowCampaign, domain.SendCodeDomainDaySpent, p.world.now)
	assert.True(t, differs)
	assert.Equal(t, domain.SendDiffNotRead, name, "a limit of 0 that is a failed read")
}

func TestShadowClassify_PutBack_EverythingElseIsUnexplained(t *testing.T) {
	p := newPutBackWorld(t, newTableWorld(t))
	for _, old := range []domain.SendCode{domain.SendCodeDomainHeld, domain.SendCodeMarketingPaused, domain.SendCodeNightPause, domain.SendCodeWarmupNotJudged} {
		name, differs := p.classify("plain.example.com", shadowCampaign, old, p.world.now)
		assert.True(t, differs, old)
		assert.Equal(t, domain.SendDiffUnexplained, name, old)
	}
}

func TestShadowClassify_Groups(t *testing.T) {
	wait := func(codes ...domain.SendCode) []domain.Wait {
		var waits []domain.Wait
		for _, code := range codes {
			item := domain.Wait{Code: code}
			if code == domain.SendCodeUnknown {
				// What a failed read of the sends of the sender domain's day says of itself.
				item.Detail = "could not be read: " + domain.UnreadDay
			}
			waits = append(waits, item)
		}
		return waits
	}
	cases := []struct {
		name  string
		hits  []string
		waits []domain.Wait
		want  string // "" is no difference
	}{
		{"fetched and may go", nil, nil, ""},
		{"fetched and the function says wait", nil, wait(domain.SendCodeDomainDaySpent), domain.SendDiffUnexplained},
		{"left out by the domain's spent day, which is the day", []string{ruleDomainSpent}, wait(domain.SendCodeDomainDaySpent), ""},
		{"left out by the domain's pace window, which is its room", []string{ruleDomainSpent}, wait(domain.SendCodeDomainRoomFull), ""},
		{"left out by a group, the function says the room", []string{ruleGroupFull}, wait(domain.SendCodeProviderRoomFull, domain.SendCodeProviderShareFull), ""},
		{"a reason more that the lane would have written down", []string{ruleGroupFull}, wait(domain.SendCodeProviderRoomFull, domain.SendCodeDomainHeld), domain.SendDiffUnexplained},
		{"a night pause the lane did not see", []string{ruleDomainSpent}, wait(domain.SendCodeNightPause, domain.SendCodeDomainDaySpent), domain.SendDiffUnexplained},
		{"a failed read does not excuse a missing hold beside it", []string{ruleDomainHeld, ruleDomainSpent}, wait(domain.SendCodeUnknown), domain.SendDiffUnexplained},
		{"left out by a hold, the function does not know it", []string{ruleDomainHeld}, wait(domain.SendCodeDomainDaySpent), domain.SendDiffUnexplained},
		{"left out by two rules, one of them missing", []string{ruleDomainHeld, rulePairShare}, wait(domain.SendCodeDomainHeld), domain.SendDiffUnexplained},
		{"left out by two rules, both there", []string{ruleDomainHeld, rulePairShare}, wait(domain.SendCodeDomainHeld, domain.SendCodeProviderShareFull), ""},
		{"a limit of 0 that is a failed read", []string{ruleDomainSpent}, wait(domain.SendCodeUnknown), domain.SendDiffNotRead},
		{"the unchecked share that could not be counted", []string{rulePairUnchecked}, wait(domain.SendCodeUnknown), domain.SendDiffNotRead},
		{"a hold is not a count: unknown is not an excuse", []string{ruleDomainHeld}, wait(domain.SendCodeUnknown), domain.SendDiffUnexplained},
		{"the night pause or all marketing paused", []string{ruleNightWorkspace}, wait(domain.SendCodeMarketingPaused), ""},
		{"a round nobody could read", []string{ruleReadFailed}, wait(domain.SendCodeUnknown), ""},
		{"an integration that is off", []string{ruleIntegrationOff}, wait(domain.SendCodeIntegrationOff), ""},
		{"a circuit that is open", []string{ruleBreaker}, wait(domain.SendCodeProviderErrors), ""},
		{"a circuit that is open and the function lets go", []string{ruleBreaker}, nil, domain.SendDiffUnexplained},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, differs := classifyGroup(c.hits, c.waits, containsAny([]string{ruleReadFailed, ruleIntegrationOff, ruleBreaker}, c.hits), true)
			assert.Equal(t, c.want != "", differs)
			assert.Equal(t, c.want, name)
		})
	}
}

// "Unknown" about something else does not make a missing limit a failed read, and a lane that stopped at its first rule is not held to the
// others.
func TestShadowClassify_Groups_WhatIsNoExcuse(t *testing.T) {
	unknown := []domain.Wait{{Code: domain.SendCodeUnknown}}
	name, _ := classifyGroup([]string{ruleDomainSpent}, unknown, false, false)
	assert.Equal(t, domain.SendDiffUnexplained, name)
	held := []domain.Wait{{Code: domain.SendCodeDomainHeld}, {Code: domain.SendCodeProviderRoomFull}}
	_, differs := classifyGroup([]string{ruleGroupFull}, held, true, false)
	assert.False(t, differs)
}

// A sender that sends one email a minute has nothing due in most of its rounds. Those say nothing of the groups, and leave the last
// answer where it is; the groups of the integration are compared, and one with no answer at all is counted as not compared.
func TestShadowGroups_TheIdleRoundsOfASlowSenderKeepItsAnswer(t *testing.T) {
	world := newTableWorld(t)
	worker, reads := world.reads()
	store := newMemoryStore()
	worker.SetSendDecisionStore(store)
	world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
	group := domain.WaitingGroup{IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Group: domain.DestinationGroupOther,
		SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday", Count: 3, ExampleEntryID: "e-1"}
	idle := func() {
		lane := worker.shadowBeginRound(world.workspace, reads).lane(world.integration)
		lane.notFetched()
		lane.publish()
	}
	compare := func() {
		space := worker.shadow.spaceOf(tableWorkspace)
		worker.shadow.compareGroups(space, tableWorkspace, []domain.WaitingGroup{group}, worker.clock())
		worker.ShadowFlushNow(tableWorkspace)
	}

	idle()
	compare()
	assert.Zero(t, store.askedAt(domain.SendMomentGroups))
	require.Len(t, store.rows(), 1)
	assert.Equal(t, domain.SendDiffNotCompared, store.rows()[0].Name)

	lane := worker.shadowBeginRound(world.workspace, reads).lane(world.integration)
	lane.leftOut(nil, []string{"plain.example.com"}, nil, nil, nil, nil)
	lane.publish()
	for i := 0; i < 50; i++ {
		idle()
	}
	compare()
	assert.Equal(t, int64(1), store.askedAt(domain.SendMomentGroups), "the answer of the one round that fetched is still there")
}

func TestShadowGroups_WhatTheFetchLeftOut(t *testing.T) {
	friday := domain.CampaignRef{Kind: domain.CampaignKindBroadcast, ID: "friday"}
	filter := &domain.NightPauseFetchFilter{
		CampaignsOwn: []domain.CampaignRef{{Kind: domain.CampaignKindAutomation, ID: "welcome"}}, CampaignsPaused: nil,
		DomainsOwn: []string{"own.example.com"}, DomainsPaused: []string{"own.example.com"}, WorkspacePaused: true,
	}
	t.Run("the night pause, level by level", func(t *testing.T) {
		welcome := domain.CampaignRef{Kind: domain.CampaignKindAutomation, ID: "welcome"}
		assert.Equal(t, "", nightRuleOf(filter, welcome, "plain.example.com"), "a campaign with a rule of its own that does not hold is not held by the workspace's")
		assert.Equal(t, ruleNightDomain, nightRuleOf(filter, friday, "own.example.com"), "a sender with a rule of its own that holds")
		assert.Equal(t, ruleNightWorkspace, nightRuleOf(filter, friday, "plain.example.com"), "no rule of its own: the workspace's")
		assert.Equal(t, "", nightRuleOf(filter, friday, ""), "a row with no From address is the lane's own check")
		assert.Equal(t, "", nightRuleOf(&domain.NightPauseFetchFilter{DomainsOwn: []string{"own.example.com"}}, friday, "own.example.com"), "an own rule that does not hold")
		assert.Equal(t, "", nightRuleOf(nil, friday, "own.example.com"))
		paused := *filter
		paused.CampaignsPaused = []domain.CampaignRef{welcome}
		assert.Equal(t, ruleNightCampaign, nightRuleOf(&paused, welcome, "plain.example.com"))
		noDomains := &domain.NightPauseFetchFilter{WorkspacePaused: true}
		assert.Equal(t, ruleNightWorkspace, nightRuleOf(noDomains, friday, "plain.example.com"))
	})

	t.Run("a record gives the rules that name the group, and none for a group nobody reached", func(t *testing.T) {
		rec := &laneRecord{groups: map[domain.DestinationGroup]bool{domain.DestinationGroupGmail: true},
			domains: map[string]map[string]bool{"a.example.com": {ruleDomainHeld: true, ruleDomainSpent: true}},
			pairs: map[domain.FullClassPair]string{{Domain: "a.example.com", Class: domain.ShareClassOf(domain.DestinationGroupYahoo)}: rulePairShare,
				{Domain: "a.example.com", Class: domain.ShareClassUncheckedFirst}: rulePairUnchecked},
			reached: map[reachKey]struct{}{{"b.example.com", domain.DestinationGroupApple, domain.EmailQueueSourceBroadcast, "friday", false}: {}}}
		group := func(name string, g domain.DestinationGroup, unchecked bool) domain.WaitingGroup {
			return domain.WaitingGroup{SenderDomain: name, Group: g, SourceType: domain.EmailQueueSourceBroadcast, SourceID: "friday", UncheckedFirst: unchecked}
		}
		hits, ok := rec.hitsFor(group("a.example.com", domain.DestinationGroupGmail, false))
		assert.True(t, ok)
		assert.Equal(t, []string{ruleGroupFull, ruleDomainHeld, ruleDomainSpent}, hits)
		hits, _ = rec.hitsFor(group("a.example.com", domain.DestinationGroupYahoo, true))
		assert.Equal(t, []string{ruleDomainHeld, ruleDomainSpent, rulePairShare, rulePairUnchecked}, hits)
		hits, ok = rec.hitsFor(group("b.example.com", domain.DestinationGroupApple, false))
		assert.True(t, ok, "fetched rows of the group: the lane's answer is that it goes")
		assert.Empty(t, hits)
		_, ok = rec.hitsFor(group("b.example.com", domain.DestinationGroupOther, false))
		assert.False(t, ok, "no row of it was fetched and nothing left it out: the lane has no answer")

		hits, ok = (&laneRecord{allOut: ruleBreaker}).hitsFor(group("x", domain.DestinationGroupOther, false))
		assert.True(t, ok)
		assert.Equal(t, []string{ruleBreaker}, hits)
		_, ok = (&laneRecord{notAsked: true}).hitsFor(group("x", domain.DestinationGroupOther, false))
		assert.False(t, ok)
	})
}

func TestShadowClassify_Pool(t *testing.T) {
	flow := []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld, domain.SendCodeDomainDaySpent}
	broadcast := []domain.SendCode{domain.SendCodeIntegrationOff, domain.SendCodeDomainHeld}

	ask := func(world *tableWorld, mutate func(a *domain.PoolSenderAsk)) (string, string) {
		worker, reads := world.reads()
		store := newMemoryStore()
		worker.SetSendDecisionStore(store)
		world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
		require.NotNil(t, worker.shadowBeginRound(world.workspace, reads))
		require.True(t, worker.shadow.Enabled(tableWorkspace))
		a := domain.PoolSenderAsk{Pool: domain.SendPoolFlow, IntegrationID: tableIntegration, SenderDomain: "plain.example.com", Free: true, Checked: flow, RecordsRead: true, CountsRead: true,
			Limit: world.limitOf("plain.example.com"), LimitKnown: true}
		mutate(&a)
		worker.shadow.PoolSenderAsked(tableWorkspace, a)
		worker.ShadowFlushNow(tableWorkspace)
		rows := store.rows()
		require.LessOrEqual(t, len(rows), 1)
		require.Equal(t, int64(1), store.askedAt(domain.SendMomentPool))
		if len(rows) == 0 {
			return "", ""
		}
		return rows[0].Name, rows[0].OldCode + " -> " + rows[0].NewCode
	}

	t.Run("agree: free and free", func(t *testing.T) {
		name, _ := ask(newTableWorld(t), func(a *domain.PoolSenderAsk) {})
		assert.Empty(t, name)
	})
	t.Run("agree: held and held", func(t *testing.T) {
		world := newTableWorld(t)
		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
		name, _ := ask(world, func(a *domain.PoolSenderAsk) { a.Free, a.OldCode = false, domain.SendCodeDomainHeld })
		assert.Empty(t, name)
	})
	t.Run("the pool says free and the sender is held: unexplained", func(t *testing.T) {
		world := newTableWorld(t)
		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
		name, words := ask(world, func(a *domain.PoolSenderAsk) {})
		assert.Equal(t, domain.SendDiffUnexplained, name)
		assert.Equal(t, "flow:free -> domain_held", words)
	})
	t.Run("the pool's read of the records failed and it went on: pool_read_failed", func(t *testing.T) {
		name, words := ask(newTableWorld(t), func(a *domain.PoolSenderAsk) { a.RecordsRead = false })
		assert.Equal(t, domain.SendDiffPoolReadFailed, name)
		assert.Equal(t, "flow:free -> unknown", words)
	})
	t.Run("the pool's count of the day failed and it went on: pool_read_failed", func(t *testing.T) {
		name, _ := ask(newTableWorld(t), func(a *domain.PoolSenderAsk) { a.CountsRead = false })
		assert.Equal(t, domain.SendDiffPoolReadFailed, name)
	})
	t.Run("the flow's pool counted the day half a minute ago: pool_count_older, both ways", func(t *testing.T) {
		// The day is 100. Its last three places were taken in the last twenty seconds: the pool's count, read before them, lacks them.
		world := newTableWorld(t)
		world.sent("plain.example.com", domain.DestinationGroupOther, 97, false, time.Hour)
		world.sentAt("plain.example.com", world.ago(5*time.Second), world.ago(10*time.Second), world.ago(20*time.Second))
		name, words := ask(world, func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown = 97, true })
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
		assert.Equal(t, "flow:free -> domain_day_spent", words)
		name, _ = ask(world, func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown = 100, true })
		assert.Equal(t, domain.SendDiffUnexplained, name, "with the same count nothing explains it")

		// The other way: two sends left the 24 hours in the last twenty seconds, and the pool, which read before, still has them.
		world = newTableWorld(t)
		world.sent("plain.example.com", domain.DestinationGroupOther, 98, false, time.Hour)
		world.sentAt("plain.example.com", world.ago(domain.SenderDomainCapWindow+10*time.Second), world.ago(domain.SenderDomainCapWindow+20*time.Second))
		spent := func(counted int) func(a *domain.PoolSenderAsk) {
			return func(a *domain.PoolSenderAsk) {
				a.Free, a.OldCode, a.Counted, a.CountKnown = false, domain.SendCodeDomainDaySpent, counted, true
			}
		}
		name, words = ask(world, spent(100))
		assert.Equal(t, domain.SendDiffPoolCountOlder, name)
		assert.Equal(t, "flow:domain_day_spent -> may_go", words)
		name, _ = ask(world, spent(98))
		assert.Equal(t, domain.SendDiffUnexplained, name)

		world.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
		name, _ = ask(world, func(a *domain.PoolSenderAsk) { a.Counted, a.CountKnown = 97, true })
		assert.Equal(t, domain.SendDiffUnexplained, name, "an older count never explains a hold")
	})
	t.Run("the broadcast's pool never looks at the day: only its checks are compared", func(t *testing.T) {
		world := newTableWorld(t)
		world.sent("plain.example.com", domain.DestinationGroupOther, 100, false, time.Hour) // the day is spent
		name, _ := ask(world, func(a *domain.PoolSenderAsk) { a.Pool, a.Checked = domain.SendPoolBroadcast, broadcast })
		assert.Empty(t, name, "the day is not one of the checks the broadcast's pool makes")
		name, words := ask(world, func(a *domain.PoolSenderAsk) {})
		assert.Equal(t, domain.SendDiffUnexplained, name, "the flow's pool does, and says free")
		assert.Equal(t, "flow:free -> domain_day_spent", words)
	})
	t.Run("the pool counts the day spent where a place comes free inside the window: two_seconds", func(t *testing.T) {
		world := newTableWorld(t)
		sends := domain.DomainSends{ByGroup: map[domain.DestinationGroup][]time.Time{}}
		for i := 0; i < 100; i++ {
			sends.ByGroup[domain.DestinationGroupOther] = append(sends.ByGroup[domain.DestinationGroupOther], world.now.Add(-domain.SenderDomainCapWindow+time.Second+time.Duration(i)*time.Second))
		}
		world.sends["plain.example.com"] = sends
		name, _ := ask(world, func(a *domain.PoolSenderAsk) { a.Free, a.OldCode = false, domain.SendCodeDomainDaySpent })
		assert.Equal(t, domain.SendDiffTwoSeconds, name)
	})
	t.Run("the pool says it is off and it is on: unexplained", func(t *testing.T) {
		name, _ := ask(newTableWorld(t), func(a *domain.PoolSenderAsk) { a.Free, a.OldCode = false, domain.SendCodeIntegrationOff })
		assert.Equal(t, domain.SendDiffUnexplained, name)
	})
	t.Run("with the rule off the pool is not called", func(t *testing.T) {
		world := newTableWorld(t)
		worker, reads := world.reads()
		worker.SetSendDecisionStore(newMemoryStore())
		assert.Nil(t, worker.shadowBeginRound(world.workspace, reads))
		assert.False(t, worker.shadow.Enabled(tableWorkspace))
	})
}

// A way to put an email back that no row of the table knows is counted as unexplained, so a new release of a claim cannot go uncounted. The
// words every release in worker.go writes are read from the file and each must have its row.
func TestShadowCodes_EveryReasonTheWorkerWritesHasARow(t *testing.T) {
	source, err := os.ReadFile("worker.go")
	require.NoError(t, err)
	text := string(source)

	var reasons []string
	for _, match := range regexp.MustCompile(`"claim released: ([^"]+)"`).FindAllStringSubmatch(text, -1) {
		reasons = append(reasons, "claim released: "+match[1])
	}
	for _, match := range regexp.MustCompile(`moveAside\(workspace, integration, entry, "([^"]+)"`).FindAllStringSubmatch(text, -1) {
		reasons = append(reasons, "claim released: "+match[1])
	}
	for _, match := range regexp.MustCompile(`settleNotEligible\(workspace, entry, [^"]*"([^"]+)"`).FindAllStringSubmatch(text, -1) {
		reasons = append(reasons, match[1])
	}
	require.NotEmpty(t, reasons)
	for _, reason := range reasons {
		if strings.HasSuffix(reason, ": ") {
			continue // the first words of a reason that goes on with a detail: the rows below are asked with the details
		}
		_, known := putBackKindOf(reason)
		assert.True(t, known, "the reason %q has no row in the table of putBackKinds", reason)
	}
	// the one the panic path writes, which is not a literal
	_, known := putBackKindOf("claim released: processing the email failed unexpectedly: boom")
	assert.True(t, known)
	// the sender domain's own words are matched, whatever the record's reason says
	for _, reason := range []string{"claim released: the sender domain cannot send now: sender domain held (held_manual): vacation",
		"claim released: the sender domain cannot send now: sender domain's day cap spent: 100 sent of 100 today",
		"claim released: the sender domain cannot send now: sender domain's day cap is 0: its mail waits until the cap is raised"} {
		kind, known := putBackKindOf(reason)
		assert.True(t, known, reason)
		assert.NotEmpty(t, kind.code, reason)
	}

	// Each rule of the fetch has its codes, and every code a rule names is one of the function's.
	for rule, codes := range ruleCodes {
		require.NotEmpty(t, codes, rule)
		for _, code := range codes {
			assert.Contains(t, domain.SendCodes, code, rule)
		}
	}
}

// A function that is too strict invents a reason. Every email that leaves shows it, and no known name covers it: not the two seconds,
// not what only the last look knows.
func TestShadowClassify_AnInventedReasonIsUnexplained(t *testing.T) {
	names := func(reason string, seconds bool, add domain.SendCode) []string {
		world := newTableWorld(t)
		if seconds { // the day of 100 is spent, and its oldest send leaves the day inside the round's two seconds
			world.sent("plain.example.com", domain.DestinationGroupOther, 99, false, time.Hour)
			world.sent("plain.example.com", domain.DestinationGroupOther, 1, false, 24*time.Hour-time.Second)
		}
		worker, reads := world.reads()
		store := newMemoryStore()
		worker.SetSendDecisionStore(store)
		worker.shadow.hooks.Store(&shadowHooks{add: add})
		world.workspace.Settings.SendingRules.DecisionShadow = domain.DecisionShadowOn
		entry := capsRow("who@example.net", "plain.example.com")
		entry.IntegrationID = tableIntegration
		lane := worker.shadowBeginRound(world.workspace, reads).lane(world.integration)
		lane.pass([]*domain.EmailQueueEntry{entry})
		lane.attach(entry, false)
		if reason == "" {
			worker.shadow.leaving(entry)
		} else {
			worker.shadow.putBack(entry, reason)
		}
		lane.detach(entry)
		worker.ShadowFlushNow(tableWorkspace)
		var out []string
		for _, row := range store.rows() {
			out = append(out, row.Name)
		}
		return out
	}
	const unsubscribed, daySpent = "claim released: the person unsubscribed after this email was queued",
		"claim released: the sender domain cannot send now: sender domain's day cap spent: 100 sent of 100 today"

	assert.Empty(t, names("", false, ""))
	assert.Equal(t, []string{domain.SendDiffUnexplained}, names("", false, domain.SendCodeDomainHeld))
	assert.Equal(t, []string{domain.SendDiffLastLookOnly}, names(unsubscribed, false, ""))
	assert.Equal(t, []string{domain.SendDiffUnexplained}, names(unsubscribed, false, domain.SendCodeDomainHeld))
	assert.Equal(t, []string{domain.SendDiffTwoSeconds}, names(daySpent, true, ""))
	assert.Equal(t, []string{domain.SendDiffUnexplained}, names(daySpent, true, domain.SendCodeDomainHeld))
}

// What is kept of the words of a reason nobody knows ends before anything that can be an address or a name.
func TestShadowScrubbed(t *testing.T) {
	for reason, want := range map[string]string{
		"claim released: a new reason":                                           "claim released: a new reason",
		"claim released: pq: duplicate key value (email)=(jane.doe@example.com)": "claim released: pq",
		"":                          "",
		strings.Repeat("word ", 60): strings.TrimSpace(strings.Repeat("word ", 20)),
	} {
		assert.Equal(t, want, scrubbed(reason))
	}
}
