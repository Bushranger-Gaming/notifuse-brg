package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
	"github.com/tidwall/gjson"
)

// rulesChecker is the rules stage: the address check with the workspace's own facts (its
// suppressions and its delivery history).
type rulesChecker interface {
	CheckEmailsWith(ctx context.Context, workspaceID string, emails []string, opts addresscheck.Options) ([]addresscheck.Result, error)
}

// verifiedImporter inserts the contacts that passed, through the normal import path.
type verifiedImporter interface {
	ImportVerified(ctx context.Context, workspaceID string, rows []VerifiedRow, listIDs []string, at time.Time) (map[string]string, error)
}

const (
	// emailValidationRuleBatch is how many rows one rules transaction decides.
	emailValidationRuleBatch = 200
	// emailValidationInsertBatch is how many approved rows one insert transaction writes.
	emailValidationInsertBatch = 500
	// emailValidationRoundsPerPass bounds the rounds of one stage in one pass, so one workspace
	// with a huge upload cannot starve the probe step of the pass.
	emailValidationRoundsPerPass = 25
	// emailValidationLeaseMargin is added to the probe's timeout for the gate's lease.
	emailValidationLeaseMargin = 15 * time.Second
)

// EmailValidationWorker is the one place that checks staged addresses and the one place that
// enforces the pace. A pass per workspace does, in order: the rules stage on staged rows (no
// network but DNS, no pace), the insert of rows that passed, and at most one probe, if the one
// shared gate gives it a slot. Any number of workers may run against one database: rows are
// claimed with SKIP LOCKED and the gate is a single locked row, so two workers never decide
// the same row and never probe within a gap of each other.
//
// With the integration off, missing or unreachable, rows stay where they are and nothing is
// inserted: an address is never inserted unchecked.
type EmailValidationWorker struct {
	service  *EmailValidationService
	repo     domain.EmailValidationRepository
	checker  rulesChecker
	importer verifiedImporter
	logger   logger.Logger
	now      func() time.Time

	// interval is the pause between two passes.
	interval time.Duration
	// probeTimeout bounds one probe call.
	probeTimeout time.Duration

	mu         sync.Mutex
	purgedDays map[string]string
}

// NewEmailValidationWorker creates the worker.
func NewEmailValidationWorker(service *EmailValidationService, checker rulesChecker, importer verifiedImporter, log logger.Logger) *EmailValidationWorker {
	return &EmailValidationWorker{
		service:      service,
		repo:         service.repo,
		checker:      checker,
		importer:     importer,
		logger:       log,
		now:          service.now,
		interval:     2 * time.Second,
		probeTimeout: reacher.DefaultTimeout,
		purgedDays:   map[string]string{},
	}
}

// SetClock replaces the worker's clock (tests); the service's clock moves with it.
func (w *EmailValidationWorker) SetClock(now func() time.Time) {
	w.now = now
	w.service.SetClock(now)
}

// SetInterval sets the pause between two passes (tests).
func (w *EmailValidationWorker) SetInterval(d time.Duration) { w.interval = d }

// SetProbeTimeout bounds one probe call (tests).
func (w *EmailValidationWorker) SetProbeTimeout(d time.Duration) { w.probeTimeout = d }

// workspaceListTTL is how long the loop keeps the list of workspaces that have an email validation
// integration: listing them decrypts every workspace's secrets, which a pass every two seconds
// should not do.
const workspaceListTTL = 10 * time.Second

// Start runs passes until ctx is done. Call it in a goroutine.
func (w *EmailValidationWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	var cached []*domain.Workspace
	var fetched time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if cached == nil || time.Since(fetched) >= workspaceListTTL {
				cached, fetched = w.workspacesWithValidation(ctx), time.Now()
			}
			for _, workspace := range cached {
				if ctx.Err() != nil {
					return
				}
				w.ProcessWorkspace(ctx, workspace)
			}
		}
	}
}

// workspacesWithValidation lists the workspaces that have an email validation integration.
func (w *EmailValidationWorker) workspacesWithValidation(ctx context.Context) []*domain.Workspace {
	workspaces, err := w.service.workspaceRepo.List(ctx)
	if err != nil {
		w.logger.WithField("error", err.Error()).Error("Email validation worker could not list the workspaces")
		return nil
	}
	var out []*domain.Workspace
	for _, workspace := range workspaces {
		if len(workspace.GetIntegrationsByType(domain.IntegrationTypeEmailValidation)) > 0 {
			out = append(out, workspace)
		}
	}
	return out
}

// RunOnce makes one pass over every workspace that has an email validation integration, reading
// their settings afresh.
func (w *EmailValidationWorker) RunOnce(ctx context.Context) {
	for _, workspace := range w.workspacesWithValidation(ctx) {
		if ctx.Err() != nil {
			return
		}
		w.ProcessWorkspace(ctx, workspace)
	}
}

// ProcessWorkspace is one pass over one workspace.
func (w *EmailValidationWorker) ProcessWorkspace(ctx context.Context, workspace *domain.Workspace) {
	vc := newValidationContext(workspace)
	settings := vc.settings
	if !settings.Ready() {
		return // off or missing: the rows wait, nothing is inserted unchecked
	}
	logged := w.logger.WithField("workspace_id", workspace.ID)

	for round := 0; round < emailValidationRoundsPerPass; round++ {
		n, err := w.rulesStage(ctx, workspace.ID, vc)
		if err != nil {
			logged.WithField("error", err.Error()).Error("Email validation rules stage failed")
			break
		}
		if n == 0 {
			break
		}
	}
	for round := 0; round < emailValidationRoundsPerPass; round++ {
		n, err := w.insertStage(ctx, workspace.ID, vc)
		if err != nil {
			logged.WithField("error", err.Error()).Error("Email validation insert stage failed")
			break
		}
		if n == 0 {
			break
		}
	}
	if err := w.probeOnce(ctx, workspace.ID, vc); err != nil {
		logged.WithField("error", err.Error()).Error("Email validation probe step failed")
	}
	if n, err := w.repo.FinishDoneJobs(ctx, workspace.ID, w.now()); err != nil {
		logged.WithField("error", err.Error()).Error("Email validation could not finish the jobs that are done")
	} else if n > 0 {
		logged.WithField("jobs", n).Info("Email validation jobs finished")
	}
	w.purgeOnce(ctx, workspace.ID, vc)
}

// purgeOnce drops the jobs finished more than 90 days ago, at most once a day per workspace.
func (w *EmailValidationWorker) purgeOnce(ctx context.Context, workspaceID string, vc *validationContext) {
	now := w.now()
	day := vc.day(now)
	w.mu.Lock()
	done := w.purgedDays[workspaceID] == day
	w.purgedDays[workspaceID] = day
	w.mu.Unlock()
	if done {
		return
	}
	if _, err := w.repo.Purge(ctx, workspaceID, now.Add(-emailValidationRetention), vc.day(now.AddDate(-1, -1, 0))); err != nil {
		w.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Email validation purge failed")
	}
}

// passState is the state a row passes into: an upload's contact still has to be inserted, a
// check has nothing to insert.
func passState(kind string) string {
	if kind == domain.EmailValidationJobCheck {
		return domain.EmailValidationRowPassed
	}
	return domain.EmailValidationRowApproved
}

// rulesStage decides staged rows by the rules and the delivery history: a reject stops there with
// its reason, an address with a delivered email passes without a probe, and the rest wait for one.
func (w *EmailValidationWorker) rulesStage(ctx context.Context, workspaceID string, vc *validationContext) (int, error) {
	settings := vc.settings
	opts := addresscheck.Options{SkipDisposable: !settings.DisposableCheckOn(), SkipTypo: !settings.TypoSuggestionsOn()}
	n, err := w.repo.ProcessStaged(ctx, workspaceID, emailValidationRuleBatch, func(rows []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
		emails := make([]string, len(rows))
		for i, row := range rows {
			emails[i] = row.Email
		}
		results, err := w.checker.CheckEmailsWith(ctx, workspaceID, emails, opts)
		if err != nil {
			return nil, err
		}
		if len(results) != len(rows) {
			return nil, fmt.Errorf("the address check answered %d results for %d rows", len(results), len(rows))
		}
		now := w.now()
		day := vc.day(now)
		decisions := make([]domain.EmailValidationDecision, len(rows))
		for i, row := range rows {
			r := results[i]
			d := domain.EmailValidationDecision{
				RowID: row.ID, Stage: domain.EmailValidationStageRules, Suggestion: r.Suggestion, Attempts: row.Attempts, CheckedAt: now, Day: day,
			}
			switch {
			case r.Invalid():
				d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, r.ReasonCode, r.Reason
			case r.Status == addresscheck.StatusValid && r.Source == addresscheck.SourceDeliveryHistory:
				// An earlier email to this address was delivered: the mailbox is known to work, no probe.
				d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultDelivered
			default:
				d.State = domain.EmailValidationRowWaiting
			}
			decisions[i] = d
		}
		return decisions, nil
	})
	return n, err
}

// insertStage inserts the contacts of approved rows through the normal import path.
func (w *EmailValidationWorker) insertStage(ctx context.Context, workspaceID string, vc *validationContext) (int, error) {
	now := w.now()
	return w.repo.ProcessApproved(ctx, workspaceID, emailValidationInsertBatch, now, vc.day(now), func(rows []domain.EmailValidationClaimedRow) (map[int64]string, error) {
		failed := map[int64]string{}
		verified := make([]VerifiedRow, 0, len(rows))
		ids := map[string]int64{}
		for _, row := range rows {
			contact, err := domain.FromJSON(gjson.ParseBytes(row.Contact))
			if err != nil || contact == nil || len(row.Contact) == 0 {
				failed[row.ID] = "the staged contact could not be read"
				continue
			}
			ids[contact.Email] = row.ID
			verified = append(verified, VerifiedRow{Contact: contact, Result: row.Result, ReasonCode: row.ReasonCode})
		}
		if len(verified) == 0 {
			return failed, nil
		}
		failures, err := w.importer.ImportVerified(ctx, workspaceID, verified, rows[0].ListIDs, w.now())
		if err != nil {
			// Not written, or not subscribed: every row stays approved and is tried again.
			return nil, err
		}
		for email, reason := range failures {
			if id, ok := ids[email]; ok {
				failed[id] = reason
			}
		}
		return failed, nil
	})
}

// riskyReason is the caveat a risky pass is stored with (the contact's email_check_reason).
func riskyReason(res reacher.Result) string {
	has := func(sub string) bool {
		for _, s := range res.SubReasons {
			if s == sub {
				return true
			}
		}
		return false
	}
	switch {
	case has(reacher.SubCatchAll):
		return "catch_all"
	case has(reacher.SubFullInbox):
		return "full_inbox"
	case has(reacher.SubRole):
		return "role"
	case has(reacher.SubDisposable):
		return "disposable"
	}
	return addresscheck.ReasonMailboxUnknown
}

// invalidReason says in words why the probe refused an address.
func invalidReason(res reacher.Result) string {
	for _, sub := range res.SubReasons {
		switch sub {
		case reacher.SubNoMX:
			return "The domain has no mail server"
		case reacher.SubDisabled:
			return "The mailbox is disabled"
		case reacher.SubSyntax:
			return "The address is not valid"
		case reacher.SubDisposable:
			return "The domain is a disposable email service"
		}
	}
	return "The mail server says this mailbox does not exist"
}

// probeOnce asks the probe about the next waiting row, if the shared gate gives a slot: one probe
// at a time, at most the integration's pace per minute and daily cap, across every job and every
// check. A transport failure is not an answer about the address: the row stays, with the
// failure recorded, and the probe is not counted against the day.
func (w *EmailValidationWorker) probeOnce(ctx context.Context, workspaceID string, vc *validationContext) error {
	settings := vc.settings
	now := w.now()
	has, err := w.repo.HasProbeWork(ctx, workspaceID, now)
	if err != nil || !has {
		return err
	}
	token := w.service.newToken()
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Gap: probeGap(settings.EffectivePacePerMinute()), Lease: w.probeTimeout + emailValidationLeaseMargin,
		Day: vc.day(now), DailyCap: settings.DailyCap, Token: token,
	})
	if err != nil || !slot.Acquired {
		return err
	}

	client := w.service.reacherClient(settings)
	client.Timeout = w.probeTimeout
	refund := false
	retryAfter := time.Duration(settings.EffectiveUnknownRetryMinutes()) * time.Minute

	claimed, err := w.repo.ProcessNextProbe(ctx, workspaceID, now, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		res, probeErr := client.Check(ctx, row.Email)
		at := w.now()
		if probeErr != nil {
			_, text, _ := classifyProbeError(probeErr)
			refund = !errors.Is(probeErr, context.DeadlineExceeded)
			if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, at, text); recordErr != nil {
				w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe failure")
			}
			w.service.noteReachability(workspaceID, settings, false, text)
			// The row is left as it is, with the failure on it (no address, no token in the text).
			return domain.EmailValidationDecision{LastError: text}, nil
		}
		if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, at, ""); recordErr != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe success")
		}
		w.service.noteReachability(workspaceID, settings, true, "")

		d := domain.EmailValidationDecision{
			Stage: domain.EmailValidationStageProbe, Detail: res.Detail(), Suggestion: res.Suggestion,
			Attempts: row.Attempts + 1, CheckedAt: at, Day: vc.day(at),
		}
		switch res.Outcome {
		case reacher.OutcomeSafe:
			d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultSafe
		case reacher.OutcomeRisky:
			d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultRisky, riskyReason(res)
			d.Reason = "Passed with a caveat: " + strings.ReplaceAll(d.ReasonCode, "_", " ")
		case reacher.OutcomeInvalid:
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInvalid, invalidReason(res)
		default:
			if row.Attempts == 0 {
				// The probe could not tell: ask once more, later.
				retryAt := at.Add(retryAfter)
				d.State, d.RetryAt = domain.EmailValidationRowRetry, &retryAt
				d.Reason = "The mail server gave no answer; asking again later"
				d.CheckedAt = time.Time{}
			} else {
				d.State, d.ReasonCode = domain.EmailValidationRowRejected, domain.EmailValidationReasonUnknown
				d.Reason = "The mail server gave no answer twice"
			}
		}
		return d, nil
	})
	if err != nil {
		_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, false)
		return err
	}
	if !claimed {
		// Another worker took the row between the look and the claim: the slot was not used.
		return w.repo.AbortProbeSlot(ctx, workspaceID, token, slot.Previous)
	}
	return w.repo.ReleaseProbeSlot(ctx, workspaceID, token, refund)
}
