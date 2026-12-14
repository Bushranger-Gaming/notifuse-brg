package queue

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/emailerror"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// defaultRatePerMinute is the rate of an email integration whose limit is not set.
const defaultRatePerMinute = domain.DefaultEmailRatePerMinute

// orphanBatchSize is how many rows of unknown integrations one orphan pass handles.
const orphanBatchSize = 50

// EmailQueueWorkerConfig holds configuration for the worker pool
type EmailQueueWorkerConfig struct {
	WorkerCount  int           // Number of workspaces processed in parallel (default: 5)
	PollInterval time.Duration // How often to poll for new work (default: 1s)
	BatchSize    int           // Most rows one email integration fetches per round (default: 200)
	MaxRetries   int           // Max retry attempts before permanent failure (default: 3)

	// Emails sent at once per email integration. SMTP has its own setting because each
	// email opens its own connection, and relays often limit how many they accept.
	SendConcurrency     int // default: 10
	SMTPSendConcurrency int // default: 1

	// RoundWindow is how far ahead a round dispatches. An integration fetches what its
	// rate allows in this window, up to BatchSize, and stops dispatching once its next
	// token falls due after it. The round ends when every lane's sends are done, so
	// slow sends, workspaces beyond WorkerCount and a full orphan pass lengthen it, and
	// a lane that reaches BatchSize first waits for the rest of the round and the next
	// poll tick.
	RoundWindow time.Duration // default: 2s

	// Stop lets the sends in flight finish for ShutdownGrace, then cancels them and
	// waits at most AbortWait more for those that ignore cancellation (SMTP).
	ShutdownGrace time.Duration // default: 10s
	AbortWait     time.Duration // default: 5s

	// HistoryWriteTimeout is how long one write of a message's history row may take. A write
	// is one statement on one row and takes milliseconds; one that waits longer is waiting for
	// a lock somebody else holds, and waits for as long as they hold it: with nothing logged,
	// and with the place of the email that made it, which on an SMTP integration is the only
	// one, so the integration sends nothing meanwhile.
	HistoryWriteTimeout time.Duration // default: 5s

	// OrphanCheckInterval is how often each workspace is checked for rows whose email
	// integration no longer exists.
	OrphanCheckInterval time.Duration // default: 1 minute

	// Circuit breaker settings
	CircuitBreakerThreshold int           // Provider errors before opening circuit (default: 5)
	CircuitBreakerCooldown  time.Duration // Time before a probe send is let through (default: 1 minute)

	// Retention for entries that spent every attempt. They are kept so the
	// recipients they name can be retried, and they hold one compiled email each,
	// so they cannot be kept indefinitely. Seven days matches the lifetime of the
	// web-identify token baked into that email: nothing recoverable is discarded,
	// and no live credential outlives its own validity.
	TerminalRetentionDays int           // default: 7
	CleanupInterval       time.Duration // how often the sweep may run (default: 1 hour)
}

// DefaultWorkerConfig returns sensible default configuration
func DefaultWorkerConfig() *EmailQueueWorkerConfig {
	return &EmailQueueWorkerConfig{
		WorkerCount:             5,
		PollInterval:            1 * time.Second,
		BatchSize:               200,
		MaxRetries:              3,
		SendConcurrency:         10,
		SMTPSendConcurrency:     1,
		RoundWindow:             2 * time.Second,
		ShutdownGrace:           10 * time.Second,
		AbortWait:               5 * time.Second,
		HistoryWriteTimeout:     5 * time.Second,
		OrphanCheckInterval:     time.Minute,
		CircuitBreakerThreshold: 5,
		CircuitBreakerCooldown:  getCircuitBreakerCooldown(),
		TerminalRetentionDays:   7,
		CleanupInterval:         time.Hour,
	}
}

// withSendDefaults returns a copy of c whose sending settings left at zero take their
// default, so a partial configuration cannot fetch nothing or send nothing.
func (c EmailQueueWorkerConfig) withSendDefaults() *EmailQueueWorkerConfig {
	d := DefaultWorkerConfig()
	if c.BatchSize <= 0 {
		c.BatchSize = d.BatchSize
	}
	if c.SendConcurrency <= 0 {
		c.SendConcurrency = d.SendConcurrency
	}
	if c.SMTPSendConcurrency <= 0 {
		c.SMTPSendConcurrency = d.SMTPSendConcurrency
	}
	if c.RoundWindow <= 0 {
		c.RoundWindow = d.RoundWindow
	}
	if c.ShutdownGrace <= 0 {
		c.ShutdownGrace = d.ShutdownGrace
	}
	if c.AbortWait <= 0 {
		c.AbortWait = d.AbortWait
	}
	if c.HistoryWriteTimeout <= 0 {
		c.HistoryWriteTimeout = d.HistoryWriteTimeout
	}
	if c.OrphanCheckInterval <= 0 {
		c.OrphanCheckInterval = d.OrphanCheckInterval
	}
	return &c
}

// laneBatchSize is how many rows an email integration fetches for one round: what its
// rate allows within the round window, at least one and at most maxBatch.
func laneBatchSize(ratePerMinute int, window time.Duration, maxBatch int) int {
	if ratePerMinute <= 0 {
		ratePerMinute = defaultRatePerMinute
	}
	const minuteMs = int64(time.Minute / time.Millisecond)
	n := (int64(ratePerMinute)*window.Milliseconds() + minuteMs - 1) / minuteMs
	if n < 1 {
		n = 1
	}
	if n > int64(maxBatch) {
		n = int64(maxBatch)
	}
	return int(n)
}

// integrationRate is the integration's rate limit, with the default when it is not set.
// It is read from the integration on every round, never from the queued payload, so an
// edited limit applies at once.
func integrationRate(integration *domain.Integration) int {
	if rate := integration.EmailProvider.RateLimitPerMinute; rate > 0 {
		return rate
	}
	return defaultRatePerMinute
}

func containsGroup(list []domain.DestinationGroup, group domain.DestinationGroup) bool {
	for _, g := range list {
		if g == group {
			return true
		}
	}
	return false
}

// shareClasses are the classes a sender domain's day is shared out over: the destination
// groups, and the first emails to people without a good check.
var shareClasses = func() []domain.ShareClass {
	classes := make([]domain.ShareClass, 0, len(domain.DestinationGroups)+1)
	for _, group := range domain.DestinationGroups {
		classes = append(classes, domain.ShareClassOf(group))
	}
	return append(classes, domain.ShareClassUncheckedFirst)
}()

func containsClassPair(list []domain.FullClassPair, pair domain.FullClassPair) bool {
	for _, one := range list {
		if one == pair {
			return true
		}
	}
	return false
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// entrySenderDomain is the domain a queued row sends from: the domain of its From
// address, which the row was queued with; a row with none (it lets the provider use its
// own default sender) is read through the sender it names, and then the provider's
// default. "" names no domain, which no cap ever matches.
func entrySenderDomain(provider *domain.EmailProvider, entry *domain.EmailQueueEntry) string {
	if name := domain.SenderDomainOfEmail(entry.Payload.FromAddress); name != "" {
		return name
	}
	if sender := provider.GetSender(entry.Payload.SenderID); sender != nil {
		return domain.SenderDomainOfEmail(sender.Email)
	}
	return ""
}

// HistoryResender is the one thing the worker asks of message history before it sends a row
// again, beyond writing its outcome: that a message that has been tried before be marked as being
// sent now (dated, its failure cleared). domain.MessageHistoryRepository has it.
type HistoryResender interface {
	BeginResend(ctx context.Context, workspaceID string, messageID string, at time.Time, options *domain.ChannelOptions) (bool, error)
}

// movedAsideGiveUpAfter is how many times a row is moved out of the queue's window, because its
// history cannot be written, before it is given up on: with the queue's retry delay doubling
// each time it is about an hour of trying. The count is on the row (payload.moved_aside), so a
// restart does not start it over.
const movedAsideGiveUpAfter = 7

// EmailSentCallback is called when an email is successfully sent
type EmailSentCallback func(workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string, messageID string)

// CircuitOpenCallback is called the moment an integration's circuit breaker opens.
// The transition is the signal, not the state: one outage is observed by every send in
// flight. It is called once per opening, after the sends that were in flight have
// recorded their outcome, so whatever it pauses includes them. It fires again each time
// a probe fails after a cooldown, so whatever it triggers has to be idempotent.
type CircuitOpenCallback func(workspaceID string, integrationID string, lastErr *emailerror.ClassifiedError)

// EmailFailedCallback is called when an email fails to send
type EmailFailedCallback func(workspaceID string, sourceType domain.EmailQueueSourceType, sourceID string, messageID string, err error, isPermanent bool)

// EmailQueueWorker processes queued emails
type EmailQueueWorker struct {
	queueRepo          domain.EmailQueueRepository
	workspaceRepo      domain.WorkspaceRepository
	emailService       domain.EmailServiceInterface
	messageHistoryRepo domain.MessageHistoryRepository
	// automationRepo is optional; when set, the worker performs the stop-on-reply
	// just-in-time guard before sending automation emails flagged with a
	// contact_automation_id. Injected via SetAutomationRepo (kept out of the
	// constructor to avoid churning every caller).
	automationRepo domain.AutomationRepository
	// senderDomainRepo is optional; when set, the worker holds every sender domain of the
	// workspace to the daily cap of its sender_domains record, on the destination
	// throttle. Injected via SetSenderDomainRepo the same way. Without it, or when its
	// read fails, the caps of that round are none: a domain with no record sends as it
	// always did.
	senderDomainRepo domain.SenderDomainRepository
	// recordsSnapshot is the last good read of each workspace's sender domain records, and when
	// it was read: a round whose read fails goes on with a snapshot younger than
	// recordsSnapshotMaxAge, so a database hiccup does not lift every hold for the round.
	recordsMu       sync.Mutex
	recordsSnapshot map[string]recordsSnapshot
	capsSnapshot    map[string]capsSnapshot // the same of their daily caps
	// nightPauseRepo is optional; when set, the worker holds the workspace's marketing mail
	// inside the hours its night pause names. Injected via SetNightPauseRepo. Without it the
	// worker sends as it always did, which is how a test harness runs — except that the switch
	// of all marketing, kept with the sending rules, holds everything all the same.
	nightPauseRepo domain.NightPauseRepository
	// nightSnapshot is the last good read of each workspace's night pause settings, and when
	// it was read: unlike the sender domain records, a read that fails and has no snapshot
	// young enough to stand in stops the workspace's marketing mail for the round — the
	// pause is a rule someone asked for, not a limit on top, so it fails closed.
	nightMu       sync.Mutex
	nightSnapshot map[string]nightSnapshot
	// nightLogged is when each workspace last had it said that its night pause could not be
	// read and its marketing mail is being held: once an hour, not once a round.
	nightLogged map[string]time.Time
	// suppressionRepo is optional; when set, the worker looks the recipient up in
	// email_suppressions (one primary-key read) right before the provider send and does not send
	// to an address that bounced or complained. Injected via SetEmailSuppressionRepo; the app
	// always wires it.
	suppressionRepo domain.EmailSuppressionRepository
	// contactListRepo is optional; when set, the worker reads the recipient's row on the
	// email's list right before the provider send and does not send to someone who
	// unsubscribed or complained since it was queued. Injected via SetContactListRepo; the
	// app always wires it.
	contactListRepo domain.ContactListRepository
	// historyResender is optional; when set, the worker marks in message_history, right before
	// the provider call, that a message whose last attempt failed is being sent again, and moves
	// out of the window a row whose history cannot be written (see recordResend). Injected via
	// SetHistoryResender; the app always wires it.
	historyResender HistoryResender
	rateLimiter     *IntegrationRateLimiter
	destThrottle    *DestinationThrottle
	circuitBreaker  *IntegrationCircuitBreaker
	errorClassifier *emailerror.Classifier
	config          *EmailQueueWorkerConfig
	logger          logger.Logger

	// lastCleanupTime throttles the retention sweep, which walks every workspace.
	lastCleanupTime time.Time

	// lastOrphanCheck throttles, per workspace, the search for rows whose email
	// integration no longer exists.
	orphanMu        sync.Mutex
	lastOrphanCheck map[string]time.Time

	// uncheckedStore is optional; when set, the worker refreshes the mark of the unchecked
	// share on the waiting emails every uncheckedRefreshInterval and asks the mark one last look
	// right before the provider call (see checkUncheckedFirst). Injected via
	// SetUncheckedFirstStore; the app always wires it.
	uncheckedStore domain.UncheckedFirstStore
	// uncheckedRefresh is where each workspace's refresh of the marks stands, uncheckedRefreshes the
	// ones running now.
	uncheckedMu        sync.Mutex
	uncheckedRefresh   map[string]*uncheckedRefreshState
	uncheckedRefreshes sync.WaitGroup
	// uncheckedBase is, per workspace and sender domain with no cap, what it sent in the last 24
	// hours when it was last read: its day for the unchecked share.
	uncheckedBase map[string]map[string]uncheckedBaseEntry

	// reboundLogged is when each (workspace, From, integration) triple last had its move of
	// queued rows to the integration that owns the From logged at Info: one line an hour says
	// it, and the rest of the rows of that From go at Debug. Moving the sender out and back in
	// later is said again.
	reboundMu     sync.Mutex
	reboundLogged map[string]time.Time

	// refusalLogged is when each (workspace, integration, sender) was last warned about
	// emails refused because their sender is not on the integration, so a campaign of thousands
	// of refused rows is one line an hour. now is the clock it reads, replaced by tests.
	refusalMu     sync.Mutex
	refusalLogged map[string]time.Time
	now           func() time.Time

	// Control. Stop cancels ctx: no new round, token or claim. A send already claimed
	// runs on contexts the stop does not cancel. sendCtx carries what leads up to the
	// email leaving and is cancelled only once the shutdown grace runs out; writeCtx
	// records the outcome and is never cancelled, since a lost MarkAsSent means the
	// email is sent again after the restart.
	ctx        context.Context
	cancel     context.CancelFunc
	sendCtx    context.Context
	abortSends context.CancelFunc
	writeCtx   context.Context
	running    bool
	mu         sync.RWMutex

	// loopDone is closed when the loop of the latest Start returns, which can be after
	// Stop does: Stop gives up on a send that ignores its cancellation.
	loopDone chan struct{}

	// inFlight counts the rows dispatched and not yet done, for the shutdown log.
	inFlight atomic.Int64
	// unconfirmed counts, for each workspace and integration, the emails the server received in
	// full and never confirmed (emailerror.ErrUnconfirmed), each of which a retry may repeat.
	unconfirmed sync.Map // map[string]*atomic.Int64

	// Callbacks for progress tracking
	onEmailSent   EmailSentCallback
	onEmailFailed EmailFailedCallback

	// onCircuitOpen is optional; when unset an opening circuit only throttles.
	onCircuitOpen CircuitOpenCallback

	// health is told the outcome of every send that reached the provider, for
	// workspaces.integrationHealth. Optional: without one nothing is recorded.
	health domain.IntegrationHealthRecorder

	// shadow is the comparison of the send decision beside the sending (send_shadow.go): it asks the new function
	// the questions the old checks answer and counts where they differ. It sends, holds and delays nothing, and with the
	// sending rule decision_shadow off (the default) it asks and writes nothing.
	shadow *sendShadow
}

// NewEmailQueueWorker creates a new EmailQueueWorker
func NewEmailQueueWorker(
	queueRepo domain.EmailQueueRepository,
	workspaceRepo domain.WorkspaceRepository,
	emailService domain.EmailServiceInterface,
	messageHistoryRepo domain.MessageHistoryRepository,
	config *EmailQueueWorkerConfig,
	log logger.Logger,
) *EmailQueueWorker {
	if config == nil {
		config = DefaultWorkerConfig()
	}
	config = config.withSendDefaults()

	// Setup circuit breaker config with defaults
	cbConfig := CircuitBreakerConfig{
		Threshold:      config.CircuitBreakerThreshold,
		CooldownPeriod: config.CircuitBreakerCooldown,
	}
	if cbConfig.Threshold == 0 {
		cbConfig.Threshold = 5
	}
	if cbConfig.CooldownPeriod == 0 {
		cbConfig.CooldownPeriod = getCircuitBreakerCooldown()
	}

	w := &EmailQueueWorker{
		queueRepo:          queueRepo,
		workspaceRepo:      workspaceRepo,
		emailService:       emailService,
		messageHistoryRepo: messageHistoryRepo,
		// Seeded so the first sweep happens one interval from now. Left at the zero
		// time it would DELETE across every workspace database on the first poll tick,
		// during startup, for no reason — nothing has aged out in the meantime.
		lastCleanupTime:  time.Now(),
		lastOrphanCheck:  make(map[string]time.Time),
		uncheckedRefresh: make(map[string]*uncheckedRefreshState),
		recordsSnapshot:  make(map[string]recordsSnapshot),
		nightSnapshot:    make(map[string]nightSnapshot),
		nightLogged:      make(map[string]time.Time),
		reboundLogged:    make(map[string]time.Time),
		refusalLogged:    make(map[string]time.Time),
		now:              time.Now,
		rateLimiter:      NewIntegrationRateLimiter(),
		destThrottle:     NewDestinationThrottle(),
		circuitBreaker:   NewIntegrationCircuitBreaker(cbConfig),
		errorClassifier:  emailerror.NewClassifier(),
		config:           config,
		logger:           log,
	}
	w.shadow = newSendShadow(w)
	return w
}

// SetCallbacks sets callback functions for progress tracking. They are called from
// concurrent sends, so they must be safe for concurrent use.
func (w *EmailQueueWorker) SetCallbacks(onSent EmailSentCallback, onFailed EmailFailedCallback) {
	w.onEmailSent = onSent
	w.onEmailFailed = onFailed
}

// SetCircuitOpenCallback registers what happens when an integration's circuit opens.
// Without one the breaker only slows the queue down and tells nobody, which is how a
// provider refusing every message could burn through a campaign's retries unnoticed.
func (w *EmailQueueWorker) SetCircuitOpenCallback(cb CircuitOpenCallback) {
	w.onCircuitOpen = cb
}

// SetIntegrationHealth registers where the outcome of every send that reached the provider is
// reported: the provider accepted it, or refused it. A send that never got as far (a held
// sender domain, an integration that is off, a wait for the throttle, a suppressed address,
// the open circuit) reports nothing, and neither does one cut short by the shutdown.
func (w *EmailQueueWorker) SetIntegrationHealth(recorder domain.IntegrationHealthRecorder) {
	w.health = recorder
}

// initContexts derives the worker's contexts from the one it is started with.
func (w *EmailQueueWorker) initContexts(ctx context.Context) {
	w.ctx, w.cancel = context.WithCancel(ctx)
	w.sendCtx, w.abortSends = context.WithCancel(context.WithoutCancel(ctx))
	w.writeCtx = context.WithoutCancel(ctx)
}

// Start begins processing queued emails
func (w *EmailQueueWorker) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return nil
	}
	if w.loopDone != nil {
		select {
		case <-w.loopDone:
		default:
			// The previous run's loop still reads the contexts Start would replace, and
			// two loops would fetch the rows the other is sending.
			w.mu.Unlock()
			return errors.New("email queue worker is still finishing a send of its previous run")
		}
	}
	w.initContexts(ctx)
	w.running = true
	loopDone := make(chan struct{})
	w.loopDone = loopDone
	w.mu.Unlock()

	w.logger.WithFields(map[string]interface{}{
		"worker_count":          w.config.WorkerCount,
		"poll_interval":         w.config.PollInterval.String(),
		"batch_size":            w.config.BatchSize,
		"send_concurrency":      w.config.SendConcurrency,
		"smtp_send_concurrency": w.config.SMTPSendConcurrency,
		"round_window":          w.config.RoundWindow.String(),
	}).Info("Starting email queue worker")

	// Start the main processing loop
	go func() {
		defer close(loopDone)
		w.processLoop()
		w.uncheckedRefreshes.Wait()
		w.shadow.steps.Wait()
		w.shadow.waitKeeps()
		// The sends of the last round are done: what the comparison holds in memory is written once.
		w.shadow.writeAll()
	}()

	return nil
}

// Stop stops taking new work and waits for the sends in flight. Those still running
// after ShutdownGrace are cancelled; Stop then waits at most AbortWait for them, since
// an SMTP send cannot be interrupted, and returns.
func (w *EmailQueueWorker) Stop() {
	w.mu.Lock()
	if !w.running {
		w.mu.Unlock()
		return
	}
	w.running = false
	w.cancel()
	// Read under the lock: once the loop is done, a Start can replace them.
	done, abortSends := w.loopDone, w.abortSends
	w.mu.Unlock()

	w.logger.Info("Stopping email queue worker...")

	select {
	case <-done:
		w.logger.Info("Email queue worker stopped")
		return
	case <-time.After(w.config.ShutdownGrace):
	}

	w.logger.WithFields(map[string]interface{}{
		"in_flight":      w.inFlight.Load(),
		"shutdown_grace": w.config.ShutdownGrace.String(),
	}).Warn("Emails still sending after the shutdown grace; cancelling them")
	abortSends()

	select {
	case <-done:
		w.logger.Info("Email queue worker stopped")
	case <-time.After(w.config.AbortWait):
		// Their rows stay in processing and are sent again two minutes after the restart.
		w.logger.WithField("in_flight", w.inFlight.Load()).
			Error("Email queue worker stopped with sends still running")
	}
}

// IsRunning returns whether the worker is currently running
func (w *EmailQueueWorker) IsRunning() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.running
}

// processLoop is the main processing loop that polls for work
func (w *EmailQueueWorker) processLoop() {

	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-w.ctx.Done():
			return
		case <-ticker.C:
			w.processAllWorkspaces()
			if w.ctx.Err() != nil {
				return
			}
			w.cleanupTerminallyFailed()
		}
	}
}

// processAllWorkspaces runs one round: every workspace, WorkerCount at a time. It
// returns once every workspace it started is done, including after a stop, so no send
// it started outlives it.
func (w *EmailQueueWorker) processAllWorkspaces() {
	// Windows of integrations that no lane asks about any more would otherwise stay.
	w.destThrottle.Sweep()

	// Get list of all workspaces
	workspaces, err := w.workspaceRepo.List(w.ctx)
	if err != nil {
		if w.ctx.Err() == nil {
			w.logger.WithField("error", err.Error()).Error("Failed to list workspaces")
		}
		return
	}

	// Process each workspace concurrently
	var processWg sync.WaitGroup
	semaphore := make(chan struct{}, w.config.WorkerCount)

	for _, workspace := range workspaces {
		select {
		case <-w.ctx.Done():
		case semaphore <- struct{}{}:
		}
		if w.ctx.Err() != nil {
			break
		}

		processWg.Add(1)
		go func(ws *domain.Workspace) {
			defer processWg.Done()
			defer func() { <-semaphore }()

			w.processWorkspace(ws)
		}(workspace)
	}

	processWg.Wait()
}

// processWorkspace runs one lane per email integration of the workspace, concurrently,
// plus the orphan pass when it is due, and returns when they are all done.
func (w *EmailQueueWorker) processWorkspace(workspace *domain.Workspace) {
	integrations := workspace.GetIntegrationsByType(domain.IntegrationTypeEmail)

	// The marks of the unchecked share that are no longer true are turned off, every five minutes,
	// beside the round.
	w.refreshUncheckedMarks(workspace)

	// The records themselves — the state each domain is in, and its warm-up — read once a
	// round, for the lanes' fetch and their rows' last-moment ask (checkSenderDomainState),
	// and for the caps below.
	domainRecords, recordsReadAt, recordsOK := w.senderDomainRecords(workspace)

	// The night pause of the round: the settings read once (fail closed), the filter the
	// fetch leaves the paused rows out with, and the warming domains whose day has not been
	// judged yet. nil means no repo is wired; ok false means the table could not be read and
	// no good read stands in, and the workspace's marketing mail waits out the round.
	night, nightOK := w.nightPauseRound(workspace, domainRecords, recordsReadAt)

	// The caps of the workspace's sender domains, read once a round and shared by its
	// lanes: a domain's daily_cap, or the warm-up's point of the day for a domain whose
	// warm-up is on (the same number the eligibility function answers from).
	domainCaps, capsOK, capsFresh := w.senderDomainCaps(workspace)

	// What stops a domain or limits it could not be read, and no read from the last ten
	// minutes stands in: the workspace's marketing waits out the round. A stopped domain, or
	// one that has spent its day, must not send because a read failed. Only flows and
	// broadcasts pass through this queue: transactional mail goes on.
	//
	// The comparison of the send decision is handed the reads of this round, and nothing else of the round is asked of it:
	// it reads nothing of its own (shadow is nil, and does nothing, while the sending rule is off).
	shadow := w.shadowBeginRound(workspace, roundReads{records: domainRecords, recordsReadAt: recordsReadAt, recordsOK: recordsOK,
		caps: domainCaps, capsOK: capsOK, capsFresh: capsFresh, night: night, nightOK: nightOK})
	w.shadowStep(workspace)
	var lanes sync.WaitGroup
	if nightOK && recordsOK && capsOK {
		for _, integration := range integrations {
			// A switched-off integration gets no lane: nothing of it is fetched, claimed,
			// failed or counted as an attempt, and its rows wait as they are until it is
			// switched back on. A row the switch caught mid-claim is this lane's to finish:
			// it is sent, or released by the checks below it, never failed for the switch.
			if !integration.SendingEnabled() {
				shadow.off(integration)
				continue
			}
			lanes.Add(1)
			go func(integration *domain.Integration) {
				defer lanes.Done()
				w.processLaneCompared(workspace, integration, domainCaps, domainRecords, night, shadow)
			}(integration)
		}
	} else {
		shadow.unreadable()
	}

	// The pass runs against every email integration of this round, switched off ones
	// included: an integration that is off is not missing, and a row waiting for its
	// switch is not an orphan to fail or rebind — it belongs where it is.
	w.processOrphans(workspace, integrations)

	lanes.Wait()
	// The round's sends are done: the comparison takes its second copy of the buckets, for the pools that ask before the next round.
	shadow.finish()
	// The old hours of the comparison are deleted once a day, beside the rounds, whether its rule is on or not.
	w.shadowKeep(workspace)
}

// senderDomainCaps reads the daily caps of the workspace's sender domains, or says that it
// cannot. A read that fails is stood in for by the last good one while it is younger than
// recordsSnapshotMaxAge; with none that young the answer is false and the workspace's
// marketing waits. A domain the throttle has not counted yet in this process starts its day
// from the sends already made; while those cannot be read, that domain alone waits (a cap of
// zero), rather than being counted from an empty day. fresh says this read of the limits succeeded: ok with fresh false is the last good read standing in for
// one that failed, which the comparison's gate does not take for a look at today's limits.
func (w *EmailQueueWorker) senderDomainCaps(workspace *domain.Workspace) (caps map[string]int, ok, fresh bool) {
	if w.senderDomainRepo == nil {
		return nil, true, true
	}
	caps, err := w.senderDomainRepo.DailyCaps(w.ctx, workspace.ID)
	if err != nil {
		if w.ctx.Err() != nil {
			return nil, false, false
		}
		now := w.clock()
		w.recordsMu.Lock()
		last, ok := w.capsSnapshot[workspace.ID]
		w.recordsMu.Unlock()
		if !ok || now.Sub(last.at) >= recordsSnapshotMaxAge {
			w.logUnreadable(workspace.ID, "limits", err)
			return nil, false, false
		}
		w.logger.WithFields(map[string]interface{}{
			"workspace_id": workspace.ID,
			"error":        err.Error(),
			"snapshot_age": now.Sub(last.at).Round(time.Second).String(),
		}).Warn("Failed to read the limits of the sender domains: this round enforces the ones of the last good read")
		caps = last.caps
	} else {
		fresh = true
		w.recordsMu.Lock()
		if w.capsSnapshot == nil {
			w.capsSnapshot = make(map[string]capsSnapshot)
		}
		w.capsSnapshot[workspace.ID] = capsSnapshot{at: w.clock(), caps: caps}
		w.recordsMu.Unlock()
	}
	// A domain whose warm-up is on is held to the warm-up's cap of the day, never to its
	// daily_cap: DailyCaps itself answers the effective cap (the rounded warm-up limit while the
	// warm-up is on), so this bucket needs none of the separately read records to get it right,
	// and a records read that fails does not turn a warming domain back to daily_cap.

	// A domain needs its seed when its day has not been started, or when any of its pairs'
	// days has not (a process that predates the pairs leaves the day marked and the pairs
	// not): one read answers both, and while it fails the domain waits.
	fullySeeded := func(name string) bool {
		if !w.destThrottle.DomainSeeded(workspace.ID, name) {
			return false
		}
		for _, class := range shareClasses {
			if !w.destThrottle.ClassSeeded(workspace.ID, name, class) {
				return false
			}
		}
		return true
	}
	var unseeded []string
	for name := range caps {
		if !fullySeeded(name) {
			unseeded = append(unseeded, name)
		}
	}
	if len(unseeded) == 0 {
		return caps, true, fresh
	}
	sort.Strings(unseeded)
	sends, err := w.senderDomainRepo.SendTimesSince(w.ctx, workspace.ID, unseeded, w.destThrottle.now().Add(-domain.SenderDomainCapWindow))
	if err != nil {
		if w.ctx.Err() == nil {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Error("Failed to read the sends the sender domains already made today: those domains send no marketing email this round")
		}
		held := make(map[string]int, len(caps))
		for name, limit := range caps {
			held[name] = limit
		}
		for _, name := range unseeded {
			held[name] = 0
		}
		return held, true, fresh
	}
	for _, name := range unseeded {
		// The day's sends, whichever group they went to, start the domain's day; the same
		// sends in their classes (a send's class is its destination group) start each
		// pair's day.
		var day []time.Time
		byClass := make(map[domain.ShareClass][]time.Time, len(sends[name].ByGroup)+1)
		for group, times := range sends[name].ByGroup {
			day = append(day, times...)
			byClass[domain.ShareClassOf(group)] = times
		}
		byClass[domain.ShareClassUncheckedFirst] = sends[name].UncheckedFirst
		w.destThrottle.SeedDomain(workspace.ID, name, day)
		w.destThrottle.SeedDomainClasses(workspace.ID, name, shareClasses, byClass)
	}
	return caps, true, fresh
}

// uncheckedBaseTTL is how long what a sender domain with no cap sent in the last 24 hours, its
// day for the unchecked share, is kept before it is read again.
const uncheckedBaseTTL = time.Minute

// uncheckedBaseEntry is one such number and when it was read.
type uncheckedBaseEntry struct {
	at time.Time
	n  int
}

// readyUncheckedDomains gets the sender domains with no cap that have marked emails in hand ready for
// the unchecked share: their class started from the sends already made (once for each, from
// message_history), and their day, what they sent in the last 24 hours, read again when it is
// older than uncheckedBaseTTL. Only domains with marked emails are asked about, so a workspace whose
// domains all have a cap, or that has nothing marked waiting, reads nothing. The policy is told the
// day of each, and the domains whose reads fail are held: their marked emails wait this round
// rather than being counted from an empty day, and the checked mail goes on.
func (w *EmailQueueWorker) readyUncheckedDomains(workspace *domain.Workspace, policy *destinationPolicy, names []string, pcts map[string]int) {
	if len(names) == 0 || w.senderDomainRepo == nil {
		return
	}
	held := map[string]bool{}
	var unseeded []string
	for _, name := range names {
		if !w.destThrottle.ClassSeeded(workspace.ID, name, domain.ShareClassUncheckedFirst) {
			unseeded = append(unseeded, name)
		}
	}
	if len(unseeded) > 0 {
		sends, err := w.senderDomainRepo.SendTimesSince(w.ctx, workspace.ID, unseeded, w.destThrottle.now().Add(-domain.SenderDomainCapWindow))
		if err != nil {
			if w.ctx.Err() == nil {
				w.logger.WithFields(map[string]interface{}{
					"workspace_id": workspace.ID,
					"error":        err.Error(),
				}).Error("Failed to read the first emails to people without a good check the sender domains already sent today: those emails wait this round")
			}
			for _, name := range unseeded {
				held[name] = true
			}
		} else {
			for _, name := range unseeded {
				w.destThrottle.SeedDomainClasses(workspace.ID, name, []domain.ShareClass{domain.ShareClassUncheckedFirst},
					map[domain.ShareClass][]time.Time{domain.ShareClassUncheckedFirst: sends[name].UncheckedFirst})
			}
		}
	}

	now := w.clock()
	var stale []string
	w.uncheckedMu.Lock()
	for _, name := range names {
		if entry, ok := w.uncheckedBase[workspace.ID][name]; !ok || now.Sub(entry.at) >= uncheckedBaseTTL {
			stale = append(stale, name)
		}
	}
	w.uncheckedMu.Unlock()
	if len(stale) > 0 {
		counts, err := w.senderDomainRepo.SendCountsSince(w.ctx, workspace.ID, stale, w.destThrottle.now().Add(-domain.SenderDomainCapWindow))
		w.uncheckedMu.Lock()
		if err == nil {
			if w.uncheckedBase == nil {
				w.uncheckedBase = make(map[string]map[string]uncheckedBaseEntry)
			}
			if w.uncheckedBase[workspace.ID] == nil {
				w.uncheckedBase[workspace.ID] = make(map[string]uncheckedBaseEntry)
			}
			for _, name := range stale {
				w.uncheckedBase[workspace.ID][name] = uncheckedBaseEntry{at: now, n: counts[name]}
			}
		} else {
			for _, name := range stale {
				// The last number read stands in; with none, the domain's emails wait.
				if _, ok := w.uncheckedBase[workspace.ID][name]; !ok {
					held[name] = true
				}
			}
		}
		w.uncheckedMu.Unlock()
		if err != nil && w.ctx.Err() == nil {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Warn("Failed to read what the sender domains sent in the last 24 hours: the last reading stands in")
		}
	}
	w.uncheckedMu.Lock()
	for _, name := range names {
		policy.uncheckedBase[name] = w.uncheckedBase[workspace.ID][name].n
	}
	w.uncheckedMu.Unlock()
	for _, name := range names {
		policy.uncheckedShare(name, pcts[name], held[name])
	}
}

// knownUncheckedDomains are the sender domains with no cap whose day was read before: the lane
// refreshes their numbers, so that a domain whose full share left its marked emails out of the
// fetch is looked at again when its day has grown.
func (w *EmailQueueWorker) knownUncheckedDomains(workspaceID string) []string {
	w.uncheckedMu.Lock()
	defer w.uncheckedMu.Unlock()
	names := make([]string, 0, len(w.uncheckedBase[workspaceID]))
	for name := range w.uncheckedBase[workspaceID] {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// logUnreadable says, once an hour for a workspace, that its marketing waits because what
// stops or limits its sender domains cannot be read.
func (w *EmailQueueWorker) logUnreadable(workspaceID, what string, err error) {
	if !w.onceAnHour(&w.refusalMu, w.refusalLogged, workspaceID+"/unreadable/"+what) {
		return
	}
	w.logger.WithFields(map[string]interface{}{
		"workspace_id": workspaceID,
		"error":        err.Error(),
	}).Error("Failed to read the " + what + " of the sender domains and no read from the last 10 minutes stands in: no marketing email of the workspace is sent until they can be read again")
}

// recordsSnapshotMaxAge is how old the last good read of a workspace's sender domain records may
// be and still stand in for a read that fails: a hold lands in the table by a person's hand and a
// controller's write, a round is seconds long, and ten minutes is longer than a database hiccup and
// shorter than anything a hold should be left unenforced for.
const recordsSnapshotMaxAge = 10 * time.Minute

// recordsSnapshot is one workspace's sender domain records as the last successful read saw them.
type recordsSnapshot struct {
	at      time.Time
	records map[string]domain.SenderDomain
}

// capsSnapshot is one workspace's daily caps as the last successful read saw them.
type capsSnapshot struct {
	at   time.Time
	caps map[string]int
}

// clock is the worker's clock, time.Now unless a test replaced it.
func (w *EmailQueueWorker) clock() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// senderDomainRecords reads the workspace's sender domain records, and the moment the read
// it answers was taken (the zero time when there are none). The records feed two asks of
// the one eligibility function this round: the lane leaves the held domains' rows out of
// its fetch, and each row's send asks the state of its sender's domain one last time
// before the provider is called. They are keyed by the domain as a sender's From is read
// (domain.NormalizeSenderDomain), whoever wrote the record's key.
//
// The read also answers, in the one query, whether each warming domain's day has been
// judged (ListForSending, one EXISTS for the whole list): a domain whose day has not been
// judged sends nothing marketing this round — see nightPauseRound — because the hold until
// the daily step is done is part of the pause's deal, not of the warm-up's own gates.
//
// A read that fails does not lift the holds: the last good read of the workspace stands in for
// it while it is younger than recordsSnapshotMaxAge, said at Warn, and the moment answered
// is the one that read was taken, so a snapshot from before the reset is not mistaken for
// one of the new day. With none that young (the first round after a start, or an outage
// that has gone on) the answer is false, and the workspace's marketing waits until the
// records can be read again: nobody knows then which domain is stopped.
func (w *EmailQueueWorker) senderDomainRecords(workspace *domain.Workspace) (map[string]domain.SenderDomain, time.Time, bool) {
	if w.senderDomainRepo == nil {
		return nil, time.Time{}, true
	}
	// The moment of the read is the one its sending day was worked out at, not the one it came
	// back at: a read that is out while the day turns speaks of the day before.
	readAt := w.clock()
	dayStart := workspace.Settings.EffectiveSendingRules().SendingDay().DayStart(readAt)
	records, err := w.senderDomainRepo.ListForSending(w.ctx, workspace.ID, dayStart)
	if err != nil {
		if w.ctx.Err() != nil {
			return nil, time.Time{}, false
		}
		now := w.clock()
		w.recordsMu.Lock()
		last, ok := w.recordsSnapshot[workspace.ID]
		w.recordsMu.Unlock()
		if ok && now.Sub(last.at) < recordsSnapshotMaxAge {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"error":        err.Error(),
				"snapshot_age": now.Sub(last.at).Round(time.Second).String(),
			}).Warn("Failed to read the sender domain records: this round enforces the states of the last good read")
			return last.records, last.at, true
		}
		w.logUnreadable(workspace.ID, "records", err)
		return nil, time.Time{}, false
	}
	byDomain := make(map[string]domain.SenderDomain, len(records))
	for _, record := range records {
		byDomain[domain.NormalizeSenderDomain(record.Domain)] = record
	}
	w.recordsMu.Lock()
	if w.recordsSnapshot == nil {
		w.recordsSnapshot = make(map[string]recordsSnapshot)
	}
	w.recordsSnapshot[workspace.ID] = recordsSnapshot{at: readAt, records: byDomain}
	w.recordsMu.Unlock()
	return byDomain, readAt, true
}

// nightSnapshot is one workspace's night pause settings as the last successful read saw them.
type nightSnapshot struct {
	at   time.Time
	rows []domain.NightPauseRow
}

// nightWarmupHoldRetry is how long a row held back because its warming domain's day has not
// been judged waits before it is read again: the engine judges at the reset itself, so a
// minute is longer than the hold should ever last, and only a failure of the engine's pass
// makes the row come round again.
const nightWarmupHoldRetry = time.Minute

// roundNight is the night pause as one round of the worker sees it: the sending rules of the
// workspace the round has, the own settings keyed as the pure function reads them, the
// warming domains whose day has not been judged yet, and the filter the fetch leaves the
// paused rows out with. nil (a nil pointer, not an empty one) means no repo is wired and all
// marketing is not paused: nothing about the pause is asked this round.
type roundNight struct {
	rules    domain.SendingRules
	own      map[domain.NightPauseKey]domain.NightPauseRow
	unjudged map[string]bool
	// warming are the warming domains that started before the round's sending day (dayStart):
	// the ones the hold-until-judged can apply to. A round that began before the reset and
	// hands rows over after it sees the day turn (dayTurned) and holds these again, because
	// their judgement of the new day cannot have reached a round built before it began.
	warming  map[string]bool
	dayStart time.Time
	filter   *domain.NightPauseFetchFilter
}

// dayTurned says whether the sending day of now is another one than the round's: the reset
// (22:00 UTC by default) fell inside the round, so rows it hands over from here on belong
// to a day whose judgement the round never read.
func (n *roundNight) dayTurned(now time.Time) bool {
	return n.rules.SendingDay().DayStart(now).After(n.dayStart)
}

// warmupHold says whether the hold-until-judged applies to the domain at the moment given:
// its day was not judged when the round read the records, or the day has turned since the
// round began and the domain was warming before that day, so nothing of its judgement can
// be known to this round.
func (n *roundNight) warmupHold(name string, now time.Time) bool {
	if n.unjudged[name] {
		return true
	}
	return n.dayTurned(now) && n.warming[name]
}

// nightPauseRows reads the workspace's night pause settings, or reports that it cannot. A
// read that fails is stood in for by the last good read while it is younger than
// recordsSnapshotMaxAge (the same window the sender domain records use), said at Warn; with
// none that young the answer is false, and the caller holds the workspace's marketing mail
// for the round — the pause fails closed.
func (w *EmailQueueWorker) nightPauseRows(workspace *domain.Workspace) ([]domain.NightPauseRow, bool) {
	if w.nightPauseRepo == nil {
		return nil, true
	}
	rows, err := w.nightPauseRepo.List(w.ctx, workspace.ID)
	if err == nil {
		w.nightMu.Lock()
		w.nightSnapshot[workspace.ID] = nightSnapshot{at: w.clock(), rows: rows}
		w.nightMu.Unlock()
		return rows, true
	}
	if w.ctx.Err() != nil {
		return nil, false
	}
	now := w.clock()
	w.nightMu.Lock()
	last, ok := w.nightSnapshot[workspace.ID]
	w.nightMu.Unlock()
	if ok && now.Sub(last.at) < recordsSnapshotMaxAge {
		w.logger.WithFields(map[string]interface{}{
			"workspace_id": workspace.ID,
			"error":        err.Error(),
			"snapshot_age": now.Sub(last.at).Round(time.Second).String(),
		}).Warn("Failed to read the night pause settings: this round enforces the ones of the last good read")
		return last.rows, true
	}
	if w.onceAnHour(&w.nightMu, w.nightLogged, workspace.ID) {
		w.logger.WithFields(map[string]interface{}{
			"workspace_id": workspace.ID,
			"error":        err.Error(),
		}).Error("Failed to read the night pause settings and no read from the last 10 minutes stands in: this round sends no marketing email of the workspace")
	}
	return nil, false
}

// nightPauseRound assembles what the round asks of the night pause: the rows, the sending
// rules, the filter for the fetch, and the warming domains whose day has not been judged
// (they send nothing marketing after the reset until the daily step of their own domain is
// done; only the unjudged domain is held). recordsReadAt is the moment the records were
// read: when it falls on another sending day than the round's, the records speak of the
// day before — a snapshot read before the reset and stood in for a read that failed after
// it — so every warming domain of it counts as not judged.
// It answers nil and true when no repo is wired and all marketing is not paused.
func (w *EmailQueueWorker) nightPauseRound(workspace *domain.Workspace, domainRecords map[string]domain.SenderDomain, recordsReadAt time.Time) (*roundNight, bool) {
	rows, ok := w.nightPauseRows(workspace)
	if !ok {
		return nil, false
	}
	rules := workspace.Settings.EffectiveSendingRules()
	if w.nightPauseRepo == nil {
		if rules.MarketingPaused() {
			// The switch is kept with the rules, not in the repo: it holds everything even where no night
			// pause repo is wired. With the switch off nothing is asked, as before.
			return &roundNight{
				rules:    rules,
				own:      map[domain.NightPauseKey]domain.NightPauseRow{},
				unjudged: map[string]bool{},
				warming:  map[string]bool{},
				dayStart: rules.SendingDay().DayStart(w.clock()),
				filter:   &domain.NightPauseFetchFilter{WorkspacePaused: true},
			}, true
		}
		return nil, true
	}
	now := w.clock()
	night := &roundNight{
		rules:    rules,
		own:      make(map[domain.NightPauseKey]domain.NightPauseRow, len(rows)),
		unjudged: map[string]bool{},
		warming:  map[string]bool{},
		filter:   &domain.NightPauseFetchFilter{},
	}
	for _, row := range rows {
		night.own[row.Key()] = row
		switch row.Kind {
		case domain.NightPauseKindSender:
			night.filter.DomainsOwn = append(night.filter.DomainsOwn, row.Ref)
			if domain.NightPauseRowPaused(row, rules.NightPause, now) {
				night.filter.DomainsPaused = append(night.filter.DomainsPaused, row.Ref)
			}
		case domain.NightPauseKindAutomation, domain.NightPauseKindBroadcast:
			ref := domain.CampaignRef{Kind: row.Kind, ID: row.Ref}
			night.filter.CampaignsOwn = append(night.filter.CampaignsOwn, ref)
			if domain.NightPauseRowPaused(row, rules.NightPause, now) {
				night.filter.CampaignsPaused = append(night.filter.CampaignsPaused, ref)
			}
		}
	}
	holds, _ := domain.NightPauseWindowHolds(rules.NightPause, now)
	night.filter.WorkspacePaused = holds

	dayStart := rules.SendingDay().DayStart(now)
	night.dayStart = dayStart
	staleRead := !recordsReadAt.IsZero() && rules.SendingDay().DayStart(recordsReadAt).Before(dayStart)
	for name, record := range domainRecords {
		if !record.WarmupEnabled || !warmupStartedBeforeDay(&record, rules.SendingDay(), dayStart) {
			continue
		}
		night.warming[name] = true
		if staleRead || (record.WarmupDayJudged != nil && !*record.WarmupDayJudged) {
			night.unjudged[name] = true
		}
	}
	if rules.MarketingPaused() {
		// All marketing is paused: no level's own setting counts, the fetch hands over nothing.
		night.filter = &domain.NightPauseFetchFilter{WorkspacePaused: true}
	}
	return night, true
}

// warmupStartedBeforeDay reports whether a domain's warm-up began on a sending day before
// dayStart: the day it was switched on has nothing to be judged by, since it is the day the
// ramp began, so it is never held for a judgement of that day. The same reading the engine
// makes of its records (startedBefore), on the workspace's own schedule.
func warmupStartedBeforeDay(record *domain.SenderDomain, schedule domain.SendingDaySchedule, dayStart time.Time) bool {
	if record.WarmupStartDate == nil {
		return true
	}
	return schedule.DayStart(*record.WarmupStartDate).Before(dayStart)
}

// processLane sends one round of an integration's queue. It returns at once when the
// integration's next token falls after the round, then asks the circuit breaker,
// fetches what the integration's rate allows in a round, and dispatches the rows in
// order, at most K at a time and each when its token falls due, until the next
// token falls after the round's deadline. It returns once every send it started is done.
// night is the round's night pause (nil when no repo is wired): the fetch leaves the paused
// rows out, and the warming domains whose day has not been judged are held the same way.
func (w *EmailQueueWorker) processLane(workspace *domain.Workspace, integration *domain.Integration, domainCaps map[string]int, domainRecords map[string]domain.SenderDomain, night *roundNight) {
	w.processLaneCompared(workspace, integration, domainCaps, domainRecords, night, nil)
}

// processLaneCompared is processLane with the comparison of the send decision's handle on the round (nil while its rule is off).
func (w *EmailQueueWorker) processLaneCompared(workspace *domain.Workspace, integration *domain.Integration, domainCaps map[string]int, domainRecords map[string]domain.SenderDomain, night *roundNight, shadow *roundShadow) {
	// The comparison's handle on this lane: what it leaves out of its fetch, and the facts its emails are asked against.
	lane := shadow.lane(integration)
	defer lane.publish()
	ratePerMinute := integrationRate(integration)
	// A lane whose next token falls after this round would fetch only to send nothing.
	// Checked before Allow, so that no probe is taken for a round that cannot send it.
	if !w.rateLimiter.TokenDueBy(integration.ID, ratePerMinute, time.Now().Add(w.config.RoundWindow)) {
		lane.notFetched()
		return
	}

	// The integration's throttle, when it has one or a slowdown is in force, and the caps
	// of its sender domains. Groups whose window is full for this round are left out of
	// the fetch, so that their rows, first in the queue, cannot hold up the other groups
	// behind them; when every group is full there is nothing to fetch, and no probe is
	// taken for a round that cannot send it.
	throttleKey := workspace.ID + "/" + integration.ID
	policy := destinationPolicyFor(&integration.EmailProvider, ratePerMinute, domainCaps, w.destThrottle.now())
	if policy == nil {
		// Nothing limits the integration, but the unchecked share holds every sender domain.
		policy = emptyDestinationPolicy()
	}
	// A domain whose warm-up is on paces itself: ceil(today's cap / the day's open
	// windows) in a 15-minute window of its own, whatever per-window total the
	// integration was hand-set to. The open windows are the day's 96 less the ones the
	// domain's night pause closes (its own setting, else the workspace's): 68 for
	// 01:00-08:00, so 500 a day is 8 a window, not 6.
	rules := workspace.Settings.EffectiveSendingRules()
	for name, record := range domainRecords {
		if record.WarmupEnabled {
			var own *domain.NightPauseRow
			if night != nil {
				if row, ok := night.own[domain.NightPauseKey{Kind: domain.NightPauseKindSender, Ref: name}]; ok {
					own = &row
				}
			}
			policy.warm(name, domainCaps[name], domain.NightPauseRowOpenWindows(own, rules.NightPause))
			policy.providerShare(name, record.ProviderShares)
		}
	}
	// The share of first emails to people without a good check, for every sender domain of the
	// lane, warming or not: the domain's own percent, else the default. The day of a domain with
	// no cap, what it sent in the last 24 hours, is read when it has marked emails in hand (see
	// readyUncheckedDomains); the ones read before are kept up to date.
	pcts := map[string]int{}
	knowShare := func(name string) {
		if _, known := pcts[name]; known {
			return
		}
		pct := domain.UncheckedFirstSharePctDefault
		if record, ok := domainRecords[name]; ok {
			pct, _ = record.UncheckedShare()
		}
		pcts[name] = pct
		policy.uncheckedShare(name, pct, false)
	}
	for _, name := range laneSenderDomains(integration, domainCaps) {
		knowShare(name)
	}
	ready := map[string]struct{}{}
	var known []string
	for _, name := range w.knownUncheckedDomains(workspace.ID) {
		if _, capped := domainCaps[name]; !capped {
			knowShare(name)
			known = append(known, name)
			ready[name] = struct{}{}
		}
	}
	w.readyUncheckedDomains(workspace, policy, known, pcts)
	now := w.destThrottle.now()
	roundEnd := now.Add(w.config.RoundWindow)
	// The groups whose window is full for this round are left out of the fetch, and when every
	// group is full there is nothing to fetch.
	fullGroups, allFull := w.destThrottle.Blocked(throttleKey, policy, roundEnd)
	if allFull {
		lane.everyGroupFull(fullGroups)
		return
	}
	// The sender domains that have spent their day are left out of the fetch the same
	// way: their rows are the oldest in the queue and none of them goes until the day
	// slides, so left in they would fill every batch and starve the other domains.
	fullDomains := w.destThrottle.BlockedDomains(workspace.ID, policy, roundEnd)
	// The pairs that have spent their share of a warming domain's day - or of its
	// pacing window - are left out of the fetch the same way, as pairs: a full pair's
	// rows are the oldest of the domain's for that provider and, left in, they would
	// fill each batch ahead of the rows that may go. Rows of the same domain to other
	// groups, and of other domains to the same group, are still fetched. So are the pairs
	// of a domain and the unchecked class: its first emails to people without a good check
	// that have no place left, the marked rows, while the domain's checked mail goes on.
	fullClassPairs := w.destThrottle.BlockedClassPairs(workspace.ID, policy, roundEnd)
	spentDomains := append([]string(nil), fullDomains...)
	// The sender domains held by their state — a person, the warm-up gate, a blocklist
	// listing — are left out of the fetch the same way a spent domain's are: their rows
	// can never go while the hold is on, and fetched they would be claimed and released
	// again every round. They stay pending as they are, due, until the domain is
	// released; the pre-send check below catches a hold that lands after this snapshot.
	// A warming domain whose day has not been judged is held the same way: nothing
	// marketing of it leaves after the reset until the daily step of its own domain is done.
	var heldDomains, unjudgedDomains []string
	for name, record := range domainRecords {
		if record.SenderDomainHeld() {
			fullDomains = append(fullDomains, name)
			heldDomains = append(heldDomains, name)
		}
	}
	if night != nil {
		for name := range night.unjudged {
			fullDomains = append(fullDomains, name)
			unjudgedDomains = append(unjudgedDomains, name)
		}
	}
	lane.leftOut(fullGroups, spentDomains, heldDomains, unjudgedDomains, fullClassPairs, night)

	ticket, allowed := w.circuitBreaker.Allow(integration.ID)
	if !allowed {
		// Open within its cooldown, or a probe is already out: the rows stay as they are.
		lane.allOut(ruleBreaker)
		return
	}

	// Sized to the current pace, which is below the configured rate while the provider
	// asks to slow down.
	limit := laneBatchSize(w.rateLimiter.EffectivePerMinute(integration.ID, ratePerMinute), w.config.RoundWindow, w.config.BatchSize)
	if ticket.Probe {
		// After the cooldown, one email tells whether the provider is back.
		limit = 1
	}

	probeSent := false
	defer func() {
		if ticket.Probe && !probeSent {
			w.circuitBreaker.CancelProbe(integration.ID, ticket)
		}
	}()

	entries, err := w.fetchLaneRows(workspace.ID, integration.ID, limit, fullGroups, fullDomains, fullClassPairs, night)
	if err != nil {
		if w.ctx.Err() == nil {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id":   workspace.ID,
				"integration_id": integration.ID,
				"error":          err.Error(),
			}).Error("Failed to fetch pending emails")
		}
		lane.notFetched()
		return
	}
	if len(entries) == 0 {
		return
	}

	// Counted from the end of the fetch, so a slow database delays the round instead
	// of leaving no time to send.
	deadline := time.Now().Add(w.config.RoundWindow)
	throttleDeadline := w.destThrottle.now().Add(w.config.RoundWindow)

	w.logger.WithFields(map[string]interface{}{
		"workspace_id":   workspace.ID,
		"integration_id": integration.ID,
		"count":          len(entries),
		"probe":          ticket.Probe,
	}).Debug("Processing queued emails")

	concurrency := w.config.SendConcurrency
	if integration.EmailProvider.Kind == domain.EmailProviderKindSMTP {
		concurrency = w.config.SMTPSendConcurrency
	}
	slots := make(chan struct{}, concurrency)

	var sends sync.WaitGroup
	var openedMu sync.Mutex
	var openedErr *emailerror.ClassifiedError

	// The generation of the round's first token. Once a throttle cuts the pace, the rows
	// left wait for the next round, so they still go out in order.
	var roundGeneration uint64
	dispatched := false

	// The rows the round has dispatched, which stay due until their sends claim them, and how
	// many more it may dispatch: no more than the first fetch was sized for.
	taken := map[string]struct{}{}
	room := limit
	// The groups and the sender domains a fetch leaves out: the ones with no place left at its
	// start, and the ones the round found had none left as it went.
	excluded := fullGroups
	excludedDomains := fullDomains
	excludedClassPairs := fullClassPairs

passes:
	for {
		// The groups and the sender domains with no place left for a row of this fetch.
		full := map[domain.DestinationGroup]struct{}{}
		fullSenders := map[string]struct{}{}
		fullClassPairs := map[domain.FullClassPair]struct{}{}

		// The sender domains with no cap that have marked emails in this fetch are made ready for the
		// unchecked share before their emails are reserved.
		var unready []string
		for _, entry := range entries {
			if !entry.UncheckedFirst {
				continue
			}
			name := entrySenderDomain(&integration.EmailProvider, entry)
			if _, capped := domainCaps[name]; capped || name == "" {
				continue
			}
			// Also a From domain that is none of the integration's senders.
			knowShare(name)
			if _, done := ready[name]; !done {
				ready[name] = struct{}{}
				unready = append(unready, name)
			}
		}
		sort.Strings(unready)
		w.readyUncheckedDomains(workspace, policy, unready, pcts)
		// The comparison takes its copy of the buckets here, before the round takes a single place in them, and asks the lanes of the rows.
		lane.pass(entries)

		for _, entry := range entries {
			if _, done := taken[entry.ID]; done {
				continue
			}
			if room == 0 {
				break passes
			}
			select {
			case <-w.ctx.Done():
			case slots <- struct{}{}:
			}
			if w.ctx.Err() != nil {
				break passes
			}
			// Nothing is dispatched once a send of this round has opened the circuit.
			if !ticket.Probe && w.circuitBreaker.IsOpen(integration.ID) {
				break passes
			}
			if dispatched && w.rateLimiter.CurrentGeneration(integration.ID) != roundGeneration {
				break passes
			}
			// A row whose group has no place left in this round stays in the queue as it is:
			// not claimed, not counted as an attempt, and the rows of the other groups behind
			// it are still sent. The same for a row whose sender domain has spent its day:
			// it stays as it is, and the domain is left out of the next fetch of the round
			// (with the group, when the group is what was full), so that the domain's
			// remaining rows cannot fill the batches ahead of the other domains'.
			var destSlot DestinationSlot
			{
				group := domain.DestinationGroupOf(entry.ContactEmail)
				senderDomain := entrySenderDomain(&integration.EmailProvider, entry)
				var reserved bool
				destSlot, reserved = w.destThrottle.ReserveFor(throttleKey, workspace.ID, policy, group, senderDomain, entry.UncheckedFirst, throttleDeadline)
				if !reserved {
					groupFull, domainFull, classFull, uncheckedFull := w.destThrottle.RefusedByFor(throttleKey, workspace.ID, policy, group, senderDomain, entry.UncheckedFirst, throttleDeadline)
					if domainFull {
						fullSenders[senderDomain] = struct{}{}
					}
					if !domainFull && !groupFull {
						// Only a pair was full: its rows are left out of the next fetch of the
						// round as a pair - the domain's rows to other groups, other domains'
						// rows to the group, and the domain's checked mail, go on being fetched
						// and sent.
						if classFull {
							fullClassPairs[domain.FullClassPair{Domain: senderDomain, Class: domain.ShareClassOf(group)}] = struct{}{}
						}
						if uncheckedFull {
							fullClassPairs[domain.FullClassPair{Domain: senderDomain, Class: domain.ShareClassUncheckedFirst}] = struct{}{}
						}
					}
					if groupFull || (!domainFull && !classFull && !uncheckedFull) {
						full[group] = struct{}{}
					}
					<-slots
					continue
				}
			}
			slot, ok := w.rateLimiter.ReserveBefore(integration.ID, ratePerMinute, deadline)
			if !ok {
				// The next token falls in the next round; so do the rows left.
				w.destThrottle.Cancel(destSlot)
				break passes
			}
			// The email goes when its token falls due, which can be later than its place in
			// the throttle's window did. The window counts from when it goes.
			destSlot = w.destThrottle.NotBefore(destSlot, w.destThrottle.now().Add(slot.Delay))
			if !dispatched {
				roundGeneration = slot.Generation
				dispatched = true
			}

			var probe *Ticket
			if ticket.Probe {
				probe = &ticket
				probeSent = true
			}

			taken[entry.ID] = struct{}{}
			room--
			sends.Add(1)
			w.inFlight.Add(1)
			lane.attach(entry, probe != nil)
			go func(entry *domain.EmailQueueEntry) {
				defer sends.Done()
				defer w.inFlight.Add(-1)
				defer func() { <-slots }()
				defer lane.detach(entry)

				// A throttle while this send waited cut the pace: its token belongs to the
				// old pace, so the row is left for the next round. The lane's own deferred
				// CancelProbe does not fire once probeSent is set, so a probe is given back
				// here, or the breaker would refuse every later probe.
				wait := slot.Delay
				if destSlot.Delay > wait {
					wait = destSlot.Delay
				}
				if !w.waitForToken(slot.Reservation, wait) ||
					w.rateLimiter.CurrentGeneration(integration.ID) != slot.Generation {
					w.destThrottle.Cancel(destSlot)
					if probe != nil {
						w.circuitBreaker.CancelProbe(integration.ID, *probe)
					}
					return
				}
				if opened := w.processReservedEntry(workspace, integration, entry, domainRecords, night, probe, slot.Generation, destSlot); opened != nil {
					openedMu.Lock()
					if openedErr == nil {
						openedErr = opened
					}
					openedMu.Unlock()
				}
			}(entry)
		}

		// A fetch that held rows of a group with no place left for them may have held little
		// else: the rows of the groups behind them in the queue were never fetched. The groups
		// that are full are left out of the next fetch, until the round has seen every group
		// it can send to. Each fetch leaves out at least one group more than the last, so
		// there are no more fetches than groups.
		if (len(full) == 0 && len(fullSenders) == 0 && len(fullClassPairs) == 0) || room == 0 {
			break
		}
		grew := false
		for _, group := range domain.DestinationGroups {
			if _, ok := full[group]; ok && !containsGroup(excluded, group) {
				excluded = append(excluded, group)
				grew = true
			}
		}
		for name := range fullSenders {
			if !containsString(excludedDomains, name) {
				excludedDomains = append(excludedDomains, name)
				grew = true
			}
		}
		for pair := range fullClassPairs {
			if !containsClassPair(excludedClassPairs, pair) {
				excludedClassPairs = append(excludedClassPairs, pair)
				grew = true
			}
		}
		// A fetch that leaves out nothing it had not left out already would return the same
		// rows (a row with no From address is not told apart by the fetch), and the round
		// has seen all it can.
		if !grew || len(excluded) >= len(domain.DestinationGroups) {
			break
		}
		// The rows already dispatched are due until their sends claim them, and may come back:
		// the fetch is longer by as many.
		entries, err = w.fetchLaneRows(workspace.ID, integration.ID, limit+len(taken), excluded, excludedDomains, excludedClassPairs, night)
		if err != nil {
			if w.ctx.Err() == nil {
				w.logger.WithFields(map[string]interface{}{
					"workspace_id":   workspace.ID,
					"integration_id": integration.ID,
					"error":          err.Error(),
				}).Error("Failed to fetch pending emails")
			}
			break
		}
		if len(entries) == 0 {
			break
		}
	}

	sends.Wait()

	// Every send that was in flight when the circuit opened has recorded its outcome by
	// now, so a pause triggered here holds the rows that failed alongside the one that
	// opened it, instead of leaving them to be retried.
	if openedErr != nil {
		w.logger.WithFields(map[string]interface{}{
			"integration_id": integration.ID,
			"workspace_id":   workspace.ID,
			"error":          openedErr.Error(),
		}).Warn("Circuit breaker opened for integration")
		if w.onCircuitOpen != nil {
			w.onCircuitOpen(workspace.ID, integration.ID, openedErr)
		}
	}
}

// laneSenderDomains are the sender domains a lane's rows can be sent from: the domains of the
// integration's senders and the domains with a cap, in order.
func laneSenderDomains(integration *domain.Integration, caps map[string]int) []string {
	seen := map[string]struct{}{}
	var names []string
	add := func(name string) {
		if name == "" {
			return
		}
		if _, done := seen[name]; !done {
			seen[name] = struct{}{}
			names = append(names, name)
		}
	}
	for _, sender := range integration.EmailProvider.Senders {
		add(domain.SenderDomainOfEmail(sender.Email))
	}
	for name := range caps {
		add(name)
	}
	sort.Strings(names)
	return names
}

// fetchLaneRows fetches up to limit due rows of the integration, leaving out the rows of the
// destination groups, and of the sender domains, that have no place left in the round, and
// the rows the night pause holds (night, the round's own answer).
//
// The sender-domain exclusion matches the From address the queue row carries, so it cannot hold
// back a row with no From address of its own — one that lets the provider use its default sender,
// whose resolved sender's domain can have spent its cap: the SQL sees no domain where that row
// is. Such a row is still refused by the round's own per-row check (entrySenderDomain reads
// through the provider's sender, not the payload), which puts it back and lets the rows behind it
// go out, so it costs one place in one round, not the window. The night pause leaves no-From rows
// to the same check for the same reason.
func (w *EmailQueueWorker) fetchLaneRows(workspaceID, integrationID string, limit int, excluded []domain.DestinationGroup, excludedDomains []string, excludedClassPairs []domain.FullClassPair, night *roundNight) ([]*domain.EmailQueueEntry, error) {
	if len(excludedClassPairs) > 0 {
		// The pairs are part of the night-pause fetch's filter, carried by it whether the
		// round's pause holds anything or not (an empty pause filter adds nothing, and the
		// repository's fetch delegates downwards on its own).
		var filter *domain.NightPauseFetchFilter
		if night != nil {
			filter = night.filter
		}
		return w.queueRepo.FetchPendingForIntegrationWithNightPause(w.ctx, workspaceID, integrationID, limit, excluded, excludedDomains, excludedClassPairs, filter)
	}
	if night != nil && !night.filter.Empty() {
		return w.queueRepo.FetchPendingForIntegrationWithNightPause(w.ctx, workspaceID, integrationID, limit, excluded, excludedDomains, nil, night.filter)
	}
	if len(excludedDomains) > 0 {
		return w.queueRepo.FetchPendingForIntegrationExcludingSenderDomains(w.ctx, workspaceID, integrationID, limit, excluded, excludedDomains)
	}
	if len(excluded) > 0 {
		return w.queueRepo.FetchPendingForIntegrationExcludingGroups(w.ctx, workspaceID, integrationID, limit, excluded)
	}
	return w.queueRepo.FetchPendingForIntegration(w.ctx, workspaceID, integrationID, limit)
}

// waitForToken waits until the reserved token is due. A stop ends the wait, gives the
// token back and reports false: the row has not been claimed and stays as it is.
func (w *EmailQueueWorker) waitForToken(reservation *rate.Reservation, delay time.Duration) bool {
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-w.ctx.Done():
		}
	}
	if w.ctx.Err() != nil {
		reservation.Cancel()
		return false
	}
	return true
}

// processOrphans fails the rows whose email integration no longer exists, so that they
// still reach a terminal state. It runs at most once per OrphanCheckInterval per
// workspace, sooner while a pass finds a full batch.
func (w *EmailQueueWorker) processOrphans(workspace *domain.Workspace, integrations []*domain.Integration) {
	if !w.orphanCheckDue(workspace.ID) {
		return
	}

	integrationIDs := make([]string, 0, len(integrations))
	for _, integration := range integrations {
		integrationIDs = append(integrationIDs, integration.ID)
	}

	entries, err := w.queueRepo.FetchPendingOrphans(w.ctx, workspace.ID, integrationIDs, orphanBatchSize)
	if err != nil {
		if w.ctx.Err() == nil {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Error("Failed to fetch emails of unknown integrations")
		}
		return
	}
	if len(entries) == orphanBatchSize {
		// More are probably waiting: look again next round rather than in a minute.
		w.orphanMu.Lock()
		delete(w.lastOrphanCheck, workspace.ID)
		w.orphanMu.Unlock()
	}

	for _, entry := range entries {
		if w.ctx.Err() != nil {
			return
		}
		w.failOrphan(workspace, entry)
	}
}

// orphanCheckDue reports whether the workspace's orphan pass is due, and if so records
// that it runs now.
func (w *EmailQueueWorker) orphanCheckDue(workspaceID string) bool {
	w.orphanMu.Lock()
	defer w.orphanMu.Unlock()

	if last, ok := w.lastOrphanCheck[workspaceID]; ok && time.Since(last) < w.config.OrphanCheckInterval {
		return false
	}
	w.lastOrphanCheck[workspaceID] = time.Now()
	return true
}

// failOrphan deals with a row whose email integration is gone. When exactly one other
// integration that can serve marketing owns the row's From (the integration was deleted after
// its senders were split off to others), the row moves there like any row whose sender moved,
// and its integration's lane sends it. Otherwise it records a failed attempt, spending the
// row's attempts like any failure, so the row ends in a terminal state instead of waiting
// forever.
func (w *EmailQueueWorker) failOrphan(workspace *domain.Workspace, entry *domain.EmailQueueEntry) {
	// Mark as processing first to increment attempts, then handle error
	if err := w.queueRepo.MarkAsProcessing(w.ctx, workspace.ID, entry.ID, entry.IntegrationID); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Warn("Failed to mark entry as processing")
		return
	}
	if w.moveToSenderOwner(workspace, entry.IntegrationID, entry) {
		return
	}
	w.handleError(workspace, entry, fmt.Errorf("integration not found: %s", entry.IntegrationID), nil)
}

// SetAutomationRepo injects the automation repository used by the stop-on-reply
// just-in-time guard. Optional; when unset the guard is skipped.
func (w *EmailQueueWorker) SetAutomationRepo(repo domain.AutomationRepository) {
	w.automationRepo = repo
}

// SetHistoryResender injects what the worker uses to mark a message that failed before as
// being sent again. With it, the message's history row is written just before the provider is
// called (failure cleared, dated at this send), and a row whose history cannot be written is put
// back in the queue, out of the window, instead of holding its integration. Without it the
// worker writes a re-send's history after the send, as it did before.
func (w *EmailQueueWorker) SetHistoryResender(resender HistoryResender) {
	w.historyResender = resender
}

// SetSenderDomainRepo injects the sender domain repository whose caps the destination
// throttle holds each domain to. Optional; when unset a domain sends as it always did.
func (w *EmailQueueWorker) SetSenderDomainRepo(repo domain.SenderDomainRepository) {
	w.senderDomainRepo = repo
}

// uncheckedRefreshInterval is how often a workspace's marks of the unchecked share are refreshed.
const uncheckedRefreshInterval = 5 * time.Minute

// uncheckedRefreshTimeout is the longest one batch of the refresh may take.
const uncheckedRefreshTimeout = 5 * time.Second

// uncheckedRefreshBatch is how many marked emails one batch looks at. A batch that fails makes the
// next one a quarter as large, down to uncheckedRefreshMinBatch, so that a slow database still lets
// the refresh get on.
const (
	uncheckedRefreshBatch    = 1000
	uncheckedRefreshMinBatch = 10
)

// uncheckedRefreshAlertAfter is how many failures in a row make the refresh an error in the log:
// people who got a good check stay held for as long as it fails.
const uncheckedRefreshAlertAfter = 3

// uncheckedRefreshState is where the refresh of one workspace's marks stands.
type uncheckedRefreshState struct {
	last    time.Time // when it last began
	running bool
	after   string // the id the next batch goes on from, "" the first
	batch   int
	failed  int // in a row, with no batch done in between
}

// SetUncheckedFirstStore injects what the worker refreshes and reads the mark of the unchecked
// share through. Optional; when unset the worker sends as it always did.
func (w *EmailQueueWorker) SetUncheckedFirstStore(store domain.UncheckedFirstStore) {
	w.uncheckedStore = store
}

// refreshUncheckedMarks starts, every uncheckedRefreshInterval for the workspace, the refresh that
// turns off the marks of the waiting emails whose address got a good check or a delivery since the
// email was queued. It runs beside the round, never before its sends: a slow one holds up nothing. One
// at a time for a workspace; the worker's loop waits for it when it stops.
func (w *EmailQueueWorker) refreshUncheckedMarks(workspace *domain.Workspace) {
	if w.uncheckedStore == nil {
		return
	}
	now := w.clock()
	w.uncheckedMu.Lock()
	state, ok := w.uncheckedRefresh[workspace.ID]
	if !ok {
		state = &uncheckedRefreshState{batch: uncheckedRefreshBatch}
		w.uncheckedRefresh[workspace.ID] = state
	}
	if state.running || (ok && now.Sub(state.last) < uncheckedRefreshInterval) {
		w.uncheckedMu.Unlock()
		return
	}
	state.running, state.last = true, now
	w.uncheckedMu.Unlock()

	ctx := w.ctx
	skip := workspace.Settings.EffectiveSendingRules().UncheckedShareSkipCategories
	w.uncheckedRefreshes.Add(1)
	go func() {
		defer w.uncheckedRefreshes.Done()
		w.runUncheckedRefresh(ctx, workspace.ID, skip, state)
	}()
}

// runUncheckedRefresh goes through the workspace's marked emails batch by batch. A batch that fails
// ends it: the next try, a minute later, goes on from there with a smaller batch, and nothing the
// batches before it did is lost. Only the running refresh touches after, batch and failed.
func (w *EmailQueueWorker) runUncheckedRefresh(ctx context.Context, workspaceID string, skip []string, state *uncheckedRefreshState) {
	var err error
	for ctx.Err() == nil {
		batchCtx, cancel := context.WithTimeout(ctx, uncheckedRefreshTimeout)
		var last string
		_, last, err = w.uncheckedStore.RefreshUncheckedFirst(batchCtx, workspaceID, skip, state.after, state.batch)
		cancel()
		if err != nil {
			break
		}
		if state.failed >= uncheckedRefreshAlertAfter {
			w.logger.WithFields(map[string]interface{}{
				"event":        "unchecked_refresh_back",
				"workspace_id": workspaceID,
			}).Info("The marks of first emails to people without a good check are refreshed again")
		}
		state.after, state.failed = last, 0
		if last == "" {
			state.batch = uncheckedRefreshBatch
			break
		}
	}

	if err != nil && ctx.Err() == nil {
		state.failed++
		if state.batch == uncheckedRefreshMinBatch {
			state.after = "" // not even the smallest batch gets past here: the others are not left waiting for it
		}
		state.batch = max(state.batch/4, uncheckedRefreshMinBatch)
		log := w.logger.WithFields(map[string]interface{}{
			"event":           "unchecked_refresh_failed",
			"workspace_id":    workspaceID,
			"failed_in_a_row": state.failed,
			"error":           err.Error(),
		})
		if state.failed == uncheckedRefreshAlertAfter {
			log.Error("The marks of first emails to people without a good check have failed to refresh three times in a row without getting on: people checked since then are still held; tried again every minute")
		} else {
			log.Warn("Failed to refresh the marks of the first emails to people without a good check; tried again in a minute")
		}
	}

	w.uncheckedMu.Lock()
	if err != nil {
		state.last = state.last.Add(time.Minute - uncheckedRefreshInterval)
	}
	state.running = false
	w.uncheckedMu.Unlock()
}

// SetEmailSuppressionRepo injects the repository the worker reads email_suppressions through.
// Optional; when unset (a test harness) the lookup is skipped.
func (w *EmailQueueWorker) SetEmailSuppressionRepo(repo domain.EmailSuppressionRepository) {
	w.suppressionRepo = repo
}

// SetContactListRepo injects the repository the worker reads a person's row on a list
// through. Optional; when unset (a test harness) the opt-out check is skipped.
func (w *EmailQueueWorker) SetContactListRepo(repo domain.ContactListRepository) {
	w.contactListRepo = repo
}

// SetNightPauseRepo injects the repository the worker reads the night pause settings
// through. Optional; when unset the worker sends as it always did, which is how a test
// harness runs. When it is set and its read fails with no good read young enough to stand
// in, the workspace's marketing mail is held for the round: the pause is a rule someone
// asked for, so it fails closed, the opposite of the sender domain records.
func (w *EmailQueueWorker) SetNightPauseRepo(repo domain.NightPauseRepository) {
	w.nightPauseRepo = repo
}

// processEntry claims and sends one row whose token is due. A probe row carries the
// ticket its lane was granted; any other row asks the breaker now, since the circuit
// may have opened while it waited for its token. generation is the one its token was
// reserved in. It returns the classified error when this send's failure opened the
// circuit, for the lane to act on once its sends are done.
func (w *EmailQueueWorker) processEntry(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, probe *Ticket, generation uint64) *emailerror.ClassifiedError {
	return w.processReservedEntry(workspace, integration, entry, nil, nil, probe, generation, DestinationSlot{})
}

// processReservedEntry is processEntry for a row that holds a place in the integration's
// destination throttle. The place is given back when the row is not sent after all: the
// circuit opened while it waited, a reply ended the journey, its sender was gone, the night
// pause held it. Without that, an outage that opens the circuit mid-round would use up the
// window's places on emails that never left. A row that is sent moves its place to the
// moment it is handed to the provider, which is what the window counts. The zero slot holds
// nothing.
// records is the round's snapshot of the workspace's sender domain records
// (senderDomainRecords), which the sender state check below asks; nil skips the check,
// which a round whose records could not be read does. night is the round's night pause
// (roundNight); nil skips that check too, which a round without the repo wired does.
func (w *EmailQueueWorker) processReservedEntry(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, records map[string]domain.SenderDomain, night *roundNight, probe *Ticket, generation uint64, place DestinationSlot) *emailerror.ClassifiedError {
	reachedProvider := false
	claimed := false
	// marked says the message's history row was written as sent before the provider was called
	// (a message sent again, or the stop-on-reply row of a Mailgun automation email): if the
	// send then fails, the row must be corrected, or it reads sent for an email that was not.
	marked := false
	// A send that panics must not take the worker down with it, nor leave its row at the head of
	// the window to panic the worker again each time it is fetched. Registered first, so it runs
	// after the other defers have given back the throttle place and the probe.
	defer func() {
		if recovered := recover(); recovered != nil {
			w.settlePanicked(workspace, integration, entry, recovered, claimed, reachedProvider)
		}
	}()
	defer func() {
		if !reachedProvider {
			w.destThrottle.Cancel(place)
		}
	}()

	var ticket Ticket
	if probe != nil {
		ticket = *probe
	} else {
		var allowed bool
		ticket, allowed = w.circuitBreaker.Allow(integration.ID)
		if !allowed {
			w.logger.WithFields(map[string]interface{}{
				"entry_id":       entry.ID,
				"integration_id": integration.ID,
			}).Debug("Circuit breaker open, leaving the email queued")
			return nil
		}
	}

	// A probe that never reaches the provider is given back, so the next round can
	// probe at once instead of after another cooldown.
	settled := false
	defer func() {
		if ticket.Probe && !settled {
			w.circuitBreaker.CancelProbe(integration.ID, ticket)
		}
	}()

	if w.ctx.Err() != nil {
		return nil
	}

	// Mark as processing (this increments attempts)
	// The claim holds only while the row is still queued on the integration this lane fetched it
	// for: another instance may have moved it to the integration that owns its From meanwhile.
	if err := w.queueRepo.MarkAsProcessing(w.ctx, workspace.ID, entry.ID, integration.ID); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Warn("Failed to mark entry as processing, may be processed by another worker")
		return nil
	}
	claimed = true

	// Where a reply goes is the sender's to say, read now: a change counts for the waiting emails too.
	// A flow that stops when somebody answers keeps the address its template names, where its replies
	// are read.
	if entry.Payload.ContactAutomationID == nil {
		entry.Payload.EmailOptions.ReplyTo = integration.EmailProvider.ReplyToOf(entry.Payload.ResolvedSenderID, entry.Payload.FromAddress, entry.Payload.EmailOptions.ReplyTo)
	}

	// Build the send request
	request := entry.Payload.ToSendEmailProviderRequest(
		workspace.ID,
		entry.IntegrationID,
		entry.MessageID,
		entry.ContactEmail,
		&integration.EmailProvider,
	)

	// Stop-on-reply for capture providers (e.g. SES, which overwrites the Message-ID): give
	// the send a place to write the provider-returned MessageId so we can store the
	// recipient-visible Message-ID post-send. Only the captured value is meaningful here.
	var capturedMessageID string
	if entry.SourceType == domain.EmailQueueSourceAutomation && domain.ProviderCapturesMessageID(entry.ProviderKind) {
		request.CapturedMessageID = &capturedMessageID
	}

	// Stop-on-reply just-in-time guard: for automation sends flagged with a
	// contact_automation_id, re-check the journey is still active right before
	// sending. If a reply exited it after this email was enqueued, cancel the send.
	//
	// This check belongs HERE, at the actual provider call, and moving it earlier
	// reopens the hole it exists to close. Stopping a journey has two async windows:
	// a contact asleep in a delay, which the event interrupt closes by flipping the
	// journey status so the scheduler stops picking it up; and an email already
	// sitting in this queue, which nothing upstream can recall. The email node only
	// enqueues, so a guard there proves nothing about the moment of sending. The
	// third layer is the optimistic lock on the journey persist, which stops the
	// executor writing over an exit that landed mid-tick. Remove any one and
	// "exited" stops meaning no further mail goes out.
	if w.automationRepo != nil && entry.Payload.ContactAutomationID != nil {
		ca, lookupErr := w.automationRepo.GetContactAutomation(w.sendCtx, workspace.ID, *entry.Payload.ContactAutomationID)
		if lookupErr != nil {
			// Fail open (send) but make it observable — a silent allow could mask a
			// systematically broken guard.
			w.logger.WithFields(map[string]interface{}{
				"entry_id":              entry.ID,
				"contact_automation_id": *entry.Payload.ContactAutomationID,
				"error":                 lookupErr.Error(),
			}).Warn("Stop-on-reply JIT guard lookup failed; proceeding with send (fail-open)")
		} else if ca != nil && ca.Status != domain.ContactAutomationStatusActive {
			w.logger.WithFields(map[string]interface{}{
				"entry_id":              entry.ID,
				"contact_automation_id": *entry.Payload.ContactAutomationID,
				"status":                string(ca.Status),
			}).Info("Skipping automation email: journey no longer active (stop-on-reply)")
			// Remove the entry from the queue without sending.
			if delErr := w.queueRepo.MarkAsSent(w.writeCtx, workspace.ID, entry.ID); delErr != nil {
				w.logger.WithFields(map[string]interface{}{
					"entry_id": entry.ID,
					"error":    delErr.Error(),
				}).Warn("Failed to remove cancelled (stop-on-reply) entry")
			}
			return nil
		}
	}

	// A row whose From (or chosen sender) left the integration it is bound to, because the
	// sender was moved to another integration while the row waited, goes to the integration
	// that owns it and is sent from there. Only when no usable integration owns the From does
	// it fall through to the refusals below.
	if w.rebindToSenderOwner(workspace, integration, entry) {
		return nil
	}

	// The From of this row was resolved from a sender chosen on a broadcast variation or an
	// automation step when it was queued. That sender can be deleted while the row waits,
	// and a retry can send it through another integration than the one that had it: the
	// provider would still send as the stored address, so the row is refused instead,
	// permanently — a retry cannot bring the sender back. This is not a provider failure,
	// so the breaker never hears of it; the probe it may hold is given back by the defer.
	//
	// After the stop-on-reply guard, so an entry a reply cancelled is dropped by the guard
	// and not failed for a sender it was never going to send with, and before the matchable
	// message_history row below, so a refused row records its failure and nothing else.
	if entry.Payload.SenderID != "" {
		if _, err := integration.EmailProvider.ResolveSender(entry.Payload.SenderID, ""); err != nil {
			w.warnSenderRefusedOnce(workspace.ID, integration.ID, entry.Payload.SenderID, entry, err)
			w.handleError(workspace, entry, err, &emailerror.ClassifiedError{
				Original:  err,
				Type:      emailerror.ErrorTypeUnknown,
				Provider:  string(integration.EmailProvider.Kind),
				Retryable: false,
			})
			return nil
		}
	}

	// The From of this row is the address of the sender it was queued with, and that sender
	// belongs to the integration that owned it then. A row bound to an integration that does
	// not have the address as a sender (a retry rebound it, the sender moved to another
	// integration or was deleted, the integration was swapped) would still go out as the stored
	// address, through a connection that never owned it, and look like a send from the owner.
	// It is refused for good, as a row whose chosen sender is gone is: a retry cannot bring
	// the sender back. A row with no From lets the provider use its own default sender, which
	// it owns.
	if entry.Payload.FromAddress != "" && !integration.EmailProvider.HasSenderEmail(entry.Payload.FromAddress) {
		err := fmt.Errorf("from address %s is not a sender of integration %s: refusing to send as an address the integration does not own", entry.Payload.FromAddress, integration.ID)
		w.warnSenderRefusedOnce(workspace.ID, integration.ID, entry.Payload.FromAddress, entry, err)
		w.handleError(workspace, entry, err, &emailerror.ClassifiedError{
			Original:  err,
			Type:      emailerror.ErrorTypeUnknown,
			Provider:  string(integration.EmailProvider.Kind),
			Retryable: false,
		})
		return nil
	}

	// A hard-bounced or complained address is not mailed, whichever contact or flow queued
	// the row: email_suppressions is keyed by the address, so a contact re-created after its
	// deletion is still blocked. The same last-moment position as the eligibility check, for
	// the same reason: the row can have waited hours behind rate limits since it was queued.
	if !w.checkNotSuppressed(workspace, integration, entry) {
		return nil
	}

	// Someone who unsubscribed after this email was queued is not mailed either: the list
	// status was read when the email was queued, and it can have waited up to two days.
	if !w.checkNotOptedOut(workspace, integration, entry) {
		return nil
	}

	// The sender state, asked one last time before the provider call. This row can have
	// waited hours behind rate limits since it was queued, and its sender's domain can
	// have been held — or its day spent — in that time; a hold must stop the mail that is
	// already in the queue, not only the mail the pool would have queued. The same
	// question the pool pick asked (domain.CheckSenderEligibility), read from the
	// round's snapshot: a hold that lands after it goes out with this round's rows and
	// is caught by the next.
	if !w.checkSenderDomainState(workspace, integration, entry, records) {
		return nil
	}

	// The night pause, asked one last time with the clock of this moment, the same place
	// the sender state is asked: this row can have waited hours behind rate limits since it
	// was queued, and the hours its owners named can have begun in that time — a change of
	// the pause counts at once for the waiting emails. An email whose provider call has
	// begun is past this point and finishes.
	if !w.checkNightPause(workspace, integration, entry, night) {
		return nil
	}

	// The unchecked share, asked one last time with what is read now: a row that waited for
	// days may have got a good check or a delivery since it was marked. Marked rows only.
	if !w.checkUncheckedFirst(workspace, integration, entry, &place) {
		return nil
	}

	// The first moment of the comparison of the send decision: the email is about to leave, and the new function is asked whether it
	// may (send_shadow_send.go). It is a calculation on facts the round made, in a recover; it cannot hold the email.
	w.shadow.leaving(entry)

	// Send the email. The place in the destination window is dated from here, not from when
	// it was taken: everything above waits on the database, and a window that counted from
	// the earlier time would let the next email to the group follow this one too soon. The
	// same wait can have let the emails of the places taken after this one go first, and then
	// this one follows them at the window's pace: it waits for the gap they ask for.
	if !w.destThrottle.Handoff(w.sendCtx, place) {
		// Cancelled because the shutdown grace ran out while it waited for its turn: nothing
		// was sent, and the row stays in processing, as it does for a send cut at that point.
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
		}).Warn("Send aborted at shutdown while waiting for its turn in the destination window; the email will be retried after the restart")
		return nil
	}

	// A message that has been tried before and is sent again (the queue retried it, or a
	// campaign's retry revived the row with the same message id) has a history row, which says
	// failed or, when the attempt before this one could not correct it, sent. It is marked as
	// sent now, right before the provider is called: the failure is cleared and the row is dated
	// at this send, which is what a delay after the email counts from and what a delivery event
	// is matched to the message by. The write needs the row's lock, and a lock somebody else
	// holds would make it wait for ever and, with it, the place this email holds; so it waits for
	// HistoryWriteTimeout at most, and a row that cannot be written is put back in the queue, out
	// of the window, with nothing sent (the throttle place goes back through the defer above, as
	// for any row that does not reach the provider).
	resent, ok := w.recordResend(workspace, integration, entry)
	if !ok {
		return nil
	}
	marked = resent

	// Stop-on-reply: persist the matchable message_history row (carrying smtp_message_id)
	// BEFORE the email physically leaves the provider, so a fast inbound reply (e.g. an
	// auto-responder) can always resolve via GetBySMTPMessageID even if it arrives in the
	// window before the post-send upsert. The post-send upsert below preserves the value
	// (ON CONFLICT COALESCE). Only matters for automation sends where we set the Message-ID.
	//
	// After the throttle handoff and the mark above, immediately before the provider call, and
	// not earlier: this write says sent (and, over a failed row, clears the failure and dates the
	// message), so it must not run for a send that is then cancelled or refused before the
	// provider is reached, and the date it leaves is the moment of the send.
	if entry.SourceType == domain.EmailQueueSourceAutomation && domain.ProviderSetsOwnMessageID(entry.ProviderKind) {
		if w.upsertMessageHistory(w.sendCtx, workspace.ID, workspace.Settings.SecretKey, entry, "", nil) == nil {
			marked = true
		}
	}

	reachedProvider = true
	err := w.emailService.SendEmail(w.sendCtx, *request, true) // isMarketing = true
	if err != nil {
		if w.sendCtx.Err() != nil {
			// Cancelled because the shutdown grace ran out: the provider did not refuse
			// the email, and may even have accepted it. Recording a failure would count
			// against the provider and schedule a retry on top of the possible send, so
			// the row stays in processing, as a send cut by a crash would, and is
			// retried two minutes after the restart.
			w.logger.WithFields(map[string]interface{}{
				"entry_id": entry.ID,
				"error":    err.Error(),
			}).Warn("Send aborted at shutdown; the email will be retried after the restart")
			return nil
		}

		// The server had the whole message and never answered: the retry can deliver it twice.
		// Counted and said each time, so that how often it happens can be read.
		if errors.Is(err, emailerror.ErrUnconfirmed) {
			w.logger.WithFields(map[string]interface{}{
				"entry_id":          entry.ID,
				"message_id":        entry.MessageID,
				"workspace_id":      workspace.ID,
				"integration_id":    integration.ID,
				"unconfirmed_total": w.countUnconfirmed(workspace.ID, integration.ID),
			}).Warn("The mail server never confirmed an email it had received in full; the retry may deliver it twice")
		}

		// Classify the error
		classifiedErr := w.errorClassifier.Classify(err, integration.EmailProvider.Kind)

		// Log the classification for debugging. The original error is redacted: a
		// server's own refusal may name the recipient, and the log is not where the
		// address goes — the queue row keeps it.
		w.logger.WithFields(map[string]interface{}{
			"entry_id":    entry.ID,
			"error_type":  classifiedErr.Type,
			"provider":    classifiedErr.Provider,
			"http_status": classifiedErr.HTTPStatus,
			"retryable":   classifiedErr.Retryable,
			"original":    redactEmailAddresses(err.Error()),
		}).Debug("Classified send error")

		// A refusal for the sending pace slows the integration down and gives the email
		// back, without counting against the provider, until the pace has sat at its
		// floor: then the provider is refusing more than slowing down can fix.
		if classifiedErr.RateLimited {
			outcome := w.rateLimiter.RecordThrottle(integration.ID, integrationRate(integration), generation)
			if outcome.Decreased {
				w.logger.WithFields(map[string]interface{}{
					"integration_id": integration.ID,
					"workspace_id":   workspace.ID,
					"from_per_min":   outcome.From,
					"to_per_min":     outcome.To,
					"error":          err.Error(),
				}).Warn("Provider asked to send more slowly; lowering the integration's pace")
			}
			if !outcome.AtFloor {
				settled = true
				if w.health != nil {
					// No error to show anyone: the email goes out later at the lower pace.
					w.health.RecordPaced(workspace.ID, integration.ID)
				}
				if ticket.Probe {
					// Neither back nor down: the next probe goes once the lower pace
					// gives a token.
					w.circuitBreaker.CancelProbe(integration.ID, ticket)
				}
				w.releaseThrottled(workspace, integration, entry, err, marked)
				return nil
			}
		}

		// The provider refused it: reported whatever happens to the email next, a retry included,
		// with the class the breaker is told here. A refusal for the pace gets this far only once
		// slowing down no longer helps.
		if w.health != nil {
			w.health.RecordRefused(workspace.ID, integration.ID, string(classifiedErr.Type), err)
		}

		// Record failure to circuit breaker (only counts provider errors)
		settled = true
		counted, opened := w.circuitBreaker.RecordFailure(integration.ID, ticket, classifiedErr)
		if classifiedErr.IsRecipientError() {
			// The provider took the request at this pace.
			w.rateLimiter.RecordAccepted(integration.ID, generation)
		}

		// A send allowed before the circuit opened and refused after it shares the
		// outage of the sends that opened it. It is scheduled for a retry even when the
		// provider calls the refusal permanent, so the pause that follows the opening
		// holds it with the rest instead of giving the recipient up.
		if !counted && classifiedErr.IsProviderError() && w.circuitBreaker.IsOpen(integration.ID) {
			held := *classifiedErr
			held.Retryable = true
			classifiedErr = &held
		}

		w.settleFailure(workspace, integration, entry, err, classifiedErr, marked)
		if opened {
			return classifiedErr
		}
		return nil
	}

	settled = true
	w.shadow.sentOK(workspace.ID)
	w.circuitBreaker.RecordSuccess(integration.ID, ticket)
	w.rateLimiter.RecordAccepted(integration.ID, generation)
	if w.health != nil {
		w.health.RecordAccepted(workspace.ID, integration.ID)
	}

	// Mark as sent
	if err := w.queueRepo.MarkAsSent(w.writeCtx, workspace.ID, entry.ID); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Error("Failed to mark email as sent")
		return nil
	}

	// Upsert message history (success - clears any previous failure). capturedMessageID
	// carries the SES-returned Message-ID for the reply-matching row (empty for others).
	w.upsertMessageHistory(w.writeCtx, workspace.ID, workspace.Settings.SecretKey, entry, capturedMessageID, nil)

	w.logger.WithFields(map[string]interface{}{
		"entry_id":     entry.ID,
		"message_id":   entry.MessageID,
		"recipient":    entry.ContactEmail,
		"source_type":  entry.SourceType,
		"source_id":    entry.SourceID,
		"workspace_id": workspace.ID,
	}).Debug("Email sent successfully")

	// Call success callback
	if w.onEmailSent != nil {
		w.onEmailSent(workspace.ID, entry.SourceType, entry.SourceID, entry.MessageID)
	}
	return nil
}

// checkSenderDomainState is the queue worker's ask of the one eligibility question
// (domain.CheckSenderEligibility) — the same question the pool pick asked before the row
// was queued: may this row's sender's domain send now, and how many today. A row that
// cannot is not sent: it is released with the queue's retry delay and its attempt
// returned, never failed and never counted against the provider, so it goes out the
// moment the domain can send again. The day's sends are read from the throttle's own
// domain bucket (DomainSentToday) — the same bucket that enforces the cap, never a second
// count — and a row with no From domain, or whose domain has no record, sends as it
// always did.
func (w *EmailQueueWorker) checkSenderDomainState(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, records map[string]domain.SenderDomain) bool {
	if records == nil {
		return true
	}
	name := entrySenderDomain(&integration.EmailProvider, entry)
	if name == "" {
		return true
	}
	record, known := records[name]
	if !known {
		return true
	}
	answer := domain.CheckSenderEligibility(&record, w.destThrottle.DomainSentToday(workspace.ID, name),
		domain.SenderSendContext{
			// NewAddress is not known here today (whether the workspace has ever
			// delivered to this recipient), which the planned scope and role rules
			// read; v54 answers for every send the same.
			Campaign: domain.CampaignRef{Kind: campaignKindOf(entry.SourceType), ID: entry.SourceID},
		})
	if answer.Eligible {
		return true
	}
	// One line an hour for each domain an integration's sends are being held back by: a
	// domain held across a whole campaign's queue would otherwise say it once a row.
	if w.onceAnHour(&w.refusalMu, w.refusalLogged, workspace.ID+"/"+integration.ID+"/"+name) {
		w.logger.WithFields(map[string]interface{}{
			"entry_id":      entry.ID,
			"message_id":    entry.MessageID,
			"source_type":   entry.SourceType,
			"workspace_id":  workspace.ID,
			"sender_domain": name,
			"reason":        answer.Reason,
		}).Info("Not sending a queued email: its sender domain cannot send now, released for retry")
	}
	w.releaseClaimUntil(workspace.ID, integration.ID, entry,
		"claim released: the sender domain cannot send now: "+answer.Reason,
		// The delay a failed send of this attempt gets: the row's attempts, this claim's included.
		domain.CalculateNextRetryTime(entry.Attempts+1))
	return false
}

// checkNightPause is the queue worker's ask of the night pause, one last time before the
// provider is called: does any level's setting hold this email's campaign or its sender's
// domain at this moment. A row that is held is not sent: it is released, its attempt
// returned, never failed and never counted against the provider. The place it holds in the
// destination window goes back through the caller's defer, as for any row that does not
// reach the provider: a paused email uses no place in any limit, and its attempts and its
// place in the queue stay as they are.
//
// When the row goes back is decided by what the next fetch can see on its own: a row whose
// campaign or sender domain the fetch leaves out while the pause holds is due at once —
// the fetch holds it, and a change of the setting counts at once instead of at the window's
// end. Only a row without a From address (and not paused by its campaign's own rule), which
// the fetch cannot see, waits, and never until the end of the pause: at most
// nightPauseReleaseRetry, so an owner who lifts or shortens the window is waited out in
// minutes, not hours.
//
// The same ask holds a row whose warming sender domain's day has not been judged yet:
// nothing marketing of a warming domain leaves after the reset until the daily step of that
// domain is done, and only that domain is held. A row the fetch can see is due at once;
// one it cannot waits the minute of nightWarmupHoldRetry.
func (w *EmailQueueWorker) checkNightPause(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, night *roundNight) bool {
	if night == nil {
		return true
	}
	now := w.clock()
	name := entrySenderDomain(&integration.EmailProvider, entry)
	state := domain.NightPauseInForce(now, night.rules.NightPause, night.own, campaignKindOf(entry.SourceType), entry.SourceID, name)
	if state.PausedNow {
		resumes := now
		if state.ResumesAt != nil {
			resumes = *state.ResumesAt
		} else if state.Source == domain.NightPauseSourceAll {
			// The pause of all marketing has no end of its own: never due at once, or it would come round
			// at every round.
			resumes = now.Add(nightPauseReleaseRetry)
		}
		// The fetch leaves out a row whose From is on a paused domain, and one whose
		// campaign is paused by its own rule whatever its From; either is due at once.
		// A row only the workspace's answer holds, with no From the fetch could read, waits
		// for the window — but never longer than the retry below, so a change counts soon.
		// The switch of all marketing is not the night pause, and says so in the reason and in the log.
		allPaused := state.Source == domain.NightPauseSourceAll
		until := now
		reason := "claim released: the night pause holds the email"
		if allPaused {
			reason = "claim released: all marketing is paused"
		}
		if !fetchSeesThePause(entry.Payload.FromAddress, state) {
			if resumes.After(now.Add(nightPauseReleaseRetry)) {
				until = now.Add(nightPauseReleaseRetry)
			} else {
				until = resumes
			}
			if allPaused {
				reason = "claim released: all marketing is paused, due again at " + until.UTC().Format(time.RFC3339)
			} else {
				reason = "claim released: the night pause holds the email until " + until.UTC().Format(time.RFC3339)
			}
		}
		// One line an hour for each campaign and domain the night holds, as the sender
		// state does: a window that holds a whole queue would otherwise say it once a row.
		if w.onceAnHour(&w.refusalMu, w.refusalLogged, workspace.ID+"/"+integration.ID+"/night/"+campaignKindOf(entry.SourceType)+"/"+entry.SourceID+"/"+name) {
			w.logger.WithFields(map[string]interface{}{
				"entry_id":      entry.ID,
				"message_id":    entry.MessageID,
				"source_type":   entry.SourceType,
				"workspace_id":  workspace.ID,
				"sender_domain": name,
				"source":        state.Source,
				"resumes_at":    resumes.UTC().Format(time.RFC3339),
				"due_again_at":  until.UTC().Format(time.RFC3339),
			}).Info(heldLogLine(allPaused))
		}
		w.releaseClaimUntil(workspace.ID, integration.ID, entry, reason, until)
		return false
	}
	if night.warmupHold(name, now) {
		until := now.Add(nightWarmupHoldRetry)
		if entry.Payload.FromAddress != "" {
			// The fetch leaves the unjudged domain's rows out on its own; this row is due
			// at once and the fetch holds it.
			until = now
		}
		w.releaseClaimUntil(workspace.ID, integration.ID, entry,
			"claim released: the day of the sender domain has not been judged yet",
			until)
		return false
	}
	return true
}

// nightPauseReleaseRetry is how long a row without a From address — one the fetch cannot
// see, so the SQL exclusion cannot hold it — waits after the pause holds it: at most five
// minutes, never until the end of the window, so an owner's change of the setting counts
// within minutes for these rows too.
const nightPauseReleaseRetry = 5 * time.Minute

// heldLogLine is what the log says of a queued email the pause holds: the switch of all marketing is
// not the night pause.
func heldLogLine(allPaused bool) string {
	if allPaused {
		return "Not sending a queued email: all marketing is paused"
	}
	return "Not sending a queued email: the night pause holds it"
}

// fetchSeesThePause says whether the next fetch leaves this row out by itself: its From
// address is in the payload (the SQL reads the domain off it, whatever sender the row
// resolves to at the last moment), or its campaign is paused by its own rule, which the
// fetch matches on the source alone. A row held only by the workspace's or a sender's
// answer, with no From in its payload, is invisible to the fetch.
func fetchSeesThePause(fromAddress string, state domain.NightPauseState) bool {
	return fromAddress != "" || state.Source == domain.NightPauseSourceCampaign
}

// campaignKindOf names the campaign kind a queued row's source is: a broadcast or an
// automation flow, which the eligibility question's context carries for the campaign-side
// rules that read it (domain.SenderSendContext).
func campaignKindOf(sourceType domain.EmailQueueSourceType) string {
	if sourceType == domain.EmailQueueSourceBroadcast {
		return domain.CampaignKindBroadcast
	}
	return domain.CampaignKindAutomation
}

// rebindToSenderOwner moves a claimed row whose From, or chosen sender, is no longer a sender of
// the integration it is bound to onto the one integration that owns it, and leaves it pending
// for that integration's lane. It reports whether the row was dealt with: moved, or released
// because it could not be moved. It reports false when the row needs no move, or when no
// integration can take it (none owns the From, only a transactional-only one does, or several
// do), and the caller refuses it as before.
//
// Moving a row is not a send and not a failure: the attempt its claim counted is returned, the
// circuit breaker is never told, and the throttle place it holds goes back through the caller's
// defers, as for any row that does not reach the provider. Without this, splitting an
// integration's senders over several integrations would fail every row queued on the old one
// whose sender moved.
func (w *EmailQueueWorker) rebindToSenderOwner(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry) bool {
	provider := &integration.EmailProvider
	senderLeft := entry.Payload.SenderID != "" && !provider.HasSender(entry.Payload.SenderID)
	fromLeft := entry.Payload.FromAddress != "" && !provider.HasSenderEmail(entry.Payload.FromAddress)
	if !senderLeft && !fromLeft {
		return false
	}
	return w.moveToSenderOwner(workspace, integration.ID, entry)
}

// moveToSenderOwner is the move itself, for a row claimed on boundID, an integration that has
// not got its From (or that is gone): to the one integration that owns it, with the sender of
// that integration at the From as its sender. A row that cannot be moved, because the move
// failed or the row is no longer the claim of boundID, is released: back to pending with its
// attempt returned, never left in processing for the stuck-row reclaim to find and count against
// its attempts.
func (w *EmailQueueWorker) moveToSenderOwner(workspace *domain.Workspace, boundID string, entry *domain.EmailQueueEntry) bool {
	owner := workspace.SenderOwnerOfFrom(boundID, entry.Payload.SenderID, entry.Payload.ResolvedSenderID, entry.Payload.FromAddress)
	if owner == nil {
		return false
	}

	// A row that names a sender takes the owner's sender at its From: the id the sender had
	// before the split is on no sender of the owner when the integration was split off through the
	// console, and the worker sends a row only through an integration that has the sender it names.
	ownerSenderID := ""
	if entry.Payload.SenderID != "" || entry.Payload.ResolvedSenderID != "" {
		ownerSenderID = owner.EmailProvider.SenderIDForAddress(entry.Payload.FromAddress, entry.Payload.SenderID, entry.Payload.ResolvedSenderID)
	}
	moved, err := w.queueRepo.RebindToIntegration(w.writeCtx, workspace.ID, entry.ID, boundID, owner.ID,
		owner.EmailProvider.Kind, owner.EmailProvider.RateLimitPerMinute, ownerSenderID)
	if err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id":       entry.ID,
			"integration_id": boundID,
			"owner_id":       owner.ID,
			"error":          err.Error(),
		}).Error("Failed to move an email to the integration that owns its sender")
		w.releaseClaim(workspace.ID, boundID, entry, "claim released: moving the email to the integration that owns its sender failed: "+err.Error())
		return true
	}
	if !moved {
		w.releaseClaim(workspace.ID, boundID, entry, "claim released: the email's integration changed while it waited")
		return true
	}

	fields := map[string]interface{}{
		"workspace_id":     workspace.ID,
		"from_address":     entry.Payload.FromAddress,
		"from_integration": boundID,
		"to_integration":   owner.ID,
		"entry_id":         entry.ID,
	}
	key := workspace.ID + "|" + strings.ToLower(entry.Payload.FromAddress) + "|" + owner.ID
	if w.onceAnHour(&w.reboundMu, w.reboundLogged, key) {
		w.logger.WithFields(fields).Info("Moving queued emails whose sender left their integration to the integration that owns it")
	} else {
		w.logger.WithFields(fields).Debug("Moved a queued email to the integration that owns its sender")
	}
	return true
}

// checkNotSuppressed looks the recipient up in email_suppressions, one primary-key read with no
// scan and no join, right before the provider send, and reports whether the email may go out.
// A suppressed address is settled the way a rule-blocked one is: skipped, with the reason on
// its message_history row, never retried and never counted against the provider. The lookup
// fails closed: an address whose suppression cannot be read is not sent, but a read that merely
// failed is retried with its attempt returned, because the database being down for a minute
// must not spend the row's attempts. The retry is backed off (the queue's own retry delay), so a
// database that is down is not asked again by every round of every worker for the same row.
func (w *EmailQueueWorker) checkNotSuppressed(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry) bool {
	if w.suppressionRepo == nil {
		return true
	}
	suppression, err := w.suppressionRepo.Get(w.sendCtx, workspace.ID, entry.ContactEmail)
	if err != nil {
		if errors.Is(err, domain.ErrEmailSuppressionNotFound) {
			return true
		}
		w.logger.WithFields(map[string]interface{}{
			"entry_id":     entry.ID,
			"workspace_id": workspace.ID,
			"error":        err.Error(),
		}).Warn("Reading the email suppression failed; the email will be retried")
		w.releaseClaimUntil(workspace.ID, integration.ID, entry,
			"claim released: reading the email suppression failed: "+err.Error(),
			// The delay a failed send of this attempt gets: the row's attempts, this claim's included.
			domain.CalculateNextRetryTime(entry.Attempts+1))
		return false
	}
	w.settleNotEligible(workspace, entry, fmt.Sprintf("%s address suppressed (%s)", domain.MessageSkippedPrefix, suppression.Cause))
	return false
}

// checkNotOptedOut reads the recipient's row on the email's list right before the provider
// send and reports whether the email may go out. The list status was read when the email was
// queued and the email can have waited two days; an unsubscribe writes the list row and not
// email_suppressions, so checkNotSuppressed cannot see it. A removed membership keeps its
// opt-out, so it counts. Unsubscribed or complained is settled as skipped. Bounced is left to
// email_suppressions: a flow's one retry after a sender-side rejection goes out to a contact
// still marked bounced on purpose. No row, or any other status, sends.
// A read that fails is handled as checkNotSuppressed handles it: the email waits. The address
// is not logged.
//
// Rows queued before IgnoresOptOut existed have no field: a flow's row is checked, a
// broadcast's row only when it carries a List-Unsubscribe URL (a notice carries none).
func (w *EmailQueueWorker) checkNotOptedOut(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry) bool {
	if w.contactListRepo == nil || entry.Payload.ListID == "" || entry.Payload.IgnoresOptOut {
		return true
	}
	if entry.SourceType == domain.EmailQueueSourceBroadcast && entry.Payload.EmailOptions.ListUnsubscribeURL == "" {
		return true
	}
	row, err := w.contactListRepo.GetContactListIncludingRemoved(w.sendCtx, workspace.ID, entry.ContactEmail, entry.Payload.ListID)
	if err != nil {
		var notFound *domain.ErrContactListNotFound
		if errors.As(err, &notFound) {
			return true
		}
		w.logger.WithFields(map[string]interface{}{
			"entry_id":     entry.ID,
			"workspace_id": workspace.ID,
			"list_id":      entry.Payload.ListID,
			"error":        err.Error(),
		}).Warn("Reading the contact's list status failed; the email will be retried")
		w.releaseClaimUntil(workspace.ID, integration.ID, entry,
			"claim released: reading the contact's list status failed: "+err.Error(),
			domain.CalculateNextRetryTime(entry.Attempts+1))
		return false
	}
	switch row.Status {
	case domain.ContactListStatusUnsubscribed:
		w.settleNotEligible(workspace, entry, domain.MessageSkippedPrefix+" the person unsubscribed after this email was queued")
		return false
	case domain.ContactListStatusComplained:
		w.settleNotEligible(workspace, entry, domain.MessageSkippedPrefix+" the person complained after this email was queued")
		return false
	}
	return true
}

// checkUncheckedFirst is the last look at the mark of the unchecked share, for a marked row
// only, right before the provider call: domain.IsUncheckedFirst is asked again with the
// contact's check and the address's history read now. Still true: the email goes on as a first
// email, counted in the class. No longer true (a good check or a delivery came in since the row
// was marked): the mark is cleared, the place the email holds in the class is given back, and the
// email goes on, counted in its provider's class only. A read that fails makes the email wait:
// it is put back, due in a while, with nothing sent. It reports whether the send may go on.
func (w *EmailQueueWorker) checkUncheckedFirst(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, place *DestinationSlot) bool {
	if w.uncheckedStore == nil || !entry.UncheckedFirst {
		return true
	}
	check, sends, err := w.uncheckedStore.UncheckedFirstFacts(w.sendCtx, workspace.ID, entry.ContactEmail)
	if err != nil {
		if w.sendCtx.Err() != nil {
			// Cancelled because the shutdown grace ran out: nothing was sent.
			return false
		}
		w.logger.WithFields(map[string]interface{}{
			"entry_id":     entry.ID,
			"workspace_id": workspace.ID,
			"error":        err.Error(),
		}).Warn("Reading the check and the history of the address failed; the email waits and will be retried")
		w.releaseClaimUntil(workspace.ID, integration.ID, entry,
			"claim released: reading the check and the history of the address failed: "+err.Error(),
			domain.CalculateNextRetryTime(entry.Attempts+1))
		return false
	}
	if domain.IsUncheckedFirst(check, domain.HasDelivery(sends, w.clock()), false) {
		return true
	}
	// A check or a delivery came in since the row was marked: only the last look knows, and the comparison counts it.
	w.shadow.lastLook(entry, "check_changed")
	entry.UncheckedFirst = false
	*place = w.destThrottle.ReleaseClass(*place, domain.ShareClassUncheckedFirst)
	if err := w.uncheckedStore.ClearUncheckedFirst(w.writeCtx, workspace.ID, entry.ID); err != nil {
		// The row is sent next, and deleted: the stale mark does not outlive it.
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Warn("Failed to clear the mark of a first email that is no longer one")
	}
	return true
}

// settleNotEligible settles a queued email a send-time check refused (the suppression
// lookup): the message_history row records why it was not sent, and the queue row is
// removed the way the stop-on-reply guard removes one — never retried, never counted
// against the provider, the circuit breaker told nothing, and no callback fired. An
// automation journey is settled by this the same way it is by any other not-sent email:
// the email node completed when the row was enqueued, so nothing here owes the journey
// another step.
func (w *EmailQueueWorker) settleNotEligible(workspace *domain.Workspace, entry *domain.EmailQueueEntry, reason string) {
	// Not put back but ended, and only the last look knows why: the comparison counts it under its own name.
	w.shadow.putBack(entry, reason)
	// The queue row and the message id name the email; the address is player data and is not
	// logged (the reason, which says why, carries none either).
	w.logger.WithFields(map[string]interface{}{
		"entry_id":     entry.ID,
		"message_id":   entry.MessageID,
		"source_type":  entry.SourceType,
		"workspace_id": workspace.ID,
		"reason":       reason,
	}).Info("Not sending a queued email: skipped at send time")

	// The reason is recorded where every other not-sent outcome is: the row's status_info,
	// through the same upsert a refused send uses, so it is capped and visible the same way.
	w.upsertMessageHistory(w.writeCtx, workspace.ID, workspace.Settings.SecretKey, entry, "", errors.New(reason))
	if err := w.queueRepo.MarkAsSent(w.writeCtx, workspace.ID, entry.ID); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Warn("Failed to remove an email skipped at send time")
	}
}

// releaseClaim puts a claimed row the worker will not send back to pending, with its attempt
// returned, while it is still the claim of integrationID. A row someone else has moved or
// claimed since is left alone by the update itself.
func (w *EmailQueueWorker) releaseClaim(workspaceID, integrationID string, entry *domain.EmailQueueEntry, reason string) {
	w.shadow.putBack(entry, reason)
	w.logReleaseFailure(integrationID, entry,
		w.queueRepo.ReleaseClaim(w.writeCtx, workspaceID, entry.ID, integrationID, reason))
}

// releaseClaimUntil is releaseClaim for a row that should wait before it is read again: it is
// due at retryAt, not at once.
func (w *EmailQueueWorker) releaseClaimUntil(workspaceID, integrationID string, entry *domain.EmailQueueEntry, reason string, retryAt time.Time) {
	w.shadow.putBack(entry, reason)
	w.logReleaseFailure(integrationID, entry,
		w.queueRepo.ReleaseClaimUntil(w.writeCtx, workspaceID, entry.ID, integrationID, reason, retryAt))
}

func (w *EmailQueueWorker) logReleaseFailure(integrationID string, entry *domain.EmailQueueEntry, err error) {
	if err == nil {
		return
	}
	// The row stays processing and is reclaimed after two minutes, as a send cut by a crash is
	w.logger.WithFields(map[string]interface{}{
		"entry_id":       entry.ID,
		"integration_id": integrationID,
		"error":          err.Error(),
	}).Error("Failed to release a claimed email that was not sent")
}

// countUnconfirmed counts one more send of the integration that the server never confirmed, and
// answers how many there have been since the worker was built.
func (w *EmailQueueWorker) countUnconfirmed(workspaceID, integrationID string) int64 {
	total, _ := w.unconfirmed.LoadOrStore(workspaceID+"/"+integrationID, new(atomic.Int64))
	return total.(*atomic.Int64).Add(1)
}

// onceAnHour reports whether key was not seen in the last hour, and records that it is seen
// now. The entries of the past hour are all that is read: the others are dropped when the map
// grows.
func (w *EmailQueueWorker) onceAnHour(mu *sync.Mutex, seen map[string]time.Time, key string) bool {
	now := w.now()
	mu.Lock()
	defer mu.Unlock()
	if last, ok := seen[key]; ok && now.Sub(last) < senderRefusalLogInterval {
		return false
	}
	if len(seen) >= 1024 {
		for k, at := range seen {
			if now.Sub(at) >= senderRefusalLogInterval {
				delete(seen, k)
			}
		}
	}
	seen[key] = now
	return true
}

// senderRefusalLogInterval is how long a refusal of one (workspace, integration, sender) stays quiet
// after it has been warned about.
const senderRefusalLogInterval = time.Hour

// warnSenderRefusedOnce says, at most once an hour for each (workspace, integration, sender), that
// queued emails are being refused for good because their sender is not on the integration they are
// bound to. Each refused row already leaves its own failure in message history (the reason names
// the address and the integration) and in the queue, but a sender renamed or deleted while a
// campaign is queued refuses every remaining row one by one, and nothing said so to whoever runs
// the instance. The line names what to check.
func (w *EmailQueueWorker) warnSenderRefusedOnce(workspaceID, integrationID, sender string, entry *domain.EmailQueueEntry, reason error) {
	key := workspaceID + "|" + integrationID + "|" + strings.ToLower(sender)
	if !w.onceAnHour(&w.refusalMu, w.refusalLogged, key) {
		return
	}

	// Only a broadcast has a retry to offer; an automation's email is gone with its journey
	advice := "check that integration's senders"
	if entry.SourceType == domain.EmailQueueSourceBroadcast {
		advice += ", then retry the broadcast"
	}
	w.logger.WithFields(map[string]interface{}{
		"workspace_id":   workspaceID,
		"integration_id": integrationID,
		"sender":         sender,
		"source_type":    entry.SourceType,
		"source_id":      entry.SourceID,
		"entry_id":       entry.ID,
		"reason":         reason.Error(),
	}).Warn("Queued emails are refused because their sender is not on the integration they are bound to; " + advice + " (logged once an hour for each sender)")
}

// releaseThrottled gives back a row whose send the provider refused for its pace. The
// row keeps its attempt and is sent again at the lower pace. Message history is written
// only over a row that would otherwise read as sent (marked: the one the pre-send upsert left,
// or the failed one recordResend marked as being sent again): writing a first row would fire
// the email.sent webhook and timeline entries for an email not sent yet. When that correction
// cannot be written the row is not given back as it is, because it would be tried again with a
// history row that says sent: it is moved aside instead, and its next attempt marks it again.
func (w *EmailQueueWorker) releaseThrottled(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, sendErr error, marked bool) {
	if marked {
		if err := w.upsertMessageHistory(w.writeCtx, workspace.ID, workspace.Settings.SecretKey, entry, "", sendErr); err != nil {
			w.moveAside(workspace, integration, entry, "message history could not record the refused attempt: "+shortError(err))
			return
		}
	}

	w.shadow.putBack(entry, "claim released: the provider refused the email for its pace")
	if err := w.queueRepo.ReleaseThrottled(w.writeCtx, workspace.ID, entry.ID, sendErr.Error()); err != nil {
		// The row stays processing and is reclaimed after two minutes, as a send cut
		// by a crash is.
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Error("Failed to give back an email the provider refused for its pace")
		return
	}

	w.logger.WithFields(map[string]interface{}{
		"entry_id":   entry.ID,
		"message_id": entry.MessageID,
		"error":      redactEmailAddresses(sendErr.Error()),
	}).Debug("Provider refused the email for its pace; it will be sent again more slowly")
}

// handleError handles a send error, scheduling retry or deleting permanently failed entries
// classifiedErr may be nil for internal errors (e.g., integration not found)
func (w *EmailQueueWorker) handleError(workspace *domain.Workspace, entry *domain.EmailQueueEntry, sendErr error, classifiedErr *emailerror.ClassifiedError) {
	w.settleFailure(workspace, nil, entry, sendErr, classifiedErr, false)
}

// settleFailure is handleError for a send that reached the point where its history row may
// already say sent (marked: see processReservedEntry). The failure is written to the history
// row before the queue row is settled; when marked and that write cannot be made, the queue row
// is neither retried nor given up on: the history row would read sent for an email that was
// refused, and the next attempt, which marks it again, would be the only thing left to correct
// it. The row is moved aside instead (see moveAside), which returns the attempt. integration is
// needed only then.
func (w *EmailQueueWorker) settleFailure(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, sendErr error, classifiedErr *emailerror.ClassifiedError, marked bool) {
	entry.Attempts++ // Increment since MarkAsProcessing already did this

	// Determine if this is a permanent failure (non-retryable recipient error or max attempts)
	isPermanent := entry.Attempts >= entry.MaxAttempts
	if classifiedErr != nil && !classifiedErr.Retryable {
		isPermanent = true
	}

	logFields := map[string]interface{}{
		"entry_id":     entry.ID,
		"message_id":   entry.MessageID,
		"attempts":     entry.Attempts,
		"max_attempts": entry.MaxAttempts,
		"error":        redactEmailAddresses(sendErr.Error()),
		"is_permanent": isPermanent,
	}
	if classifiedErr != nil {
		logFields["error_type"] = classifiedErr.Type
	}
	w.logger.WithFields(logFields).Warn("Failed to send email")

	// Upsert message history with failure info (no captured Message-ID on a failed send).
	if err := w.upsertMessageHistory(w.writeCtx, workspace.ID, workspace.Settings.SecretKey, entry, "", sendErr); err != nil && marked && integration != nil {
		w.moveAside(workspace, integration, entry, "message history could not record the failed attempt: "+shortError(err))
		return
	}

	if isPermanent {
		// The entry is kept, not deleted. Deleting it was what made the recipient
		// unrecoverable: nothing downstream knew the campaign had given up on anyone,
		// and there was nothing left to retry. Held in a terminal state it is inert —
		// the fetch skips a row with no attempts left — until a retry revives it or
		// the retention sweep collects it.
		w.logger.WithFields(map[string]interface{}{
			"entry_id":   entry.ID,
			"message_id": entry.MessageID,
			"attempts":   entry.Attempts,
		}).Warn("Email permanently failed")

		if err := w.queueRepo.MarkAsPermanentlyFailed(w.writeCtx, workspace.ID, entry.ID, sendErr.Error()); err != nil {
			w.logger.WithFields(map[string]interface{}{
				"entry_id": entry.ID,
				"error":    err.Error(),
			}).Error("Failed to record permanently failed queue entry")
		}

		// Call failure callback (isPermanent = true)
		if w.onEmailFailed != nil {
			w.onEmailFailed(workspace.ID, entry.SourceType, entry.SourceID, entry.MessageID, sendErr, true)
		}
		return
	}

	// Schedule retry with exponential backoff
	nextRetry := domain.CalculateNextRetryTime(entry.Attempts)
	if err := w.queueRepo.MarkAsFailed(w.writeCtx, workspace.ID, entry.ID, sendErr.Error(), &nextRetry); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id": entry.ID,
			"error":    err.Error(),
		}).Error("Failed to mark as failed for retry")
	}

	// Call failure callback (isPermanent = false, will retry)
	if w.onEmailFailed != nil {
		w.onEmailFailed(workspace.ID, entry.SourceType, entry.SourceID, entry.MessageID, sendErr, false)
	}
}

// upsertMessageHistory creates or updates a message history record after a send attempt
// On success: FailedAt and StatusInfo are nil (clears any previous failure)
// On failure: FailedAt is set to now, StatusInfo contains the error
func (w *EmailQueueWorker) upsertMessageHistory(
	ctx context.Context,
	workspaceID string,
	secretKey string,
	entry *domain.EmailQueueEntry,
	capturedMessageID string,
	sendErr error,
) error {
	now := time.Now().UTC()

	message := &domain.MessageHistory{
		ID:              entry.MessageID,
		ContactEmail:    entry.ContactEmail,
		TemplateID:      entry.TemplateID,
		TemplateVersion: int64(entry.Payload.TemplateVersion),
		Channel:         "email",
		MessageData:     domain.MessageData{Data: entry.Payload.TemplateData}, // Include template data for logging
		// The moment the email is handed to the provider, not the moment it was queued:
		// the first write (the pre-send upsert just before the provider call) fixes the
		// time, and the repository's ON CONFLICT clause does not update created_at, and
		// moves sent_at only for a message that failed and is sent again (then it is the
		// moment of that send), so a failure keeps the attempt's time and a second write
		// of the same send does not move it.
		SentAt:    now,
		CreatedAt: now,
		UpdatedAt: now,
	}
	message.ChannelOptions = historyChannelOptions(entry)
	// What the compiled HTML carries, decided when the entry was built. An entry
	// queued before the flags existed has neither and records NULL.
	message.OpensTracked = entry.Payload.OpensTracked
	message.ClicksTracked = entry.Payload.ClicksTracked

	// Set source (broadcast or automation)
	if entry.SourceType == domain.EmailQueueSourceBroadcast {
		message.BroadcastID = &entry.SourceID
	} else if entry.SourceType == domain.EmailQueueSourceAutomation {
		message.AutomationID = &entry.SourceID
	}
	// The list the email was sent for. The complaint/bounce trigger on message_history
	// records the contact's status on this list, and only when it is set.
	if entry.Payload.ListID != "" {
		message.ListID = &entry.Payload.ListID
	}

	// Record the recipient-visible Message-ID for ALL automation sends on providers
	// where we set the Message-ID ourselves, so an inbound reply's In-Reply-To
	// matches the exact source automation (not just exit_on_reply ones). This is
	// what lets a reply to a non-exit_on_reply automation NOT wrongly exit a
	// different exit_on_reply automation for the same contact.
	if entry.SourceType == domain.EmailQueueSourceAutomation && domain.ProviderSetsOwnMessageID(entry.ProviderKind) {
		// set_own (e.g. Mailgun): store the bracket-free value we set as the header.
		smtpMessageID := domain.RFCMessageIDValue(entry.MessageID, entry.Payload.FromAddress)
		message.SMTPMessageID = &smtpMessageID
	} else if entry.SourceType == domain.EmailQueueSourceAutomation && domain.ProviderCapturesMessageID(entry.ProviderKind) && capturedMessageID != "" {
		// capture (e.g. SES overwrites the Message-ID): store the provider-returned id,
		// reconstructed into the recipient-visible RFC Message-ID value. Only known
		// post-send, so this never runs on the pre-send upsert.
		smtpMessageID := domain.SESStoredMessageID(capturedMessageID)
		message.SMTPMessageID = &smtpMessageID
	}

	// Set failure info if send failed (will be cleared on retry success via UPSERT)
	if sendErr != nil {
		message.FailedAt = &now
		errStr := sendErr.Error()
		if len(errStr) > 255 {
			errStr = errStr[:255]
		}
		message.StatusInfo = &errStr
	}
	// On success: FailedAt and StatusInfo remain nil, clearing any previous failure

	// Upsert record (log errors but don't fail the send operation). One row, one statement: it
	// waits for HistoryWriteTimeout at most, because a write that waits on somebody else's lock
	// holds the place of the email that made it, and logs nothing while it waits.
	writeCtx, cancel := context.WithTimeout(ctx, w.config.HistoryWriteTimeout)
	defer cancel()
	if err := w.messageHistoryRepo.Upsert(writeCtx, workspaceID, secretKey, message); err != nil {
		w.logger.WithFields(map[string]interface{}{
			"entry_id":   entry.ID,
			"message_id": entry.MessageID,
			"error":      err.Error(),
		}).Warn("Failed to upsert message history")
		return err
	}
	return nil
}

// historyChannelOptions is what a send of the row records in message_history.channel_options: the
// options of the email and the From address it goes out from. It is the one home of that: the
// write of a send, the mark of a message sent again (which gives the row the sender of this attempt,
// not the attempt before's) and, through the upsert's own conflict rule, a send written over a failed
// row all take it from here, so a message sent again reads as the send that went out. The From is
// the queue row's own, which an operator's requeue or a move to the integration that owns it can
// have made another than the failed attempt's. The From name is the row's too: it is the name the
// provider is given (the request carries Payload.FromName), so it is recorded whenever the row has
// one, and a name set by the email's own options stays when the row has none. Until then only that
// option was recorded, so a row sent with the sender's name and no option had no from_name at all.
// The integration is the one that sends THIS attempt — the row's own, so a resend through another
// integration records that one and not the first try's.
func historyChannelOptions(entry *domain.EmailQueueEntry) *domain.ChannelOptions {
	options := entry.Payload.EmailOptions.ToChannelOptions()
	if options == nil {
		options = &domain.ChannelOptions{}
	}
	options.FromAddress = entry.Payload.FromAddress
	options.IntegrationID = entry.IntegrationID
	// The mark the row still carries after the last look: what the unchecked share counted.
	options.UncheckedFirst = entry.UncheckedFirst
	if entry.Payload.FromName != "" {
		fromName := entry.Payload.FromName
		options.FromName = &fromName
	}
	return options
}

// recordResend marks the history row of a message that has been tried before as being sent now,
// right before the provider is called. It reports whether there was a row to mark (resent), and
// whether the send may go on (ok). It does nothing for a message with no row (a first send), and
// without a resender wired. A write that fails, or waits for HistoryWriteTimeout on a lock
// somebody else holds, puts the row back in the queue (see moveAside) and nothing is sent: an
// email is not sent whose history cannot be recorded.
func (w *EmailQueueWorker) recordResend(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry) (resent bool, ok bool) {
	if w.historyResender == nil {
		return false, true
	}

	ctx, cancel := context.WithTimeout(w.sendCtx, w.config.HistoryWriteTimeout)
	defer cancel()
	resent, err := w.historyResender.BeginResend(ctx, workspace.ID, entry.MessageID, time.Now().UTC(), historyChannelOptions(entry))
	if err == nil {
		return resent, true
	}
	if w.sendCtx.Err() != nil {
		// Cancelled because the shutdown grace ran out: nothing was sent, and the row stays in
		// processing, as it does for a send cut at that point.
		return false, false
	}
	w.moveAside(workspace, integration, entry, "message history could not be written: "+shortError(err))
	return false, false
}

// moveAside puts a row the worker claimed and could neither send nor settle, for a reason that is
// neither the provider's nor a throttle's (its history cannot be written, its send panicked),
// back in the queue with its attempt returned and due later: the fetch passes it by, and the rows
// behind it are sent. The delay is the queue's retry delay, doubled each time the row is moved
// aside. How many times it has been is on the row (payload.moved_aside, written by the queue's
// MoveAside in the same statement), so a restart of the worker does not start the count, or the
// delay, over, and a row moved aside movedAsideGiveUpAfter times is given up on with the reason,
// like any other row the queue stops trying, so a campaign that waits for it can finish and a
// retry (which starts the count again) can revive it. Said once, the first time, with no
// address; the row, its message and its integration name it.
func (w *EmailQueueWorker) moveAside(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, reason string) {
	times := entry.Payload.MovedAside + 1

	fields := map[string]interface{}{
		"entry_id":       entry.ID,
		"message_id":     entry.MessageID,
		"workspace_id":   workspace.ID,
		"integration_id": integration.ID,
		"source_type":    entry.SourceType,
		"times":          times,
		"reason":         reason,
	}

	if times >= movedAsideGiveUpAfter {
		failure := fmt.Sprintf("given up after %d tries: %s", times, reason)
		w.logger.WithFields(fields).Warn("Giving up on a queued email that could not be sent or settled: " + failure)
		if err := w.queueRepo.MarkAsPermanentlyFailed(w.writeCtx, workspace.ID, entry.ID, failure); err != nil {
			w.logger.WithFields(map[string]interface{}{
				"entry_id": entry.ID,
				"error":    err.Error(),
			}).Error("Failed to record permanently failed queue entry")
		}
		if w.onEmailFailed != nil {
			w.onEmailFailed(workspace.ID, entry.SourceType, entry.SourceID, entry.MessageID, errors.New(failure), true)
		}
		return
	}

	retryAt := domain.CalculateNextRetryTime(times)
	fields["retry_at"] = retryAt
	if times == 1 {
		w.logger.WithFields(fields).Warn("A queued email could not be sent or settled; it is put back in the queue, due later, so the rows behind it are sent (logged once for each email)")
	} else {
		w.logger.WithFields(fields).Debug("A queued email that could not be sent or settled is put back again")
	}
	w.shadow.putBack(entry, "claim released: "+reason)
	w.logReleaseFailure(integration.ID, entry,
		w.queueRepo.MoveAside(w.writeCtx, workspace.ID, entry.ID, integration.ID, "claim released: "+reason, retryAt, times))
}

// settlePanicked deals with a send that panicked, after it was recovered. A row that was claimed
// and had not reached the provider is moved aside, like any row that cannot be processed. One
// that had reached it may have gone out, and is settled as failed for good, with the panic as the
// reason: left in processing it would be reclaimed two minutes later and panic again for ever, and
// sent a second time if the first had gone. The panic is logged every time: it is a defect, not
// a condition of the data.
func (w *EmailQueueWorker) settlePanicked(workspace *domain.Workspace, integration *domain.Integration, entry *domain.EmailQueueEntry, recovered interface{}, claimed, reachedProvider bool) {
	w.logger.WithFields(map[string]interface{}{
		"entry_id":         entry.ID,
		"message_id":       entry.MessageID,
		"workspace_id":     workspace.ID,
		"integration_id":   integration.ID,
		"panic":            fmt.Sprint(recovered),
		"claimed":          claimed,
		"reached_provider": reachedProvider,
	}).Error("Processing a queued email panicked")
	if !claimed {
		return
	}
	cause := fmt.Errorf("processing the email failed unexpectedly: %v", recovered)
	if !reachedProvider {
		w.moveAside(workspace, integration, entry, shortError(cause))
		return
	}
	// Not marked, whatever the history row says: the email may have gone out, and a row moved
	// aside after that would be sent a second time.
	w.handleError(workspace, entry, cause, &emailerror.ClassifiedError{
		Original:  cause,
		Type:      emailerror.ErrorTypeUnknown,
		Provider:  string(integration.EmailProvider.Kind),
		Retryable: false,
	})
}

// shortError is an error's text, cut to what a queue row's last error needs to show.
func shortError(err error) string {
	const limit = 240
	text := err.Error()
	if len(text) > limit {
		return text[:limit]
	}
	return text
}

// emailAddressPattern matches an email address where an error message may carry one:
// a server's own refusal often quotes the recipient it refused ("RCPT TO rejected
// for name@domain with code 550").
var emailAddressPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// redactEmailAddresses replaces the email addresses in a message with a marker, for
// the logs: the queue row keeps the address, and everything the worker needs from
// the error — its stage, its code, its classification — survives without it.
func redactEmailAddresses(message string) string {
	return emailAddressPattern.ReplaceAllString(message, "[address redacted]")
}

// cleanupTerminallyFailed sweeps abandoned entries past the retention window. It runs
// on the poll loop but no more often than CleanupInterval, because it walks every
// workspace and nothing here is urgent.
func (w *EmailQueueWorker) cleanupTerminallyFailed() {
	retentionDays := w.config.TerminalRetentionDays
	if retentionDays <= 0 {
		return
	}

	interval := w.config.CleanupInterval
	if interval <= 0 {
		interval = time.Hour
	}
	if time.Since(w.lastCleanupTime) < interval {
		return
	}
	w.lastCleanupTime = time.Now()

	workspaces, err := w.workspaceRepo.List(w.ctx)
	if err != nil {
		w.logger.WithField("error", err.Error()).Error("Failed to list workspaces for queue retention sweep")
		return
	}

	for _, workspace := range workspaces {
		deleted, err := w.queueRepo.DeleteTerminallyFailedOlderThan(w.ctx, workspace.ID, retentionDays)
		if err != nil {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"error":        err.Error(),
			}).Error("Failed to sweep expired failed queue entries")
			continue
		}
		if deleted > 0 {
			w.logger.WithFields(map[string]interface{}{
				"workspace_id": workspace.ID,
				"deleted":      deleted,
			}).Info("Swept expired failed queue entries")
		}
	}
}

// GetStats returns statistics about the rate limiters
func (w *EmailQueueWorker) GetStats() map[string]RateLimiterStats {
	return w.rateLimiter.GetStats()
}

// GetConfig returns the worker configuration
func (w *EmailQueueWorker) GetConfig() *EmailQueueWorkerConfig {
	return w.config
}

// GetCircuitBreakerStats returns statistics about all circuit breakers
func (w *EmailQueueWorker) GetCircuitBreakerStats() map[string]CircuitBreakerStats {
	return w.circuitBreaker.GetStats()
}
