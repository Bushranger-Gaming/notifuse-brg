package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// fakeWarmupHistory answers the page's history reads with what the test gives it.
type fakeWarmupHistory struct {
	domain.SenderWarmupRepository
	days    map[string]map[string]domain.SenderDayCounts
	entries []domain.SenderDomainLogEntry
	results map[string]domain.SenderIntegrationResults
	// feedback is what the delivery events say; feedbackErr that they could not be read.
	feedback    map[string]domain.SenderFeedbackSeen
	feedbackErr error
}

func (f *fakeWarmupHistory) FeedbackSeen(context.Context, string, time.Time, time.Time) (map[string]domain.SenderFeedbackSeen, error) {
	return f.feedback, f.feedbackErr
}

func (f *fakeWarmupHistory) IntegrationResults(context.Context, string, time.Time, time.Time) (map[string]domain.SenderIntegrationResults, error) {
	return f.results, nil
}

func (f *fakeWarmupHistory) History(_ context.Context, _ string, _ []time.Time, _ time.Time) (map[string]map[string]domain.SenderDayCounts, []domain.SenderDomainLogEntry, error) {
	return f.days, f.entries, nil
}

// warmingRecordOfDay is a warming domain on `day` of the default scale, its exact limit the
// scale's own arithmetic leaves there.
func warmingRecordOfDay(name string, day int) *domain.SenderDomain {
	status := domain.SenderWarmupStatusWarming
	record := &domain.SenderDomain{
		Domain: name, DailyCap: 480, State: domain.SenderDomainStateActive,
		WarmupEnabled: true, WarmupDay: &day, WarmupStatus: &status,
		WarmupStartCap: 500, WarmupSteps: domain.DefaultWarmupSteps(),
		WarmupBadDayCutPct: 25, WarmupMinUsePct: 50,
		BounceStopEnabled: boolPtr(true), BounceStopThresholdPct: 5,
	}
	limit := 500.0
	for d := 2; d <= day; d++ {
		limit *= 1 + domain.WarmupGrowthForDay(record.WarmupSteps, d)/100
	}
	record.WarmupCap = &limit
	return record
}

func TestSenderDomainServiceListDescribesTheDomain(t *testing.T) {
	list := func(t *testing.T, f *senderDomainFixture) []domain.SenderDomainView {
		t.Helper()
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()
		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)
		require.NoError(t, err)
		return views
	}

	t.Run("a warming domain says its day, today's cap and tomorrow's if today is clean", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.records = map[string]*domain.SenderDomain{"mail.example.com": warmingRecordOfDay("mail.example.com", 6)}

		view := list(t, f)[0]

		assert.Equal(t, 1404, view.TodaysCap, "day 6 of the default scale")
		assert.Equal(t, 1614, view.TomorrowsCapIfClean, "day 7 grows 15%")
		assert.Equal(t, 1053, view.TomorrowsCapIfBad, "a bad day cuts 25%, never below the start")
		require.NotNil(t, view.NextGrowthPct)
		assert.Equal(t, 15.0, *view.NextGrowthPct)
		assert.Equal(t, domain.SenderLimitWarmupCap, view.BindingLimit)
		assert.Equal(t, "About 1,404 a day today, held by the warm-up's limit (day 6)", view.BindingLimitText)
		assert.True(t, view.WarmupEnabled)
		assert.Nil(t, view.TomorrowsCapWithoutHold, "nobody holds it")
	})

	t.Run("a warming domain held by hand says it stays, and what it would have grown to", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		record, hold := warmingRecordOfDay("mail.example.com", 6), true
		record.WarmupHold = &hold
		f.records = map[string]*domain.SenderDomain{"mail.example.com": record}

		view := list(t, f)[0]

		assert.Equal(t, 1404, view.TodaysCap)
		assert.Equal(t, 1404, view.TomorrowsCapIfClean)
		assert.Equal(t, 1053, view.TomorrowsCapIfBad)
		require.NotNil(t, view.TomorrowsCapWithoutHold)
		assert.Equal(t, 1614, *view.TomorrowsCapWithoutHold)
	})

	t.Run("a domain with the warm-up off is held by its own limit, in plain words", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.records = map[string]*domain.SenderDomain{
			"mail.example.com": {Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateActive},
		}

		view := list(t, f)[0]

		assert.Equal(t, 480, view.TodaysCap)
		assert.Equal(t, 480, view.TomorrowsCapIfClean)
		assert.Equal(t, 480, view.TomorrowsCapIfBad)
		assert.Nil(t, view.NextGrowthPct)
		assert.Equal(t, domain.SenderLimitDomainCap, view.BindingLimit)
		assert.Equal(t, "About 480 a day today, held by the domain's limit", view.BindingLimitText)
	})

	t.Run("the integration's throttle binds a domain whose cap is higher, and a warming domain is not held by it", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.workspace.Integrations[0].EmailProvider.Throttle = &domain.ThrottleSettings{Enabled: true, MaxPerWindow: 5, WindowSeconds: 900}
		f.records = map[string]*domain.SenderDomain{
			"mail.example.com": {Domain: "mail.example.com", DailyCap: 5000, State: domain.SenderDomainStateActive},
			"shop.example.org": warmingRecordOfDay("shop.example.org", 6),
		}

		views := list(t, f)

		assert.Equal(t, domain.SenderLimitIntegration, views[0].BindingLimit)
		assert.Equal(t, "About 480 a day today, held by the integration's throttle", views[0].BindingLimitText)
		assert.Equal(t, domain.SenderLimitWarmupCap, views[1].BindingLimit, "the warm-up owns the pace of its domain")
	})

	t.Run("the provider's rate per minute always binds", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.workspace.Integrations[0].EmailProvider.RateLimitPerMinute = 1
		f.records = map[string]*domain.SenderDomain{"shop.example.org": warmingRecordOfDay("shop.example.org", 14)}

		view := list(t, f)[1]

		assert.Equal(t, domain.SenderLimitProvider, view.BindingLimit)
		assert.Equal(t, "About 1,440 a day today, held by the provider's rate limit", view.BindingLimitText)
	})

	t.Run("a held domain is not sending, and says who holds it", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		reason := "5.3% of today's emails bounced"
		record := warmingRecordOfDay("mail.example.com", 3)
		record.State, record.StateReason = domain.SenderDomainStateHeldGate, &reason
		f.records = map[string]*domain.SenderDomain{"mail.example.com": record}

		view := list(t, f)[0]

		assert.Equal(t, domain.SenderLimitHeld, view.BindingLimit)
		assert.Equal(t, "Not sending: held by the bounce stop (until the sending day turns) (5.3% of today's emails bounced)", view.BindingLimitText)
		assert.Equal(t, 781, view.TodaysCap, "the stop does not change the day's limit")
	})

	t.Run("state_resumes_at: the next reset for the stop of the day, null for every other hold", func(t *testing.T) {
		stoppedAt := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
		held := func(state string, stopAt, since *time.Time) *domain.SenderDomain {
			reason := "5.3% of today's emails bounced"
			record := warmingRecordOfDay("mail.example.com", 3)
			record.State, record.StateReason, record.StateSince, record.BounceStopAt = state, &reason, since, stopAt
			return record
		}
		resumes := func(t *testing.T, record *domain.SenderDomain, mutate func(*senderDomainFixture)) *time.Time {
			t.Helper()
			f := newSenderDomainFixture(t)
			f.workspace = senderDomainWorkspace()
			f.records = map[string]*domain.SenderDomain{"mail.example.com": record}
			if mutate != nil {
				mutate(f)
			}
			return list(t, f)[0].StateResumesAt
		}

		got := resumes(t, held(domain.SenderDomainStateHeldGate, &stoppedAt, &stoppedAt), nil)
		require.NotNil(t, got)
		assert.Equal(t, time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC), *got, "the next 00:00Z")

		assert.Nil(t, resumes(t, held(domain.SenderDomainStateHeldManual, nil, &stoppedAt), nil))
		assert.Nil(t, resumes(t, held(domain.SenderDomainStateHeldBlocklist, nil, &stoppedAt), nil))
		assert.Nil(t, resumes(t, held(domain.SenderDomainStateActive, nil, nil), nil))
		keyHold := time.Date(2026, 12, 11, 8, 30, 0, 0, time.UTC)
		assert.Nil(t, resumes(t, held(domain.SenderDomainStateHeldGate, nil, &keyHold), nil), "a held_gate an API key wrote has no stop behind it")
		assert.Nil(t, resumes(t, held(domain.SenderDomainStateHeldGate, &stoppedAt, &keyHold), nil), "an old stop's timestamp is not this hold's")

		// The reset has passed (a stop of yesterday) and the judging has failed so far: null,
		// never a time in the past.
		yesterday := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC)
		assert.Nil(t, resumes(t, held(domain.SenderDomainStateHeldGate, &yesterday, &yesterday), nil))

		// A reset of 06:30: the stop of 08:00 on the 11th belongs to the day that began at 06:30.
		rules := utcDayRules()
		rules.SendingDayResetUTC = "06:30"
		got = resumes(t, held(domain.SenderDomainStateHeldGate, &stoppedAt, &stoppedAt), func(f *senderDomainFixture) {
			f.workspace.Settings.SendingRules = &rules
		})
		require.NotNil(t, got)
		assert.Equal(t, time.Date(2026, 12, 12, 6, 30, 0, 0, time.UTC), *got)
	})

	t.Run("the last 14 days: what was sent, the share that bounced, and what happened", func(t *testing.T) {
		f := newSenderDomainFixture(t) // now is 11 Dec 2026, 09:00 UTC
		f.workspace = senderDomainWorkspace()
		f.records = map[string]*domain.SenderDomain{"mail.example.com": warmingRecordOfDay("mail.example.com", 6)}
		at := func(day int) time.Time { return time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC) }
		f.service.SetWarmupRepo(&fakeWarmupHistory{
			days: map[string]map[string]domain.SenderDayCounts{"mail.example.com": {
				"2026-12-11": {Sent: 1000, Bounced: 53, ByIntegration: map[string]domain.SenderSendCounts{"": {Sent: 1000, Bounced: 53}}},
				"2026-12-10": {Sent: 500, Bounced: 5},
				"2026-12-09": {Sent: 400},
			}},
			entries: []domain.SenderDomainLogEntry{
				{Domain: "mail.example.com", Day: at(9), Kind: domain.SenderLogKindResume, Outcome: "active", Detail: "sending again (new day)"},
				{Domain: "mail.example.com", Day: at(10), Kind: domain.SenderLogKindJudgement, Outcome: domain.SenderWarmupOutcomeGrew, DayAfter: 5},
				{Domain: "mail.example.com", Day: at(11), Kind: domain.SenderLogKindJudgement, Outcome: domain.SenderWarmupOutcomeSteppedBack, DayAfter: 4},
				{Domain: "mail.example.com", Day: at(11), Kind: domain.SenderLogKindStop, Outcome: "stopped", Detail: "5.3% of today's emails bounced"},
			},
		})

		view := list(t, f)[0]

		require.Len(t, view.History, 14)
		assert.Equal(t, "2026-12-11", view.History[0].Date, "newest first, today first")
		assert.Equal(t, "2026-11-28", view.History[13].Date)
		assert.Equal(t, 1000, view.History[0].Sent)
		assert.Equal(t, 5.3, view.History[0].BouncedPct)
		assert.Equal(t, "stopped for the day: 5.3% of today's emails bounced", view.History[0].Happened)
		assert.Equal(t, 500, view.History[1].Sent)
		assert.Equal(t, 1.0, view.History[1].BouncedPct)
		assert.Equal(t, "stepped back to day 4", view.History[1].Happened, "the verdict of 10 Dec is the judgement of the morning of 11 Dec")
		assert.Equal(t, "sending again (new day); grew to day 5", view.History[2].Happened)
		assert.Equal(t, "", view.History[5].Happened)

		// The screen reads the verdict and the stop as words, not as text.
		assert.Equal(t, "", view.History[0].Outcome, "today has no verdict yet")
		assert.True(t, view.History[0].Stopped)
		assert.Equal(t, domain.SenderWarmupOutcomeSteppedBack, view.History[1].Outcome)
		assert.False(t, view.History[1].Stopped)
		assert.Equal(t, domain.SenderWarmupOutcomeGrew, view.History[2].Outcome, "the verdict of 9 Dec is the judgement of the morning of 10 Dec")
		assert.Equal(t, "", view.History[5].Outcome, "a day without warm-up has none")
		assert.False(t, view.History[5].Stopped)

		require.NotNil(t, view.HardBounceRateToday)
		assert.Equal(t, 5.3, *view.HardBounceRateToday)
		require.NotNil(t, view.SentToday)
		require.NotNil(t, view.HardBouncedToday)
		assert.Equal(t, 1000, *view.SentToday, "the numbers behind the rate, from the same reading")
		assert.Equal(t, 53, *view.HardBouncedToday)
	})

	t.Run("each domain says whether the 5% stop applies: by the workspace's scope", func(t *testing.T) {
		build := func(scope string) map[string]domain.SenderDomainView {
			f := newSenderDomainFixture(t)
			f.workspace = senderDomainWorkspace() // mail.example.com (a record), shop.example.org (none)
			rules := utcDayRules()
			rules.BounceStopScope = scope
			f.workspace.Settings.SendingRules = &rules
			f.records = map[string]*domain.SenderDomain{"mail.example.com": {Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateActive}}
			byName := map[string]domain.SenderDomainView{}
			for _, view := range list(t, f) {
				byName[view.Domain] = view
			}
			return byName
		}

		listed := build(domain.BounceStopScopeListed)
		assert.False(t, listed["mail.example.com"].BounceStopApplies, "a record whose own switch is off")
		assert.False(t, listed["shop.example.org"].BounceStopApplies, "no record")

		all := build(domain.BounceStopScopeAll)
		assert.True(t, all["mail.example.com"].BounceStopApplies, "under all every sender domain")
		assert.True(t, all["shop.example.org"].BounceStopApplies, "also one without a record")

		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		on := warmingRecordOfDay("mail.example.com", 3) // own switch on
		f.records = map[string]*domain.SenderDomain{on.Domain: on}
		views := list(t, f)
		assert.True(t, viewOf(views, "mail.example.com").BounceStopApplies, "listed: a record whose own switch is on")
		require.NotNil(t, viewOf(views, "mail.example.com").BounceStopEnabled)

		// A domain set to false is never stopped, also under all; null follows the workspace.
		off := false
		f = newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		rules := utcDayRules()
		rules.BounceStopScope = domain.BounceStopScopeAll
		f.workspace.Settings.SendingRules = &rules
		never := warmingRecordOfDay("mail.example.com", 3)
		never.BounceStopEnabled = &off
		f.records = map[string]*domain.SenderDomain{never.Domain: never}
		views = list(t, f)
		assert.False(t, viewOf(views, "mail.example.com").BounceStopApplies, "all, false")
		assert.True(t, viewOf(views, "shop.example.org").BounceStopApplies, "all, no record")
		assert.Nil(t, viewOf(views, "shop.example.org").BounceStopEnabled, "the word of a domain with no record is null")
	})

	t.Run("a domain that sent and of which nothing was reported says so", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		missing := warmingRecordOfDay("mail.example.com", 6)
		declared := warmingRecordOfDay("other.example.org", 6)
		source := domain.SenderFeedbackMessageHistory
		declared.FeedbackSource = &source
		off := &domain.SenderDomain{Domain: "off.example.net", DailyCap: 480, State: domain.SenderDomainStateActive}
		f.records = map[string]*domain.SenderDomain{missing.Domain: missing, declared.Domain: declared, off.Domain: off}

		at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
		f.service.warmupRepo = &fakeWarmupHistory{feedback: map[string]domain.SenderFeedbackSeen{
			missing.Domain:  {Sent: 40},
			declared.Domain: {Sent: 40},
			off.Domain:      {Sent: 40, Reported: 39, Delivered: 38, Deferred: 3, LastEventAt: &at},
		}}

		views := list(t, f)

		byName := map[string]domain.SenderDomainView{}
		for _, view := range views {
			byName[view.Domain] = view
		}
		assert.True(t, byName["mail.example.com"].FeedbackMissing)
		assert.False(t, byName["other.example.org"].FeedbackMissing, "its days are not read from the delivery events")
		assert.False(t, byName["off.example.net"].FeedbackMissing)
		require.NotNil(t, byName["off.example.net"].Feedback, "also before its warm-up is on: the check before a release")
		assert.Equal(t, 3, byName["off.example.net"].Feedback.Deferred)

		f.service.warmupRepo = &fakeWarmupHistory{feedbackErr: errors.New("down")}
		for _, view := range list(t, f) {
			assert.Nil(t, view.Feedback, "unreadable is not the same as nothing arrived")
			assert.False(t, view.FeedbackMissing)
		}
	})

	t.Run("without the warm-up's storage the history is 14 empty days", func(t *testing.T) {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.records = map[string]*domain.SenderDomain{}

		view := list(t, f)[0]

		assert.Len(t, view.History, 14)
		assert.Nil(t, view.HardBounceRateToday)
		assert.Nil(t, view.SentToday, "no storage, no reading: absent, never a made-up zero")
		assert.Nil(t, view.HardBouncedToday)
		assert.False(t, view.HasRecord)
		assert.Equal(t, 500, view.WarmupStartCap, "the page shows what switching the warm-up on would do")
		assert.Equal(t, domain.DefaultWarmupSteps(), view.WarmupSteps)
		assert.Equal(t, 25.0, view.WarmupBadDayCutPct)
		assert.Equal(t, 50.0, view.WarmupMinUsePct)
		assert.Nil(t, view.BounceStopEnabled, "null: follow the workspace")
	})
}

func TestSenderDomainServiceUpdateWritesTheWarmupSettings(t *testing.T) {
	f := newSenderDomainFixture(t)
	f.workspace = senderDomainWorkspace()
	f.records = map[string]*domain.SenderDomain{}
	f.holdRecords()
	f.holdWorkspace()
	f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)

	enabled, cut, minUse, threshold := true, 30.0, 40.0, 8.0
	start := 400
	until := 8
	steps := []domain.WarmupStep{{UntilDay: &until, GrowthPct: 20}, {UntilDay: nil, GrowthPct: 3}}
	source := domain.SenderFeedbackDeliveryEvents
	record, _, err := f.service.Update(context.Background(), domain.UpdateSenderDomainRequest{
		WorkspaceID: senderDomainWorkspaceID, Domain: "mail.example.com",
		WarmupEnabled: &enabled, WarmupStartCap: &start, WarmupSteps: steps,
		WarmupBadDayCutPct: &cut, WarmupMinUsePct: &minUse,
		FeedbackSource: &source, BounceStopThresholdPct: &threshold,
	})

	require.NoError(t, err)
	assert.True(t, record.WarmupEnabled)
	assert.Equal(t, 400, record.WarmupStartCap)
	assert.Equal(t, steps, record.WarmupSteps)
	assert.Equal(t, 30.0, record.WarmupBadDayCutPct)
	assert.Equal(t, 40.0, record.WarmupMinUsePct)
	assert.Equal(t, 8.0, record.BounceStopThresholdPct)
	assert.Equal(t, source, *record.FeedbackSource)
	assert.Equal(t, 400, record.EffectiveDailyCap())

	t.Run("the answer to switching it on says from which day and limit it starts", func(t *testing.T) {
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.records["off.example.com"] = &domain.SenderDomain{Domain: "off.example.com", DailyCap: 480, State: domain.SenderDomainStateActive}
		on := true
		record, _, err := f.service.Update(context.Background(), domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID, Domain: "off.example.com", WarmupEnabled: &on,
		})
		require.NoError(t, err)
		require.NotNil(t, record.WarmupStarts)
		assert.Equal(t, 1, record.WarmupStarts.Day)
		assert.Equal(t, 500, record.WarmupStarts.Limit)
		assert.Equal(t, "The warm-up starts at day 1 with a limit of 500 a day", record.WarmupStarts.Text)

		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		again, _, err := f.service.Update(context.Background(), domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID, Domain: "off.example.com", WarmupEnabled: &on,
		})
		require.NoError(t, err)
		assert.Nil(t, again.WarmupStarts, "already on: nothing started")
	})

	t.Run("a value out of range is refused as a validation error", func(t *testing.T) {
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		zero := 0
		_, _, err := f.service.Update(context.Background(), domain.UpdateSenderDomainRequest{
			WorkspaceID: senderDomainWorkspaceID, Domain: "mail.example.com", WarmupStartCap: &zero,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "warmup_start_cap must be at least 1")
	})
}

// The view says what the 5% stop counts of today beside the day's own numbers, what it leaves out and
// why: the integrations that report nothing to us, and the platforms the workspace names. A domain
// only silent integrations send for is shown as one the stop can't see.
func TestSenderDomainServiceListDescribesWhatTheStopCounts(t *testing.T) {
	const name, day = "mail.example.com", "2026-12-11"
	postal := domain.MailPlatformPostal
	reports, silent := domain.SenderIntegrationResults{Sent: 100, Bounced: 5, Delivered: 95}, domain.SenderIntegrationResults{Sent: 900, Bounced: 4}
	view := func(t *testing.T, skip []string, word *bool, results map[string]domain.SenderIntegrationResults) domain.SenderDomainView {
		t.Helper()
		f := newSenderDomainFixture(t)
		sender := []domain.EmailSender{domain.NewEmailSender("news@"+name, "News")}
		rules := utcDayRules()
		rules.BounceStopSkipPlatforms = skip
		f.workspace = &domain.Workspace{ID: senderDomainWorkspaceID, Name: "Kanga", Settings: domain.WorkspaceSettings{SendingRules: &rules}, Integrations: domain.Integrations{
			{ID: "postal", Name: "Postal one", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Platform: &postal, Senders: sender}},
			{ID: "other", Name: "Other", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Senders: sender}},
		}}
		f.records = map[string]*domain.SenderDomain{name: {Domain: name, DailyCap: 480, State: domain.SenderDomainStateActive, BounceStopEnabled: word}}
		f.service.SetWarmupRepo(&fakeWarmupHistory{results: results, days: map[string]map[string]domain.SenderDayCounts{name: {day: {
			Sent: 1000, Bounced: 9, ByIntegration: map[string]domain.SenderSendCounts{"postal": {Sent: 900, Bounced: 4}, "other": {Sent: 100, Bounced: 5}}}}}})
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()
		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)
		require.NoError(t, err)
		one := viewOf(views, name)
		require.NotNil(t, one)
		require.NotNil(t, one.BounceStopToday)
		require.Equal(t, 1000, *one.SentToday, "sent_today stays all mail")
		require.Equal(t, 9, *one.HardBouncedToday)
		return *one
	}
	none := []string{}

	t.Run("a silent integration's mail is left out and it is named", func(t *testing.T) {
		got := view(t, none, nil, map[string]domain.SenderIntegrationResults{"postal": silent, "other": reports})
		assert.True(t, got.BounceStopApplies)
		assert.False(t, got.BounceStopBlind, "the other one reports")
		assert.Equal(t, 100, got.BounceStopToday.Sent)
		assert.Equal(t, 5, got.BounceStopToday.HardBounced)
		assert.Equal(t, 900, got.BounceStopToday.LeftOut)
		assert.Equal(t, []string{"Postal one"}, got.BounceStopToday.NoResults)
		assert.Equal(t, 5.0, *got.BounceStopToday.RatePct)
		assert.Equal(t, 5.0, *got.HardBounceRateToday, "the rate the page shows is the stop's own")
	})
	t.Run("all report: everything counts", func(t *testing.T) {
		got := view(t, none, nil, map[string]domain.SenderIntegrationResults{"postal": {Sent: 900, Delivered: 800}, "other": reports})
		assert.Equal(t, 1000, got.BounceStopToday.Sent)
		assert.Equal(t, 0, got.BounceStopToday.LeftOut)
		assert.Equal(t, []string{}, got.BounceStopToday.NoResults, "a list, never null")
		assert.False(t, got.BounceStopBlind)
	})
	t.Run("nobody reports: the stop applies and is blind", func(t *testing.T) {
		got := view(t, none, nil, map[string]domain.SenderIntegrationResults{"postal": silent, "other": {Sent: 100}})
		assert.True(t, got.BounceStopApplies)
		assert.True(t, got.BounceStopBlind)
		assert.Equal(t, []string{"Postal one", "Other"}, got.BounceStopToday.NoResults)
		assert.Equal(t, 0, got.BounceStopToday.Sent)
		assert.Nil(t, got.BounceStopToday.RatePct, "no rate of nothing")
		assert.Nil(t, got.HardBounceRateToday)
	})
	t.Run("a domain set to false is not called blind", func(t *testing.T) {
		no := false
		got := view(t, none, &no, map[string]domain.SenderIntegrationResults{"postal": silent, "other": {Sent: 100}})
		assert.False(t, got.BounceStopApplies)
		assert.False(t, got.BounceStopBlind)
	})
	t.Run("nothing sent in three days: nothing to say about results", func(t *testing.T) {
		got := view(t, none, nil, nil)
		assert.False(t, got.BounceStopBlind)
		assert.Equal(t, []string{}, got.BounceStopToday.NoResults)
	})
	t.Run("a platform the workspace leaves out, and a person's own word against it", func(t *testing.T) {
		results := map[string]domain.SenderIntegrationResults{"postal": {Sent: 900, Delivered: 800}, "other": reports}
		got := view(t, []string{postal}, nil, results)
		assert.Equal(t, 900, got.BounceStopToday.LeftOut)
		assert.Empty(t, got.BounceStopSkippedPlatform, "the domain sends through another one too")
		yes := true
		got = view(t, []string{postal}, &yes, results)
		assert.Equal(t, 0, got.BounceStopToday.LeftOut)
	})
}

// A domain whose every integration sends through a platform the workspace leaves out: the stop does not
// apply, and the platform is named.
func TestSenderDomainServiceListNamesTheSkippedPlatform(t *testing.T) {
	postal := domain.MailPlatformPostal
	f := newSenderDomainFixture(t)
	rules := utcDayRules()
	rules.BounceStopSkipPlatforms = []string{postal}
	f.workspace = &domain.Workspace{ID: senderDomainWorkspaceID, Name: "Kanga", Settings: domain.WorkspaceSettings{SendingRules: &rules}, Integrations: domain.Integrations{
		{ID: "postal", Name: "Postal", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Platform: &postal, Senders: []domain.EmailSender{domain.NewEmailSender("news@mail.example.com", "News")}}},
	}}
	f.records = map[string]*domain.SenderDomain{"mail.example.com": {Domain: "mail.example.com", DailyCap: 480, State: domain.SenderDomainStateActive}}
	f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
	f.holdWorkspace()
	f.holdRecords()
	views, err := f.service.List(context.Background(), senderDomainWorkspaceID)
	require.NoError(t, err)
	got := viewOf(views, "mail.example.com")
	assert.False(t, got.BounceStopApplies)
	assert.Equal(t, postal, got.BounceStopSkippedPlatform)
}
