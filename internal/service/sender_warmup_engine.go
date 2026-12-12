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
// Brisbane midnight a held domain waits to be sending again: the brief asks for at least every
// 15 minutes.
const SenderWarmupEngineInterval = 5 * time.Minute

// The changes the engine says it made, in the one structured log line each makes (field
// "change"). brg-crm's watcher posts them; they carry a domain and never an address.
const (
	SenderWarmupEventGrew        = "grew"
	SenderWarmupEventHeld        = "held"
	SenderWarmupEventSteppedBack = "stepped_back"
	SenderWarmupEventStopped     = "stopped_for_today"
	SenderWarmupEventResumed     = "sending_again"
)

// SenderWarmupEngine is the loop that moves the sender domains' warm-up and holds them on a bad
// day. One pass for a workspace does these, each safe to repeat and safe with several workers
// (every write is a conditional update or the claim of a key):
//
//  1. At Brisbane midnight every domain still in held_gate goes back to active (the bounce stop
//     of yesterday is over). It can stop again today.
//  2. Once a Brisbane day, a domain whose warm-up is on is judged on the day before (the rules of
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

// RunWorkspace runs one pass over one workspace at the moment given. The moment is a parameter, so
// a test's simulated clock drives the Brisbane day.
func (e *SenderWarmupEngine) RunWorkspace(ctx context.Context, workspaceID string, now time.Time) error {
	today := domain.BrisbaneDay(now)

	// First, because a domain stopped yesterday must be sending again before today's bounces
	// are looked at: the new day starts clean.
	resumed, err := e.warmup.ResumeGateHolds(ctx, workspaceID, today, now)
	if err != nil {
		return err
	}
	for _, one := range resumed {
		if one.State == domain.SenderDomainStateActive {
			e.emit(workspaceID, SenderWarmupEventResumed, one.Domain, "Sender domain sending again (new day)", nil)
		}
	}

	records, err := e.domains.List(ctx, workspaceID)
	if err != nil {
		return err
	}
	judged := e.judgeDay(ctx, workspaceID, records, today, now)
	if err := e.stopCheck(ctx, workspaceID, records, today, now); err != nil && judged == nil {
		return err
	}
	return judged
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

// startedBefore reports whether the warm-up's start date is a Brisbane day before today: the day
// it was switched on has nothing to be judged by, since it is the day the ramp began.
func startedBefore(record *domain.SenderDomain, today time.Time) bool {
	if record.WarmupStartDate == nil {
		return true
	}
	return domain.BrisbaneDay(*record.WarmupStartDate).Before(today)
}

// judgeDay judges, once for the Brisbane day, every domain whose warm-up is on, on the day before.
func (e *SenderWarmupEngine) judgeDay(ctx context.Context, workspaceID string, records []domain.SenderDomain, today, now time.Time) error {
	var due []domain.SenderDomain
	for i := range records {
		record := records[i]
		if !record.WarmupEnabled || !startedBefore(&record, today) {
			continue
		}
		judged, err := e.warmup.Judged(ctx, workspaceID, record.Domain, today)
		if err != nil {
			return err
		}
		if !judged {
			due = append(due, record)
		}
	}
	if len(due) == 0 {
		return nil
	}

	from := today.AddDate(0, 0, -1)
	counts, err := e.warmup.DayCounts(ctx, workspaceID, from, today)
	if err != nil {
		return err
	}
	// A day the bounce stop fired on is a bad day of the warm-up, whatever the final rate
	// came to (sends after the stop diluted it).
	stops, err := e.warmup.StopsOnDay(ctx, workspaceID, from)
	if err != nil {
		return err
	}
	for i := range due {
		record := &due[i]
		name := domain.NormalizeSenderDomain(record.Domain)
		health := e.healthOf(ctx, workspaceID, record, counts, from, today)

		before := record.WarmupDayNumber()
		limit := record.WarmupLimit()
		gatesOn := record.WarmupGatesEnabled == nil || *record.WarmupGatesEnabled
		judgement := domain.JudgeWarmupDay(before, limit, record.WarmupScale(), gatesOn, stops[name], health)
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
			Domain: name, Day: today, Kind: domain.SenderLogKindJudgement, Outcome: judgement.Outcome,
			Detail: judgement.Reason, DayBefore: before, DayAfter: judgement.Day,
			CapBefore: limit, CapAfter: judgement.Cap,
		}
		won, err := e.warmup.ApplyJudgement(ctx, workspaceID, entry, judgement.Status, now)
		if err != nil {
			return err
		}
		if !won {
			continue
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
	return nil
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
	health.Deferred, health.Blocked = feedback.Deferred, feedback.Blocked
	return health
}
