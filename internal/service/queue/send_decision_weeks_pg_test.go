package queue_test

// Two simulated weeks of the old worker on a real PostgreSQL, with DecideSend asked beside it. The worker is
// the real one on the real queue, the real fetch, the real records and the real warm-up engine; the
// provider is a recorder and the clock is the test's (five minutes a step, the harness of
// real_day_pg_test.go). Before every round every waiting email is asked of DecideSend with the facts of that
// round, and of the functions the worker asks today. After the round, what the worker did is compared with what
// the function said, by code:
//
//	an email the worker sent must be one the function lets go, or one whose only reason is others_ahead;
//	an email it left must have, from the function, the reasons the old functions give, by kind, and no other,
//	or else an estimate that others stand ahead of it.
//
// Nothing here changes what the worker does: it sends the same emails it always did.
//
// The clock. The world's time is the test's: the worker, its throttle, its night pause and its windows read it through RunOnClock, and the warm-up engine
// is handed it by the step. Some of what the engine runs on reads the real clock and has no hook, and the real date and time of day were then a part of
// the world: on the 14th of December the 14 simulated days (which began on the 5th) gave one set of emails at midday and another at 23:00 UTC. Each one is
// pinned here, in the test, and listed by what it does:
//
//	message_history is written with time.Now() (worker.go upsertMessageHistory), and the warm-up engine and the sender domains' counts read it by day:
//	the step puts the rows of its round on the world's clock (stamp), in the worlds that stand still as in the others;
//	a failed email is retried at time.Now() plus a minute, two, four (domain.CalculateNextRetryTime), which the fetch compares with the database's NOW():
//	EMAIL_QUEUE_RETRY_BASE is set so far off that no retry falls due in a run, whatever the speed of the machine it runs on;
//	the six emails that wait for a retry (events, day 2 12:00) were held by the database's NOW() plus 45 minutes, which no test can set: they are held
//	for ever and let go by the world's clock at 12:45;
//	the rate limiter's tokens, the circuit's cooldown and the round's deadline stay on the real clock: a rate no round can use up and a cooldown of
//	an hour set by the test take them out of the world (a run longer than an hour of real time would not).
//
// TestWeeksOffWorld_TheRealClockIsNotRead runs the same few days with the real clock before, in and after them and fails when any of it differs.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/internal/service/queue"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// weeksStart is a reset of the sending day (22:00 UTC): the warm-ups begin on day 1 with nothing to judge. A test that wants the world on other days
// (the guard of the real clock) sets it before it builds the world, and puts it back.
var weeksStart = time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)

// weeksRealClock lets the real clock into the worlds that stand still again, as it was before the pins above: the rows of the history keep the time
// the worker wrote them at, the retries and the hold of six emails run on the real clock. For showing that the guard of the real clock fails when it does
// (SEND_DECISION_REAL_CLOCK=1 on any test of the weeks, and the test of the guard itself).
var weeksRealClock = os.Getenv("SEND_DECISION_REAL_CLOCK") != ""

// weeksDomains are four warming domains and three others, on three integrations: p1 and p3 with a daily limit, p2 with no record at all.
var weeksDomains = []struct{ name, integration string }{
	{"w1.example.com", "intg-1"}, {"w2.example.com", "intg-1"}, {"p1.example.com", "intg-1"},
	{"w3.example.com", "intg-2"}, {"p2.example.com", "intg-2"},
	{"w4.example.com", "intg-3"}, {"p3.example.com", "intg-3"},
}

// weeksProviders are the five destination groups. The classifier knows Gmail and Apple by their own domains
// only, so those two are theirs, with addresses that are made up and mail that is only recorded.
var weeksProviders = []string{"gmail.com", "outlook.test", "yahoo.test", "icloud.com", "example.net"}

// weeksCampaigns are four flows (the first leaves the unchecked share out, as its category does) and a broadcast.
var weeksCampaigns = []struct{ id, category string }{
	{"welcome", "Welcome"}, {"cold", "Cold"}, {"cross-sell", "Cross-sell"}, {"reactivation", ""}, {"friday", ""},
}

type weeks struct {
	*realDay
	email     *mocks.MockEmailServiceInterface
	stepBegan time.Time // the real time the step began, under mu
	roundSent []string  // what the worker tried to send in the round, the provider taking it or not
	made      int
	opened    map[string]bool // the integrations whose circuit the round opened
	// providerDown are the integrations whose provider refuses every send, under mu
	providerDown map[string]bool
	// still says the test's clock stands still inside a step (newWeeksWith)
	still bool
	// sentFrom is the sender domain each address was sent from, under mu
	sentFrom map[string]string
	// held are the emails the world holds for a retry, until the world's clock lets them go (events)
	held []string

	// what is counted
	rounds, asked, edges, senderAsks int
	spent                            map[string]time.Duration // where the real time went
	sentWith                         map[string]int           // sends, by what the function said
	left                             map[string]int           // emails left in a round, by each code the function gave
	differences                      map[string]int
	examples                         map[string][]string
}

// weeksNeverRetry is a date no real clock has reached.
var weeksNeverRetry = time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)

func weeksAt(day int, hour, minute int) time.Time {
	return weeksStart.Add(time.Duration(day)*24*time.Hour + time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
}

func newWeeks(t *testing.T) *weeks { return newWeeksWith(t, false, false) }

// newWeeksWith is newWeeks with the comparison of the send decision on (the sending rule decision_shadow and the store of its counts
// wired), or off: the rest is the same world. still puts the worker on the test's clock, which stands still inside a step (a send that
// waits for its turn lets the time pass on it): two such worlds do the same thing at the same moments, and can be compared field by field.
func newWeeksWith(t *testing.T, shadow, still bool) *weeks {
	t.Helper()
	ctx := context.Background()
	if still && !weeksRealClock {
		// A failed email is due again at the real time plus this, times two for each try: an hour of real time and more, so that in no run it is, and what is
		// sent does not depend on how fast the machine is.
		t.Setenv("EMAIL_QUEUE_RETRY_BASE", "1000h")
	}
	db := realDayDatabase(t)
	for _, statement := range schema.SendDecisionTableDefinitions() {
		_, err := db.Exec(statement)
		require.NoError(t, err)
	}
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)

	throttle := func() *domain.ThrottleSettings {
		return &domain.ThrottleSettings{Enabled: true, PerDestination: true, MaxPerWindow: 12, WindowSeconds: 900,
			GroupLimits: map[domain.DestinationGroup]int{domain.DestinationGroupMicrosoft: 4}}
	}
	// The rate limiter's tokens run on the real clock: a lane whose next token falls after the round does not run, and two worlds on a clock that
	// stands still would not agree on when that is. A rate no round can use up takes it out of the comparison.
	rate := 60000
	if still {
		rate = 60_000_000
	}
	d := &realDay{t: t, db: db, at: weeksStart, sent: map[string]time.Time{}}
	d.workspace = &domain.Workspace{ID: "ws-1", Integrations: domain.Integrations{
		{ID: "intg-1", Name: "Mail", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: rate,
			Throttle: throttle(), Senders: []domain.EmailSender{
				{ID: "s1", Email: "news@w1.example.com", Name: "News", IsDefault: true}, {ID: "s2", Email: "news@w2.example.com", Name: "News"},
				{ID: "s3", Email: "news@p1.example.com", Name: "News"}}}},
		{ID: "intg-2", Name: "Mail 2", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: rate,
			Throttle: throttle(), Senders: []domain.EmailSender{
				{ID: "s4", Email: "news@w3.example.com", Name: "News", IsDefault: true}, {ID: "s5", Email: "news@p2.example.com", Name: "News"}}}},
		{ID: "intg-3", Name: "Mail 3", Type: domain.IntegrationTypeEmail, EmailProvider: domain.EmailProvider{Kind: domain.EmailProviderKindSMTP, RateLimitPerMinute: rate,
			Throttle: throttle(), Senders: []domain.EmailSender{
				{ID: "s6", Email: "news@w4.example.com", Name: "News", IsDefault: true}, {ID: "s7", Email: "news@p3.example.com", Name: "News"}}}},
	}}
	rules := domain.DefaultSendingRules()
	if shadow {
		rules.DecisionShadow = domain.DecisionShadowOn
	}
	d.workspace.Settings.SendingRules = &rules
	workspaceRepo.EXPECT().GetConnection(gomock.Any(), gomock.Any()).Return(db, nil).AnyTimes()
	workspaceRepo.EXPECT().GetOpenConnection(gomock.Any()).Return(db, true).AnyTimes()
	workspaceRepo.EXPECT().GetByID(gomock.Any(), gomock.Any()).DoAndReturn(func(context.Context, string) (*domain.Workspace, error) {
		return d.workspace, nil
	}).AnyTimes()

	flows := repository.NewAutomationRepository(workspaceRepo, nil)
	for _, campaign := range weeksCampaigns[:4] {
		require.NoError(t, flows.Create(ctx, "ws-1", &domain.Automation{ID: campaign.id, WorkspaceID: "ws-1", Name: campaign.id, Status: domain.AutomationStatusDraft, Category: campaign.category,
			Trigger: &domain.TimelineTriggerConfig{EventKind: "contact.created", Frequency: domain.TriggerFrequencyOnce}, Nodes: []*domain.AutomationNode{}}))
	}

	domains := repository.NewSenderDomainRepository(workspaceRepo)
	for _, name := range []string{"w1.example.com", "w2.example.com", "w3.example.com", "w4.example.com"} {
		on, source, startCap := true, domain.SenderFeedbackMessageHistory, 100
		var shares domain.SettableProviderShares
		if name == "w1.example.com" {
			shares = domain.SettableProviderShares{Named: true, Shares: map[domain.DestinationGroup]int{domain.DestinationGroupGmail: 20, domain.DestinationGroupMicrosoft: 30}}
		}
		start := weeksStart
		_, _, _, err := domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: name, WarmupEnabled: &on, WarmupStartDate: &start,
			WarmupStartCap: &startCap, FeedbackSource: &source, ProviderShares: shares, ByAPIKey: true}, domain.DefaultCancelOnReleaseRule(), weeksStart, "test")
		require.NoError(t, err)
	}
	limit := 40
	_, _, _, err := domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "p1.example.com", DailyCap: &limit, ByAPIKey: true},
		domain.DefaultCancelOnReleaseRule(), weeksStart, "test")
	require.NoError(t, err)
	limit = 60
	_, _, _, err = domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "p3.example.com", DailyCap: &limit, ByAPIKey: true},
		domain.DefaultCancelOnReleaseRule(), weeksStart, "test")
	require.NoError(t, err)

	if still {
		// p2 has no record in B1a's weeks, so its unchecked share is a part of what it sent in the last 24 hours, which the lane reads again for its second
		// fetch while the round's last sends are writing their history: a race in the live sending, with the comparison off as well (two worlds with it off
		// part ways at day 4). A limit it never reaches takes the number out of the comparison of the two worlds.
		reach := 1000
		_, _, _, err := domains.Patch(ctx, "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: "p2.example.com", DailyCap: &reach, ByAPIKey: true},
			domain.DefaultCancelOnReleaseRule(), weeksStart, "test")
		require.NoError(t, err)
	}

	night := repository.NewNightPauseRepository(workspaceRepo)
	hours := func(kind, ref, from, to string) {
		require.NoError(t, night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: kind, Ref: ref, Mode: domain.NightPauseModeHours, From: &from, To: &to}))
	}
	require.NoError(t, night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindAutomation, Ref: "welcome", Mode: domain.NightPauseModeNever}))
	require.NoError(t, night.Upsert(ctx, "ws-1", domain.NightPauseRow{Kind: domain.NightPauseKindSender, Ref: "p2.example.com", Mode: domain.NightPauseModeNever}))
	hours(domain.NightPauseKindAutomation, "cross-sell", "14:00", "17:00")
	hours(domain.NightPauseKindBroadcast, "friday", "22:00", "03:00")

	log := logger.NewLoggerWithLevel("disabled")
	d.engine = service.NewSenderWarmupEngine(workspaceRepo, domains, repository.NewSenderWarmupRepository(workspaceRepo), log)
	d.domains, d.night, d.workspaceRepo, d.log = domains, night, workspaceRepo, log
	d.queue = repository.NewEmailQueueRepository(workspaceRepo)

	wk := &weeks{realDay: d, stepBegan: time.Now(), sentFrom: map[string]string{}, providerDown: map[string]bool{}, spent: map[string]time.Duration{}, sentWith: map[string]int{}, left: map[string]int{}, differences: map[string]int{}, examples: map[string][]string{}}
	wk.email = mocks.NewMockEmailServiceInterface(ctrl)
	d.email = wk.email
	wk.email.EXPECT().SendEmail(gomock.Any(), gomock.Any(), true).DoAndReturn(func(_ context.Context, request domain.SendEmailProviderRequest, _ bool) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		// What the worker tried to send in the round, whether the provider took it or not.
		wk.roundSent = append(wk.roundSent, request.To)
		if wk.providerDown[request.IntegrationID] {
			return errors.New("the provider is down")
		}
		require.NotContains(t, d.sent, request.To, "sent twice")
		d.sent[request.To] = d.at
		wk.sentFrom[request.To] = domain.SenderDomainOfEmail(request.FromAddress)
		return nil
	}).AnyTimes()
	d.startWorker(200)
	d.worker.SetSendDecisionStore(repository.NewSendDecisionRepository(workspaceRepo))
	// The clock runs in real time inside a step, as a clock does: a send that waits for a place the
	// throttle lent from the next two seconds is at its last look when the place is there. On a clock that
	// stands still until the next step the worker would find the place not yet free, and the old way would
	// refuse what it had reserved.
	wk.still = still
	if !still {
		d.worker.RunOnClock(wk.clock, d.pass)
	}
	return wk
}

// workspaceStore is the comparison's store on this world's database.
func (w *weeks) workspaceStore() *repository.SendDecisionRepository {
	return repository.NewSendDecisionRepository(w.workspaceRepo)
}

// clock is the step's time and the real time that has passed since the step began.
func (w *weeks) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.still {
		return w.at
	}
	return w.at.Add(time.Since(w.stepBegan))
}

// enqueue is an hour's mail: from each of the five domains, one email of each campaign, to the five providers in
// turn; three in four of the people have a good check on their contact, the others are first emails to people without one.
func (w *weeks) enqueue(now time.Time, hour int) {
	w.t.Helper()
	var rows []*domain.EmailQueueEntry
	var good []string
	rules := w.workspace.Settings.EffectiveSendingRules()
	for ci, campaign := range weeksCampaigns {
		for di, from := range weeksDomains {
			w.made++
			to := fmt.Sprintf("sim%06d@%s", w.made, weeksProviders[(hour+ci+di)%len(weeksProviders)])
			source, sourceID := domain.EmailQueueSourceAutomation, campaign.id
			if campaign.id == "friday" {
				source = domain.EmailQueueSourceBroadcast
			}
			if (hour+ci+di)%4 != 0 {
				good = append(good, to)
			}
			rows = append(rows, &domain.EmailQueueEntry{ID: fmt.Sprintf("e-%06d", w.made), Status: domain.EmailQueueStatusPending,
				SourceType: source, SourceID: sourceID, IntegrationID: from.integration, ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: to,
				MessageID: fmt.Sprintf("m-%06d", w.made), TemplateID: "tpl", MaxAttempts: 3,
				AskUncheckedFirst: !rules.UncheckedShareLeavesOut(campaign.category),
				Payload:           domain.EmailQueuePayload{FromAddress: "news@" + from.name, Subject: "Hello"}})
		}
	}
	if hour%4 == 0 {
		// A row with no From address: the provider's sender it names is what it goes out from.
		w.made++
		to := fmt.Sprintf("sim%06d@%s", w.made, weeksProviders[hour%len(weeksProviders)])
		rows = append(rows, &domain.EmailQueueEntry{ID: fmt.Sprintf("e-%06d", w.made), Status: domain.EmailQueueStatusPending,
			SourceType: domain.EmailQueueSourceAutomation, SourceID: "cold", IntegrationID: "intg-1", ProviderKind: domain.EmailProviderKindSMTP, ContactEmail: to,
			MessageID: fmt.Sprintf("m-%06d", w.made), TemplateID: "tpl", MaxAttempts: 3, AskUncheckedFirst: true,
			Payload: domain.EmailQueuePayload{SenderID: "s3", Subject: "Hello"}})
	}
	if len(good) > 0 {
		_, err := w.db.Exec(`INSERT INTO contacts (email, email_check_status) SELECT unnest($1::text[]), 'valid' ON CONFLICT (email) DO NOTHING`, pqArray(good))
		require.NoError(w.t, err)
	}
	require.NoError(w.t, w.queue.Enqueue(context.Background(), "ws-1", rows))
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	// The queue's order is the order they were made in, to the millisecond, so that it is one order.
	_, err := w.db.Exec(`UPDATE email_queue SET created_at = $1::timestamptz + split_part(id, '-', 2)::bigint * interval '1 millisecond' WHERE id = ANY($2)`, now, pqArray(ids))
	require.NoError(w.t, err)
}

// waiting is the queue as the fetch orders it, without the payload.
func (w *weeks) waiting() []*domain.EmailQueueEntry {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT id, source_type, source_id, integration_id, contact_email, COALESCE(payload->>'from_address', ''), COALESCE(payload->>'sender_id', ''),
		unchecked_first, next_retry_at FROM email_queue WHERE status = 'pending' ORDER BY priority, created_at, id`)
	require.NoError(w.t, err)
	defer rows.Close()
	var out []*domain.EmailQueueEntry
	for rows.Next() {
		entry := &domain.EmailQueueEntry{}
		var retry sql.NullTime
		require.NoError(w.t, rows.Scan(&entry.ID, &entry.SourceType, &entry.SourceID, &entry.IntegrationID, &entry.ContactEmail, &entry.Payload.FromAddress, &entry.Payload.SenderID,
			&entry.UncheckedFirst, &retry))
		if retry.Valid {
			at := retry.Time
			entry.NextRetryAt = &at
		}
		out = append(out, entry)
	}
	require.NoError(w.t, rows.Err())
	return out
}

// stamp puts the history the worker wrote for the emails of the last round on the test's clock: it writes with the
// real one, and the warm-up engine reads the days of it, the sender domains' counts read their last 24 hours of it, and the day of a domain with no cap is read from it.
func (w *weeks) stamp(sentTo []string, now time.Time) {
	if len(sentTo) == 0 {
		return
	}
	_, err := w.db.Exec(`UPDATE message_history SET sent_at = $1::timestamptz, created_at = $1::timestamptz, updated_at = $1::timestamptz, failed_at = CASE WHEN failed_at IS NULL THEN NULL ELSE $1::timestamptz END WHERE contact_email = ANY($2)`, now, pqArray(sentTo))
	require.NoError(w.t, err)
}

// round asks the function, lets the worker make one round, and compares the two.
func (w *weeks) round() {
	began := time.Now()
	waiting := w.waiting()
	w.spent["waiting"] += time.Since(began)
	if len(waiting) == 0 {
		return
	}
	began = time.Now()
	answers, senders := w.worker.RoundDecisions(w.workspace, waiting)
	w.spent["the function and the old functions"] += time.Since(began)
	began = time.Now()
	w.roundSent = nil
	w.worker.RunRound(w.workspace)
	w.spent["the worker's round"] += time.Since(began)
	began = time.Now()
	defer func() { w.spent["the comparison"] += time.Since(began) }()
	sent := map[string]bool{}
	for _, to := range w.roundSent {
		sent[to] = true
	}
	w.rounds++
	w.opened = map[string]bool{}
	w.mu.Lock()
	for id, down := range w.providerDown {
		w.opened[id] = down && w.worker.CircuitHolds(id)
	}
	w.mu.Unlock()
	w.compareSenders(senders)
	for i, entry := range waiting {
		w.compare(entry, answers[i], sent[entry.ContactEmail])
	}
}

// compare says what the function and the old functions made of an email the worker sent or left. A hold
// leaves a domain's day out of the old answer: the sender eligibility stops at the state.
func (w *weeks) compare(entry *domain.EmailQueueEntry, answer queue.RoundAnswer, sent bool) {
	w.asked++
	var codes []string
	for _, wait := range answer.New {
		codes = append(codes, string(wait.Code))
	}
	tell := func(format string, args ...any) {
		key := fmt.Sprintf(format, args...)
		w.differences[key]++
		if len(w.examples[key]) < 3 {
			w.examples[key] = append(w.examples[key], fmt.Sprintf("%s (%s) on day %d at %s", entry.ID, entry.SourceID, int(w.clock().Sub(weeksStart)/(24*time.Hour)), w.clock().Format("15:04")))
		}
	}
	// The sender eligibility says "day" and the throttle says "limit" of the same sender domain; the new function's
	// domain_day_spent and domain_room_full are both its limit. They are one kind here (the table test of
	// the package tells them apart). Behind a hold of the domain's state nothing is said of its limit.
	if answer.Edge {
		w.edges++
	}
	all, want := mergeDomain(answer.NewOf), mergeDomain(answer.OldOf)
	if all["domain_held"] {
		delete(all, "domain_limit")
		delete(want, "domain_limit")
	}
	ahead := hasCode(answer.New, domain.SendCodeOthersAhead)

	if sent {
		// What the worker sent must be what the function lets go, or what only others ahead hold back.
		switch {
		case len(answer.New) == 0:
			w.sentWith["may go"]++
		case len(all) == 0:
			w.sentWith["others_ahead"]++
		default:
			tell("sent, and the function says %v", codes)
		}
		if len(want) > 0 {
			tell("sent, and the old functions say %s", kinds(want))
		}
		return
	}
	for _, code := range codes {
		w.left[code]++
	}
	if len(codes) == 0 {
		w.left["(none)"]++
	}
	// What the worker left must have, from the function, the reasons the old functions give, by kind, and
	// no other; or else be held back by others ahead and nothing else.
	switch {
	case want["unknown"]:
		if !all["unknown"] {
			tell("left, the round could not read, and the function does not say unknown: %s", kinds(all))
		}
	case len(all) == 0 && len(want) == 0 && ahead:
	case kinds(all) != kinds(want):
		tell("left, old says %s, new says %s", kinds(want), kinds(all))
	case len(all) == 0 && w.opened[entry.IntegrationID]:
		// The provider refused sends in this round and the circuit opened with them: nothing is
		// dispatched after that, and no fact of the start of the round could say so.
		w.sentWith["(left) the circuit opened in the round"]++
	case len(all) == 0:
		tell("left, and nothing stands in its way")
	}
}

// compareSenders compares what the pool asks of every sender, with the sender eligibility and the integration's switch.
func (w *weeks) compareSenders(senders []queue.SenderAnswer) {
	for _, sender := range senders {
		w.senderAsks++
		if sender.Edge {
			w.edges++
		}
		got, want := mergeDomain(sender.NewOf), mergeDomain(sender.OldOf)
		if got["domain_held"] {
			delete(got, "domain_limit")
			delete(want, "domain_limit")
		}
		if kinds(got) != kinds(want) {
			key := fmt.Sprintf("a sender, old says %s, new says %s", kinds(want), kinds(got))
			w.differences[key]++
			if len(w.examples[key]) < 3 {
				w.examples[key] = append(w.examples[key], fmt.Sprintf("%s on %s at %s", sender.Domain, sender.Integration, w.clock().Format("01-02 15:04")))
			}
		}
	}
}

// mergeDomain is a set of kinds with the domain's day and its limit as one.
func mergeDomain(set map[string]bool) map[string]bool {
	merged := map[string]bool{}
	for kind := range set {
		if kind == "domain_day" {
			kind = "domain_limit"
		}
		merged[kind] = true
	}
	return merged
}

func hasCode(waits []domain.Wait, code domain.SendCode) bool {
	for _, wait := range waits {
		if wait.Code == code {
			return true
		}
	}
	return false
}

func kinds(set map[string]bool) string {
	var list []string
	for kind := range set {
		list = append(list, kind)
	}
	sort.Strings(list)
	return "[" + strings.Join(list, " ") + "]"
}

// away renames a table for a while: the read of it fails.
func (w *weeks) rename(from, to string) {
	_, err := w.db.Exec(fmt.Sprintf(`ALTER TABLE %s RENAME TO %s`, from, to))
	require.NoError(w.t, err)
}

func (w *weeks) patchState(name, state string, byAPIKey bool) {
	reason := "simulated"
	_, _, _, err := w.domains.Patch(context.Background(), "ws-1", &domain.UpdateSenderDomainRequest{WorkspaceID: "ws-1", Domain: name, State: &state, StateReason: &reason, ByAPIKey: byAPIKey},
		domain.DefaultCancelOnReleaseRule(), w.clock(), "test")
	require.NoError(w.t, err)
}

// events are what happens to the workspace during the weeks, at the step they begin.
func (w *weeks) events(now time.Time) {
	off := false
	switch now {
	case weeksAt(1, 12, 0): // the records cannot be read for an hour
		w.rename("sender_domains", "sender_domains_away")
	case weeksAt(1, 13, 0):
		w.rename("sender_domains_away", "sender_domains")
	case weeksAt(2, 2, 0): // a person holds p1 for six hours
		w.patchState("p1.example.com", domain.SenderDomainStateHeldManual, false)
	case weeksAt(2, 8, 0):
		w.patchState("p1.example.com", domain.SenderDomainStateActive, false)
	case weeksAt(3, 6, 0): // the 5% stop holds w2 to the next reset
		w.patchState("w2.example.com", domain.SenderDomainStateHeldGate, true)
	case weeksAt(4, 0, 0):
		w.patchState("w2.example.com", domain.SenderDomainStateActive, true)
	case weeksAt(4, 3, 0): // all marketing paused for an hour
		w.workspace.Settings.SendingRules.MarketingPause = &domain.MarketingPause{On: true}
	case weeksAt(4, 4, 0):
		w.workspace.Settings.SendingRules.MarketingPause = nil
	case weeksAt(5, 0, 0): // the second integration is off for a day
		w.workspace.Integrations[1].Enabled = &off
	case weeksAt(6, 0, 0):
		w.workspace.Integrations[1].Enabled = nil
	case weeksAt(6, 12, 0): // the night pause cannot be read for an hour
		w.rename("night_pauses", "night_pauses_away")
	case weeksAt(6, 13, 0):
		w.rename("night_pauses_away", "night_pauses")
	case weeksAt(2, 12, 0): // six emails wait for a retry, the way a failed one does
		if w.still && !weeksRealClock {
			// The fetch compares a retry's date with the database's own NOW(), which is the real time and no test can set: a date on the world's clock would be
			// long past, or not yet reached, by the day the test runs on. The six are dated far ahead of any real clock, and the world lets them go itself.
			rows, err := w.db.Query(`UPDATE email_queue SET next_retry_at = $1 WHERE id IN (SELECT id FROM email_queue WHERE status = 'pending' ORDER BY created_at, id LIMIT 6) RETURNING id`, weeksNeverRetry)
			require.NoError(w.t, err)
			w.held = nil
			for rows.Next() {
				var id string
				require.NoError(w.t, rows.Scan(&id))
				w.held = append(w.held, id)
			}
			require.NoError(w.t, rows.Close())
			break
		}
		// The database's own clock holds them: 45 minutes of the real clock.
		_, err := w.db.Exec(`UPDATE email_queue SET next_retry_at = NOW() + interval '45 minutes' WHERE id IN (SELECT id FROM email_queue WHERE status = 'pending' ORDER BY created_at, id LIMIT 6)`)
		require.NoError(w.t, err)
	case weeksAt(2, 12, 45): // the world lets the six go, 45 minutes of its own clock on
		if w.still && !weeksRealClock {
			_, err := w.db.Exec(`UPDATE email_queue SET next_retry_at = NULL WHERE id = ANY($1)`, pqArray(w.held))
			require.NoError(w.t, err)
		}
	case weeksAt(3, 10, 0): // the second integration's provider refuses every send for a quarter of an hour: its circuit opens
		w.mu.Lock()
		w.providerDown["intg-2"] = true
		w.mu.Unlock()
	case weeksAt(3, 10, 15):
		w.mu.Lock()
		w.providerDown["intg-2"] = false
		w.mu.Unlock()
	case weeksAt(3, 11, 0): // an hour on, the circuits are closed again
		w.worker.ClearBreakers()
	case weeksAt(8, 8, 0): // Gmail is slowed down to one in a quarter of an hour on the first integration for six hours
		w.workspace.Integrations[0].EmailProvider.DestinationSlowdowns = []domain.DestinationSlowdown{
			{Group: domain.DestinationGroupGmail, Factor: 0.05, Until: weeksAt(8, 14, 0), Reason: "simulated"}}
	case weeksAt(8, 14, 0):
		w.workspace.Integrations[0].EmailProvider.DestinationSlowdowns = nil
	}
}

func (w *weeks) run(days int) { w.runWith(days, w.round) }

// runWith is the weeks with the round the test gives: B1a's compares what the worker did with what the function said before it;
// the comparison of the send decision's tests let the worker make its round and look at what it counted.
func (w *weeks) runWith(days int, round func()) {
	w.t.Helper()
	for step := 0; step < days*288; step++ {
		w.step(step, days, round)
	}
}

// step is one five minutes of the weeks: the events, the queue's clean-up and the hour's mail, the engine, and the round.
func (w *weeks) step(step, days int, round func()) {
	w.t.Helper()
	ctx := context.Background()
	engineAway := func(now time.Time) bool { // away at the reset of day 7 for two hours, and while the records it reads are away
		return (!now.Before(weeksAt(7, 0, 0)) && now.Before(weeksAt(7, 2, 0))) || (!now.Before(weeksAt(1, 12, 0)) && now.Before(weeksAt(1, 13, 0)))
	}
	now := weeksStart.Add(time.Duration(step) * 5 * time.Minute)
	w.mu.Lock()
	w.at, w.stepBegan = now, time.Now()
	w.mu.Unlock()
	w.events(now)
	if step%288 == 0 {
		// The queue's own clean-up, at each reset: what has waited for a day and a half is taken out, as
		// a campaign that is stopped or an email that is cancelled is. Without it the queue of the weeks only
		// grows (the unchecked share holds some for ever) and the run takes longer than it is worth.
		_, err := w.db.Exec(`DELETE FROM email_queue WHERE created_at < $1`, now.Add(-36*time.Hour))
		require.NoError(w.t, err)
	}
	if step%12 == 0 && step < (days*24-1)*12 {
		began := time.Now()
		w.enqueue(now, step/12)
		w.spent["queueing"] += time.Since(began)
	}
	if !engineAway(now) && step%12 == 0 { // the engine looks every hour: it judges at the reset, which is on the hour
		began := time.Now()
		require.NoError(w.t, w.engine.RunWorkspace(ctx, "ws-1", now))
		w.spent["the warm-up engine"] += time.Since(began)
	}
	w.mu.Lock()
	w.roundSent = nil
	w.mu.Unlock()
	round()
	if w.still && weeksRealClock {
		// The history keeps the real time: what the engine reads of the days, and what the counts of the last 24 hours read, is then the real clock's.
		return
	}
	began := time.Now()
	w.stamp(w.roundSent, now)
	w.spent["history stamp"] += time.Since(began)
}

func TestSendDecision_TwoSimulatedWeeks(t *testing.T) {
	// The circuit stays open for the hour the test says, not for the minute of the real clock.
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	days := 14
	if short := os.Getenv("SEND_DECISION_DAYS"); short != "" { // a shorter run while the test is being worked on
		_, _ = fmt.Sscan(short, &days)
	}
	started := time.Now()
	w := newWeeks(t)
	w.run(days)

	var waitingAtEnd int
	require.NoError(t, w.db.QueryRow(`SELECT COUNT(*) FROM email_queue WHERE status = 'pending'`).Scan(&waitingAtEnd))
	t.Logf("%d days in %s: %d emails queued, %d sent, %d left waiting; %d rounds, %d emails and %d senders asked of both", days, time.Since(started).Round(time.Second), w.made, len(w.sent), waitingAtEnd, w.rounds, w.asked, w.senderAsks)
	t.Logf("real time went: %v", w.spent)
	t.Logf("the worker's sends by what the function said, and the emails left that only the circuit explains: %v", w.sentWith)
	t.Logf("%d times the sender eligibility said \"day spent\" while the throttle had a place due inside the round's window", w.edges)
	codes := make([]string, 0, len(w.left))
	for code := range w.left {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		t.Logf("left with the reason %-22s %d times", code, w.left[code])
	}

	// Every code the weeks can make is made: the ones whose source does not exist yet are answered from the
	// question's holds, which a queue row has not got.
	for _, code := range domain.SendCodes {
		switch code {
		case domain.SendCodeHeldByHand, domain.SendCodeNotChecked, domain.SendCodeMicrosoftBacklog:
			continue
		}
		assert.Positive(t, w.left[string(code)], "the weeks never left an email for %s", code)
	}

	keys := make([]string, 0, len(w.differences))
	for key := range w.differences {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		t.Errorf("unexplained, %d times: %s; for example %v", w.differences[key], key, w.examples[key])
	}
}
