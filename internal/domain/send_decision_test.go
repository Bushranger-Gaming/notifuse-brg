package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The facts of a round in which nothing is against the email asked about: DecideSend says it may go.
// Each test then turns one fact, or several, against it.

const (
	decisionIntegration = "intg-1"
	decisionDomain      = "mail.example.com"
)

// decisionNow is 13:00 in Brisbane, outside the default night pause.
var decisionNow = time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)

func decisionLane() LaneKey {
	return LaneKey{Integration: decisionIntegration, Domain: decisionDomain, Group: DestinationGroupGmail}
}

func openFacts() SendFacts {
	return SendFacts{
		Now:       decisionNow,
		NextReset: decisionNow.Add(19 * time.Hour),
		Night: Got(NightFacts{Asked: true, Rule: DefaultNightPauseRule(),
			Rows: map[NightPauseKey]NightPauseRow{}}),
		Records: Got(SenderRecordsFacts{
			ByDomain: map[string]SenderDomain{decisionDomain: {Domain: decisionDomain, State: SenderDomainStateActive}},
			Unjudged: map[string]bool{},
		}),
		Domains: Got(map[string]DomainFacts{decisionDomain: {
			Day: Got(Block{}), Window: Got(Block{}), Unchecked: Got(Block{}),
		}}),
		Integrations: map[string]IntegrationFacts{decisionIntegration: {Enabled: true}},
		Lanes: map[LaneKey]LaneFacts{decisionLane(): {
			Share:   Got(Block{}),
			PerHour: 60,
		}},
	}
}

func decisionQuestion(scope QuestionScope) SendQuestion {
	return SendQuestion{
		Scope:          scope,
		Integration:    decisionIntegration,
		SenderDomain:   decisionDomain,
		Group:          DestinationGroupGmail,
		SourceType:     EmailQueueSourceBroadcast,
		SourceID:       "friday",
		UncheckedFirst: true,
		DueAt:          decisionNow.Add(-time.Minute),
	}
}

func codesOf(waits []Wait) []SendCode {
	codes := make([]SendCode, 0, len(waits))
	for _, wait := range waits {
		codes = append(codes, wait.Code)
	}
	return codes
}

func TestDecideSend_NothingAgainstItMayGo(t *testing.T) {
	for _, scope := range []QuestionScope{ScopeGroup, ScopeEmail, ScopeSender} {
		assert.Empty(t, DecideSend(openFacts(), decisionQuestion(scope)), "scope %d", scope)
	}
}

// What a fact that is against the email gives, as the one thing wrong. Each is also a check the
// list has: the codes of these cases are the list but for the order, the holds and the unknown.
type decisionCase struct {
	name   string
	code   SendCode
	scope  QuestionScope
	facts  func(f *SendFacts)
	ask    func(q *SendQuestion)
	until  *time.Time
	detail string
}

func at(t time.Time) *time.Time { return &t }

func decisionCases() []decisionCase {
	later := decisionNow.Add(7 * time.Minute)
	setDomain := func(f *SendFacts, change func(d *DomainFacts)) {
		domains := map[string]DomainFacts{}
		for name, known := range f.Domains.Value {
			domains[name] = known
		}
		known := domains[decisionDomain]
		change(&known)
		domains[decisionDomain] = known
		f.Domains = Got(domains)
	}
	setLane := func(f *SendFacts, change func(l *LaneFacts)) {
		lanes := map[LaneKey]LaneFacts{}
		for key, known := range f.Lanes {
			lanes[key] = known
		}
		known := lanes[decisionLane()]
		change(&known)
		lanes[decisionLane()] = known
		f.Lanes = lanes
	}
	setRecord := func(f *SendFacts, change func(r *SenderDomain)) {
		records := SenderRecordsFacts{ByDomain: map[string]SenderDomain{}, Unjudged: f.Records.Value.Unjudged}
		for name, known := range f.Records.Value.ByDomain {
			records.ByDomain[name] = known
		}
		record := records.ByDomain[decisionDomain]
		change(&record)
		records.ByDomain[decisionDomain] = record
		f.Records = Got(records)
	}
	return []decisionCase{
		{name: "not due", code: SendCodeNotDue, scope: ScopeEmail, until: at(later),
			ask: func(q *SendQuestion) { q.DueAt = later }},
		{name: "held by a person", code: SendCodeHeldByHand, scope: ScopeEmail, detail: "to check with Sam",
			ask: func(q *SendQuestion) { q.Holds.ByHand, q.Holds.ByHandNote = true, "to check with Sam" }},
		{name: "not checked", code: SendCodeNotChecked, scope: ScopeEmail,
			ask: func(q *SendQuestion) { q.Holds.NotChecked = true }},
		{name: "microsoft backlog", code: SendCodeMicrosoftBacklog, scope: ScopeEmail,
			ask: func(q *SendQuestion) { q.Holds.MicrosoftBacklog = true }},
		{name: "integration off", code: SendCodeIntegrationOff, scope: ScopeSender,
			facts: func(f *SendFacts) {
				f.Integrations = map[string]IntegrationFacts{decisionIntegration: {Enabled: false}}
			}},
		{name: "domain held by a person", code: SendCodeDomainHeld, scope: ScopeSender, detail: "by a person",
			facts: func(f *SendFacts) { setRecord(f, func(r *SenderDomain) { r.State = SenderDomainStateHeldManual }) }},
		{name: "domain held by a block list", code: SendCodeDomainHeld, scope: ScopeSender, detail: "block list",
			facts: func(f *SendFacts) { setRecord(f, func(r *SenderDomain) { r.State = SenderDomainStateHeldBlocklist }) }},
		{name: "domain held by the 5% stop, until the reset", code: SendCodeDomainHeld, scope: ScopeSender, detail: "5% stop",
			until: at(decisionNow.Add(19 * time.Hour)),
			facts: func(f *SendFacts) { setRecord(f, func(r *SenderDomain) { r.State = SenderDomainStateHeldGate }) }},
		{name: "all marketing paused", code: SendCodeMarketingPaused, scope: ScopeGroup,
			facts: func(f *SendFacts) { f.MarketingPaused = true }},
		{name: "night pause at workspace level", code: SendCodeNightPause, scope: ScopeGroup, detail: "the hours of the workspace",
			until: at(time.Date(2026, 12, 14, 22, 0, 0, 0, time.UTC)),
			facts: func(f *SendFacts) { f.Now = time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC) }}, // 03:00 in Brisbane
		{name: "warm-up not judged", code: SendCodeWarmupNotJudged, scope: ScopeGroup, until: at(decisionNow.Add(time.Minute)),
			facts: func(f *SendFacts) { f.Records.Value.Unjudged[decisionDomain] = true }},
		{name: "domain day spent", code: SendCodeDomainDaySpent, scope: ScopeSender, until: at(later),
			facts: func(f *SendFacts) {
				setDomain(f, func(d *DomainFacts) { d.Day = Got(Block{Full: true, Until: at(later), DayFull: true}) })
			}},
		{name: "provider share full", code: SendCodeProviderShareFull, scope: ScopeGroup, until: at(later), detail: "provider share used up for this quarter hour",
			facts: func(f *SendFacts) {
				setLane(f, func(l *LaneFacts) { l.Share = Got(Block{Full: true, Until: at(later)}) })
			}},
		{name: "unchecked share full for today", code: SendCodeUncheckedFull, scope: ScopeGroup, until: at(later), detail: "unchecked share used up for today",
			facts: func(f *SendFacts) {
				setDomain(f, func(d *DomainFacts) { d.Unchecked = Got(Block{Full: true, Until: at(later), DayFull: true}) })
			}},
		{name: "unchecked share full for the quarter hour", code: SendCodeUncheckedFull, scope: ScopeGroup, until: at(later), detail: "unchecked share used up for this quarter hour",
			facts: func(f *SendFacts) {
				setDomain(f, func(d *DomainFacts) { d.Unchecked = Got(Block{Full: true, Until: at(later)}) })
			}},
		{name: "provider errors", code: SendCodeProviderErrors, scope: ScopeGroup, until: at(later),
			facts: func(f *SendFacts) {
				f.Integrations = map[string]IntegrationFacts{decisionIntegration: {Enabled: true, Breaker: Block{Full: true, Until: at(later)}}}
			}},
		{name: "provider slowdown", code: SendCodeProviderSlowdown, scope: ScopeGroup, until: at(later),
			facts: func(f *SendFacts) {
				setLane(f, func(l *LaneFacts) { l.Slowdown = Block{Full: true, Until: at(later)} })
			}},
		{name: "provider room full", code: SendCodeProviderRoomFull, scope: ScopeGroup, until: at(later),
			facts: func(f *SendFacts) { setLane(f, func(l *LaneFacts) { l.Room = Block{Full: true, Until: at(later)} }) }},
		{name: "domain room full", code: SendCodeDomainRoomFull, scope: ScopeGroup, until: at(later),
			facts: func(f *SendFacts) {
				setDomain(f, func(d *DomainFacts) { d.Window = Got(Block{Full: true, Until: at(later)}) })
			}},
		{name: "others ahead", code: SendCodeOthersAhead, scope: ScopeEmail,
			until: at(decisionNow.Add(3 * time.Minute)), detail: "about",
			ask: func(q *SendQuestion) { q.Ahead = 3 }}, // three ahead, 60 an hour
	}
}

// Each check alone, asked as the scope it belongs to, and again in every scope that asks it.
func TestDecideSend_EachCheckAlone(t *testing.T) {
	for _, c := range decisionCases() {
		t.Run(c.name, func(t *testing.T) {
			facts, q := openFacts(), decisionQuestion(c.scope)
			if c.facts != nil {
				c.facts(&facts)
			}
			if c.ask != nil {
				c.ask(&q)
			}
			waits := DecideSend(facts, q)
			require.Len(t, waits, 1, "%v", waits)
			assert.Equal(t, c.code, waits[0].Code)
			assert.Equal(t, c.detail, waits[0].Detail)
			if c.until == nil {
				assert.Nil(t, waits[0].Until)
			} else if assert.NotNil(t, waits[0].Until) {
				assert.WithinDuration(t, *c.until, *waits[0].Until, time.Second)
			}
		})
	}
}

// A check about a group is answered for one email too, and one about the sender is in both; a check
// of the email alone is not asked of a group, and the sender is asked only what is about a sender.
func TestDecideSend_WhatEachScopeAsks(t *testing.T) {
	for _, c := range decisionCases() {
		t.Run(c.name, func(t *testing.T) {
			facts, q := openFacts(), decisionQuestion(c.scope)
			if c.facts != nil {
				c.facts(&facts)
			}
			if c.ask != nil {
				c.ask(&q)
			}
			asked := map[QuestionScope]bool{ScopeEmail: true}
			switch c.scope {
			case ScopeSender:
				asked[ScopeGroup], asked[ScopeSender] = true, true
			case ScopeGroup:
				asked[ScopeGroup] = true
			}
			for _, scope := range []QuestionScope{ScopeGroup, ScopeEmail, ScopeSender} {
				q.Scope = scope
				assert.Equal(t, asked[scope], len(DecideSend(facts, q)) > 0, "scope %d", scope)
			}
		})
	}
}

// With everything against the email the codes come in the order of the list.
func TestDecideSend_WithEverythingAgainstItTheOrderIsTheLists(t *testing.T) {
	facts, q := openFacts(), decisionQuestion(ScopeEmail)
	for _, c := range decisionCases() {
		if c.facts != nil && c.name != "night pause at workspace level" {
			c.facts(&facts)
		}
		if c.ask != nil {
			c.ask(&q)
		}
	}
	// The integration is off and its breaker is open: two cases that each set the integration's facts.
	facts.Integrations = map[string]IntegrationFacts{decisionIntegration: {Enabled: false, Breaker: Block{Full: true, Until: at(decisionNow)}}}
	// The night pause too: the clock is inside it. The warm-up case already set the unjudged domain.
	facts.Now = time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
	q.DueAt = facts.Now.Add(time.Hour)
	q.Ahead = 3
	waits := DecideSend(facts, q)

	want := SendCodes[:len(SendCodes)-1] // every code but unknown, which needs a fact that could not be read
	assert.Equal(t, want, codesOf(waits))
	assert.Equal(t, SendCodeNotDue, waits[0].Code, "the first is the one a screen shows")
}

// The list is the table of the plan: every code once, and unknown last.
func TestSendCodes(t *testing.T) {
	seen := map[SendCode]bool{}
	for _, code := range SendCodes {
		assert.False(t, seen[code], "%s twice", code)
		seen[code] = true
	}
	assert.Len(t, SendCodes, 18)
	assert.Equal(t, SendCodeNotDue, SendCodes[0])
	assert.Equal(t, SendCodeUnknown, SendCodes[len(SendCodes)-1])
}

// A fact that cannot be read is an answer: the email waits, with the code unknown and never an empty list.
func TestDecideSend_AFactThatCannotBeReadIsUnknown(t *testing.T) {
	cases := []struct {
		name  string
		scope QuestionScope
		facts func(f *SendFacts)
		ask   func(q *SendQuestion)
	}{
		{"the integration is not in the facts", ScopeSender, func(f *SendFacts) { f.Integrations = nil }, nil},
		{"the sender domain records", ScopeSender, func(f *SendFacts) { f.Records = Read[SenderRecordsFacts]{} }, nil},
		{"the night pause settings", ScopeGroup, func(f *SendFacts) { f.Night = Read[NightFacts]{} }, nil},
		{"the daily limits as a whole", ScopeSender, func(f *SendFacts) { f.Domains = Read[map[string]DomainFacts]{} }, nil},
		{"the sends of the domain's day", ScopeSender, func(f *SendFacts) {
			f.Domains = Got(map[string]DomainFacts{decisionDomain: {Day: Read[Block]{}, Window: Got(Block{}), Unchecked: Got(Block{})}})
		}, nil},
		{"the sends of the domain's quarter hour", ScopeGroup, func(f *SendFacts) {
			f.Domains = Got(map[string]DomainFacts{decisionDomain: {Day: Got(Block{}), Window: Read[Block]{}, Unchecked: Got(Block{})}})
		}, nil},
		{"the sends of the unchecked share", ScopeGroup, func(f *SendFacts) {
			f.Domains = Got(map[string]DomainFacts{decisionDomain: {Day: Got(Block{}), Window: Got(Block{}), Unchecked: Read[Block]{}}})
		}, nil},
		{"the share for the provider", ScopeGroup, func(f *SendFacts) {
			f.Lanes = map[LaneKey]LaneFacts{decisionLane(): {Share: Read[Block]{}}}
		}, nil},
		{"the lane is not in the facts", ScopeGroup, func(f *SendFacts) { f.Lanes = nil }, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			facts, q := openFacts(), decisionQuestion(c.scope)
			c.facts(&facts)
			waits := DecideSend(facts, q)
			require.Len(t, waits, 1, "%v", waits)
			assert.Equal(t, SendCodeUnknown, waits[0].Code)
			assert.Nil(t, waits[0].Until)
			assert.NotEmpty(t, waits[0].Detail)
		})
	}

	t.Run("nothing is known of a round that read nothing", func(t *testing.T) {
		for _, scope := range []QuestionScope{ScopeGroup, ScopeEmail, ScopeSender} {
			waits := DecideSend(SendFacts{}, decisionQuestion(scope))
			require.NotEmpty(t, waits, "scope %d", scope)
			assert.Equal(t, SendCodeUnknown, waits[len(waits)-1].Code)
		}
	})

	t.Run("the unchecked share is not read for an email that is not marked", func(t *testing.T) {
		facts, q := openFacts(), decisionQuestion(ScopeGroup)
		facts.Domains = Got(map[string]DomainFacts{decisionDomain: {Day: Got(Block{}), Window: Got(Block{}), Unchecked: Read[Block]{}}})
		q.UncheckedFirst = false
		assert.Empty(t, DecideSend(facts, q))
	})

	t.Run("what is known comes before it, and a fact that is read is not unknown", func(t *testing.T) {
		facts, q := openFacts(), decisionQuestion(ScopeGroup)
		facts.Integrations = map[string]IntegrationFacts{decisionIntegration: {Enabled: false}}
		facts.Night = Read[NightFacts]{}
		waits := DecideSend(facts, q)
		assert.Equal(t, []SendCode{SendCodeIntegrationOff, SendCodeUnknown}, codesOf(waits))
		assert.Contains(t, waits[1].Detail, "night pause settings")
	})
}

// The worker sends nothing of a workspace whose sender records or daily limits cannot be read, so an email
// with no sender domain waits as well.
func TestDecideSend_AnEmailWithNoSenderDomainWaitsForTheReadsToo(t *testing.T) {
	for name, fail := range map[string]func(f *SendFacts){
		"the records": func(f *SendFacts) { f.Records = Read[SenderRecordsFacts]{} },
		"the limits":  func(f *SendFacts) { f.Domains = Read[map[string]DomainFacts]{} },
		"the pause":   func(f *SendFacts) { f.Night = Read[NightFacts]{} },
	} {
		facts, q := openFacts(), decisionQuestion(ScopeEmail)
		q.SenderDomain = ""
		facts.Lanes = map[LaneKey]LaneFacts{{Integration: decisionIntegration, Group: DestinationGroupGmail}: {}}
		require.Empty(t, DecideSend(facts, q))
		fail(&facts)
		assert.Equal(t, []SendCode{SendCodeUnknown}, codesOf(DecideSend(facts, q)), name)
	}
}

// A sender domain the facts do not hold has no daily limit, but every domain has an unchecked share: a
// marked email of it waits, because nobody counted its sends. Other emails go.
func TestDecideSend_TheUncheckedShareOfADomainNobodyCounted(t *testing.T) {
	facts := openFacts()
	facts.Domains = Got(map[string]DomainFacts{})
	q := decisionQuestion(ScopeEmail)
	assert.Equal(t, []Wait{{Code: SendCodeUnknown, Detail: "could not be read: the sends of the unchecked share"}}, DecideSend(facts, q))
	q.UncheckedFirst = false
	assert.Empty(t, DecideSend(facts, q))
	q.UncheckedFirst = true
	q.SenderDomain = ""
	facts.Lanes[LaneKey{Integration: decisionIntegration, Group: DestinationGroupGmail}] = LaneFacts{}
	assert.Empty(t, DecideSend(facts, q), "an email with no sender domain has no share")
}

// A domain with no record, or none of its own limits, is not held: the question is about facts, and none says no.
func TestDecideSend_ADomainWithNothingAgainstIt(t *testing.T) {
	facts, q := openFacts(), decisionQuestion(ScopeEmail)
	q.SenderDomain, q.UncheckedFirst = "free.example.com", false
	facts.Lanes = map[LaneKey]LaneFacts{{Integration: decisionIntegration, Domain: "free.example.com", Group: DestinationGroupGmail}: {Share: Got(Block{})}}
	assert.Empty(t, DecideSend(facts, q))

	q.SenderDomain = ""
	facts.Lanes = map[LaneKey]LaneFacts{{Integration: decisionIntegration, Group: DestinationGroupGmail}: {Share: Got(Block{})}}
	assert.Empty(t, DecideSend(facts, q), "an email with no sender domain has none of the domain's limits")
}

// The pause is asked of the level whose setting is in force: the campaign's own, then the sender's.
func TestDecideSend_TheNightPauseIsOfTheLevelInForce(t *testing.T) {
	night := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC) // 03:00 in Brisbane
	never := NightPauseRow{Kind: NightPauseKindBroadcast, Ref: "friday", Mode: NightPauseModeNever}
	facts, q := openFacts(), decisionQuestion(ScopeGroup)
	facts.Now = night
	assert.Equal(t, []SendCode{SendCodeNightPause}, codesOf(DecideSend(facts, q)))

	facts.Night = Got(NightFacts{Asked: true, Rule: DefaultNightPauseRule(), Rows: map[NightPauseKey]NightPauseRow{never.Key(): never}})
	assert.Empty(t, DecideSend(facts, q), "the broadcast never pauses, whatever the workspace says")

	facts.Night = Got(NightFacts{Asked: false})
	assert.Empty(t, DecideSend(facts, q), "no pause is asked this round")
}

// Others ahead is asked of one email only, and only when the round's walk of the queue found that the
// places run out before it; the estimate is the emails ahead at the pace of the domain.
func TestDecideSend_OthersAhead(t *testing.T) {
	facts, q := openFacts(), decisionQuestion(ScopeEmail)
	assert.Empty(t, DecideSend(facts, q), "nothing ahead takes its places")

	q.Ahead = 30
	waits := DecideSend(facts, q)
	require.Len(t, waits, 1)
	assert.Equal(t, SendCodeOthersAhead, waits[0].Code)
	assert.WithinDuration(t, decisionNow.Add(30*time.Minute), *waits[0].Until, time.Second, "30 ahead at 60 an hour")

	facts.Lanes = map[LaneKey]LaneFacts{decisionLane(): {Share: Got(Block{})}}
	waits = DecideSend(facts, q)
	require.Len(t, waits, 1)
	assert.Nil(t, waits[0].Until, "a domain whose pace is not known has no estimate")

	q.Scope = ScopeGroup
	assert.Empty(t, DecideSend(facts, q), "a group is not asked about the emails ahead of one of its emails")
}

// The speed asked for: 2,000 groups decided in 10 ms. The number is logged; the test fails at ten times it. It measures wall-clock time, so it runs only with
// the cost-tests switch; TestDecideSend_TwoThousandGroups_Correct has the same 2,000 groups with no clock.
func TestDecideSend_TwoThousandGroups(t *testing.T) {
	requireCostTests(t)
	const groups = 2000
	best := decideTwoThousandGroups(t, 5)
	t.Logf("DecideSend for %d groups: %s (bound: under 100ms)", groups, best)
	assert.Less(t, best, 100*time.Millisecond, "ten times the 10 ms asked for")
}

// Every one of 2,000 groups of a world with no limit may go: no wait is answered for any of them. One round, and no clock.
func TestDecideSend_TwoThousandGroups_Correct(t *testing.T) {
	decideTwoThousandGroups(t, 1)
}

// decideTwoThousandGroups decides 2,000 groups of a world with no limit, round after round, and answers the time of the quickest round. The test fails at once
// when any group is made to wait.
func decideTwoThousandGroups(t *testing.T, rounds int) time.Duration {
	t.Helper()
	const groups = 2000
	facts := openFacts()
	domains := map[string]DomainFacts{}
	lanes := map[LaneKey]LaneFacts{}
	var questions []SendQuestion
	names := []DestinationGroup{DestinationGroupGmail, DestinationGroupMicrosoft, DestinationGroupYahoo, DestinationGroupApple, DestinationGroupOther}
	for i := 0; i < groups; i++ {
		name := "d" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676)) + ".example.com"
		group := names[i%len(names)]
		domains[name] = DomainFacts{Day: Got(Block{}), Window: Got(Block{}), Unchecked: Got(Block{})}
		lanes[LaneKey{Integration: decisionIntegration, Domain: name, Group: group}] = LaneFacts{Share: Got(Block{})}
		questions = append(questions, SendQuestion{Scope: ScopeGroup, Integration: decisionIntegration, SenderDomain: name, Group: group,
			SourceType: EmailQueueSourceAutomation, SourceID: "flow-" + name, UncheckedFirst: i%3 == 0})
	}
	facts.Domains, facts.Lanes = Got(domains), lanes
	facts.Night = Got(NightFacts{Asked: true, Rule: DefaultNightPauseRule(), Rows: map[NightPauseKey]NightPauseRow{
		{Kind: NightPauseKindSender, Ref: "daa.example.com"}: {Kind: NightPauseKindSender, Ref: "daa.example.com", Mode: NightPauseModeNever},
	}})
	facts.Records = Got(SenderRecordsFacts{ByDomain: map[string]SenderDomain{}, Unjudged: map[string]bool{}})

	best := time.Hour
	for round := 0; round < rounds; round++ {
		start := time.Now()
		for _, q := range questions {
			if waits := DecideSend(facts, q); len(waits) > 0 {
				t.Fatalf("%s may go: %v", q.SenderDomain, waits)
			}
		}
		if took := time.Since(start); took < best {
			best = took
		}
	}
	return best
}

// What an answer could not read is told by name, so that a comparison does not read the words of a detail.
func TestUnreadOf(t *testing.T) {
	assert.Empty(t, UnreadOf(nil))
	assert.Empty(t, UnreadOf([]Wait{{Code: SendCodeNightPause, Detail: "the hours of the workspace"}}))

	// Nothing is known: every read an email's group asks fails.
	waits := DecideSend(SendFacts{}, SendQuestion{Scope: ScopeGroup, Integration: "intg-1", SenderDomain: "a.example.com", Group: DestinationGroupOther})
	assert.ElementsMatch(t, []string{UnreadIntegration, UnreadNightPause, UnreadRecords, UnreadDomainLimits, UnreadIntegrationLimits}, UnreadOf(waits))

	// A sender's own question asks three of them.
	waits = DecideSend(SendFacts{}, SendQuestion{Scope: ScopeSender, Integration: "intg-1", SenderDomain: "a.example.com"})
	assert.ElementsMatch(t, []string{UnreadIntegration, UnreadRecords, UnreadDomainLimits}, UnreadOf(waits))
}

// One `unknown` reason says which reads it could not make, or nothing.
func TestUnreadOfWait(t *testing.T) {
	names, ok := UnreadOfWait(Wait{Code: SendCodeUnknown, Detail: "could not be read: " + UnreadRecords + ", " + UnreadDomainLimits})
	assert.True(t, ok)
	assert.Equal(t, []string{UnreadRecords, UnreadDomainLimits}, names)
	for _, wait := range []Wait{
		{Code: SendCodeUnknown},
		{Code: SendCodeUnknown, Detail: "could not be read: "},
		{Code: SendCodeUnknown, Detail: "something went wrong"},
		{Code: SendCodeNightPause, Detail: "could not be read: " + UnreadRecords},
	} {
		_, ok := UnreadOfWait(wait)
		assert.False(t, ok, "%+v", wait)
	}
}
