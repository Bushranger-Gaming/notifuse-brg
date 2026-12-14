package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	ImportVerified(ctx context.Context, tx *sql.Tx, workspaceID string, rows []VerifiedRow, listIDs []string, skipExisting bool, at time.Time) (*VerifiedImportOutcome, error)
}

const (
	// emailValidationRuleBatch is how many rows one rules transaction decides.
	emailValidationRuleBatch = 200
	// emailValidationInsertBatch is how many approved rows one insert transaction writes.
	emailValidationInsertBatch = 500
	// emailValidationRoundsPerPass bounds the rounds of one stage in one pass, so one workspace
	// with a huge upload cannot starve the probe step of the pass.
	emailValidationRoundsPerPass = 25
	// emailValidationLeaseMargin is added to the probe's timeout for the lane's lease.
	emailValidationLeaseMargin = 15 * time.Second
	// emailValidationBrowserTimeout bounds a browser check (the round-3 ruling: 60 s).
	emailValidationBrowserTimeout = 60 * time.Second
	// emailValidationRateLimitWait is how long the lane is held after a 429 that names no time.
	emailValidationRateLimitWait = 30 * time.Second
	// The trust guard's numbers, ONE definition with Build B's temporary day-1 job (brg-crm
	// scripts/server/crm_smtp_probe.py at PR #81 head b57f1ba): the control inbox must have
	// answered safe within CANARY_FRESH (line 80), and among a group's last BRAKE_WINDOW
	// answers fewer than BRAKE_MIN may be invalid unless the share is under BRAKE_SHARE (line
	// 81). After STREAK (line 77) checks in a row without an answer the control inbox is asked
	// before anything else is.
	emailValidationCanaryFresh = 15 * time.Minute
	emailValidationBrakeWindow = domain.EmailValidationBrakeWindow
	emailValidationBrakeMin    = domain.EmailValidationBrakeMin
	emailValidationBrakeShare  = domain.EmailValidationBrakeShare
	emailValidationStreak      = 5
	// emailValidationControlMinPace is the least the control check is given a minute, whatever its
	// provider group's own pace.
	emailValidationControlMinPace = 1
	// emailValidationRerouteEvery is how often the waiting rows are matched with the settings when
	// nothing changed: another worker may have decided a row by settings it had read a moment before.
	emailValidationRerouteEvery = 10 * time.Minute
	// emailValidationOffGrace is how long a provider has to stay switched off before its waiting
	// people are added as not checked: that can't be undone, a slip of the switch can.
	emailValidationOffGrace = 5 * time.Minute
	// emailValidationMoveBatch is how many waiting rows one statement moves to another lane.
	emailValidationMoveBatch = 5000
	// A doubted "invalid" is asked again after 15 minutes, doubling to at most 6 hours.
	emailValidationDoubtFirst = 15 * time.Minute
	emailValidationDoubtMax   = 6 * time.Hour
	// emailValidationBlockedMessage is the fault that stops the worker until a person's Test
	// connection succeeds (which clears it).
	emailValidationBlockedMessage = "the probe answered by a verification method that was not chosen; run Test connection to clear this"
)

// EmailValidationWorker is the one place that checks staged addresses and the one place that
// enforces the pace. A pass per workspace does, in order: the rules stage on staged rows (no
// network but DNS, no pace), the insert of rows that passed, and one probe per lane, if the
// shared gate gives each its slot. Any number of workers may run against one database: rows are
// claimed with SKIP LOCKED and the gate is a single locked row, so two workers never decide the
// same row and never probe within a pace window of each other.
//
// With the integration off, missing or unreachable, rows stay where they are and nothing is
// inserted: an address is never inserted unchecked - except the addresses whose provider's
// method is off, which are added as "not checked" by design (never a reason to reject).
type EmailValidationWorker struct {
	service  *EmailValidationService
	repo     domain.EmailValidationRepository
	checker  rulesChecker
	importer verifiedImporter
	logger   logger.Logger
	now      func() time.Time

	// interval is the pause between two passes.
	interval time.Duration
	// probeTimeout bounds one probe call over port 25.
	probeTimeout time.Duration

	// server is the checker server this worker works for: 0 is the worker as it was built, which works for the first server when only one is
	// configured and owns the state the servers share (below); a worker made by forServer works for one server of the list, with that
	// server's repository, settings, client and logger, and is the same code. root is the worker that owns the shared state (nil in the root).
	server int
	root   *EmailValidationWorker
	// able are the servers that could ask when this pass began (several servers only): P1 asks whether a person drew a proxy's fault from every one of them.
	able []int
	// stopToLog says this pass noted a refusal that reaches the limit (the lane would stop): the log line is written only after the
	// transaction that carries the row and the count has committed, from what the database then says, so a stop that was lost with its
	// transaction is never announced (a worker killed between the answer and the commit logs nothing).
	stopToLog bool
	// restBegun says this server rests (R14): it is set by the stall that begins the rest, or by a pass that finds the rest in force, and nothing is
	// asked of the server for the rest of the pass, whichever lane is asking. Every pass of probeLanes begins by clearing it.
	restBegun atomic.Bool

	mu         sync.Mutex
	purgedDays map[string]string
	// routed is, per workspace, the provider methods the waiting rows were last matched with.
	routed map[string]routedAs
	// flights is the single flight per workspace and server inside the process (the state row's lease stays the guard between processes).
	flights map[string]*sync.Mutex
	// askingSince is, per workspace, server and provider, since when that server could ask that provider (R12): kept in the process, a restart
	// begins every count anew, which holds nobody back.
	askingSince map[string]time.Time
	// latest is, per workspace, the workspace as the list of workspaces last saw it (the loops of the servers read their settings from it).
	latest map[string]*domain.Workspace
}

// routedAs is how a workspace's provider groups were asked when its waiting rows were last matched
// with the settings: per group, since when its route (method and pause together) is seen as it is,
// and when the rows were last matched with them to the end (zero: not yet).
type routedAs struct {
	groups map[string]*providerRoute
	at     time.Time
	// moved: the lanes are done; only the rows of a provider switched off less than five minutes
	// ago are still to come. It spares a look at every waiting row on each pass until then.
	moved bool
}

// providerRoute is how one provider group is routed right now: the method in force (a stored smtp
// or browser of Yahoo reads as off) and whether its checks are stopped by the pause setting. Since
// is the moment the route became what it is - the clock the five minutes of the off grace run on.
type providerRoute struct {
	method string
	paused bool
	key    string
	since  time.Time
}

// providerOffAddable tells whether a provider switched off may already add its people as not
// checked: it has been off for the five minutes of the grace, and its checks are not stopped by
// the pause setting (paused wins over off). ONE rule, shared by the rules stage (its staged people
// are added directly only once this holds; until then they wait like any other) and the reroute
// (the waiting people follow after the same five minutes).
func providerOffAddable(route *providerRoute, now time.Time) bool {
	return route.method == domain.EmailValidationMethodOff && !route.paused &&
		now.Sub(route.since) >= emailValidationOffGrace
}

// routesFor is the provider routes in force and, kept on the worker, since when each became what
// it is: the one place the five minutes of the off grace are counted from, for the rules stage and
// the reroute alike. A group whose method or pause changed starts its clock at this moment; so
// does every group after a restart of the server (at most five minutes later it behaves as today).
func (w *EmailValidationWorker) routesFor(workspaceID string, settings *domain.EmailValidationSettings, now time.Time) map[string]*providerRoute {
	routes := map[string]*providerRoute{}
	w.mu.Lock()
	last := w.routed[workspaceID]
	if last.groups == nil {
		last.groups = map[string]*providerRoute{}
	}
	changed := false
	for _, group := range domain.EmailValidationGroupsInOrder {
		route := &providerRoute{method: settings.MethodOf(group), paused: settings.PausedOf(group)}
		route.key = route.method
		if route.paused {
			route.key += "+paused"
		}
		if group == domain.EmailValidationGroupMicrosoft {
			// Which lane each of its domains is asked in is part of how the group is routed: a change of
			// the mail-server setting must match the waiting people with it like a change of the method.
			route.key += "+" + strings.Join(settings.MicrosoftLanes(), ",")
		}
		routes[group] = route
		if old := last.groups[group]; old == nil || old.key != route.key {
			route.since = now
			changed = true
		} else {
			route.since = old.since
		}
		last.groups[group] = route
	}
	if changed {
		last.at, last.moved = time.Time{}, false
	}
	w.routed[workspaceID] = last
	w.mu.Unlock()
	return routes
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
		routed:       map[string]routedAs{},
		flights:      map[string]*sync.Mutex{},
		askingSince:  map[string]time.Time{},
		latest:       map[string]*domain.Workspace{},
	}
}

// SetClock replaces the worker's clock (tests); the service's clock moves with it.
func (w *EmailValidationWorker) SetClock(now func() time.Time) {
	w.now = now
	w.service.SetClock(now)
}

// SetInterval sets the pause between two passes (tests).
func (w *EmailValidationWorker) SetInterval(d time.Duration) { w.interval = d }

// SetProbeTimeout bounds one probe call over port 25 (tests).
func (w *EmailValidationWorker) SetProbeTimeout(d time.Duration) { w.probeTimeout = d }

// workspaceListTTL is how long the loop keeps the list of workspaces that have an email validation
// integration: listing them decrypts every workspace's secrets, which a pass every two seconds
// should not do.
const workspaceListTTL = 10 * time.Second

// Start runs passes until ctx is done. Call it in a goroutine. One loop works the stages and the first server's lanes, as it always did; beside
// it there is one loop for every other server that is switched on, so a slow check of one server never holds another back, and the other way round.
// The loops follow the settings within the time the list of workspaces is kept (workspaceListTTL): a server that is added starts asking, and one
// that is switched off or taken out stops, without a restart. They end with ctx, and Start returns when every one of them has.
func (w *EmailValidationWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	var wg sync.WaitGroup
	loops := map[loopKey]context.CancelFunc{}
	defer func() {
		for _, stop := range loops {
			stop()
		}
		wg.Wait()
	}()
	var cached []*domain.Workspace
	var fetched time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if cached == nil || time.Since(fetched) >= workspaceListTTL {
				cached, fetched = w.workspacesWithValidation(ctx), time.Now()
				w.reconcileLoops(ctx, &wg, loops, cached)
			}
			for _, workspace := range cached {
				if ctx.Err() != nil {
					return
				}
				w.processWorkspace(ctx, workspace, func(id int) bool { return id == domain.EmailValidationFirstServerID })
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

// ProcessWorkspace is one pass over one workspace: the stages once, then every switched-on server's lanes once, side by side, returning when all
// are done.
func (w *EmailValidationWorker) ProcessWorkspace(ctx context.Context, workspace *domain.Workspace) {
	w.processWorkspace(ctx, workspace, func(int) bool { return true })
}

// ProcessWorkspaceServers is a pass in which only the servers named work their lanes (the stages run as always); the others stay in the settings, as
// they were, and do nothing in this pass. It is how a pass of one server is made on its own (tests, tools).
func (w *EmailValidationWorker) ProcessWorkspaceServers(ctx context.Context, workspace *domain.Workspace, servers ...int) {
	w.processWorkspace(ctx, workspace, func(id int) bool { return slices.Contains(servers, id) })
}

// processWorkspace is a pass over one workspace. The probe part is the lanes of the servers that work in this pass: all of them for ProcessWorkspace,
// the first server alone for the worker's own loop (the loop of every other server runs beside it, see Start).
func (w *EmailValidationWorker) processWorkspace(ctx context.Context, workspace *domain.Workspace, works func(server int) bool) {
	vc := newValidationContext(workspace)
	settings := vc.settings
	if !settings.Ready() {
		return // off or missing: the rows wait, nothing is inserted unchecked
	}
	logged := w.logger.WithField("workspace_id", workspace.ID)

	// The provider routes (method and pause, and since when) are read once per pass: the rules
	// stage and the reroute count the same five minutes of the off grace from them.
	routes := w.routesFor(workspace.ID, settings, w.now())
	for round := 0; round < emailValidationRoundsPerPass; round++ {
		n, err := w.rulesStage(ctx, workspace.ID, vc, routes)
		if err != nil {
			logged.WithField("error", err.Error()).Error("Email validation rules stage failed")
			break
		}
		if n == 0 {
			break
		}
	}
	if err := w.rerouteWaiting(ctx, workspace.ID, vc, routes); err != nil {
		logged.WithField("error", err.Error()).Error("Email validation could not match the waiting rows with the settings")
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
	w.probeServers(ctx, workspace.ID, vc, logged, works)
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
	w.mu.Unlock()
	if done {
		return
	}
	if _, err := w.repo.Purge(ctx, workspaceID, now.Add(-emailValidationRetention), vc.day(now.AddDate(-1, -1, 0))); err != nil {
		// The day is not marked: the next pass tries again.
		w.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Email validation purge failed")
		return
	}
	w.mu.Lock()
	w.purgedDays[workspaceID] = day
	w.mu.Unlock()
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
// its reason, an address with a delivered email passes without a probe, an address of a group
// whose method is off is added as not checked (its provider is never a reason to reject) once the
// provider has been off for five minutes - until then, and while its checks are stopped by the
// pause setting, it waits like any other - and the rest wait for a probe, stamped with their
// provider group and lane.
func (w *EmailValidationWorker) rulesStage(ctx context.Context, workspaceID string, vc *validationContext, routes map[string]*providerRoute) (int, error) {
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
		recent, err := w.recentChecks(ctx, workspaceID, rows, now)
		if err != nil {
			return nil, err
		}
		decisions := make([]domain.EmailValidationDecision, len(rows))
		for i, row := range rows {
			r := results[i]
			d := domain.EmailValidationDecision{
				RowID: row.ID, Stage: domain.EmailValidationStageRules, Suggestion: r.Suggestion, Attempts: row.Attempts, CheckedAt: now, Day: day,
			}
			// The provider group is decided once, here, from the MX answer this very lookup
			// already gave: no second lookup happens for it.
			group := domain.EmailValidationGroupOf(row.Email, r.MXHosts)
			d.ProviderGroup = group
			d.Lane = settings.LaneOf(group, row.Email)
			switch {
			case r.Invalid():
				d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, r.ReasonCode, r.Reason
				if r.ReasonCode == addresscheck.ReasonSuppressedBounced || r.ReasonCode == addresscheck.ReasonSuppressedComplaint {
					// One code for the suppression list, and a counter of its own: such a row is
					// left alone (skipped), never rejected. The cause stays in the detail.
					d.State, d.ReasonCode, d.Detail = domain.EmailValidationRowSkipped, domain.EmailValidationReasonSuppressed, r.ReasonCode
				}
			case r.Status == addresscheck.StatusValid && r.Source == addresscheck.SourceDeliveryHistory:
				// An earlier email to this address was delivered: the mailbox is known to work, no probe.
				d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultDelivered
			case recentDecision(&d, recent[row.Email], row.JobKind):
				// Decided on a mailbox check already on record: no probe, whatever the provider's
				// method or pause says now.
			case settings.MethodOf(group) == domain.EmailValidationMethodOff && providerOffAddable(routes[group], now):
				// The checker cannot judge this provider (its method is off, and it has been off
				// for five minutes): the address is added as not checked, never rejected for it,
				// and asks for no slot. Switched off a moment ago, or stopped by the pause
				// setting, its people wait instead - adding them cannot be undone.
				d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultNotChecked, domain.EmailValidationReasonNotChecked
				d.Reason = notCheckedReason(group)
			default:
				d.State = domain.EmailValidationRowWaiting
			}
			decisions[i] = d
		}
		return decisions, nil
	})
	return n, err
}

// recentChecks reads the mailbox checks on record for the people of the uploads among the rows. A
// check of a list asks every mailbox: it was started to ask them.
func (w *EmailValidationWorker) recentChecks(ctx context.Context, workspaceID string, rows []domain.EmailValidationClaimedRow, now time.Time) (map[string]domain.EmailCheckWrite, error) {
	var emails []string
	for _, row := range rows {
		if row.JobKind == domain.EmailValidationJobUpload {
			emails = append(emails, row.Email)
		}
	}
	return w.repo.RecentMailboxChecks(ctx, workspaceID, emails, now.Add(-domain.EmailValidationRecentCheck))
}

// recentDecision decides a row on a mailbox check its contact carries, with the words an answer of
// the checker itself gets. It answers false, and leaves the decision alone, when there is none or
// when it does not say what the mailbox is.
func recentDecision(d *domain.EmailValidationDecision, check domain.EmailCheckWrite, jobKind string) bool {
	switch check.Status {
	case domain.EmailCheckStatusValid:
		d.State, d.Result = passState(jobKind), domain.EmailValidationResultSafe
	case domain.EmailCheckStatusRisky:
		switch check.Reason {
		case domain.EmailValidationReasonAcceptsAll, reacher.SubCatchAll:
			d.State, d.Result, d.ReasonCode = passState(jobKind), domain.EmailValidationResultRisky, domain.EmailValidationReasonAcceptsAll
			d.Reason = "This mail server accepts every address, so we can't confirm the mailbox"
		case reacher.SubFullInbox:
			// What an upload stored before a full mailbox was rejected.
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonFullMailbox, "The mailbox is full"
		default:
			return false
		}
	case domain.EmailCheckStatusInvalid:
		switch check.Reason {
		case domain.EmailValidationReasonFullMailbox:
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonFullMailbox, "The mailbox is full"
		case domain.EmailSuppressionSourceMailboxMissing:
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInvalid, "The mailbox does not exist"
		default:
			return false
		}
	default:
		return false
	}
	d.Detail = domain.EmailValidationDetailRecentCheck
	return true
}

// rerouteWaiting follows a change of the settings while people of a job wait for their check. The
// rules stage stamps a row with the lane its provider is asked in, so when a provider is switched
// to another method afterwards nobody would ever ask about its waiting rows and the job would never
// end. Rows of a provider that is off now are decided as the rules stage decides them (added as not
// checked, nobody is rejected for it); rows whose provider is asked in another lane now move there
// and keep their tries. Adding people unchecked can't be undone, so it waits until the provider has
// been off for five minutes (providerOffAddable, the same clock the rules stage counts on); until
// then its rows just wait, and a provider whose checks are stopped by the pause setting is decided
// nothing at all - paused wins over off. It runs at the first pass, when the routes changed, when a
// resumed job brings rows of a switched-off provider back, and every ten minutes, and goes on at
// the next pass until nothing is left.
func (w *EmailValidationWorker) rerouteWaiting(ctx context.Context, workspaceID string, vc *validationContext, routes map[string]*providerRoute) error {
	settings, now := vc.settings, w.now()
	var off []string
	settledAll := true
	for _, group := range domain.EmailValidationGroupsInOrder {
		route := routes[group]
		if route.method == domain.EmailValidationMethodOff && !route.paused {
			off = append(off, group)
			settledAll = settledAll && providerOffAddable(route, now)
		}
	}
	w.mu.Lock()
	last := w.routed[workspaceID]
	gated := !last.at.IsZero() && now.Sub(last.at) < emailValidationRerouteEvery
	w.mu.Unlock()
	if gated {
		// Nothing changed and the rows were matched to the end lately - unless a job that was
		// paused brought rows of a switched-off provider back: a resumed job is answered at the
		// next pass, not at the reroute's own interval.
		if len(off) == 0 {
			return nil
		}
		has, err := w.repo.HasSwitchedOffWork(ctx, workspaceID, off)
		if err != nil || !has {
			return err
		}
	}
	var addable []string
	for _, group := range off {
		if providerOffAddable(routes[group], now) {
			addable = append(addable, group)
		}
	}
	if last.moved && len(addable) == 0 {
		return nil
	}
	done := false
	for round := 0; round < emailValidationRoundsPerPass && !done; round++ {
		n, err := w.repo.ProcessSwitchedOff(ctx, workspaceID, addable, emailValidationRuleBatch, func(rows []domain.EmailValidationClaimedRow) ([]domain.EmailValidationDecision, error) {
			at := w.now()
			decisions := make([]domain.EmailValidationDecision, len(rows))
			for i, row := range rows {
				decisions[i] = domain.EmailValidationDecision{
					RowID: row.ID, Stage: domain.EmailValidationStageRules, State: passState(row.JobKind),
					Result: domain.EmailValidationResultNotChecked, ReasonCode: domain.EmailValidationReasonNotChecked,
					Reason: notCheckedReason(row.ProviderGroup), Attempts: row.Attempts, Doubts: row.Doubts, CheckedAt: at, Day: vc.day(at),
				}
			}
			return decisions, nil
		})
		if err != nil {
			return err
		}
		done = n == 0
	}
	// Only Microsoft has more than one lane, and a provider whose checks are stopped by the pause
	// setting is moved nowhere: its rows wait as they are until it is unpaused.
	if group := domain.EmailValidationGroupMicrosoft; settings.MethodOf(group) != domain.EmailValidationMethodOff && !settings.PausedOf(group) {
		// The lane depends on the domain: hotmail.com and the other Microsoft domains may be asked by
		// different ways (setting microsoft_mail_server), so each is moved by its own.
		for _, scope := range []struct{ scope, sample string }{
			{domain.EmailValidationScopeHotmail, "a@" + domain.EmailValidationHotmailDomain},
			{domain.EmailValidationScopeOthers, "a@outlook.com"},
		} {
			lane := settings.LaneOf(group, scope.sample)
			n, err := w.repo.MoveToLane(ctx, workspaceID, group, scope.scope, lane, now.Add(retryWait(settings, lane)), emailValidationMoveBatch)
			if err != nil {
				return err
			}
			done = done && n < emailValidationMoveBatch
		}
	}
	if done {
		w.mu.Lock()
		last.moved = true
		if settledAll {
			last.at = now
		}
		w.routed[workspaceID] = last
		w.mu.Unlock()
	}
	return nil
}

// notCheckedReason says, in words, why an address was added without a check.
func notCheckedReason(group string) string {
	return fmt.Sprintf("We can't check %s mailboxes", emailValidationGroupWord(group))
}

// emailValidationGroupWord is a group's plain name.
func emailValidationGroupWord(group string) string {
	switch group {
	case domain.EmailValidationGroupGmail:
		return "Gmail"
	case domain.EmailValidationGroupApple:
		return "iCloud"
	case domain.EmailValidationGroupMicrosoft:
		return "Microsoft"
	case domain.EmailValidationGroupYahoo:
		return "Yahoo"
	default:
		return "this provider's"
	}
}

// mixOf names the provider groups whose people are not going to be checked and those whose checks stand
// still, which decide how the people without a check are mixed in. Paused wins over off, as everywhere.
func (w *EmailValidationWorker) mixOf(ctx context.Context, workspaceID string, vc *validationContext, now time.Time) (domain.EmailValidationMix, error) {
	var mix domain.EmailValidationMix
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(now))
	if err != nil {
		return mix, err
	}
	for _, group := range domain.EmailValidationGroupsInOrder {
		switch {
		case vc.settings.PausedOf(group), group == domain.EmailValidationGroupMicrosoft && vc.settings.MicrosoftLanesStopped(gate):
			mix.Still = append(mix.Still, group)
		case vc.settings.MethodOf(group) == domain.EmailValidationMethodOff:
			mix.Off = append(mix.Off, group)
		}
	}
	return mix, nil
}

// insertStage inserts the contacts of approved rows through the normal import path, on the
// transaction that moves the rows' own state: the contact, every list of the job and the row's
// "inserted" state are all written, or none of them (the rows stay approved). A row whose address
// became a contact since it was staged is left alone in skip mode, and one that landed on the
// suppression list is refused, each ending as its own outcome.
func (w *EmailValidationWorker) insertStage(ctx context.Context, workspaceID string, vc *validationContext) (int, error) {
	now := w.now()
	mix, err := w.mixOf(ctx, workspaceID, vc, now)
	if err != nil {
		return 0, err
	}
	return w.repo.ProcessApproved(ctx, workspaceID, emailValidationInsertBatch, mix, now, vc.day(now), vc.day, func(tx *sql.Tx, rows []domain.EmailValidationClaimedRow) (map[int64]domain.EmailValidationInsertOutcome, error) {
		outcomes := map[int64]domain.EmailValidationInsertOutcome{}
		verified := make([]VerifiedRow, 0, len(rows))
		ids := map[string]int64{}
		for _, row := range rows {
			contact, err := domain.FromJSON(gjson.ParseBytes(row.Contact))
			if err != nil || contact == nil || len(row.Contact) == 0 {
				outcomes[row.ID] = domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertFailed, Reason: "The staged contact could not be read"}
				continue
			}
			ids[contact.Email] = row.ID
			verified = append(verified, VerifiedRow{Contact: contact, Result: row.Result, ReasonCode: row.ReasonCode, CheckOnRecord: row.Detail == domain.EmailValidationDetailRecentCheck})
		}
		if len(verified) == 0 {
			return outcomes, nil
		}
		skip := rows[0].ExistingContacts != domain.ExistingContactsUpdate
		done, err := w.importer.ImportVerified(ctx, tx, workspaceID, verified, rows[0].ListIDs, skip, w.now())
		if err != nil {
			// Not written, or not on every list: nothing is kept, every row stays approved and is tried again.
			return nil, err
		}
		for email, reason := range done.Failed {
			if id, ok := ids[email]; ok {
				outcomes[id] = domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertFailed, Reason: reason}
			}
		}
		for email := range done.AlreadyContact {
			if id, ok := ids[email]; ok {
				outcomes[id] = domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertAlreadyContact, Reason: alreadyContactReason}
			}
		}
		for email := range done.KeptStricter {
			if id, ok := ids[email]; ok {
				outcomes[id] = domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertKeptStricter}
			}
		}
		for email := range done.Suppressed {
			if id, ok := ids[email]; ok {
				outcomes[id] = domain.EmailValidationInsertOutcome{Kind: domain.EmailValidationInsertSuppressed, Reason: suppressionReason("")}
			}
		}
		return outcomes, nil
	})
}

// hasSubReason reports whether the checker named this sub-reason.
func hasSubReason(res reacher.Result, sub string) bool {
	for _, s := range res.SubReasons {
		if s == sub {
			return true
		}
	}
	return false
}

// riskyReason is the caveat a risky pass is stored with (the contact's email_check_reason). A full
// mailbox is none: it is rejected.
func riskyReason(res reacher.Result) string {
	switch {
	case hasSubReason(res, reacher.SubCatchAll):
		return "catch_all"
	case hasSubReason(res, reacher.SubRole):
		return "role"
	case hasSubReason(res, reacher.SubDisposable):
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

// reacherMethodsFor is the request a group's probe is asked by: both methods named, always. The mail-server
// lane of Microsoft is asked by SMTP whatever the group's browser setting says.
func reacherMethodsFor(settings *domain.EmailValidationSettings, group, lane string) reacher.CheckMethods {
	if lane == domain.EmailValidationLaneMicrosoftMail {
		return reacher.SMTPMethods()
	}
	if group == domain.EmailValidationGroupMicrosoft && settings.MethodOf(group) == domain.EmailValidationMethodBrowser {
		return reacher.BrowserMethodsForMicrosoft()
	}
	return reacher.SMTPMethods()
}

// probeLanes runs the lanes of the workspace: the shared port-25 lane, and beside it the web
// lane when Microsoft's consumer mailboxes are asked by the browser. Each lane probes at most
// one address per pass; the pass interval and the lanes' pace windows do the rest.
func (w *EmailValidationWorker) probeLanes(ctx context.Context, workspaceID string, vc *validationContext, logged logger.Logger) {
	settings := vc.settings
	w.forgetOldAddress(ctx, workspaceID, vc, logged)
	w.restBegun.Store(false)
	if w.resting(ctx, workspaceID, vc, logged) {
		return // R14: this server rests; nothing is asked of it, controls included
	}
	steps := []func() error{func() error { return w.probePhysical(ctx, workspaceID, vc, logged) }}
	if slices.Contains(settings.MicrosoftLanes(), domain.EmailValidationLaneWeb) {
		steps = append(steps, func() error { return w.probeLane(ctx, workspaceID, vc, domain.EmailValidationLaneWeb, logged) })
	}
	var wg sync.WaitGroup
	for _, step := range steps {
		wg.Add(1)
		go func(step func() error) {
			defer wg.Done()
			if err := step(); err != nil {
				logged.WithField("error", err.Error()).Error("Email validation probe step failed")
			}
		}(step)
	}
	wg.Wait()
}

// mailLaneReady says whether the mail-server lane may ask now, and does what a lane does before asking: it
// stays silent while Microsoft is paused or its method is off (and its control, which a pause makes stale, must
// be asked again), and goes on by itself when its rest is over. Port 25 and the other lanes go on whatever it says.
func (w *EmailValidationWorker) mailLaneReady(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, logged logger.Logger) (bool, error) {
	settings := vc.settings
	now := w.now()
	// A pause counts also while a fault stops the worker: what the lane learned is from before it, so the answers that wait for a good
	// one are released even then. It is looked at first.
	if switchedOff(settings, domain.EmailValidationGroupMicrosoft) {
		return false, w.mailLaneSwitchedOff(ctx, workspaceID, vc, gate)
	}
	if gate.BlockedReason != "" {
		return false, nil
	}
	if gate.Mail.Stopped {
		resumed, err := w.repo.ResumeLane(ctx, workspaceID, domain.EmailValidationLaneMicrosoftMail, now, settings.MailRestsOf())
		if err != nil || !resumed {
			return false, err
		}
		logRestOver(logged, domain.EmailValidationLaneMicrosoftMail, gate)
	}
	if !gate.MailProofPending && gate.ProofCatchAllWaits(now) {
		// B1: the proof of the lane came back "risky, catch-all" a moment ago and is owed again, a minute after (C13). The lane is not ready, as while it
		// rests, and port 25 goes on with the other classes (Gmail, Apple and the rest): nobody of the mail lane is asked, and nobody else stands still.
		return false, nil
	}
	return gate.ControlFailedUntil(now) == nil, nil
}

// mailLaneSwitchedOff is what the mail-server lane does while it is switched off (Microsoft is paused, its method is off, or the
// mail-server way is not in use): a pause makes the made-up control stale, so the special answer is not read again before it
// is asked, and the "invalid" answers that wait for a good one are from before the pause: they are asked again, never
// confirmed after it. It does nothing while there is nothing to forget.
func (w *EmailValidationWorker) mailLaneSwitchedOff(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate) error {
	hotmail, special := gate.HotmailControl, gate.MailControl
	if special.ChecksSince == nil && gate.MailInvalidStreak == 0 && hotmail.ChecksSince == nil && hotmail.Accepted == 0 &&
		!special.Rested && special.Failed == 0 && special.UnreliableAt == nil && !hotmail.Rested && hotmail.Failed == 0 && hotmail.UnreliableAt == nil && !gate.MailProofPending {
		return nil
	}
	if err := w.repo.InvalidateMailControl(ctx, workspaceID, w.now()); err != nil {
		return err
	}
	// A pause is a start from the beginning for the controls: one rest first again if one of them goes bad.
	w.logReadingOver(workspaceID, special.UnreliableAt != nil, hotmail.UnreliableAt != nil, "Microsoft was paused or its mail-server way was switched off")
	return nil
}

// withoutGroups is the groups of skip plus every group that is not one of only: the groups left aside to
// leave only those named.
func withoutGroups(skip, only []string) []string {
	out := slices.Clone(skip)
	for _, group := range domain.EmailValidationGroupsInOrder {
		if !slices.Contains(only, group) && !slices.Contains(out, group) {
			out = append(out, group)
		}
	}
	return out
}

// turnClass is one of the four that share the port-25 slot when the mail-server lane has work: Gmail, the mail
// server of Microsoft, Apple, and every other group together. lane is the lane its rows are in, groups the
// provider groups the slot may be given to for it, key the pace key whose starts say when it last had a turn.
type turnClass struct {
	name   string
	lane   string
	groups []string
	keys   []string
}

// turnClasses are the classes of the fair turns, in the order the file's order breaks a tie by when the
// starts say nothing.
func turnClasses() []turnClass {
	others := []string{}
	for _, group := range domain.EmailValidationGroupsInOrder {
		if group != domain.EmailValidationGroupGmail && group != domain.EmailValidationGroupApple {
			others = append(others, group)
		}
	}
	return []turnClass{
		{name: "gmail", lane: domain.EmailValidationLanePort25, groups: []string{domain.EmailValidationGroupGmail}, keys: []string{domain.EmailValidationGroupGmail}},
		{name: "microsoft_mail", lane: domain.EmailValidationLaneMicrosoftMail, groups: []string{domain.EmailValidationGroupMicrosoft}, keys: []string{domain.EmailValidationPaceMicrosoftMail}},
		{name: "apple", lane: domain.EmailValidationLanePort25, groups: []string{domain.EmailValidationGroupApple}, keys: []string{domain.EmailValidationGroupApple}},
		{name: "others", lane: domain.EmailValidationLanePort25, groups: others, keys: others},
	}
}

// probePhysical works the port-25 slot: the port-25 lane and, sharing the slot, the mail-server lane of
// Microsoft. As long as no mail-server row is due the port-25 lane works exactly as before. When one is
// (asked without the lane's pace: a lane that spent its minute still has people due, it is only not given
// the turn), the slot gives its next start to one of {gmail, microsoft_mail, apple, every other group
// together} that has due work and is not at its limit: one that has had no start for 5 minutes first, else
// the one with the most people still undecided per recent start (see nextTurn; the starts are stored, so
// this holds over a restart); a tie goes to the one whose last start is longest ago, then to the file's
// order. Within one the order is as before. With no class to give it to, nothing is asked in that pass.
func (w *EmailValidationWorker) probePhysical(ctx context.Context, workspaceID string, vc *validationContext, logged logger.Logger) error {
	settings := vc.settings
	now := w.now()
	if !settings.MailServerInUse() {
		// Switched off is like paused: the mail-server way is not in use any more, or Microsoft's method is off. What the
		// lane learned is from before it: the "invalid" answers that wait are released and the made-up control is stale
		// (see mailLaneSwitchedOff), so a refusal of an hour ago is never confirmed by a good answer after the way is on again.
		gate, err := w.repo.GateState(ctx, workspaceID, vc.day(now))
		if err != nil {
			return err
		}
		if err := w.mailLaneSwitchedOff(ctx, workspaceID, vc, gate); err != nil {
			return err
		}
		return w.probeLane(ctx, workspaceID, vc, domain.EmailValidationLanePort25, logged)
	}
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(now))
	if err != nil {
		return err
	}
	// What needs no check of its own and no slot: the rows decided by a confirmation or by 24 hours of waiting.
	w.mailHousekeeping(ctx, workspaceID, vc, gate, logged)
	mailMayAsk, err := w.mailLaneReady(ctx, workspaceID, vc, gate, logged)
	if err != nil {
		return err
	}
	if !mailMayAsk {
		return w.probeLane(ctx, workspaceID, vc, domain.EmailValidationLanePort25, logged)
	}
	snapshot, err := w.repo.PaceSnapshot(ctx, workspaceID, now, settings.GroupWindows())
	if err != nil {
		return err
	}
	// Whether a mail-server person is due is asked without the lane's pace: a lane that spent its minute is
	// nextTurn's to leave out, as every class at its own limit is, not a reason for the slot to fall back to
	// the file's order or to ask the confirmation that belongs to the end of an import. A paused or
	// switched-off Microsoft still counts as nobody.
	var mailSkip []string
	if switchedOff(settings, domain.EmailValidationGroupMicrosoft) {
		mailSkip = []string{domain.EmailValidationGroupMicrosoft}
	}
	mailDue, err := w.repo.HasProbeWork(ctx, workspaceID, now, domain.EmailValidationLaneMicrosoftMail, mailSkip)
	if err != nil {
		return err
	}
	if !mailDue {
		// Nobody of the mail lane is due at all (not merely at its limit): somebody who waits for a confirmation
		// would wait for ever at the end of an import, so one mailbox that passed before is asked again.
		if err := w.mailConfirmAsk(ctx, workspaceID, vc, gate, logged); err != nil {
			return err
		}
		return w.probeLane(ctx, workspaceID, vc, domain.EmailValidationLanePort25, logged)
	}
	chosen, rest, err := w.nextTurns(ctx, workspaceID, vc, snapshot, now)
	if err != nil || chosen == nil {
		return err
	}
	missed, err := w.probeLaneOnlyClaimed(ctx, workspaceID, vc, chosen.lane, chosen.groups, logged)
	if err != nil || !missed || w.server == 0 {
		return err
	}
	// The chosen class claimed nobody: another server holds its only row. The next class is tried in this pass, so that a slow check of one server
	// does not idle the other. With one server this can not happen (w.server is 0 there) and the path is the one it always was.
	for _, class := range rest {
		if missed, err = w.probeLaneOnlyClaimed(ctx, workspaceID, vc, class.lane, class.groups, logged); err != nil || !missed {
			return err
		}
	}
	return nil
}

// nextTurn is the class that gets the slot's next start (see probePhysical), nil when none has work. Among the
// classes that have due work and are not at their own limit (a class at its limit has no work here: it is never
// chosen, and the slot never waits for it while another class has work):
//
//   - a class that has had no start for EmailValidationTurnIdleAfter (5 minutes) goes first, the longest idle of them,
//     so nobody who waits gets nothing;
//   - else the class with the highest number of people still undecided in the running jobs per start of the last
//     EmailValidationTurnShareWindow (10 minutes) plus one, so that the slot is shared by the number of people who wait;
//     a tie goes to the longest idle, then to the file's order.
//
// The starts are the stored ones, so a restart changes nothing. The people are the jobs' counters per provider group
// (the ones PendingAhead reads), read only when two classes tie on being idle or not; the mail server's own people are
// the group's counter when it is the only way Microsoft is asked, else a count of the rows in lane ms_mail.
func (w *EmailValidationWorker) nextTurn(ctx context.Context, workspaceID string, vc *validationContext, snapshot domain.EmailValidationPace, now time.Time) (*turnClass, error) {
	chosen, _, err := w.nextTurns(ctx, workspaceID, vc, snapshot, now)
	return chosen, err
}

// nextTurns is nextTurn and the other classes that have due work, in the order of the file: where the chosen class turns out to claim nobody
// (another server holds its only row) the pass tries the next, so a slow check of one server does not idle another.
func (w *EmailValidationWorker) nextTurns(ctx context.Context, workspaceID string, vc *validationContext, snapshot domain.EmailValidationPace, now time.Time) (*turnClass, []*turnClass, error) {
	type candidate struct {
		class  *turnClass
		last   time.Time
		starts int
		skip   []string
	}
	var candidates []candidate
	classes := turnClasses()
	for i := range classes {
		class := &classes[i]
		skip := withoutGroups(w.skipGroupsAtLimit(vc, snapshot, class.lane), class.groups)
		has, err := w.repo.HasProbeWork(ctx, workspaceID, now, class.lane, skip)
		if err != nil {
			return nil, nil, err
		}
		if !has {
			continue
		}
		c := candidate{class: class, skip: skip}
		for _, key := range class.keys {
			if at := snapshot.LastStartAt[key]; at.After(c.last) {
				c.last = at
			}
			c.starts += snapshot.RecentStarts[key]
		}
		candidates = append(candidates, c)
	}
	switch len(candidates) {
	case 0:
		return nil, nil, nil
	case 1:
		return candidates[0].class, nil, nil
	}
	// A class that waited long enough goes first; the file's order breaks a tie between two that never started.
	idle := candidates[:0:0]
	for _, c := range candidates {
		if now.Sub(c.last) >= domain.EmailValidationTurnIdleAfter {
			idle = append(idle, c)
		}
	}
	pool := candidates
	byPeople := len(idle) == 0
	var people map[string]int
	if byPeople {
		var err error
		if people, err = w.turnPeople(ctx, workspaceID, vc); err != nil {
			return nil, nil, err
		}
	} else {
		pool = idle
	}
	// before says a goes before b: (by people) the higher people per start of the window, else (always) the longest idle.
	before := func(a, b candidate) bool {
		if byPeople {
			// people_a / (starts_a + 1) against people_b / (starts_b + 1), cross-multiplied.
			left, right := people[a.class.name]*(b.starts+1), people[b.class.name]*(a.starts+1)
			if left != right {
				return left > right
			}
		}
		return a.last.Before(b.last)
	}
	best := pool[0]
	for _, c := range pool[1:] {
		switch {
		case before(c, best):
			best = c
		case before(best, c):
		default:
			// Nobody started yet (or the very same moment): the file's order decides.
			a, okA, err := w.repo.NextProbeOrder(ctx, workspaceID, now, best.class.lane, best.skip)
			if err != nil {
				return nil, nil, err
			}
			b, okB, err := w.repo.NextProbeOrder(ctx, workspaceID, now, c.class.lane, c.skip)
			if err != nil {
				return nil, nil, err
			}
			if okA && okB && b.Before(a) {
				best = c
			}
		}
	}
	var rest []*turnClass
	for _, c := range candidates {
		if c.class != best.class {
			rest = append(rest, c.class)
		}
	}
	return best.class, rest, nil
}

// turnPeople is the people of each class who are still undecided in the running jobs, from the jobs' counters per provider
// group; a group that is switched off or paused is not asked, so its people are nobody's. Microsoft's people are the mail
// server class's when the mail server is the only way they are asked; when it is one of two ways at once, the mail
// server's are counted among the rows of its lane (an index finds them: see RunningPendingInLane) and the rest of the
// group's counter is the other class's only when the group may also be asked through the port-25 lane.
func (w *EmailValidationWorker) turnPeople(ctx context.Context, workspaceID string, vc *validationContext) (map[string]int, error) {
	settings := vc.settings
	pending, err := w.repo.RunningPendingByGroup(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	microsoft := pending[domain.EmailValidationGroupMicrosoft]
	lanes := settings.MicrosoftLanes()
	mail := microsoft
	if len(lanes) > 1 && microsoft > 0 {
		if mail, err = w.repo.RunningPendingInLane(ctx, workspaceID, domain.EmailValidationLaneMicrosoftMail); err != nil {
			return nil, err
		}
	}
	if switchedOff(settings, domain.EmailValidationGroupMicrosoft) {
		microsoft, mail = 0, 0
	}
	out := map[string]int{}
	for _, class := range turnClasses() {
		n := 0
		switch class.name {
		case "microsoft_mail":
			n = mail
		default:
			for _, group := range class.groups {
				switch {
				case group == domain.EmailValidationGroupMicrosoft:
					if slices.Contains(lanes, domain.EmailValidationLanePort25) {
						n += max(microsoft-mail, 0)
					}
				case !switchedOff(settings, group):
					n += pending[group]
				}
			}
		}
		out[class.name] = n
	}
	return out, nil
}

// skipGroupsAtLimit names the groups a lane must leave aside right now: those whose checks are
// stopped by the pause setting, those switched off (a pace of zero, or a method that reads as off),
// and those that spent their rolling window. The control inbox is asked whatever its provider's
// pause says (see askCanary).
func (w *EmailValidationWorker) skipGroupsAtLimit(vc *validationContext, snapshot domain.EmailValidationPace, lane string) []string {
	settings := vc.settings
	var skip []string
	for _, group := range domain.EmailValidationGroupsInOrder {
		starts, pace, key := snapshot.GroupStarts[group], settings.GroupPaceOf(group), group
		if lane == domain.EmailValidationLaneMicrosoftMail && group == domain.EmailValidationGroupMicrosoft {
			// The mail-server way has its own pace, kept apart from the browser's under its own key.
			starts, pace, key = snapshot.GroupStarts[domain.EmailValidationPaceMicrosoftMail], settings.MailPaceOf(), domain.EmailValidationPaceMicrosoftMail
		}
		// A provider this server is ahead on, by 3 starts or more, of a server that can ask it, is left aside for this turn (R12).
		if switchedOff(settings, group) || starts >= pace || vc.held[key] {
			skip = append(skip, group)
		}
	}
	return skip
}

// switchedOff says a group is not checked at all by its settings: paused, a method that reads as off,
// or a pace of zero. A group that only spent its rolling window is not: that is over in a minute.
func switchedOff(settings *domain.EmailValidationSettings, group string) bool {
	return settings.PausedOf(group) || settings.MethodOf(group) == domain.EmailValidationMethodOff || settings.GroupPaceOf(group) <= 0
}

// probeLane asks the probe about the next due row of one lane, if the shared gate gives the
// lane a slot. A group at its limit is skipped and the next address of another group is taken
// instead; the order holds within a group. Nothing is decided on a fault of ours: the row waits.
func (w *EmailValidationWorker) probeLane(ctx context.Context, workspaceID string, vc *validationContext, lane string, logged logger.Logger) error {
	return w.probeLaneOnly(ctx, workspaceID, vc, lane, nil, logged)
}

// probeLaneOnly is probeLane for the groups named (nil: every group): the fair turns of the port-25 slot
// hand it to one of them.
func (w *EmailValidationWorker) probeLaneOnly(ctx context.Context, workspaceID string, vc *validationContext, lane string, only []string, logged logger.Logger) error {
	_, err := w.probeLaneOnlyClaimed(ctx, workspaceID, vc, lane, only, logged)
	return err
}

// probeLaneOnlyClaimed is probeLaneOnly and says whether the lane had due work that nobody could be claimed for (another server holds the rows): missed.
func (w *EmailValidationWorker) probeLaneOnlyClaimed(ctx context.Context, workspaceID string, vc *validationContext, lane string, only []string, logged logger.Logger) (missed bool, err error) {
	settings := vc.settings
	now := w.now()
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(now))
	if err != nil {
		return false, err
	}
	if gate.BlockedReason != "" {
		return false, nil // a fault that stops the worker; the status says why, the rows wait
	}
	if stopped, _ := gate.LaneStopped(lane); stopped {
		// A Microsoft lane stopped itself. It rests, and goes on by itself when the rest is over - but
		// not while Microsoft is paused in the settings: nothing is checked then, and the page must not
		// say the lane went on. It stays stopped, with its time, and goes on in the pass that finds the
		// pause gone and the rest over. The second checks are moved behind that moment by the resume.
		// Port 25 and the other lanes go on meanwhile: this lane's stop is its own.
		if switchedOff(settings, domain.EmailValidationGroupMicrosoft) {
			return false, nil
		}
		resumed, err := w.repo.ResumeLane(ctx, workspaceID, lane, now, settings.StopLimitsOf(lane).Rests)
		if err != nil || !resumed {
			return false, err
		}
		logRestOver(logged, lane, gate)
	}
	// A control check that failed less than five minutes ago: an "invalid" could not be acted on,
	// so no new address is asked until they are over. The status says why.
	if gate.ControlFailedUntil(now) != nil {
		return false, nil
	}
	snapshot, err := w.repo.PaceSnapshot(ctx, workspaceID, now, settings.GroupWindows())
	if err != nil {
		return false, err
	}
	skip := w.skipGroupsAtLimit(vc, snapshot, lane)
	if only != nil {
		skip = withoutGroups(skip, only)
	}
	has, err := w.repo.HasProbeWork(ctx, workspaceID, now, lane, skip)
	if err != nil || !has {
		return false, err
	}
	// While zen.spamhaus.org lists the probe's IP nothing new is asked: an "invalid" could not be
	// acted on, and a listed IP should be quiet.
	if w.probeIPListed(ctx, workspaceID, vc, gate, now) {
		return false, nil
	}
	// After five checks in a row without an answer, the control inbox is asked before anything
	// else is (Build B's STREAK rule), unless it answered safe within its fresh minutes: if it
	// does not answer safe, nothing is asked now. Not being able to ask it now (no slot) is no
	// answer and is recorded nowhere.
	if gate.NoAnswerStreak >= emailValidationStreak || gate.CanaryWanted {
		// An owed check is asked for real, whatever age the last answer has: the answer that was
		// owed is the one of a moment ago, and a row's own check taking the lane's window every
		// time before it would never let the control inbox in.
		var proof controlAnswer
		if gate.CanaryWanted {
			proof = w.askCanary(ctx, workspaceID, vc)
		} else {
			proof = w.control(ctx, workspaceID, vc)
		}
		switch proof {
		case controlNotSafe:
			if err := w.repo.RecordProbeResult(ctx, workspaceID, now, "the probe cannot reach a known-good mailbox"); err != nil {
				return false, err
			}
			return false, nil
		case controlNotAsked:
			return false, nil
		default:
			if gate.CanaryWanted {
				if err := w.repo.SetCanaryWanted(ctx, workspaceID, false); err != nil {
					return false, err
				}
			}
		}
	}
	if lane == domain.EmailValidationLaneMicrosoftMail && gate.MailControl.Wanted {
		// A special answer came while the made-up control was not fresh: it is asked before any address, in the
		// slot of its own pass (like the control inbox that is owed). Nobody is asked about while it is not.
		if !settings.SpecialAnswerOn() || gate.MailControl.Distrusted(settings) {
			if err := w.repo.SetMailControlWanted(ctx, workspaceID, false); err != nil {
				return false, err
			}
		} else {
			return false, w.askMailControl(ctx, workspaceID, vc)
		}
	}
	if lane == domain.EmailValidationLaneMicrosoftMail && gate.HotmailControl.Wanted {
		// A "safe" at hotmail.com, hotmail.fr or hotmail.nl came while the made-up control at hotmail.com was not good and fresh
		// (or the last one was not refused and another is owed): asked before any address, in the slot of its own pass.
		return false, w.askHotmailControl(ctx, workspaceID, vc)
	}
	if lane == domain.EmailValidationLaneMicrosoftMail {
		if asked, err := w.mailProof(ctx, workspaceID, vc, gate); err != nil || asked {
			return false, err
		}
	}
	found, err := w.asked(vc).ProcessNextProbe(ctx, workspaceID, now, lane, skip, func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
		d, err := w.probeRow(ctx, workspaceID, vc, lane, row)
		if d.State != "" {
			// The decision comes from a check of this server: it is the server that gave the row's last answer, and the check was an
			// answer about this person (or a documented silence): it counts in the day's answers and in the row's asked. A server that
			// is down answers nothing and decides nothing here.
			d.Server = w.serverID()
			d.Answered = true
		}
		return d, err
	})
	w.logStopIfItHappened(ctx, workspaceID, vc, err)
	return !found, err
}

// logStopIfItHappened writes the log line of a stop for refusals in a row that this pass noted, but
// only now that the transaction carrying the row, the count and the stop has committed (or been
// lost): what the database says is what the line says.
func (w *EmailValidationWorker) logStopIfItHappened(ctx context.Context, workspaceID string, vc *validationContext, err error) {
	if !w.stopToLog {
		return
	}
	w.stopToLog = false
	if err != nil {
		return // the decision, with its refusal and its stop, was lost with the transaction: nothing happened, nothing is announced
	}
	gate, gerr := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if gerr != nil || !gate.Mail.Stopped || gate.Mail.RestUntil == nil || !domain.EmailValidationMailStopIsRefusals(gate.Mail.StopReason) {
		return
	}
	w.logMailRefusals(workspaceID, vc.settings.MailRefusalsInARowOf(), gate.Mail.RestHours, *gate.Mail.RestUntil, gate.Mail.RejectedBefore, gate.Mail.RefusalPeople)
}

// asked is the repository for what a check asked through this pass's address learns (WithAskedHost): the address is the one of the settings the check
// is made with, so an answer that comes in after another process has seen the server's new address and forgotten what the old one taught the row
// (ForgetAddress) counts for nothing there. With an unchanged address nothing differs.
func (w *EmailValidationWorker) asked(vc *validationContext) domain.EmailValidationRepository {
	return w.repo.WithAskedHost(domain.EmailValidationEndpointKey(vc.settings.EndpointURL))
}

// probeIPListed reports whether zen.spamhaus.org lists the probe's IP, and keeps what it saw in
// the gate so the status of every job can say so. An answer that cannot tell leaves what was
// known before as it was.
func (w *EmailValidationWorker) probeIPListed(ctx context.Context, workspaceID string, vc *validationContext, gate domain.EmailValidationGate, now time.Time) bool {
	verdict := w.service.zenVerdict(ctx, probeIPOf(vc.settings))
	switch {
	case verdict.Listed != nil && *verdict.Listed:
		if err := w.repo.SetIPListed(ctx, workspaceID, &now); err != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record the listed probe IP")
		}
		return true
	case verdict.CantTell || verdict.Listed == nil:
		return gate.IPListedAt != nil
	}
	if gate.IPListedAt != nil {
		if err := w.repo.SetIPListed(ctx, workspaceID, nil); err != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not clear the listed probe IP")
		}
	}
	return false
}

// probeRow asks the probe about one claimed row of one lane: it takes the lane's slot, asks,
// and decides. An empty decision leaves the row exactly as it was, with only the last error on
// it if there was one - a fault is never a verdict.
//
// What an answer that is not a verdict comes to is told apart in three cases, never one:
//   - no answer ABOUT THIS ADDRESS (its own check timed out, 524 or 504, the probe could not reach
//     the mail server, its browser crashed) while the checker is proven good (the control inbox
//     answered safe within its fresh minutes, or does now): it is the row's try. The first time
//     the row goes to retry after the integration's wait, the second time its group's unknown
//     policy ends it with reason "no answer". A 5xx other than 524 and 504 is this too once the
//     control inbox has answered safe: until then it is proof of nothing.
//   - the CHECKER ITSELF is down or refuses us (not reachable, a TLS fault, access refused, a 5xx
//     the control inbox does not answer safe after, or the control inbox itself not answering
//     safe): no try is used, nothing ends, the row keeps its place and the lane waits.
//   - an "invalid" IN DOUBT (the block list can't tell, the group's brake): the row keeps its
//     state and its tries and is not asked before a time that doubles from 15 minutes to 6 hours.
//     Never a reject on a doubted answer, and the rows behind it go on.
func (w *EmailValidationWorker) probeRow(ctx context.Context, workspaceID string, vc *validationContext, lane string, row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
	settings := vc.settings
	group := row.ProviderGroup
	if group == "" {
		group = domain.EmailValidationGroupOther
	}
	if w.restBegun.Load() {
		// R14: this server began to rest in this pass (another check of it stalled): nothing more is asked of it, the row keeps its place and its tries.
		return domain.EmailValidationDecision{LastError: row.LastError}, nil
	}
	now := w.now()
	token := w.service.newToken()
	timeout := w.probeTimeout
	if lane == domain.EmailValidationLaneWeb {
		timeout = emailValidationBrowserTimeout
	}
	paceKey, pace, window := group, settings.GroupPaceOf(group), settings.GroupWindowOf(group)
	if lane == domain.EmailValidationLaneMicrosoftMail {
		// The mail-server way takes the port-25 slot under a pace key of its own, at its own speed.
		paceKey, pace, window = domain.EmailValidationPaceMicrosoftMail, settings.MailPaceOf(), time.Minute
	}
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Lane: lane, LanePace: settings.MailLanePerMinuteOf(), Group: paceKey, GroupPace: pace, GroupWindow: window,
		Lease: timeout + emailValidationLeaseMargin, Day: vc.day(now), DailyCap: settings.DailyCap, Token: token,
	})
	if err != nil || !slot.Acquired {
		// Another probe of the lane or the group holds the window: the row is left as it is and
		// asked again when the window opens; what its last check said stays on it.
		return domain.EmailValidationDecision{LastError: row.LastError}, err
	}
	// held is set when the lane's lease is kept on purpose (a 429): releasing it is then wrong.
	held := false
	release := func(refund bool) {
		if !held {
			_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, refund)
		}
	}
	defer release(false)

	client := w.service.reacherClient(settings)
	client.Timeout = timeout
	methods := reacherMethodsFor(settings, group, lane)

	// The checker's own gate being full (429) is never a verdict, never a failure and never a
	// use of the retry. Nothing sleeps here (the claiming transaction and the row lock would stay
	// open for it, and the lane's lease would run out under it): the lane stays taken until the
	// wait the checker named is over (30 seconds when it names none), the day's count is given
	// back, the row keeps its place with nothing changed, and the pass ends. The same address is
	// the next one asked, once the lane is free.
	started := w.now()
	res, probeErr := client.Check(ctx, row.Email, methods)
	var statusErr *reacher.StatusError
	if lane != domain.EmailValidationLaneWeb && stalledCheck(w.now().Sub(started), probeErr) {
		// R14: a port-25 check that took more than 12 seconds, or got no answer at all, is a stall of this server, noted whatever it answered; the second
		// within ten minutes makes the server rest. F4, G1: a stall never costs a person a try. What it answered that decides (safe, risky: stallDecides)
		// decides as any answer does, slow as it was; anything else (no answer, a refusal that came slowly, an unknown that says nothing) leaves its row
		// exactly as it was, the first stall included: its place in the line is the back of it (StalledAt), its tries, no wait, no note and no count. When
		// the first question after the rest shows port 25 good, the check that began the rest is that person's own, and he is charged it as one try
		// (chargeRestRow): the retry policy then ends him, and a person whose address always stalls ends, with every provider behind him decided.
		if probeErr != nil || !stallDecides(lane, res) {
			w.noteStallOf(ctx, workspaceID, vc, &row)
			// G2: the check reached a mail server (or waited on one): it keeps its place in the day's count. What is given back is what never reached one
			// (a 429 of the checker's own gate, a checker that could not be reached), below.
			release(false)
			return domain.EmailValidationDecision{LastError: row.LastError, StalledAt: w.now()}, nil
		}
		w.noteStall(ctx, workspaceID, vc)
	}
	if errors.As(probeErr, &statusErr) && statusErr.RateLimited() {
		// What a 429 holds. The checker's gate (email-validator/gate/default.conf in brg-crm) is ONE bucket and one question at a time for the whole
		// port-25 lane of one checker: every provider and Microsoft's mail server together; nothing in it is per provider. So a 429 of a checker's gate
		// rightly holds that server's whole port-25 slot, for Retry-After as it named it, and only that server's: the other servers are other gates, and
		// the browser lane has a bucket of its own. (Since the slot paces its starts as the gate counts them, AcquireProbeSlot, this is a fault of the
		// gate, not a thing the pace causes.)
		wait := emailValidationRateLimitWait
		if statusErr.RetryAfter > 0 {
			wait = statusErr.RetryAfter
		}
		if err := w.repo.HoldProbeSlot(ctx, workspaceID, token, w.now().Add(wait), true); err != nil {
			return domain.EmailValidationDecision{}, err
		}
		held = true
		return domain.EmailValidationDecision{LastError: "the checker's own limit was reached; asked again after its wait"}, nil
	}

	if probeErr != nil {
		if errors.Is(probeErr, reacher.ErrUnexpectedMethod) {
			// A FAULT THAT STOPS THE WORKER: rows wait, the status says why, and only a person's
			// successful Test connection clears it.
			release(true)
			if err := w.repo.SetBlocked(ctx, workspaceID, emailValidationBlockedMessage, w.now()); err != nil {
				return domain.EmailValidationDecision{}, err
			}
			_ = w.repo.RecordProbeResult(ctx, workspaceID, w.now(), emailValidationBlockedMessage)
			w.service.noteReachability(workspaceID, settings, false, emailValidationBlockedMessage)
			logged := w.logger.WithField("workspace_id", workspaceID)
			logged.Error("Email validation stopped: " + emailValidationBlockedMessage)
			return domain.EmailValidationDecision{}, nil
		}
		proxyEvery := false
		if vc.settings.ServerCount() > 1 && proxyFault(probeErr) {
			// F5, R13: with several servers a 502, 503, 504 or 530 is what stands in front of the checker saying it can not be reached: the server is found
			// down, whatever the person's address. Its next question waits 60 seconds, the person is left as he was (no try, and nobody asks a control inbox
			// for him: the control is the check of the checker, and the checker is not there), and another server takes him. With ONE server nothing
			// changes (R11): the control inbox decides below, as it always did.
			//
			// P1: the row goes to the back of its line as a stalled one does (the people behind it are decided), and the servers that drew the fault are kept
			// on it. When every server that can ask has drawn one, the proxies are no longer the checkers' fault but this address's (a gate that cuts a long
			// check with 504 does it on every server): the control inbox decides below, as it did before several servers: good, and it is the person's try
			// (the retry policy ends him); not good, and the checker is down, nobody is charged and the servers are counted again from none.
			if marks := withServer(row.ProxyServers, w.serverID()); !coversServers(marks, w.able) {
				release(true)
				_, text, _ := classifyProbeError(probeErr)
				w.holdDown(ctx, workspaceID, vc, text)
				return domain.EmailValidationDecision{LastError: text, StalledAt: w.now(), ProxyServer: w.serverID()}, nil
			}
			proxyEvery = true
		}
		// endsProxy: when the control inbox answered NOT good on a person who drew a proxy's fault everywhere, the checker is the one at fault, nobody is charged, and
		// the count of servers starts again. A proof that is only deferred (no slot for the control inbox just now: OwedServer) keeps the servers that drew the
		// fault: his next ask must cover them at once and be decided by the control that was asked meanwhile, not begin the count again (Q1).
		endsProxy := func(d domain.EmailValidationDecision, err error) (domain.EmailValidationDecision, error) {
			if proxyEvery && d.State == "" && d.OwedServer == 0 {
				d.ProxyReset = true
			}
			return d, err
		}
		if errors.Is(probeErr, reacher.ErrTimedOut) {
			// This address's own check did not answer in time (the call's deadline, or 524/504
			// cut it): not proof the checker is down. The check counted: it reached a mail server.
			release(false)
			return endsProxy(w.noAnswer(ctx, workspaceID, vc, lane, group, row, "the check of this address timed out", false))
		}
		if errors.As(probeErr, &statusErr) && statusErr.Code >= 500 {
			// A 5xx (other than 524 and 504, which are timeouts above) proves nothing yet: one
			// address can make the checker fail every time while every other address is answered.
			// The control inbox decides, in its own slot (owed if none is free): safe, and the fault
			// is this address's - its try, one retry, then "no answer"; not safe, and the checker is
			// down - no try is used and the lane waits. A refused connection, a TLS fault or a
			// refused token never gets here: it stays the checker's at once.
			_, text, _ := classifyProbeError(probeErr)
			release(false)
			return endsProxy(w.serverFault(ctx, workspaceID, vc, lane, group, row, text))
		}
		// The checker is down or refuses us: no try is used, nothing ends, the row keeps its place
		// (no address, no token in the text) and asks again at the lane's next slot.
		_, text, _ := classifyProbeError(probeErr)
		release(true)
		if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, w.now(), text); recordErr != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe failure")
		}
		w.service.noteReachability(workspaceID, settings, false, text)
		// The server is down (no connection, a refused token): with several servers it waits before its next question (R13), its own lease held.
		w.holdDown(ctx, workspaceID, vc, "")
		return domain.EmailValidationDecision{LastError: text}, nil
	}
	if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, w.now(), ""); recordErr != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe success")
	}
	w.service.noteReachability(workspaceID, settings, true, "")

	if lane == domain.EmailValidationLaneMicrosoftMail && res.Outcome == reacher.OutcomeUnknown && res.ErrorText != "" {
		// Microsoft's mail server said why in a temporary error: a refusal of us, or its special answer.
		if d, handled, err := w.mailErrorText(ctx, workspaceID, vc, row, group, res, now, release); handled {
			return d, err
		}
	}
	if res.ProberTrouble != "" {
		// The probe could not judge (its browser crashed, or it could not reach the mailbox's
		// server): never a verdict in any group.
		text := "the probe's browser failed"
		if res.ProberTrouble == reacher.ProberTroubleNoConnect {
			text = "the probe could not reach the mail server"
		}
		release(false)
		// Only the headless trouble (its browser crashed or met a page it does not know) is what the
		// group's unknown page policy covers; no_connect is not.
		return w.noAnswer(ctx, workspaceID, vc, lane, group, row, text, res.ProberTrouble == reacher.ProberTroubleHeadless)
	}
	// acceptsAll: a "safe" at hotmail.com, hotmail.fr or hotmail.nl whose control stays bad after a rest is read as at any server that
	// accepts every address (mailHotmailSafe).
	acceptsAll := false
	if lane == domain.EmailValidationLaneMicrosoftMail && res.Outcome == reacher.OutcomeSafe && domain.EmailValidationHotmailControlDomain(row.Email) {
		// A "safe" at one of the three domains that Reacher does not test for a catch-all says something only while the made-up
		// control at hotmail.com is good and fresh: before that nobody is decided on it, and it confirms nobody.
		d, handled, readAsAcceptsAll, err := w.mailHotmailSafe(ctx, workspaceID, vc)
		if handled {
			return d, err
		}
		acceptsAll = readAsAcceptsAll
	} else if lane == domain.EmailValidationLaneMicrosoftMail && res.Outcome == reacher.OutcomeSafe {
		// C9: a plain "safe" at outlook.com and the other Microsoft names proves nothing (9 of 27 invented outlook.com addresses were taken for a moment on
		// 13 December, on both checkers; a real mailbox there answers with the special answer, which is not "safe" and takes the path of mailErrorText
		// above). It is read as "this mail server accepts every address": passed as risky, reason accepts_all, it confirms nobody who waits (no
		// mailConfirm below), does not start the count of refusals over, and is no limit of the 50 a day (that is for the reading at hotmail.com). The
		// three hotmail names, the special answer and the browser lane are as they were. It holds with one server as with several.
		acceptsAll = true
	}
	if err := w.repo.NoteAnswered(ctx, workspaceID, w.now()); err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not reset the no-answer streak")
	}
	w.noteLaneCheck(ctx, workspaceID, vc, lane, row, true)
	if lane == domain.EmailValidationLaneMicrosoftMail && res.Outcome == reacher.OutcomeSafe && !acceptsAll {
		// A good answer of the mail-server lane shows that Microsoft's server still answers us: the "invalid"
		// answers that wait for one are confirmed. Only "safe" does (see mailGoodAnswer): a "risky" confirms nobody and
		// does not start the count of refusals over, and it is no refusal either.
		w.mailConfirm(ctx, workspaceID, vc, now)
	}

	at := w.now()
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, Detail: res.Detail(), Suggestion: res.Suggestion,
		Attempts: row.Attempts + 1, CheckedAt: at, Day: vc.day(at),
		ProviderGroup: group, Lane: lane, Doubts: row.Doubts,
	}
	switch res.Outcome {
	case reacher.OutcomeSafe:
		if !settings.SafeProvesMailboxOf(group) || acceptsAll {
			// Ops' control: at these providers a safe answer proves the mailbox; everywhere else
			// the server accepts every address and bounces later, so it proves nothing. Nor does it at hotmail.com, hotmail.fr and
			// hotmail.nl while their made-up control stays bad after a rest: Microsoft accepts every address there.
			d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultRisky
			d.ReasonCode, d.Reason = domain.EmailValidationReasonAcceptsAll, "This mail server accepts every address, so we can't confirm the mailbox"
			break
		}
		d.State, d.Result = passState(row.JobKind), domain.EmailValidationResultSafe
	case reacher.OutcomeRisky:
		if lane == domain.EmailValidationLaneMicrosoftMail && mailRefusalInDisguise(res) {
			// A role name that Microsoft refused (see mailRefusalInDisguise): handled exactly like "invalid".
			release(false)
			return w.mailInvalid(ctx, workspaceID, vc.settings, row, group, vc.day(at), at)
		}
		if hasSubReason(res, reacher.SubFullInbox) {
			// Also on a server that accepts every address: "full" is said about this mailbox. The
			// trust guard is not asked: it is there for the checker's "does not exist".
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonFullMailbox, "The mailbox is full"
			break
		}
		d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultRisky, riskyReason(res)
		d.Reason = "Passed with a caveat: " + strings.ReplaceAll(d.ReasonCode, "_", " ")
	case reacher.OutcomeInvalid:
		if res.Skipped() {
			// No mailbox was asked (the checker found no mail server for the domain, or could
			// not parse the address). Our own DNS check - the rules stage's, which sent this row
			// on - said the domain takes mail, so the row may not be rejected on it: no answer
			// about this address, the row's try. The checker itself answered, so it needs no
			// proof; the second time the group's unknown policy ends it.
			return w.noAnswerDecision(settings, row, group, lane, at, vc.day(at), "The checker asked no mailbox about this address"), nil
		}
		if lane == domain.EmailValidationLaneMicrosoftMail {
			// Microsoft's server refusing US is answered "invalid" with no text, exactly as a dead mailbox is
			// (the makers' issue #1684): the answer cannot show which. Nobody is rejected on it until a later
			// good answer of the lane shows that the server still answers us.
			release(false)
			return w.mailInvalid(ctx, workspaceID, settings, row, group, vc.day(at), at)
		}
		// The guard may need the control inbox, which takes a probe slot of its own: this
		// probe's slot is given back first (the check itself is done and counted), so the lane is
		// free for it. Releasing twice is harmless - the token no longer names a lease.
		release(false)
		return w.invalidThroughGuard(ctx, workspaceID, vc, row, group, lane, d, at, invalidReason(res))
	default:
		// A real unknown of a group the checker can judge: the group's own policy says whether
		// the one retry ends in a reject or in an address added as not checked.
		d = w.unknownDecision(settings, row, d, at, "The mail server gave no answer", domain.EmailValidationReasonUnknown)
	}
	return d, nil
}

// invalidThroughGuard acts on an "invalid" answer through the whole trust guard as before (the control inbox, our
// IP on the block list, the group's brake): the row is rejected as invalid, or - when the guard doubts the
// answer - it keeps its state and its tries and is asked again later, never rejected on a doubt. d is the
// decision so far (what the check was), reason the words of the reject.
func (w *EmailValidationWorker) invalidThroughGuard(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow, group, lane string, d domain.EmailValidationDecision, at time.Time, reason string) (domain.EmailValidationDecision, error) {
	// F8: an "invalid" of a check that was asked at the old address of this server (another process has seen the new one, and the row forgot what the old
	// one taught it) is nothing in the doubt path too, not only where it would reject its person (B2): it adds no doubt, delays nobody (no time he is not
	// asked before) and rejects nobody. The same test the write makes, made first, so that the brake and the doubt never read an answer of the old address.
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(at))
	if err != nil {
		return domain.EmailValidationDecision{}, err
	}
	if gate.AskedHost != "" && gate.AskedHost != domain.EmailValidationEndpointKey(vc.settings.EndpointURL) {
		return domain.EmailValidationDecision{LastError: domain.EmailValidationStaleAddressText}, nil
	}
	verdict, why, err := w.doubt(ctx, workspaceID, vc, group)
	if err != nil {
		return domain.EmailValidationDecision{}, err
	}
	switch verdict {
	case doubtListed, doubtControlNotAsked, doubtControlNotSafe:
		// The probe box, not the address: the row keeps its place and its tries, nothing is
		// decided, and the lane waits (a listed IP and a failed control check each hold the
		// asking, see probeLane). A control check that could not be asked for just now is owed.
		if verdict == doubtControlNotAsked {
			if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
				return domain.EmailValidationDecision{}, err
			}
		}
		return domain.EmailValidationDecision{LastError: "could not be checked: " + why}, nil
	case doubtInDoubt, doubtBrake:
		if verdict == doubtBrake && row.Doubts >= domain.EmailValidationDoubtLimit {
			// Six doubts about 14 hours long never settled it (the brake's window does not move
			// when the last people of a group are all really invalid): the row ends, rejected as
			// in_doubt - never as invalid, never added as not checked.
			d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInDoubt, domain.EmailValidationInDoubtReason
			return d, nil
		}
		// "Invalid" is acted on only when the whole guard holds: the row keeps its state and
		// its tries and is asked again later, never rejected on it.
		retryAt := at.Add(emailValidationDoubtWait(row.Doubts))
		return domain.EmailValidationDecision{
			State: row.State, Attempts: row.Attempts, Doubts: row.Doubts + 1, RetryAt: &retryAt,
			LastError: "could not be checked: " + why, ProviderGroup: group, Lane: lane,
		}, nil
	}
	d.State, d.ReasonCode, d.Reason = domain.EmailValidationRowRejected, domain.EmailValidationReasonInvalid, reason
	return d, nil
}

// emailValidationDoubtWait is how long a row whose "invalid" was doubted for the nth time waits:
// 15 minutes, doubling, at most 6 hours.
func emailValidationDoubtWait(doubts int) time.Duration {
	wait := emailValidationDoubtFirst
	for i := 0; i < doubts && wait < emailValidationDoubtMax; i++ {
		wait *= 2
	}
	if wait > emailValidationDoubtMax {
		wait = emailValidationDoubtMax
	}
	return wait
}

// retryWait is how long a first check without an answer waits for the second: the integration's wait,
// and on the Microsoft lane at least its own.
func retryWait(settings *domain.EmailValidationSettings, lane string) time.Duration {
	wait := time.Duration(settings.EffectiveUnknownRetryMinutes()) * time.Minute
	if domain.EmailValidationLaneHasStop(lane) {
		if own := settings.StopLimitsOf(lane).Rests.SecondTry(); wait < own {
			return own
		}
	}
	return wait
}

// unknownDecision is how an answer that was not one ends a row's try: the first time the row waits
// for its retry (after the integration's wait), the second time its group's unknown policy ends
// it - rejected under rejectCode, or added as not checked. what names the cause in words.
func (w *EmailValidationWorker) unknownDecision(settings *domain.EmailValidationSettings, row domain.EmailValidationClaimedRow, d domain.EmailValidationDecision, at time.Time, what, rejectCode string) domain.EmailValidationDecision {
	d.Attempts = row.Attempts + 1
	if row.Attempts == 0 {
		retryAt := at.Add(retryWait(settings, d.Lane))
		d.State, d.RetryAt = domain.EmailValidationRowRetry, &retryAt
		d.Reason = what + "; it will be asked again later"
		return d
	}
	if settings.UnknownPolicyOf(d.ProviderGroup) == domain.EmailValidationUnknownRejectAfterRetry {
		d.State, d.ReasonCode = domain.EmailValidationRowRejected, rejectCode
		d.Reason = what + " twice"
		return d
	}
	d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultNotChecked, domain.EmailValidationReasonNotChecked
	d.Reason = what + " twice, so it was added without a check"
	return d
}

// noAnswerDecision is the decision for an address nothing answered for: one retry after the
// integration's wait, then the group's unknown policy, with reason "no answer".
func (w *EmailValidationWorker) noAnswerDecision(settings *domain.EmailValidationSettings, row domain.EmailValidationClaimedRow, group, lane string, at time.Time, day, what string) domain.EmailValidationDecision {
	d := domain.EmailValidationDecision{
		Stage: domain.EmailValidationStageProbe, CheckedAt: at, Day: day, ProviderGroup: group, Lane: lane, Doubts: row.Doubts,
	}
	return w.unknownDecision(settings, row, d, at, what, domain.EmailValidationReasonNoAnswer)
}

// noAnswer is what a check that gave no answer about its address comes to: the checker is proved
// good first, with the control inbox (fresh, or asked now). Only then is it the row's try; if the
// control inbox does not answer safe the checker is not trusted just now, no try is used and
// nothing ends; if it could not be asked for just now, the same, and the check is owed.
//
// unknownPage says the trouble was the probe's headless one (its browser crashed or the provider
// showed it a page it does not know): the group's unknown page policy then decides the second
// time - no_answer (the default) goes on to the group's unknown policy, not_checked adds the
// address as not checked.
func (w *EmailValidationWorker) noAnswer(ctx context.Context, workspaceID string, vc *validationContext, lane, group string, row domain.EmailValidationClaimedRow, what string, unknownPage bool) (domain.EmailValidationDecision, error) {
	var proof controlAnswer
	several := vc.settings.ServerCount() > 1
	if several {
		// R13: a server that is down never uses up a person's try. With several servers the control inbox is asked now, through the server that failed:
		// an answer from minutes ago proves nothing about a server that may have gone down since. ONE question: askCanary alone (control() asks it
		// itself when its answer is stale, and a second question right after it finds no slot and leaves the control owed). When the timeout of this
		// person at THIS server was marked as owed a proof and the control inbox has answered safe since (C3), that is the proof: the next timeout is the
		// person's try. Without it a server whose control can never get a slot right after a check (one a minute) would ask for a fresh control after
		// every timeout for ever, and the person would never end.
		if proven, err := w.owedProofHolds(ctx, workspaceID, vc, row); err != nil {
			return domain.EmailValidationDecision{}, err
		} else if proven {
			proof = controlSafe
		} else {
			proof = w.askCanary(ctx, workspaceID, vc)
		}
	} else {
		// Alone, the control inbox's fresh minutes stand, as they always did.
		proof = w.control(ctx, workspaceID, vc)
	}
	switch proof {
	case controlNotAsked:
		if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
			return domain.EmailValidationDecision{}, err
		}
		if several {
			return w.owedProof(), nil
		}
		return domain.EmailValidationDecision{LastError: what + "; the control inbox could not be asked just now"}, nil
	case controlNotSafe:
		return domain.EmailValidationDecision{LastError: what + "; the control inbox did not answer safe, so the checker is not trusted just now"}, nil
	}
	w.noteNoAnswer(ctx, workspaceID, vc)
	stop := w.noteLaneCheck(ctx, workspaceID, vc, lane, row, false)
	if lane == domain.EmailValidationLaneMicrosoftMail {
		// The control inbox may have answered minutes before the checker went down. This lane asks several times a minute
		// and rests after six silent checks, so the inbox is asked afresh before its next check.
		if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
			return domain.EmailValidationDecision{}, err
		}
	}
	at := w.now()
	if unknownPage && row.Attempts > 0 && vc.settings.UnknownPagePolicyOf(group) == domain.EmailValidationUnknownPageNotChecked {
		d := domain.EmailValidationDecision{
			Stage: domain.EmailValidationStageProbe, CheckedAt: at, Day: vc.day(at), ProviderGroup: group, Lane: lane, Doubts: row.Doubts,
			Attempts: row.Attempts + 1,
		}
		d.State, d.Result, d.ReasonCode = passState(row.JobKind), domain.EmailValidationResultNotChecked, domain.EmailValidationReasonNotChecked
		d.Reason = "The provider showed the checker a page it doesn't know"
		return d, nil
	}
	return afterLaneRest(w.noAnswerDecision(vc.settings, row, group, lane, at, vc.day(at), "The checker gave no answer about this address"), stop), nil
}

// afterLaneRest moves the second check of the row whose missing answer stopped the Microsoft lane
// behind the lane's rest. The row is held by its worker, so the stop's own move skips it; the resume
// (ResumeLane) moves everybody's, whoever left them where they are, and is what holds if this does not.
func afterLaneRest(d domain.EmailValidationDecision, stop domain.EmailValidationLaneCheckResult) domain.EmailValidationDecision {
	if !stop.Stopped || d.State != domain.EmailValidationRowRetry {
		return d
	}
	if after := stop.RestUntil.Add(domain.EmailValidationLaneRetryAfterRest); d.RetryAt == nil || d.RetryAt.Before(after) {
		d.RetryAt = &after
	}
	return d
}

// emailValidationFaultOwed is the last error of a row the checker failed on (a 5xx) while the
// control inbox could not be asked for just now: the proof is owed, the row keeps its place.
const emailValidationFaultOwed = "the checker failed on this address; the control inbox could not be asked just now"

// faultOwedMarker is that last error as server `server` writes it: it names the server (for server 1 it is the text it always was). The marker says
// whose proof is owed, and only the server it names may read it as its own proof (C2): a control inbox of another server that is "good, none owed"
// proves nothing about this one's failure.
func faultOwedMarker(server int) string {
	if server <= domain.EmailValidationFirstServerID {
		return emailValidationFaultOwed
	}
	return fmt.Sprintf("%s (server %d)", emailValidationFaultOwed, server)
}

// owedProof is the decision that leaves a row as it is with the proof of this server's failure owed: its marker names the server, and the server
// and the moment are on the row (a person owed a proof is left to that server for a while).
func (w *EmailValidationWorker) owedProof() domain.EmailValidationDecision {
	return domain.EmailValidationDecision{LastError: faultOwedMarker(w.serverID()), OwedServer: w.serverID(), OwedAt: w.now()}
}

// owedProofHolds says the failure marked on this row was this server's and its proof has been given since: the control inbox of this server answered
// safe after the marked failure and none is owed. The control inbox's state is the server's own, and the owed flag is set with the marker and
// cleared only by an answer of the control inbox (RecordCanary), so "good and none owed" is an answer given AFTER the marked failure, never some
// minutes before it. A marker of another server is nothing of this one's.
func (w *EmailValidationWorker) owedProofHolds(ctx context.Context, workspaceID string, vc *validationContext, row domain.EmailValidationClaimedRow) (bool, error) {
	if row.LastError != faultOwedMarker(w.serverID()) {
		return false, nil
	}
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return false, err
	}
	// B3: the proof is a safe answer of the control inbox that is YOUNGER than the moment the proof was marked owed, and none is owed since: "good and
	// none owed" is not enough, for an answer from before the failure proves nothing about it.
	if row.OwedAt != nil && (gate.CanaryAt == nil || !gate.CanaryAt.After(*row.OwedAt)) {
		return false, nil
	}
	return !gate.CanaryWanted && gate.CanaryOK != nil && *gate.CanaryOK, nil
}

// serverFault is what a 5xx of the checker (other than 524 and 504) comes to. It proves nothing
// yet: one address can make the checker fail every time while every other address is answered.
// The control inbox is asked afresh (an answer from before the fault proves nothing now), in its
// own slot:
//   - it answers safe: the fault is this address's, the row's try (one retry, then "no answer");
//   - it does not: the checker is down, no try is used, nothing ends, the lane waits (D5);
//   - no slot for it just now: the proof is owed, the row keeps its place and its tries. When the
//     owed check has answered safe and the SAME row fails again, the fault is this address's: the
//     control inbox was answered after its first failure, and the pace gives no slot right after
//     a check, so asking it every time the row fails would never come to an end.
func (w *EmailValidationWorker) serverFault(ctx context.Context, workspaceID string, vc *validationContext, lane, group string, row domain.EmailValidationClaimedRow, text string) (domain.EmailValidationDecision, error) {
	proven, err := w.owedProofHolds(ctx, workspaceID, vc, row)
	if err != nil {
		return domain.EmailValidationDecision{}, err
	}
	if !proven {
		switch w.askCanary(ctx, workspaceID, vc) {
		case controlNotAsked:
			if err := w.repo.SetCanaryWanted(ctx, workspaceID, true); err != nil {
				return domain.EmailValidationDecision{}, err
			}
			return w.owedProof(), nil
		case controlNotSafe:
			if recordErr := w.repo.RecordProbeResult(ctx, workspaceID, w.now(), text); recordErr != nil {
				w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a probe failure")
			}
			w.service.noteReachability(workspaceID, vc.settings, false, text)
			return domain.EmailValidationDecision{LastError: text}, nil
		}
	}
	w.noteNoAnswer(ctx, workspaceID, vc)
	stop := w.noteLaneCheck(ctx, workspaceID, vc, lane, row, false)
	at := w.now()
	return afterLaneRest(w.noAnswerDecision(vc.settings, row, group, lane, at, vc.day(at), "The checker failed on this address"), stop), nil
}

// noteLaneCheck records one check of the Microsoft (web) lane, answered or not, in the window of
// its address, and stops the lane when the window's limit is passed: more than web_stop_max (5) of
// the last 30 checks of every Microsoft domain except outlook.com, or more than
// web_stop_outlook_max (15) of the last 30 of outlook.com. A check without an answer is a page the
// checker doesn't know (or a crashed browser), a timeout or no connection; a 429 and a checker that
// is down are never recorded here: they say nothing about the lane's mailboxes. A second check (the
// address was asked before) is recorded and counted like a first one (the owner's decision of 13
// December: stop them too when Microsoft stays silent), and can stop the lane with the same rest; it is
// stored as a second check, so it is no proof for the second checks that wait for first checks. A
// stopped lane stays stopped, also after a restart of the server, until its rest is over or a workspace
// owner starts it by hand; port 25 goes on and nothing about the Microsoft rows is decided.
func (w *EmailValidationWorker) noteLaneCheck(ctx context.Context, workspaceID string, vc *validationContext, lane string, row domain.EmailValidationClaimedRow, answered bool) domain.EmailValidationLaneCheckResult {
	if !domain.EmailValidationLaneHasStop(lane) {
		return domain.EmailValidationLaneCheckResult{}
	}
	second := row.Attempts > 0
	if second {
		if err := w.repo.RecordLaneSecondTry(ctx, workspaceID, lane, answered); err != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not count a second check of the Microsoft lane")
		}
	}
	res, err := w.repo.RecordLaneCheck(ctx, workspaceID, lane, domain.EmailValidationLaneWindowOf(row.Email), w.now(), answered, second, vc.settings.StopLimitsOf(lane))
	if err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a check of the Microsoft lane")
		return domain.EmailValidationLaneCheckResult{}
	}
	w.logLaneStopped(workspaceID, lane, res)
	return res
}

// logRestOver logs, once (only the worker whose ResumeLane did it gets here), that a stopped Microsoft lane went on by itself when its rest was over:
// the reason it had stopped for, and how long it rested. No address.
func logRestOver(logged logger.Logger, lane string, gate domain.EmailValidationGate) {
	_, hours := gate.LaneStopped(lane)
	logged.WithField("lane", lane).WithField("rest_hours", hours).Info("Email validation: the rest of the Microsoft lane is over, its checks go on; it had stopped for this reason: " + laneStopWhy(gate, lane))
}

// laneStopWhy says in words why the lane stopped: the reason a stop that is no count of checks gives, else the count that made it.
func laneStopWhy(gate domain.EmailValidationGate, lane string) string {
	silent, of, window, reason := gate.Mail.StoppedSilent, gate.Mail.StoppedOf, gate.Mail.StoppedWindow, gate.Mail.StopReason
	if lane == domain.EmailValidationLaneWeb {
		silent, of, window, reason = gate.WebStoppedSilent, gate.WebStoppedOf, gate.WebStoppedWindow, ""
	}
	if reason != "" {
		return reason
	}
	which := "the Microsoft domains besides outlook.com"
	if window == domain.EmailValidationLaneWindowB {
		which = "outlook.com"
	}
	return fmt.Sprintf("%d of the last %d checks of %s got no answer", silent, of, which)
}

// logLaneStopped logs, as an error and without an address, that a check recorded for the lane stopped it.
func (w *EmailValidationWorker) logLaneStopped(workspaceID, lane string, res domain.EmailValidationLaneCheckResult) {
	if !res.Stopped {
		return
	}
	count, which := res.A, "the Microsoft domains besides outlook.com"
	if res.StoppedBy == domain.EmailValidationLaneWindowB {
		count, which = res.B, "outlook.com"
	}
	w.logger.WithField("workspace_id", workspaceID).WithField("lane", lane).Error(fmt.Sprintf(
		"Email validation stopped the Microsoft lane: %d of the last %d checks of %s got no answer (more than %d); it rests %d hours and goes on by itself at %s",
		count.Silent, count.Of, which, count.Max, res.RestHours, res.RestUntil.UTC().Format(time.RFC3339)))
}

// noteNoAnswer records a probe attempt without an answer; the streak it answers is what asks
// for the control inbox after five of them.
func (w *EmailValidationWorker) noteNoAnswer(ctx context.Context, workspaceID string, vc *validationContext) {
	if _, err := w.repo.NoteNoAnswer(ctx, workspaceID, w.now()); err != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record a check without an answer")
	}
}

// doubtVerdict is what the trust guard made of an "invalid" answer.
type doubtVerdict int

const (
	// doubtNone: the whole guard holds, the invalid may be acted on.
	doubtNone doubtVerdict = iota
	// doubtInDoubt: the block list can't tell: the answer is not acted on.
	doubtInDoubt
	// doubtBrake: the group's brake holds (too many of its last answers were invalid): the answer
	// is not acted on, and after the sixth doubt the row ends as in_doubt.
	doubtBrake
	// doubtListed: zen.spamhaus.org lists the probe's IP.
	doubtListed
	// doubtControlNotAsked: the control inbox could not be asked just now (no slot).
	doubtControlNotAsked
	// doubtControlNotSafe: the control inbox was asked and did not answer safe.
	doubtControlNotSafe
)

// doubt is the trust guard of an "invalid" answer (Build B's doubt, crm_smtp_probe.py lines
// 770-788, with the final numbers of rule 10): an invalid may be acted on only when ALL hold -
// zen.spamhaus.org gives a definite all-clear for the probe's IP, the control inbox answered
// safe within the last 15 minutes, and the group's last answers are not mostly invalid. It
// says which of them did not, and why in words ("" when the invalid may be acted on).
func (w *EmailValidationWorker) doubt(ctx context.Context, workspaceID string, vc *validationContext, group string) (doubtVerdict, string, error) {
	settings := vc.settings
	verdict := w.service.zenVerdict(ctx, probeIPOf(settings))
	switch {
	case verdict.Listed != nil && *verdict.Listed:
		return doubtListed, "the probe's IP is listed on zen.spamhaus.org", nil
	case verdict.CantTell || verdict.Listed == nil:
		return doubtInDoubt, "the block list gave no usable answer for the probe's IP", nil
	}
	switch w.control(ctx, workspaceID, vc) {
	case controlNotAsked:
		return doubtControlNotAsked, "the control inbox could not be asked just now", nil
	case controlNotSafe:
		return doubtControlNotSafe, "the control inbox did not answer safe", nil
	}
	answers, invalid, err := w.repo.GroupAnswerWindow(ctx, workspaceID, group, emailValidationBrakeWindow)
	if err != nil {
		return doubtNone, "", err
	}
	if invalid >= emailValidationBrakeMin && float64(invalid) >= emailValidationBrakeShare*float64(answers) {
		return doubtBrake, fmt.Sprintf("too many invalid answers for %s addresses (%d of the last %d)", emailValidationGroupWord(group), invalid, answers), nil
	}
	return doubtNone, "", nil
}

// controlAnswer is what asking for the control inbox came to.
type controlAnswer int

const (
	// controlNotAsked: no slot was to be had just now (single flight, pace, the day's cap of
	// another caller): nothing was asked, so nothing is recorded and nothing counts.
	controlNotAsked controlAnswer = iota
	// controlSafe: the inbox answered safe, now or within its fresh minutes.
	controlSafe
	// controlNotSafe: it was asked and did not answer safe.
	controlNotSafe
)

// control proves the checker with the control inbox: a safe answer within the last 15 minutes
// stands and the inbox is not asked again; otherwise it is asked now, in the slot of ITS OWN
// lane (whatever lane the caller works for: that lane's single flight and pace hold), and only an
// answer that came back is recorded.
func (w *EmailValidationWorker) control(ctx context.Context, workspaceID string, vc *validationContext) controlAnswer {
	gate, err := w.repo.GateState(ctx, workspaceID, vc.day(w.now()))
	if err != nil {
		return controlNotAsked
	}
	if gate.CanaryOK != nil && *gate.CanaryOK && gate.CanaryAt != nil && w.now().Sub(*gate.CanaryAt) <= emailValidationCanaryFresh {
		return controlSafe
	}
	return w.askCanary(ctx, workspaceID, vc)
}

// askCanary asks the probe about the control inbox (the workspace's known-good address), paced
// like any check but not counted against the day. The control check adds nobody, so what its
// provider's own settings say does not apply to it: it always gets at least one check a minute
// (a group switched off, with a pace of 0 or asked less than once a minute would otherwise hold it
// back, and every lane with it), and it is always asked by the method of its group's DEFAULT
// (SMTP over port 25), never the browser or "off" the group is set to.
func (w *EmailValidationWorker) askCanary(ctx context.Context, workspaceID string, vc *validationContext) controlAnswer {
	settings := vc.settings
	if w.restBegun.Load() {
		return controlNotAsked // R14: this server rests: nothing is asked of it, controls included
	}
	address := settings.ControlAddressOf()
	group := domain.EmailValidationGroupOf(address, nil)
	canaryLane := domain.EmailValidationLanePort25
	timeout := w.probeTimeout
	pace := settings.GroupPaceOf(group)
	if pace < emailValidationControlMinPace {
		pace = emailValidationControlMinPace
	}
	now := w.now()
	token := w.service.newToken()
	slot, err := w.repo.AcquireProbeSlot(ctx, workspaceID, domain.EmailValidationSlotRequest{
		Now: now, Lane: canaryLane, LanePace: settings.MailLanePerMinuteOf(), Group: settings.ControlPaceGroup(group), GroupPace: pace,
		Lease: timeout + emailValidationLeaseMargin, Day: vc.day(now), Token: token, DontCount: true,
	})
	if err != nil || !slot.Acquired {
		return controlNotAsked
	}
	held := false
	defer func() {
		if !held {
			_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, false)
		}
	}()
	client := w.service.reacherClient(settings)
	client.Timeout = timeout
	started := w.now()
	res, err := client.CheckAs(ctx, address, reacher.SMTPMethods(), reacher.CheckKindKnownGood)
	var statusErr *reacher.StatusError
	stalled := stalledCheck(w.now().Sub(started), err)
	if stalled && w.noteStall(ctx, workspaceID, vc) {
		// R14: this check was the stall that makes the server rest: the control inbox is not trusted just now, and nothing is recorded about it.
		return controlNotSafe
	}
	if errors.As(err, &statusErr) && statusErr.RateLimited() {
		// The checker's own gate is full: the inbox was not asked about, so there is no answer
		// to record. The lane is held for the wait it named, like any check.
		wait := emailValidationRateLimitWait
		if statusErr.RetryAfter > 0 {
			wait = statusErr.RetryAfter
		}
		if holdErr := w.repo.HoldProbeSlot(ctx, workspaceID, token, w.now().Add(wait), false); holdErr == nil {
			held = true
		}
		return controlNotAsked
	}
	if err != nil {
		// The checker gave no answer at all (it is down, refuses us, or failed): that says nothing
		// about the control inbox, so no failed control check is recorded - the caller treats the
		// checker as down, which holds nothing back for five minutes and asks again at the pace. The server that failed, which was the one asked
		// (R13: the control inbox is asked through the server that failed), is found down: with several servers it waits 60 seconds, its own
		// lease held, and the person whose check it was loses no try.
		_ = w.repo.ReleaseProbeSlot(ctx, workspaceID, token, false)
		held = true
		_, text, _ := classifyProbeError(err)
		w.holdDown(ctx, workspaceID, vc, text)
		return controlNotSafe
	}
	ok := res.Outcome == reacher.OutcomeSafe && res.ProberTrouble == ""
	if recordErr := w.asked(vc).RecordCanary(ctx, workspaceID, w.now(), ok); recordErr != nil {
		w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not record the control inbox's answer")
	}
	if ok {
		// A safe answer of the control inbox proves the checker: the checks without an answer
		// before it are not a streak any more, so not every next address costs a control check.
		if err := w.repo.NoteAnswered(ctx, workspaceID, w.now()); err != nil {
			w.logger.WithField("workspace_id", workspaceID).Warn("Email validation could not reset the no-answer streak")
		}
		return controlSafe
	}
	return controlNotSafe
}

// probeIPOf is the address of the server the settings are for, asked about on the block lists. Only the first server has a default (the dedicated box
// the fork was set up with): a server of the list never silently uses another's address, and with none (it can not be saved so) nothing can be told.
func probeIPOf(settings *domain.EmailValidationSettings) string {
	if ip := strings.TrimSpace(settings.ProbeIP); ip != "" {
		return ip
	}
	if settings.ServerID() == domain.EmailValidationFirstServerID {
		return DefaultProbeIP
	}
	return ""
}

// forgetOldAddress is "another address is another sender": before this server's next question, when the address it is asked through is not the one its
// row last asked through, what the row learned is from the old address and is forgotten (once: the address is kept). It holds with one server configured too,
// which is the one thing that does (see ForgetAddress). The log names the server when there is more than one, and never an address.
func (w *EmailValidationWorker) forgetOldAddress(ctx context.Context, workspaceID string, vc *validationContext, logged logger.Logger) {
	key := domain.EmailValidationEndpointKey(vc.settings.EndpointURL)
	if key == "" {
		return
	}
	forgotten, err := w.repo.ForgetAddress(ctx, workspaceID, key, w.now())
	if err != nil {
		logged.WithField("error", err.Error()).Warn("Email validation could not look at the address its checker server is asked through")
		return
	}
	if forgotten {
		logged.Warn("Email validation: the address of this checker server changed, so what its state had learned (the control inbox, the refusals in a row, the made-up controls, the block-list look, the answers that waited for a good one) is from another sender and was forgotten")
	}
}
