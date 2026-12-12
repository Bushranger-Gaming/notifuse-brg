package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SenderWarmupEngineInterval is how often the engine's loop looks at every workspace. It is the
// longest a domain whose bounces have reached the threshold keeps sending, and the longest after
// the sending day turns a held domain waits to be sending again: the brief asks for at least
// every 15 minutes.
const SenderWarmupEngineInterval = 5 * time.Minute

// The changes the engine says it made, in the one structured log line each makes (field
// "change"). brg-crm's watcher posts them; they carry a domain and never an address.
const (
	SenderWarmupEventGrew        = "grew"
	SenderWarmupEventHeld        = "held"
	SenderWarmupEventSteppedBack = "stepped_back"
	SenderWarmupEventStopped     = "stopped_for_today"
	SenderWarmupEventResumed     = "sending_again"
	// SenderWarmupEventFeedbackSource is the engine choosing a new domain's feedback source.
	SenderWarmupEventFeedbackSource = "feedback_source_chosen"
)

// SenderWarmupEngine is the loop that moves the sender domains' warm-up and holds them on a bad
// day. One pass for a workspace does these, each safe to repeat and safe with several workers
// (every write is a conditional update or the claim of a key):
//
//  1. When the sending day turns, every domain whose 5% stop of the day before goes back to
//     active, in the same transaction that judges the day and sets the new limit. It can stop
//     again today.
//  2. Once a sending day, a domain whose warm-up is on is judged on the day before (the rules of
//     crm_warmup.py's decide(): a clean day grows, a moderate miss holds, a bad day steps back
//     one, day 1 cannot step back), reading its deferrals and block codes from the feedback source
//     the domain declares and from no other.
//  3. A domain whose hard bounces of today have reached its threshold, with at least the minimum
//     volume sent, is held in held_gate with the reason in plain words. A stop never changes the
//     warm-up day, and never touches a hold someone else made.
type SenderWarmupEngine struct {
	workspaceRepo domain.WorkspaceRepository
	domains       domain.SenderDomainRepository
	warmup        domain.SenderWarmupRepository
	logger        logger.Logger
	now           func() time.Time

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	running bool
}

// NewSenderWarmupEngine creates the engine.
func NewSenderWarmupEngine(
	workspaceRepo domain.WorkspaceRepository,
	domains domain.SenderDomainRepository,
	warmup domain.SenderWarmupRepository,
	log logger.Logger,
) *SenderWarmupEngine {
	return &SenderWarmupEngine{workspaceRepo: workspaceRepo, domains: domains, warmup: warmup, logger: log, now: time.Now}
}

// Start runs the loop until ctx ends or Stop is called. The first pass is one interval away: the
// server has only just started.
func (e *SenderWarmupEngine) Start(ctx context.Context) {
	e.mu.Lock()
	if e.running {
		e.mu.Unlock()
		return
	}
	ctx, e.cancel = context.WithCancel(ctx)
	e.done = make(chan struct{})
	e.running = true
	done := e.done
	e.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(SenderWarmupEngineInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.RunAll(ctx)
			}
		}
	}()
}

// Stop ends the loop and waits for the pass in hand.
func (e *SenderWarmupEngine) Stop() {
	e.mu.Lock()
	cancel, done, running := e.cancel, e.done, e.running
	e.running = false
	e.mu.Unlock()
	if !running {
		return
	}
	cancel()
	<-done
}

// RunAll runs one pass over every workspace.
func (e *SenderWarmupEngine) RunAll(ctx context.Context) {
	workspaces, err := e.workspaceRepo.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.logger.WithField("error", err.Error()).Error("Sender warm-up: failed to list the workspaces")
		}
		return
	}
	now := e.now()
	for _, workspace := range workspaces {
		if ctx.Err() != nil {
			return
		}
		if err := e.RunWorkspace(ctx, workspace.ID, now); err != nil && ctx.Err() == nil {
			e.logger.WithField("workspace_id", workspace.ID).WithField("error", err.Error()).
				Warn("Sender warm-up: a pass over the workspace failed")
		}
	}
}

// RunWorkspace runs one pass over one workspace at the moment given. The moment is a
// parameter, so a test's simulated clock drives the day. The day is the UTC sending day the
// workspace's sending rules name (sending_day_reset_utc, "HH:MM", midnight UTC by default):
// from one reset to the next, never the workspace's time zone. At the reset, in one
// transaction per domain, the day that ended is judged, the new limit is set, and only then
// the 5% stop is released: a release never goes out on the old limit, and a judging that
// fails leaves the domain stopped and is tried again on the next pass.
func (e *SenderWarmupEngine) RunWorkspace(ctx context.Context, workspaceID string, now time.Time) error {
	workspace, err := e.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return err
	}
	schedule := workspace.Settings.EffectiveSendingRules().SendingDay()
	day := sendingDayOf(schedule, now)

	records, err := e.domains.List(ctx, workspaceID)
	if err != nil {
		return err
	}
	// A warming domain that has no feedback source yet gets the one its events arrive in.
	e.chooseFeedbackSources(ctx, workspaceID, records, day, now)
	records, err = e.domains.List(ctx, workspaceID)
	if err != nil {
		return err
	}
	// A domain whose judging fails stays stopped (its release belongs to the judgement) and
	// is tried again on the next pass; it holds nothing else back, so the 5% stop of every
	// other domain keeps being watched.
	//
	// The wake-up is a release, so it first cancels the queued emails of the players the
	// workspace's cancel_on_release rule excludes: once for the pass and the workspace, by
	// the first release that really lets a domain go, inside that release's transaction and
	// before it. When it fails the domain stays stopped.
	cancel := &domain.ReleaseCancelling{Rules: workspace.Settings.EffectiveSendingRules().CancelOnRelease}
	failed, judgeErr := e.judgeDay(ctx, workspaceID, records, day, now, cancel)
	releaseErr := e.releaseEndedStops(ctx, workspaceID, records, day, now, failed, cancel)

	// The records as they are now: a domain released a moment ago is not stopped again on
	// the new day's first reading of its own old bounces.
	records, err = e.domains.List(ctx, workspaceID)
	if err != nil {
		return err
	}
	stopErr := e.stopCheck(ctx, workspaceID, workspace, records, day, now)
	for _, one := range []error{judgeErr, releaseErr, stopErr} {
		if one != nil {
			return one
		}
	}
	return nil
}

// SenderFeedbackLookback is how far back the engine looks for where a new domain's events
// arrive, when it has to choose its feedback source.
const SenderFeedbackLookback = 14 * 24 * time.Hour

// chooseFeedbackSources gives every warming domain that has no feedback source the one its own
// events of the last 14 days arrived in (unione_events, then provider_events), stored as the
// engine's write and audited. When none is found the domain keeps none: its days are held, and
// senderDomains.list says so (feedback_missing). It never falls back to message_history: our own
// failures do not show a provider's deferrals. A failure only logs: the next pass looks again.
func (e *SenderWarmupEngine) chooseFeedbackSources(ctx context.Context, workspaceID string, records []domain.SenderDomain, day sendingDay, now time.Time) {
	for i := range records {
		record := &records[i]
		if !record.WarmupEnabled || (record.FeedbackSource != nil && *record.FeedbackSource != "") {
			continue
		}
		name := domain.NormalizeSenderDomain(record.Domain)
		source, err := e.warmup.DetectFeedbackSource(ctx, workspaceID, name, now.Add(-SenderFeedbackLookback), now)
		if err != nil {
			e.logger.WithField("workspace_id", workspaceID).WithField("domain", name).WithField("error", err.Error()).
				Warn("Sender warm-up: could not look for the domain's feedback source")
			continue
		}
		if source == "" {
			continue
		}
		entry := domain.SenderDomainLogEntry{
			Domain: name, Day: day.start, Kind: domain.SenderLogKindFeedbackSource, Outcome: source,
			Detail: fmt.Sprintf("feedback source set to %s: this domain's events of the last 14 days arrived there", source),
		}
		set, err := e.warmup.SetFeedbackSource(ctx, workspaceID, entry, source, now)
		if err != nil {
			e.logger.WithField("workspace_id", workspaceID).WithField("domain", name).WithField("error", err.Error()).
				Warn("Sender warm-up: could not store the domain's feedback source")
			continue
		}
		if set {
			e.logger.WithFields(map[string]interface{}{
				"event": "sender_domain_warmup", "change": SenderWarmupEventFeedbackSource,
				"workspace_id": workspaceID, "domain": name, "feedback_source": source,
			}).Info("Sender domain feedback source chosen")
		}
	}
}

// sendingDay is the day a pass looks at: where it began, where it ends, and the day before it
// (the one that is judged at the reset).
type sendingDay struct {
	schedule domain.SendingDaySchedule
	start    time.Time
	end      time.Time
	previous time.Time
}

func sendingDayOf(schedule domain.SendingDaySchedule, now time.Time) sendingDay {
	start := schedule.DayStart(now)
	return sendingDay{schedule: schedule, start: start, end: schedule.NextDayStart(now), previous: schedule.PreviousDayStart(start)}
}

// releaseEndedStops ends the bounce stops whose day has ended, for the domains no judgement
// was due for (the warm-up off, or the day already judged): the ones a judgement was due for
// were released inside its transaction, and one whose judging failed stays stopped until that
// succeeds — releasing it here would let it send on the old limit.
func (e *SenderWarmupEngine) releaseEndedStops(ctx context.Context, workspaceID string, records []domain.SenderDomain, day sendingDay, now time.Time, failed map[string]bool, cancel *domain.ReleaseCancelling) error {
	var firstErr error
	for i := range records {
		record := &records[i]
		name := domain.NormalizeSenderDomain(record.Domain)
		if record.State != domain.SenderDomainStateHeldGate || record.BounceStopAt == nil || record.StateSince == nil ||
			!record.StateSince.Equal(*record.BounceStopAt) || !record.BounceStopAt.Before(day.start) || failed[name] {
			continue
		}
		if record.WarmupEnabled && startedBefore(record, day) {
			judged, err := e.warmup.Judged(ctx, workspaceID, record.Domain, day.start)
			if err != nil {
				firstErr = firstError(firstErr, err)
				continue
			}
			if !judged {
				continue // the judgement owns its release, and it has not succeeded yet
			}
		}
		resumed, err := e.warmup.ReleaseStop(ctx, workspaceID, name, day.start, now, cancel)
		if err != nil {
			firstErr = firstError(firstErr, err)
			continue
		}
		if resumed {
			e.emit(workspaceID, SenderWarmupEventResumed, name, "Sender domain sending again (new day)", resumeFields(cancel))
		}
	}
	return firstErr
}

// resumeFields are the numbers of the cancelling a release did first, for the one log line of
// the wake-up: only the release that did the cancelling has them. Never an address.
func resumeFields(cancel *domain.ReleaseCancelling) map[string]interface{} {
	if cancel == nil || !cancel.Ran {
		return nil
	}
	return map[string]interface{}{
		"cancelled": cancel.Counts.Cancelled, "cancelled_self_excluded": cancel.Counts.CancelledSelfExcluded,
		"cancelled_disabled": cancel.Counts.CancelledDisabled, "already_going_out": cancel.Counts.AlreadyGoingOut,
	}
}

func firstError(first, next error) error {
	if first != nil {
		return first
	}
	return next
}

// emit writes the one structured log line of a change: the workspace and the domain, what
// changed, and its numbers. It never carries an address.
func (e *SenderWarmupEngine) emit(workspaceID, change, name, message string, fields map[string]interface{}) {
	entry := map[string]interface{}{
		"event":        "sender_domain_warmup",
		"change":       change,
		"workspace_id": workspaceID,
		"domain":       name,
	}
	for key, value := range fields {
		entry[key] = value
	}
	e.logger.WithFields(entry).Info(message)
}

// startedBefore reports whether the warm-up's start date is a sending day before today: the day
// it was switched on has nothing to be judged by, since it is the day the ramp began.
func startedBefore(record *domain.SenderDomain, day sendingDay) bool {
	if record.WarmupStartDate == nil {
		return true
	}
	return day.schedule.DayStart(*record.WarmupStartDate).Before(day.start)
}

// judgeDay judges, once for the sending day, every domain whose warm-up is on, on the day
// before. The day's use is read two ways: what was sent against the day's limit, and whether
// the sliding 24-hour window ever reached the limit — the cap slides (v52), so an evening
// that filled it can leave the next day far under the day's limit while it was really held.
// judgeDay judges, once for the sending day, every domain whose warm-up is on, on the day
// before. The day's use is read two ways: what was sent against the day's limit, and whether
// the sliding 24-hour window ever reached the limit — the cap slides (v52), so an evening
// that filled it can leave the next day far under the day's limit while it was really held.
// It answers the domains whose judging failed (they stay as they are and are tried again on
// the next pass) and the first error.
func (e *SenderWarmupEngine) judgeDay(ctx context.Context, workspaceID string, records []domain.SenderDomain, day sendingDay, now time.Time, cancel *domain.ReleaseCancelling) (map[string]bool, error) {
	failed := make(map[string]bool)
	var due []domain.SenderDomain
	var firstErr error
	for i := range records {
		record := records[i]
		if !record.WarmupEnabled || !startedBefore(&record, day) {
			continue
		}
		judged, err := e.warmup.Judged(ctx, workspaceID, record.Domain, day.start)
		if err != nil {
			failed[domain.NormalizeSenderDomain(record.Domain)] = true
			firstErr = firstError(firstErr, err)
			continue
		}
		if !judged {
			due = append(due, record)
		}
	}
	if len(due) == 0 {
		return failed, firstErr
	}
	failAll := func(err error) (map[string]bool, error) {
		for i := range due {
			failed[domain.NormalizeSenderDomain(due[i].Domain)] = true
		}
		return failed, firstError(firstErr, err)
	}

	// The day that ended: from the start of the day before to the start of this one.
	counts, err := e.warmup.DayCounts(ctx, workspaceID, day.previous, day.start)
	if err != nil {
		return failAll(err)
	}
	peaks, err := e.warmup.DayWindowPeaks(ctx, workspaceID, day.previous, day.start)
	if err != nil {
		return failAll(err)
	}
	// A day the bounce stop fired on is a bad day of the warm-up, whatever the final rate
	// came to (sends after the stop diluted it).
	stops, err := e.warmup.StopsOnDay(ctx, workspaceID, day.previous)
	if err != nil {
		return failAll(err)
	}
	for i := range due {
		record := &due[i]
		name := domain.NormalizeSenderDomain(record.Domain)
		health := e.healthOf(ctx, workspaceID, record, counts, day.previous, day.start)

		before := record.WarmupDayNumber()
		limit := record.WarmupLimit()
		gatesOn := record.WarmupGatesEnabled == nil || *record.WarmupGatesEnabled
		heldByLimit := peaks[name] >= domain.WarmupRoundCap(limit)
		judgement := domain.JudgeWarmupDay(before, limit, record.WarmupScale(), gatesOn, stops[name], heldByLimit, health)
		if record.WarmupHold != nil && *record.WarmupHold && judgement.Outcome == domain.SenderWarmupOutcomeGrew {
			// Someone asked for the limit to be held where it is (v52's warmup_hold): a day
			// that would have grown stays. A bad day still cuts: that is the domain's safety.
			judgement = domain.SenderWarmupJudgement{
				Day: before, Cap: limit, Status: domain.SenderWarmupStatusHeld, Outcome: domain.SenderWarmupOutcomeHeld,
				Reason: "held: the warm-up is held by hand (" + judgement.Reason + ")",
			}
		}

		previousStatus := domain.SenderWarmupStatusWarming
		if record.WarmupStatus != nil && *record.WarmupStatus != "" {
			previousStatus = *record.WarmupStatus
		}
		entry := domain.SenderDomainLogEntry{
			Domain: name, Day: day.start, Kind: domain.SenderLogKindJudgement, Outcome: judgement.Outcome,
			Detail: judgement.Reason, DayBefore: before, DayAfter: judgement.Day,
			CapBefore: limit, CapAfter: judgement.Cap,
		}
		// The daily cap itself stays v52's sliding 24 hours: what is set here is the warm-up's
		// limit for the day that begins, the number that cap's bucket is seeded with. One
		// transaction: the judgement is claimed, the new day and limit are written, and only
		// then is the stop of the day that ended released. A failure rolls all of it back,
		// and the domain stays stopped.
		won, resumed, err := e.warmup.ApplyJudgement(ctx, workspaceID, entry, judgement.Status, day.start, now, cancel)
		if err != nil {
			failed[name] = true
			firstErr = firstError(firstErr, err)
			continue
		}
		if !won {
			continue
		}
		if resumed {
			e.emit(workspaceID, SenderWarmupEventResumed, name, "Sender domain sending again (new day)", resumeFields(cancel))
		}
		if judgement.Day == before && judgement.Status == previousStatus {
			continue // nothing changed: the engine says nothing
		}
		fields := map[string]interface{}{
			"warmup_day": judgement.Day, "cap": domain.WarmupRoundCap(judgement.Cap), "reason": judgement.Reason,
		}
		switch judgement.Outcome {
		case domain.SenderWarmupOutcomeHeld:
			e.emit(workspaceID, SenderWarmupEventHeld, name, "Sender domain held", fields)
		case domain.SenderWarmupOutcomeSteppedBack:
			e.emit(workspaceID, SenderWarmupEventSteppedBack, name, fmt.Sprintf("Sender domain stepped back to day %d", judgement.Day), fields)
		default:
			e.emit(workspaceID, SenderWarmupEventGrew, name, fmt.Sprintf("Sender domain grew to day %d", judgement.Day), fields)
		}
	}
	return failed, firstErr
}

// healthOf reads one domain's day: its sends and bounces from the day's counts, its deferrals and
// block codes from the domain's declared feedback source and from no other. A day that cannot be
// read says why and holds: no data is never a clean day.
func (e *SenderWarmupEngine) healthOf(ctx context.Context, workspaceID string, record *domain.SenderDomain,
	counts map[string]domain.SenderDayCounts, from, to time.Time) domain.SenderDayHealth {
	name := domain.NormalizeSenderDomain(record.Domain)
	day := counts[name]
	health := domain.SenderDayHealth{
		Sent: day.Sent, Bounced: day.Bounced, Complained: day.Complained,
		// Messages with no From address are no domain's: they are counted apart, so that they
		// are neither this domain's sends nor its clean mail.
		UnknownSender: counts[""].Sent,
	}
	if record.FeedbackSource == nil || *record.FeedbackSource == "" {
		health.Unreadable = "no feedback source is declared for this domain"
		return health
	}
	source := *record.FeedbackSource
	feedback, err := e.warmup.Feedback(ctx, workspaceID, name, source, from, to)
	if err != nil {
		e.logger.WithField("workspace_id", workspaceID).WithField("domain", name).WithField("error", err.Error()).
			Warn("Sender warm-up: the feedback of the day could not be read; the day holds")
		health.Unreadable = fmt.Sprintf("the %s feedback could not be read", source)
		return health
	}
	if source != domain.SenderFeedbackMessageHistory && feedback.Rows == 0 && day.Sent > 0 {
		// The declared event source holds not one row of the day's sends: the feedback is not
		// arriving, and a day with no news is not a clean day.
		health.Unreadable = fmt.Sprintf("no delivery feedback reached %s for %d sends", source, day.Sent)
		return health
	}
	health.Deferred, health.Blocked, health.Refused = feedback.Deferred, feedback.Blocked, feedback.Refused
	return health
}
