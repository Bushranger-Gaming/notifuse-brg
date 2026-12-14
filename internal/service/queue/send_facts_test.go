package queue

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// The new function against the functions of today. A world is a workspace with three sender domains
// (one warming, one capped, one with no record), an integration with a throttle, and a set of
// knobs that each turn one check against some of its emails. The worker's own reads make the
// round (records, night pause, daily limits, which seed the throttle), the facts are built from
// them, and every lane (domain, destination group, mark, campaign) is asked twice: of DecideSend, and of the
// functions the worker asks today (NightPauseInForce, CheckSenderEligibility, RefusedByFor, the breaker,
// and the fetch's Blocked, BlockedDomains and BlockedClassPairs). The answers are compared by
// the kind of reason: the old functions say less (a group full, a domain full), the new one says which.

const (
	tableWorkspace   = "ws-1"
	tableIntegration = "intg-1"
)

// tableDomains are the sender domains of the world.
var tableDomains = []string{"warm.example.com", "plain.example.com", "free.example.com"}

// tableCampaigns are the campaigns of the emails asked about: a broadcast and two flows.
var tableCampaigns = []domain.CampaignRef{
	{Kind: domain.CampaignKindBroadcast, ID: "friday"},
	{Kind: domain.CampaignKindAutomation, ID: "cross"},
	{Kind: domain.CampaignKindAutomation, ID: "welcome"},
}

// The Brisbane hours the clock is put at: 13:00 is outside the workspace's pause, 03:00 inside it.
var (
	tableDay   = time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)  // 13:00 in Brisbane
	tableNight = time.Date(2026, 12, 13, 17, 0, 0, 0, time.UTC) // 03:00 in Brisbane
)

type tableWorld struct {
	t           *testing.T
	now         time.Time
	workspace   *domain.Workspace
	integration *domain.Integration
	records     map[string]domain.SenderDomain
	sends       map[string]domain.DomainSends
	rows        map[domain.NightPauseKey]domain.NightPauseRow
	paused      bool
	failRecords bool
	failNight   bool
	failCaps    bool
	failSeed    map[string]bool
	breaker     bool
	// fills put sends into the integration's own buckets, once the worker's reads are made
	fills []func(w *EmailQueueWorker, policy *destinationPolicy)
}

func newTableWorld(t *testing.T) *tableWorld {
	warmCap := 480.0
	return &tableWorld{
		t:   t,
		now: tableDay,
		integration: &domain.Integration{ID: tableIntegration, Name: "Mail", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: 60000,
				Senders: []domain.EmailSender{
					{ID: "s1", Email: "news@warm.example.com", Name: "News", IsDefault: true},
					{ID: "s2", Email: "news@plain.example.com", Name: "News"},
					{ID: "s3", Email: "news@free.example.com", Name: "News"},
				},
				Throttle: &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 5, WindowSeconds: 900,
					GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 3}}}},
		records: map[string]domain.SenderDomain{
			"warm.example.com": {Domain: "warm.example.com", State: domain.SenderDomainStateActive, WarmupEnabled: true, WarmupStartCap: 480,
				WarmupCap: &warmCap, ProviderShares: map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 10}, WarmupDayJudged: boolPtr(true)},
			"plain.example.com": {Domain: "plain.example.com", State: domain.SenderDomainStateActive, DailyCap: 100},
		},
		sends: map[string]domain.DomainSends{},
		rows:  map[domain.NightPauseKey]domain.NightPauseRow{},
	}
}

func boolPtr(b bool) *bool { return &b }

// caps are what DailyCaps answers: the effective limit of every domain that has a record.
func (w *tableWorld) caps() map[string]int {
	caps := map[string]int{}
	for name, record := range w.records {
		record := record
		caps[name] = record.EffectiveDailyCap()
	}
	return caps
}

// ago is a moment before the clock.
func (w *tableWorld) ago(d time.Duration) time.Time { return w.now.Add(-d) }

// sent adds n sends of the domain, spread from a quarter of an hour ago back over the hours, in a group, and marked or not.
func (w *tableWorld) sent(name string, group domain.DestinationGroup, n int, unchecked bool, youngest time.Duration) {
	sends := w.sends[name]
	if sends.ByGroup == nil {
		sends.ByGroup = map[domain.DestinationGroup][]time.Time{}
	}
	for i := 0; i < n; i++ {
		at := w.ago(youngest + time.Duration(i)*time.Minute)
		sends.ByGroup[group] = append(sends.ByGroup[group], at)
		if unchecked {
			sends.UncheckedFirst = append(sends.UncheckedFirst, at)
		}
	}
	w.sends[name] = sends
}

// nightClock puts the clock inside the workspace's pause: 03:00 in Brisbane.
func (w *tableWorld) nightClock() { w.now = tableNight }

func (w *tableWorld) setRecord(name string, change func(r *domain.SenderDomain)) {
	record := w.records[name]
	change(&record)
	w.records[name] = record
}

func (w *tableWorld) own(row domain.NightPauseRow) { w.rows[row.Key()] = row }

// reads is the round: a worker on the world's repositories makes the three reads processWorkspace
// makes, and the lane's fills go into the throttle after them.
func (w *tableWorld) reads() (*EmailQueueWorker, roundReads) {
	t := w.t
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	domains := mocks.NewMockSenderDomainRepository(ctrl)
	domains.EXPECT().ListForSending(gomock.Any(), tableWorkspace, gomock.Any()).DoAndReturn(
		func(context.Context, string, time.Time) ([]domain.SenderDomain, error) {
			if w.failRecords {
				return nil, errors.New("records are away")
			}
			var list []domain.SenderDomain
			for _, record := range w.records {
				list = append(list, record)
			}
			return list, nil
		}).AnyTimes()
	domains.EXPECT().DailyCaps(gomock.Any(), tableWorkspace).DoAndReturn(
		func(context.Context, string) (map[string]int, error) {
			if w.failCaps {
				return nil, errors.New("caps are away")
			}
			return w.caps(), nil
		}).AnyTimes()
	domains.EXPECT().SendTimesSince(gomock.Any(), tableWorkspace, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, names []string, _ time.Time) (map[string]domain.DomainSends, error) {
			for _, name := range names {
				if w.failSeed[name] {
					return nil, errors.New("the sends are away")
				}
			}
			out := map[string]domain.DomainSends{}
			for _, name := range names {
				out[name] = w.sends[name]
			}
			return out, nil
		}).AnyTimes()
	domains.EXPECT().SendCountsSince(gomock.Any(), tableWorkspace, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ string, names []string, _ time.Time) (map[string]int, error) {
			out := map[string]int{}
			for _, name := range names {
				for _, times := range w.sends[name].ByGroup {
					out[name] += len(times)
				}
			}
			return out, nil
		}).AnyTimes()
	night := mocks.NewMockNightPauseRepository(ctrl)
	night.EXPECT().List(gomock.Any(), tableWorkspace).DoAndReturn(
		func(context.Context, string) ([]domain.NightPauseRow, error) {
			if w.failNight {
				return nil, errors.New("the pause is away")
			}
			var rows []domain.NightPauseRow
			for _, row := range w.rows {
				rows = append(rows, row)
			}
			return rows, nil
		}).AnyTimes()

	rules := domain.DefaultSendingRules()
	if w.paused {
		rules.MarketingPause = &domain.MarketingPause{On: true}
	}
	w.workspace = &domain.Workspace{ID: tableWorkspace, Integrations: domain.Integrations{*w.integration}}
	w.workspace.Settings.SendingRules = &rules

	cfg := DefaultWorkerConfig()
	worker := NewEmailQueueWorker(nil, nil, nil, nil, cfg, logger.NewLoggerWithLevel("disabled"))
	worker.initContexts(context.Background())
	worker.SetSenderDomainRepo(domains)
	worker.SetNightPauseRepo(night)
	clock := func() time.Time { return w.now }
	worker.now = clock
	worker.destThrottle.now = clock
	worker.destThrottle.jitter = func() float64 { return 0 }

	var reads roundReads
	reads.records, reads.recordsReadAt, reads.recordsOK = worker.senderDomainRecords(w.workspace)
	reads.night, reads.nightOK = worker.nightPauseRound(w.workspace, reads.records, reads.recordsReadAt)
	reads.caps, reads.capsOK, reads.capsFresh = worker.senderDomainCaps(w.workspace)

	// The lane reads what a domain with no cap sent in the last 24 hours before it asks the unchecked share
	// about it, when the domain has marked emails in hand: so does the round here.
	if reads.capsOK {
		for _, name := range tableDomains {
			if _, capped := reads.caps[name]; !capped {
				worker.readyUncheckedDomains(w.workspace, emptyDestinationPolicy(), []string{name}, map[string]int{name: domain.UncheckedFirstSharePctDefault})
			}
		}
	}
	if w.breaker {
		for i := 0; i < 5; i++ {
			ticket, _ := worker.circuitBreaker.Allow(tableIntegration)
			worker.circuitBreaker.RecordFailure(tableIntegration, ticket, &emailerror.ClassifiedError{Type: emailerror.ErrorTypeProvider, Retryable: true})
		}
	}
	if reads.capsOK {
		policy := worker.factsPolicy(w.workspace, w.integration, reads, tableDomains, w.now)
		for _, fill := range w.fills {
			fill(worker, policy)
		}
	}
	return worker, reads
}

// fillIntegration takes n places in the integration's own buckets for a group, from a domain with no
// limit of its own, and hands them to the provider: the sends the throttle counts.
func fillIntegration(group domain.DestinationGroup, n int) func(w *EmailQueueWorker, policy *destinationPolicy) {
	return func(w *EmailQueueWorker, policy *destinationPolicy) {
		for i := 0; i < n; i++ {
			slot, ok := w.destThrottle.ReserveFor(tableWorkspace+"/"+tableIntegration, tableWorkspace, policy, group, "free.example.com", false, w.destThrottle.now())
			if !ok {
				// Another fill has used the places: the bucket is as full as it is meant to be.
				return
			}
			w.destThrottle.Handoff(context.Background(), slot)
		}
	}
}

// A knob turns one check against some of the world's emails.
type tableKnob struct {
	name  string
	apply func(w *tableWorld)
}

var tableKnobs = []tableKnob{
	{"integration off", func(w *tableWorld) { off := false; w.integration.Enabled = &off }},
	{"plain held by a person", func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldManual })
	}},
	{"warm held by the 5% stop", func(w *tableWorld) {
		w.setRecord("warm.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldGate })
	}},
	{"plain on a block list", func(w *tableWorld) {
		w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.State = domain.SenderDomainStateHeldBlocklist })
	}},
	{"all marketing paused", func(w *tableWorld) { w.paused = true }},
	{"night, workspace pause", func(w *tableWorld) { w.nightClock() }},
	{"night, the broadcast never pauses", func(w *tableWorld) {
		w.nightClock()
		w.own(domain.NightPauseRow{Kind: domain.NightPauseKindBroadcast, Ref: "friday", Mode: domain.NightPauseModeNever})
	}},
	{"night, plain never pauses", func(w *tableWorld) {
		w.nightClock()
		w.own(domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "plain.example.com", Mode: domain.NightPauseModeNever})
	}},
	{"night, the flow cross has hours of its own", func(w *tableWorld) {
		from, to := "02:00", "04:00"
		w.nightClock()
		w.own(domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "cross", Mode: domain.NightPauseModeHours, From: &from, To: &to})
	}},
	{"day, warm has hours of its own", func(w *tableWorld) {
		from, to := "12:00", "14:00"
		w.own(domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "warm.example.com", Mode: domain.NightPauseModeHours, From: &from, To: &to})
	}},
	{"warm day not judged", func(w *tableWorld) {
		w.setRecord("warm.example.com", func(r *domain.SenderDomain) { r.WarmupDayJudged = boolPtr(false) })
	}},
	{"plain day spent", func(w *tableWorld) { w.sent("plain.example.com", domain.DestinationGroupOther, 100, false, time.Hour) }},
	{"plain limit is 0", func(w *tableWorld) { w.setRecord("plain.example.com", func(r *domain.SenderDomain) { r.DailyCap = 0 }) }},
	{"warm quarter hour full", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupOther, 8, false, time.Minute) }},
	{"warm day spent", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupOther, 480, false, time.Hour) }},
	{"warm gmail share full for the quarter hour", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupGmail, 1, false, 5*time.Minute) }},
	{"warm gmail share full for the day", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupGmail, 48, false, time.Hour) }},
	{"plain unchecked share full", func(w *tableWorld) { w.sent("plain.example.com", domain.DestinationGroupOther, 5, true, time.Hour) }},
	{"warm unchecked share full for the quarter hour", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupOther, 1, true, 5*time.Minute) }},
	{"warm unchecked share full for the day", func(w *tableWorld) { w.sent("warm.example.com", domain.DestinationGroupOther, 24, true, time.Hour) }},
	{"free unchecked share full, nothing sent but its first", func(w *tableWorld) { w.sent("free.example.com", domain.DestinationGroupOther, 2, true, time.Hour) }},
	{"the breaker is open", func(w *tableWorld) { w.breaker = true }},
	{"gmail slowed down and full", func(w *tableWorld) {
		w.integration.EmailProvider.DestinationSlowdowns = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.4, Until: tableDay.Add(time.Hour), Reason: "test"}}
		w.fills = append(w.fills, fillIntegration(domain.DestinationGroupGmail, 2))
	}},
	{"gmail slowed down, with room", func(w *tableWorld) {
		w.integration.EmailProvider.DestinationSlowdowns = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.4, Until: tableDay.Add(time.Hour), Reason: "test"}}
	}},
	{"the integration's window is full", func(w *tableWorld) { w.fills = append(w.fills, fillIntegration(domain.DestinationGroupOther, 5)) }},
	{"microsoft's own limit is full", func(w *tableWorld) { w.fills = append(w.fills, fillIntegration(domain.DestinationGroupMicrosoft, 3)) }},
	{"the records cannot be read", func(w *tableWorld) { w.failRecords = true }},
	{"the night pause cannot be read", func(w *tableWorld) { w.failNight = true }},
	{"the daily limits cannot be read", func(w *tableWorld) { w.failCaps = true }},
}

// scenarios are no knob, each knob alone, and every pair of knobs.
func tableScenarios() [][]int {
	scenarios := [][]int{{}}
	for i := range tableKnobs {
		scenarios = append(scenarios, []int{i})
	}
	for i := range tableKnobs {
		for j := i + 1; j < len(tableKnobs); j++ {
			scenarios = append(scenarios, []int{i, j})
		}
	}
	return scenarios
}

func scenarioName(knobs []int) string {
	if len(knobs) == 0 {
		return "nothing against it"
	}
	names := make([]string, len(knobs))
	for i, k := range knobs {
		names[i] = tableKnobs[k].name
	}
	return strings.Join(names, " + ")
}

// The kinds of reason the old functions and the new one are compared by.
const (
	kindNotDue    = "not_due"
	kindUnknown   = "unknown"
	kindOff       = "integration_off"
	kindHeld      = "domain_held"
	kindDay       = "domain_day"   // the sender eligibility's: the day's limit is spent or zero
	kindDomain    = "domain_limit" // the throttle's: the day or the quarter hour of the domain is full
	kindPause     = "night_pause"
	kindAll       = "marketing_paused"
	kindWarmup    = "warmup_not_judged"
	kindProvider  = "provider_limit"
	kindShare     = "provider_share"
	kindUnchecked = "unchecked_share"
	kindErrors    = "provider_errors"
)

// newKinds are the reasons of the new function as kinds.
func newKinds(waits []domain.Wait) map[string]bool {
	kinds := map[string]bool{}
	for _, wait := range waits {
		switch wait.Code {
		case domain.SendCodeUnknown:
			kinds[kindUnknown] = true
		case domain.SendCodeNotDue:
			kinds[kindNotDue] = true
		case domain.SendCodeIntegrationOff:
			kinds[kindOff] = true
		case domain.SendCodeDomainHeld:
			kinds[kindHeld] = true
		case domain.SendCodeDomainDaySpent:
			kinds[kindDay], kinds[kindDomain] = true, true
		case domain.SendCodeDomainRoomFull:
			kinds[kindDomain] = true
		case domain.SendCodeNightPause:
			kinds[kindPause] = true
		case domain.SendCodeMarketingPaused:
			kinds[kindAll] = true
		case domain.SendCodeWarmupNotJudged:
			kinds[kindWarmup] = true
		case domain.SendCodeProviderSlowdown, domain.SendCodeProviderRoomFull:
			kinds[kindProvider] = true
		case domain.SendCodeProviderShareFull:
			kinds[kindShare] = true
		case domain.SendCodeUncheckedFull:
			kinds[kindUnchecked] = true
		case domain.SendCodeProviderErrors:
			kinds[kindErrors] = true
		}
	}
	// The old night pause answers for all marketing alone, and says nothing of the hours then.
	if kinds[kindAll] {
		delete(kinds, kindPause)
	}
	return kinds
}

// oldKinds are the reasons the functions of today give for one lane: what the worker asks of its
// round (the reads that can fail, the integration's switch, the breaker), of the records through the
// sender eligibility, of the night pause, and of the throttle through the last look's RefusedByFor.
//
// The sender eligibility looks at the instant (the sends of the last 24 hours as they stand), the throttle
// at the round's window ahead (a place that falls due inside it is a place, and the send waits for it
// before its last look). Where the first says "day spent" and the second has a place due inside the
// window, the worker's own answer is the second's: edge says so, and kindDay is not counted.
func oldKinds(integration *domain.Integration, worker *EmailQueueWorker, reads roundReads, policy *destinationPolicy, name string, group domain.DestinationGroup, unchecked bool, campaign domain.CampaignRef) (kinds map[string]bool, edge bool) {
	kinds = map[string]bool{}
	if !reads.recordsOK || !reads.nightOK || !reads.capsOK {
		kinds[kindUnknown] = true
		return kinds, false
	}
	if !integration.SendingEnabled() {
		kinds[kindOff] = true
	}
	// Allow hands out the probe of a circuit whose cooldown is over: the question is put and the probe given back.
	if ticket, allowed := worker.circuitBreaker.Allow(integration.ID); !allowed {
		kinds[kindErrors] = true
	} else if ticket.Probe {
		worker.circuitBreaker.CancelProbe(integration.ID, ticket)
	}
	if record, ok := reads.records[name]; ok {
		answer := domain.CheckSenderEligibility(&record, worker.destThrottle.DomainSentToday(tableWorkspace, name),
			domain.SenderSendContext{Campaign: domain.CampaignRef{Kind: campaign.Kind, ID: campaign.ID}})
		if record.SenderDomainHeld() {
			kinds[kindHeld] = true
		} else if !answer.Eligible {
			kinds[kindDay] = true
		}
	}
	if reads.night != nil {
		state := domain.NightPauseInForce(worker.clock(), reads.night.rules.NightPause, reads.night.own, campaign.Kind, campaign.ID, name)
		switch {
		case state.PausedNow && state.Source == domain.NightPauseSourceAll:
			kinds[kindAll] = true
		case state.PausedNow:
			kinds[kindPause] = true
		}
		if reads.night.warmupHold(name, worker.clock()) {
			kinds[kindWarmup] = true
		}
	}
	groupFull, domainFull, classFull, uncheckedFull := worker.destThrottle.RefusedByFor(tableWorkspace+"/"+integration.ID, tableWorkspace, policy,
		group, name, unchecked, worker.destThrottle.now().Add(worker.config.RoundWindow))
	if groupFull {
		kinds[kindProvider] = true
	}
	if domainFull {
		kinds[kindDomain] = true
	}
	if classFull {
		kinds[kindShare] = true
	}
	if uncheckedFull {
		kinds[kindUnchecked] = true
	}
	if kinds[kindDay] && !kinds[kindHeld] && !domainFull {
		delete(kinds, kindDay)
		edge = true
	}
	return kinds, edge
}

// fetchLeavesOut says whether the lane's fetch leaves the rows of a lane out by what it asks of the
// throttle and the records: Blocked (the groups), BlockedDomains (the domains, and the held and the unjudged ones),
// BlockedClassPairs (the pairs). The night pause is the SQL's: the real database tests ask it.
func fetchLeavesOut(worker *EmailQueueWorker, reads roundReads, policy *destinationPolicy, name string, group domain.DestinationGroup, unchecked bool) bool {
	deadline := worker.destThrottle.now().Add(worker.config.RoundWindow)
	blockedGroups, _ := worker.destThrottle.Blocked(tableWorkspace+"/"+tableIntegration, policy, deadline)
	if containsGroup(blockedGroups, group) {
		return true
	}
	if containsString(worker.destThrottle.BlockedDomains(tableWorkspace, policy, deadline), name) {
		return true
	}
	if record, ok := reads.records[name]; ok && record.SenderDomainHeld() {
		return true
	}
	if reads.night != nil && reads.night.unjudged[name] {
		return true
	}
	for _, pair := range worker.destThrottle.BlockedClassPairs(tableWorkspace, policy, deadline) {
		if pair.Domain == name && (pair.Class == domain.ShareClassOf(group) || (unchecked && pair.Class == domain.ShareClassUncheckedFirst)) {
			return true
		}
	}
	return false
}

// laneKinds are the kinds of reason that a fetch can see: the ones it leaves a lane out for.
var fetchKinds = []string{kindHeld, kindDomain, kindProvider, kindShare, kindUnchecked, kindWarmup}

func (w *tableWorld) lanes(fn func(name string, group domain.DestinationGroup, unchecked bool, campaign domain.CampaignRef)) {
	for _, name := range tableDomains {
		for _, group := range domain.DestinationGroups {
			for _, unchecked := range []bool{false, true} {
				for _, campaign := range tableCampaigns {
					fn(name, group, unchecked, campaign)
				}
			}
		}
	}
}

func kindList(kinds map[string]bool) string {
	var list []string
	for kind := range kinds {
		list = append(list, kind)
	}
	sort.Strings(list)
	return "[" + strings.Join(list, " ") + "]"
}

// The new function says what the old ones say, for each check alone and for pairs of checks, in every
// lane. The differences there are, said once each by their kinds, are the ones the report names.
func TestDecideSend_SaysWhatTheFunctionsOfTodayAnswer(t *testing.T) {
	scenarios := tableScenarios()
	var asked, fetchLeft, fetchLax int
	laxKinds := map[string]int{}
	differences := map[string][]string{}
	for _, knobs := range scenarios {
		w := newTableWorld(t)
		for _, k := range knobs {
			tableKnobs[k].apply(w)
		}
		worker, reads := w.reads()
		var askedLanes []askedLane
		w.lanes(func(name string, group domain.DestinationGroup, unchecked bool, campaign domain.CampaignRef) {
			askedLanes = append(askedLanes, askedLane{integrationID: tableIntegration, senderDomain: name, group: group, unchecked: unchecked})
		})
		facts := worker.buildSendFacts(w.workspace, reads, askedLanes)
		var policy *destinationPolicy
		if reads.capsOK {
			names := factsDomainNames(w.workspace.GetIntegrationsByType(domain.IntegrationTypeEmail), reads, askedLanes)
			policy = worker.factsPolicy(w.workspace, w.integration, reads, names, w.now)
		}

		w.lanes(func(name string, group domain.DestinationGroup, unchecked bool, campaign domain.CampaignRef) {
			entry := &domain.EmailQueueEntry{SourceType: domain.EmailQueueSourceAutomation, SourceID: campaign.ID, ContactEmail: "someone@" + groupAddress(group),
				UncheckedFirst: unchecked, Payload: domain.EmailQueuePayload{FromAddress: "news@" + name}}
			if campaign.Kind == domain.CampaignKindBroadcast {
				entry.SourceType = domain.EmailQueueSourceBroadcast
			}
			require.Equal(t, group, domain.DestinationGroupOf(entry.ContactEmail))
			question := sendQuestionOf(w.integration, entry, 0)
			got := newKinds(domain.DecideSend(facts, question))
			want, _ := oldKinds(w.integration, worker, reads, policy, name, group, unchecked, campaign)
			asked++

			// Compared as sets, apart from two reasons the old functions cannot say for a lane
			// whose round did not run: with a read that failed they say "nothing is sent", and an
			// unknown fact hides what is behind it.
			// A held domain is one reason to the sender eligibility, which does not look further; the
			// new function lists the day's limit as well. The old functions of a round that could not read
			// answer that nothing is sent, and say nothing of what is behind it.
			if got[kindHeld] {
				delete(got, kindDay)
			}
			if want[kindUnknown] {
				if !got[kindUnknown] {
					t.Errorf("the round could not read and the new function does not say so: %s | %s", scenarioName(knobs), kindList(got))
				}
				got = map[string]bool{kindUnknown: true}
			}
			if kindList(got) != kindList(want) {
				key := fmt.Sprintf("old %s, new %s", kindList(want), kindList(got))
				differences[key] = append(differences[key], fmt.Sprintf("%s | %s/%s group %s unchecked %v", scenarioName(knobs), campaign.Kind, campaign.ID, group, unchecked))
			}
			if reads.capsOK && reads.recordsOK && reads.nightOK {
				leaves := fetchLeavesOut(worker, reads, policy, name, group, unchecked)
				if leaves {
					fetchLeft++
					assert.NotEmpty(t, got, "the fetch leaves out %s %s %v (%s) and the new function sees no reason", name, group, unchecked, scenarioName(knobs))
				}
				// A reason the fetch could have seen and does not: the Go last look catches it, one row at a time.
				if !leaves {
					for _, kind := range fetchKinds {
						if got[kind] && want[kind] {
							fetchLax++
							laxKinds[kind]++
						}
					}
				}
			}
		})
	}
	t.Logf("%d scenarios, %d lanes asked of both, the fetch leaves out %d of them; %d reasons only the last look sees, by kind: %v", len(scenarios), asked, fetchLeft, fetchLax, laxKinds)

	keys := make([]string, 0, len(differences))
	for key := range differences {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		examples := differences[key]
		if len(examples) > 3 {
			examples = examples[:3]
		}
		t.Errorf("%d lanes: %s, for example %s", len(differences[key]), key, strings.Join(examples, "; "))
	}
}

// groupAddress is a domain of the destination group. The classifier knows Gmail and Apple by their own
// domains only; the other two are brands under any suffix, so they are .test here.
func groupAddress(group domain.DestinationGroup) string {
	switch group {
	case domain.DestinationGroupGmail:
		return "gmail.com"
	case domain.DestinationGroupMicrosoft:
		return "outlook.test"
	case domain.DestinationGroupYahoo:
		return "yahoo.test"
	case domain.DestinationGroupApple:
		return "icloud.com"
	}
	return "example.net"
}

// laneAsk is the one email each knob is looked at through: a flow's first email to somebody without a check.
func tableEmail(integration *domain.Integration, name string, group domain.DestinationGroup, unchecked bool, campaign domain.CampaignRef) domain.SendQuestion {
	entry := &domain.EmailQueueEntry{SourceType: domain.EmailQueueSourceAutomation, SourceID: campaign.ID, ContactEmail: "someone@" + groupAddress(group),
		UncheckedFirst: unchecked, Payload: domain.EmailQueuePayload{FromAddress: "news@" + name}}
	if campaign.Kind == domain.CampaignKindBroadcast {
		entry.SourceType = domain.EmailQueueSourceBroadcast
	}
	return sendQuestionOf(integration, entry, 0)
}

// Each knob alone, as the codes of the emails it is turned against, and nothing for the others: the
// comparison above is only as good as the knobs doing what their names say.
func TestBuildSendFacts_EachKnobAlone(t *testing.T) {
	friday, cross := tableCampaigns[0], tableCampaigns[1]
	type lane struct {
		name      string
		group     domain.DestinationGroup
		unchecked bool
		campaign  domain.CampaignRef
	}
	gmail, other := domain.DestinationGroupGmail, domain.DestinationGroupOther
	cases := []struct {
		knob string
		want map[lane][]domain.SendCode
	}{
		{"integration off", map[lane][]domain.SendCode{{"plain.example.com", gmail, false, cross}: {domain.SendCodeIntegrationOff}}},
		{"plain held by a person", map[lane][]domain.SendCode{
			{"plain.example.com", gmail, false, cross}: {domain.SendCodeDomainHeld},
			{"warm.example.com", gmail, false, cross}:  nil,
		}},
		{"plain on a block list", map[lane][]domain.SendCode{{"plain.example.com", gmail, false, cross}: {domain.SendCodeDomainHeld}}},
		{"warm held by the 5% stop", map[lane][]domain.SendCode{{"warm.example.com", gmail, false, cross}: {domain.SendCodeDomainHeld}, {"free.example.com", gmail, false, cross}: nil}},
		{"all marketing paused", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: {domain.SendCodeMarketingPaused}}},
		{"night, workspace pause", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: {domain.SendCodeNightPause}}},
		{"night, the broadcast never pauses", map[lane][]domain.SendCode{
			{"free.example.com", gmail, false, friday}: nil,
			{"free.example.com", gmail, false, cross}:  {domain.SendCodeNightPause},
		}},
		{"night, plain never pauses", map[lane][]domain.SendCode{
			{"plain.example.com", gmail, false, cross}: nil,
			{"free.example.com", gmail, false, cross}:  {domain.SendCodeNightPause},
		}},
		{"night, the flow cross has hours of its own", map[lane][]domain.SendCode{
			{"free.example.com", gmail, false, cross}:  {domain.SendCodeNightPause},
			{"free.example.com", gmail, false, friday}: {domain.SendCodeNightPause},
		}},
		{"day, warm has hours of its own", map[lane][]domain.SendCode{}},
		{"warm day not judged", map[lane][]domain.SendCode{{"warm.example.com", gmail, false, cross}: {domain.SendCodeWarmupNotJudged}, {"plain.example.com", gmail, false, cross}: nil}},
		{"plain day spent", map[lane][]domain.SendCode{{"plain.example.com", gmail, false, cross}: {domain.SendCodeDomainDaySpent}, {"warm.example.com", gmail, false, cross}: nil}},
		{"plain limit is 0", map[lane][]domain.SendCode{{"plain.example.com", gmail, false, cross}: {domain.SendCodeDomainDaySpent}}},
		{"warm quarter hour full", map[lane][]domain.SendCode{{"warm.example.com", other, false, cross}: {domain.SendCodeDomainRoomFull}, {"plain.example.com", other, false, cross}: nil}},
		{"warm day spent", map[lane][]domain.SendCode{{"warm.example.com", other, false, cross}: {domain.SendCodeDomainDaySpent}}},
		{"warm gmail share full for the quarter hour", map[lane][]domain.SendCode{
			{"warm.example.com", gmail, false, cross}: {domain.SendCodeProviderShareFull},
			{"warm.example.com", other, false, cross}: nil,
		}},
		{"warm gmail share full for the day", map[lane][]domain.SendCode{
			{"warm.example.com", gmail, false, cross}: {domain.SendCodeProviderShareFull},
			{"warm.example.com", other, false, cross}: nil,
		}},
		{"plain unchecked share full", map[lane][]domain.SendCode{
			{"plain.example.com", gmail, true, cross}:  {domain.SendCodeUncheckedFull},
			{"plain.example.com", gmail, false, cross}: nil,
			{"warm.example.com", gmail, true, cross}:   nil,
		}},
		{"warm unchecked share full for the quarter hour", map[lane][]domain.SendCode{{"warm.example.com", other, true, cross}: {domain.SendCodeUncheckedFull}, {"warm.example.com", other, false, cross}: nil}},
		{"warm unchecked share full for the day", map[lane][]domain.SendCode{{"warm.example.com", other, true, cross}: {domain.SendCodeUncheckedFull}, {"warm.example.com", other, false, cross}: nil}},
		{"free unchecked share full, nothing sent but its first", map[lane][]domain.SendCode{{"free.example.com", other, true, cross}: {domain.SendCodeUncheckedFull}}},
		{"the breaker is open", map[lane][]domain.SendCode{{"warm.example.com", gmail, false, cross}: {domain.SendCodeProviderErrors}}},
		{"gmail slowed down and full", map[lane][]domain.SendCode{
			{"free.example.com", gmail, false, cross}:  {domain.SendCodeProviderSlowdown},
			{"warm.example.com", gmail, false, cross}:  {domain.SendCodeProviderSlowdown},
			{"free.example.com", other, false, cross}:  nil,
			{"free.example.com", other, false, friday}: nil,
		}},
		{"gmail slowed down, with room", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: nil}},
		{"the integration's window is full", map[lane][]domain.SendCode{
			{"free.example.com", other, false, cross}:  {domain.SendCodeProviderRoomFull},
			{"plain.example.com", gmail, false, cross}: {domain.SendCodeProviderRoomFull},
			{"warm.example.com", other, false, cross}:  nil, // a warming domain paces itself
		}},
		{"microsoft's own limit is full", map[lane][]domain.SendCode{
			{"free.example.com", domain.DestinationGroupMicrosoft, false, cross}: {domain.SendCodeProviderRoomFull},
			{"free.example.com", gmail, false, cross}:                            nil,
		}},
		{"the records cannot be read", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: {domain.SendCodeUnknown}}},
		{"the night pause cannot be read", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: {domain.SendCodeUnknown}}},
		{"the daily limits cannot be read", map[lane][]domain.SendCode{{"free.example.com", gmail, false, cross}: {domain.SendCodeUnknown}}},
	}
	byName := map[string]tableKnob{}
	for _, knob := range tableKnobs {
		byName[knob.name] = knob
	}
	require.Len(t, cases, len(tableKnobs), "every knob is looked at")
	for _, c := range cases {
		t.Run(c.knob, func(t *testing.T) {
			knob, ok := byName[c.knob]
			require.True(t, ok)
			w := newTableWorld(t)
			knob.apply(w)
			worker, reads := w.reads()
			var asked []askedLane
			for l := range c.want {
				asked = append(asked, askedLane{integrationID: tableIntegration, senderDomain: l.name, group: l.group, unchecked: l.unchecked})
			}
			facts := worker.buildSendFacts(w.workspace, reads, asked)
			for l, want := range c.want {
				got := codesOf(domain.DecideSend(facts, tableEmail(w.integration, l.name, l.group, l.unchecked, l.campaign)))
				// A knob that is read through all the others' reasons: only the ones it names are looked at.
				if len(want) == 0 {
					assert.Empty(t, got, "%+v", l)
				} else {
					assert.Subset(t, got, want, "%+v", l)
				}
			}
		})
	}
}

func codesOf(waits []domain.Wait) []domain.SendCode {
	codes := make([]domain.SendCode, 0, len(waits))
	for _, wait := range waits {
		codes = append(codes, wait.Code)
	}
	return codes
}

// A domain whose day could not be started from the sends it already made has no day anybody can count. Today the
// lane gives it a limit of zero, which says "spent"; the new function says it does not know.
func TestBuildSendFacts_ADomainWhoseSendsCannotBeReadIsUnknown(t *testing.T) {
	w := newTableWorld(t)
	w.failSeed = map[string]bool{"plain.example.com": true}
	worker, reads := w.reads()
	require.True(t, reads.capsOK)
	facts := worker.buildSendFacts(w.workspace, reads, []askedLane{
		{integrationID: tableIntegration, senderDomain: "plain.example.com", group: domain.DestinationGroupGmail},
		{integrationID: tableIntegration, senderDomain: "free.example.com", group: domain.DestinationGroupGmail},
	})
	cross := tableCampaigns[1]
	assert.Equal(t, []domain.SendCode{domain.SendCodeUnknown}, codesOf(domain.DecideSend(facts, tableEmail(w.integration, "plain.example.com", domain.DestinationGroupGmail, false, cross))))
	assert.Empty(t, domain.DecideSend(facts, tableEmail(w.integration, "free.example.com", domain.DestinationGroupGmail, false, cross)), "the other domains are not held by it")

	names := factsDomainNames(w.workspace.GetIntegrationsByType(domain.IntegrationTypeEmail), reads, nil)
	policy := worker.factsPolicy(w.workspace, w.integration, reads, names, w.now)
	_, domainFull, _, _ := worker.destThrottle.RefusedByFor(tableWorkspace+"/"+tableIntegration, tableWorkspace, policy, domain.DestinationGroupGmail, "plain.example.com", false, w.now.Add(time.Second))
	assert.True(t, domainFull, "the lane holds it as if its day were spent, with no word that it could not be read")
}

// What nobody has read of a domain with no cap: the marked emails of the domain are unknown, the others are not.
func TestBuildSendFacts_TheUncheckedBaseNobodyHasReadIsUnknown(t *testing.T) {
	w := newTableWorld(t)
	worker, reads := w.reads()
	delete(worker.uncheckedBase[tableWorkspace], "free.example.com")
	facts := worker.buildSendFacts(w.workspace, reads, []askedLane{
		{integrationID: tableIntegration, senderDomain: "free.example.com", group: domain.DestinationGroupGmail, unchecked: true},
		{integrationID: tableIntegration, senderDomain: "free.example.com", group: domain.DestinationGroupGmail, unchecked: false},
	})
	cross := tableCampaigns[1]
	assert.Equal(t, []domain.SendCode{domain.SendCodeUnknown}, codesOf(domain.DecideSend(facts, tableEmail(w.integration, "free.example.com", domain.DestinationGroupGmail, true, cross))))
	assert.Empty(t, domain.DecideSend(facts, tableEmail(w.integration, "free.example.com", domain.DestinationGroupGmail, false, cross)))
}

// The pool asks only about the sender: its integration, its domain's state and its day. The same
// function answers what CheckSenderEligibility answers, for every domain of every world.
func TestDecideSend_ASenderIsAsEligibleAsItWasBefore(t *testing.T) {
	asked := 0
	for _, knobs := range tableScenarios() {
		w := newTableWorld(t)
		for _, k := range knobs {
			tableKnobs[k].apply(w)
		}
		worker, reads := w.reads()
		if !reads.recordsOK || !reads.capsOK || !reads.nightOK {
			continue
		}
		var lanes []askedLane
		for _, name := range tableDomains {
			lanes = append(lanes, askedLane{integrationID: tableIntegration, senderDomain: name, group: domain.DestinationGroupGmail})
		}
		facts := worker.buildSendFacts(w.workspace, reads, lanes)
		for _, name := range tableDomains {
			record, hasRecord := reads.records[name]
			var recordPtr *domain.SenderDomain
			if hasRecord {
				recordPtr = &record
			}
			old := domain.CheckSenderEligibility(recordPtr, worker.destThrottle.DomainSentToday(tableWorkspace, name), domain.SenderSendContext{})
			waits := domain.DecideSend(facts, domain.SendQuestion{Scope: domain.ScopeSender, Integration: tableIntegration, SenderDomain: name})
			kinds := newKinds(waits)
			senderOK := !kinds[kindHeld] && !kinds[kindDay]
			assert.Equal(t, old.Eligible, senderOK, "%s | %s: %+v %v", scenarioName(knobs), name, old, codesOf(waits))
			assert.Equal(t, !w.integration.SendingEnabled(), kinds[kindOff], "the integration's switch is asked of the sender too")
			asked++
		}
	}
	t.Logf("%d senders asked of both", asked)
}

// Asking takes no place in the throttle and trims nothing of it: its buckets are as they were.
func TestBuildSendFacts_TakesNoPlaceAndChangesNothing(t *testing.T) {
	w := newTableWorld(t)
	tableKnobs[22].apply(w) // gmail slowed down and full: the integration's buckets are in use
	w.sent("warm.example.com", domain.DestinationGroupOther, 8, false, time.Minute)
	w.sent("plain.example.com", domain.DestinationGroupOther, 5, true, 23*time.Hour+59*time.Minute)
	worker, reads := w.reads()
	var asked []askedLane
	w.lanes(func(name string, group domain.DestinationGroup, unchecked bool, _ domain.CampaignRef) {
		asked = append(asked, askedLane{integrationID: tableIntegration, senderDomain: name, group: group, unchecked: unchecked})
	})
	// Two minutes on, the oldest sends are older than a day: a read that trims would drop them.
	w.now = w.now.Add(2 * time.Minute)

	snapshot := func() map[destBucketID][]destSlot {
		worker.destThrottle.mu.Lock()
		defer worker.destThrottle.mu.Unlock()
		out := map[destBucketID][]destSlot{}
		for id, bucket := range worker.destThrottle.buckets {
			out[id] = append([]destSlot(nil), bucket.slots...)
		}
		return out
	}
	before, seqBefore := snapshot(), worker.destThrottle.seq
	require.NotEmpty(t, before)
	_ = worker.buildSendFacts(w.workspace, reads, asked)
	assert.Equal(t, before, snapshot())
	assert.Equal(t, seqBefore, worker.destThrottle.seq, "no place was taken")
}

// An email whose integration is gone is not one that may go: nobody knows its limits.
func TestDecideRound_AnIntegrationThatIsGone(t *testing.T) {
	gone, here := capsRow("gone@example.net", "news.example.com"), capsRow("here@example.net", "news.example.com")
	gone.IntegrationID = "deleted"
	l := newThrottleLane(t, batchOf(10), 0)

	round := l.w.decideRound(capsWorkspace("news.example.com"), []*domain.EmailQueueEntry{gone, here})

	require.Len(t, round.waits[0], 1)
	assert.Equal(t, domain.SendCodeUnknown, round.waits[0][0].Code)
	assert.Contains(t, round.waits[0][0].Detail, "integration")
	assert.Empty(t, round.waits[1])
}
