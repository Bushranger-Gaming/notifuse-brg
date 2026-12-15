package service

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
	"github.com/google/uuid"
)

// Limits of one request.
const (
	// emailValidationMaxRows is the most rows one staging request carries.
	emailValidationMaxRows = 250000
	// emailValidationFeedSize is how many validations the live feed of a job shows.
	emailValidationFeedSize = 50
	// emailValidationStatusTTL is how long the reachability answer and the block list verdicts
	// are kept: the status block is read often and each check is a network call.
	emailValidationStatusTTL = 5 * time.Minute
	// emailValidationTestWait is how long Test connection waits for a free probe slot.
	emailValidationTestWait = 20 * time.Second
	// emailValidationRetention is how long a finished job and its rows are kept for the report.
	emailValidationRetention = 90 * 24 * time.Hour
)

// DefaultProbeIP is the address of the dedicated probe box, asked about on the block lists until
// the integration names another.
const DefaultProbeIP = "187.7.64.238"

// dnsblZones are the block lists the probe's IP is checked on.
var dnsblZones = []string{"zen.spamhaus.org", "b.barracudacentral.org"}

// hostLooker is the part of a DNS resolver the block list check uses.
type hostLooker interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

type reachEntry struct {
	at      time.Time
	ok      bool
	version string
	errText string
}

type dnsblEntry struct {
	at       time.Time
	verdicts []domain.DNSBLVerdict
}

// EmailValidationService is the email validation API: the connection test, the status of the
// probe, the upload jobs and their reports, and the "check a list" page. Every probe call it
// makes goes through the email validation integration of the workspace; nothing about the probe
// lives anywhere else. The worker (EmailValidationWorker) does the checking.
type EmailValidationService struct {
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	repo          domain.EmailValidationRepository
	listRepo      domain.ListRepository
	logger        logger.Logger
	// httpClient is the transport of every probe call; nil means a default client.
	httpClient *http.Client
	now        func() time.Time
	// testAddress is the one address Test connection checks.
	testAddress string
	dnsbl       hostLooker
	newToken    func() string

	cacheMu    sync.Mutex
	reachCache map[string]reachEntry
	dnsblCache map[string]dnsblEntry
}

// NewEmailValidationService creates the service.
func NewEmailValidationService(authService domain.AuthService, workspaceRepo domain.WorkspaceRepository, repo domain.EmailValidationRepository, listRepo domain.ListRepository, log logger.Logger) *EmailValidationService {
	return &EmailValidationService{
		authService:   authService,
		workspaceRepo: workspaceRepo,
		repo:          repo,
		listRepo:      listRepo,
		logger:        log,
		now:           time.Now,
		testAddress:   domain.EmailValidationTestAddress,
		dnsbl:         net.DefaultResolver,
		newToken:      func() string { return uuid.New().String() },
		reachCache:    map[string]reachEntry{},
		dnsblCache:    map[string]dnsblEntry{},
	}
}

// SetTestAddress points Test connection at another address. It exists for the test bed, whose
// probe may only ever be asked about reserved domains; production keeps the fixed address.
func (s *EmailValidationService) SetTestAddress(address string) { s.testAddress = address }

// SetClock replaces the clock (tests).
func (s *EmailValidationService) SetClock(now func() time.Time) { s.now = now }

// SetDNSBLResolver replaces the resolver the block list check uses (tests).
func (s *EmailValidationService) SetDNSBLResolver(r hostLooker) { s.dnsbl = r }

// SetHTTPClient replaces the transport of probe calls (tests).
func (s *EmailValidationService) SetHTTPClient(c *http.Client) { s.httpClient = c }

// reacherClient is a client for one set of integration settings.
func (s *EmailValidationService) reacherClient(settings *domain.EmailValidationSettings) *reacher.Client {
	return &reacher.Client{
		BaseURL:            settings.EndpointURL,
		AccessClientID:     settings.AccessClientID,
		AccessClientSecret: settings.AccessClientSecret,
		HTTP:               s.httpClient,
	}
}

// classifyProbeError turns a failed call into the code and words of the connection test. The
// words never carry the address or the token.
func classifyProbeError(err error) (code, message string, status int) {
	var statusErr *reacher.StatusError
	switch {
	case errors.Is(err, reacher.ErrAccessRejected):
		return domain.EmailValidationErrorAccessRejected, "Access token rejected", 0
	case errors.Is(err, reacher.ErrBadEndpoint):
		return domain.EmailValidationErrorBadEndpoint, "The endpoint URL is not valid", 0
	case errors.As(err, &statusErr):
		return domain.EmailValidationErrorHTTPStatus, fmt.Sprintf("The endpoint answered HTTP %d", statusErr.Code), statusErr.Code
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, reacher.ErrTimedOut):
		return domain.EmailValidationErrorUnreachable, "The endpoint did not answer in time", 0
	default:
		return domain.EmailValidationErrorUnreachable, err.Error(), 0
	}
}

// ---- workspace, permissions, time ----------------------------------------------------------------

// validationContext is what one request needs to know about the workspace's validator.
type validationContext struct {
	workspace *domain.Workspace
	settings  *domain.EmailValidationSettings // nil when the workspace has no such integration
	loc       *time.Location
	// held are the providers a server of several leaves aside for this turn so that every provider is split equally (R12); nil: none.
	held map[string]bool
}

func (s *EmailValidationService) validationContext(ctx context.Context, workspaceID string) (*validationContext, error) {
	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	return newValidationContext(workspace), nil
}

func newValidationContext(workspace *domain.Workspace) *validationContext {
	vc := &validationContext{workspace: workspace, loc: time.UTC}
	if tz := workspace.Settings.Timezone; tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			vc.loc = loc
		}
	}
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmailValidation) {
		if integration.EmailValidationSettings != nil {
			stored := *integration.EmailValidationSettings
			vc.settings = &stored
			break
		}
	}
	return vc
}

// day is the UTC day of an instant, the one the daily count lives in: like every other daily limit of
// the platform it turns at 00:00 UTC, whatever the workspace's time zone.
func (vc *validationContext) day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// nextMidnight is the next 00:00 UTC after t, when the daily count restarts.
func (vc *validationContext) nextMidnight(t time.Time) time.Time {
	utc := t.UTC()
	return time.Date(utc.Year(), utc.Month(), utc.Day()+1, 0, 0, 0, 0, time.UTC)
}

func (s *EmailValidationService) authorize(ctx context.Context, workspaceID string, write bool) (context.Context, *domain.User, error) {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return ctx, nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	need, word := domain.PermissionTypeRead, "read"
	if write {
		need, word = domain.PermissionTypeWrite, "write"
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceContacts, need) {
		return ctx, nil, domain.NewPermissionError(domain.PermissionResourceContacts, need,
			fmt.Sprintf("Insufficient permissions: %s access to contacts required", word))
	}
	return ctx, user, nil
}

// ---- TestConnection ------------------------------------------------------------------------------

// TestConnection checks the fixed test address through the endpoint and token it is given. It
// needs the owner of the workspace, as the integration itself does: it may use the stored secret.
// It takes a probe slot like every other probe, so it too keeps the pace of the one gate.
//
// R14, F2: the owner's own click is allowed while a server rests (it asks the checker through the typed or stored address whatever the worker
// does), and it changes nothing of the rest: the stalls, the end of the rest, the bad tries and the one question after the rest are the worker's,
// written only by NoteStall and RestTried. A stall that a test shows is not noted, and a good answer of a test does not end a rest.
func (s *EmailValidationService) TestConnection(ctx context.Context, req domain.TestEmailValidationRequest) (*domain.TestEmailValidationResult, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace.Role != "owner" {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("user_id", user.ID).Error("User is not an owner of the workspace")
		return nil, &domain.ErrUnauthorized{Message: "user is not an owner of the workspace"}
	}

	vc, err := s.validationContext(ctx, req.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if req.NewServer {
		return s.testNewServer(ctx, req, vc)
	}
	settings := &domain.EmailValidationSettings{}
	stored := vc.settings
	if req.IntegrationID != "" {
		integration := vc.workspace.GetIntegrationByID(req.IntegrationID)
		if integration == nil || integration.Type != domain.IntegrationTypeEmailValidation || integration.EmailValidationSettings == nil {
			return nil, fmt.Errorf("integration not found")
		}
		copied := *integration.EmailValidationSettings
		settings = &copied
		stored = settings
	}
	// A test of a server of the list is made through that server's endpoint and token, in its own slot of the gate, and its result is its own: the
	// first server (the default) is as it always was.
	repo := s.repo
	if req.ServerID > domain.EmailValidationFirstServerID {
		bound := stored.ForServer(req.ServerID)
		if bound == nil {
			return nil, domain.NewValidationError(fmt.Sprintf("there is no server %d", req.ServerID))
		}
		if req.IntegrationID != "" {
			settings = bound
		}
		stored = bound
		repo = s.repo.ForServer(req.ServerID)
		if err := repo.EnsureServer(ctx, req.WorkspaceID); err != nil {
			return nil, err
		}
	}
	// The stored secret belongs to the stored endpoint address: when the typed endpoint's host,
	// scheme or port differs and no secret was typed, nothing is sent anywhere - the caller is
	// asked for the secret again instead.
	if stored != nil && stored.AccessClientSecret != "" && req.AccessClientSecret == "" &&
		req.EndpointURL != "" && domain.EmailValidationEndpointChanged(stored.EndpointURL, req.EndpointURL) {
		s.logger.WithField("workspace_id", req.WorkspaceID).Info("Email validation connection test refused: the endpoint address changed and the access secret was left blank")
		return &domain.TestEmailValidationResult{
			TestAddress: s.testAddress,
			ErrorCode:   domain.EmailValidationErrorSecretRequired,
			Error:       domain.EmailValidationSecretRequiredMessage,
		}, nil
	}
	// What was typed wins over what is stored. The secret falls back to the stored one only
	// while the client id is the stored one too: a new id with a blank secret is a new token
	// whose secret has not been typed, and must not be sent with the old secret.
	if req.EndpointURL != "" {
		settings.EndpointURL = req.EndpointURL
	}
	storedID := settings.AccessClientID
	if req.AccessClientID != "" {
		settings.AccessClientID = req.AccessClientID
	}
	if req.AccessClientSecret != "" {
		settings.AccessClientSecret = req.AccessClientSecret
	} else if req.IntegrationID != "" && settings.AccessClientID != storedID {
		settings.AccessClientSecret = ""
	}

	result := &domain.TestEmailValidationResult{TestAddress: s.testAddress}

	// The probe slot: the same gate as the worker's, so a test never starts within a pace window
	// of another probe. The test address is a Gmail inbox: the shared port-25 lane.
	settings2 := stored
	if settings2 == nil {
		settings2 = &domain.EmailValidationSettings{}
	}
	token := s.newToken()
	acquired := false
	// The wait is wall time, whatever clock the pipeline runs on.
	deadline := time.Now().Add(emailValidationTestWait)
	for {
		slot, err := repo.AcquireProbeSlot(ctx, req.WorkspaceID, domain.EmailValidationSlotRequest{
			Now: s.now(), Lane: domain.EmailValidationLanePort25, LanePace: settings2.MailLanePerMinuteOf(),
			// A person waits for this answer: a provider asked less than once a minute does not hold it.
			Group: settings2.ControlPaceGroup(domain.EmailValidationGroupOf(s.testAddress, nil)), GroupPace: settings2.GroupPaceOf(domain.EmailValidationGroupOf(s.testAddress, nil)),
			Lease: reacher.DefaultTimeout + 15*time.Second, Day: vc.day(s.now()), DailyCap: settings2.DailyCap, Token: token,
		})
		if err != nil {
			s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Warn("Failed to take a probe slot for the connection test")
			break // the test still runs: a broken gate must not hide a broken endpoint
		}
		if slot.Acquired {
			acquired = true
			break
		}
		if !time.Now().Before(deadline) {
			result.ErrorCode = domain.EmailValidationErrorBusy
			result.Error = "The validator is busy with another check: try again in a moment"
			return result, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}

	started := s.now()
	testGroup := domain.EmailValidationGroupOf(s.testAddress, nil)
	probed, err := s.reacherClient(settings).CheckAs(ctx, s.testAddress, reacherMethodsFor(settings2, testGroup, domain.EmailValidationLanePort25), reacher.CheckKindKnownGood)
	result.DurationMS = s.now().Sub(started).Milliseconds()
	if acquired {
		var statusErr *reacher.StatusError
		if errors.As(err, &statusErr) && statusErr.RateLimited() {
			// The checker's own gate is full: the lane is held for the wait it named (30 seconds when
			// it names none), like the worker holds it, so nothing else starts in it before the wait is
			// over; the call goes back to the day's count.
			wait := emailValidationRateLimitWait
			if statusErr.RetryAfter > 0 {
				wait = statusErr.RetryAfter
			}
			if holdErr := repo.HoldProbeSlot(ctx, req.WorkspaceID, token, s.now().Add(wait), true); holdErr != nil {
				_ = repo.ReleaseProbeSlot(ctx, req.WorkspaceID, token, true)
			}
		} else {
			// A call that never reached a mail server does not count against the day.
			_ = repo.ReleaseProbeSlot(ctx, req.WorkspaceID, token, err != nil && !errors.Is(err, context.DeadlineExceeded))
		}
	}
	test := domain.EmailValidationLastTest{At: started}
	if err != nil {
		result.ErrorCode, result.Error, result.HTTPStatus = classifyProbeError(err)
		test.Error = result.Error
		// No address and no token in the log line.
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error_code", result.ErrorCode).Info("Email validation connection test failed")
	} else {
		result.Reachable = true
		result.Status = string(probed.Outcome)
		result.SubReasons = probed.SubReasons
		result.ReacherVersion = probed.ReacherVersion
		test.OK = true
		test.Status = result.Status
		// A working validator is known at once: the job pages and the status stop saying
		// unreachable without waiting for the cache to expire.
		s.noteReachability(req.WorkspaceID, settings, true, "")
	}
	if recordErr := repo.RecordTest(ctx, req.WorkspaceID, test); recordErr != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).Warn("Failed to record the connection test")
	}
	return result, nil
}

// testNewServer is Test connection for a server that is not saved yet (new_server): one check of the test address through the TYPED address and token
// only, like any test. Nothing stored goes anywhere: no stored token is sent (the settings it asks through hold only what was typed), and nothing is
// recorded on any server's row — no last test, no fault cleared, no slot of the gate and so no pace or lease of server 1 or of any other server, no
// reachability noted. The shared settings (what a provider group is asked by) are read only to choose the method of the check. An address that is the
// address of a saved server is not asked at all (server_saved): that server is tested where it is saved, through its own slot.
func (s *EmailValidationService) testNewServer(ctx context.Context, req domain.TestEmailValidationRequest, vc *validationContext) (*domain.TestEmailValidationResult, error) {
	shared := vc.settings
	if req.IntegrationID != "" {
		integration := vc.workspace.GetIntegrationByID(req.IntegrationID)
		if integration == nil || integration.Type != domain.IntegrationTypeEmailValidation || integration.EmailValidationSettings == nil {
			return nil, fmt.Errorf("integration not found")
		}
		shared = integration.EmailValidationSettings
	}
	if shared == nil {
		shared = &domain.EmailValidationSettings{}
	}
	result := &domain.TestEmailValidationResult{TestAddress: s.testAddress}
	// The typed address is a saved server's: nothing is asked. A test that takes no slot of the gate must not reach a checker that the worker is asking
	// through the slot of its server (one request at a time, and the burst of its gate is not ours to use): that server is tested where it is saved.
	for _, saved := range shared.AllServers() {
		if domain.EmailValidationSameServerAddress(saved.EndpointURL, req.EndpointURL) {
			result.ErrorCode, result.Error = domain.EmailValidationErrorServerSaved, domain.EmailValidationServerSavedMessage
			return result, nil
		}
	}
	typed := &domain.EmailValidationSettings{EndpointURL: req.EndpointURL, AccessClientID: req.AccessClientID, AccessClientSecret: req.AccessClientSecret}
	started := s.now()
	testGroup := domain.EmailValidationGroupOf(s.testAddress, nil)
	probed, err := s.reacherClient(typed).CheckAs(ctx, s.testAddress, reacherMethodsFor(shared, testGroup, domain.EmailValidationLanePort25), reacher.CheckKindKnownGood)
	result.DurationMS = s.now().Sub(started).Milliseconds()
	if err != nil {
		result.ErrorCode, result.Error, result.HTTPStatus = classifyProbeError(err)
		// No address and no token in the log line.
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error_code", result.ErrorCode).Info("Email validation connection test of a new server failed")
		return result, nil
	}
	result.Reachable = true
	result.Status = string(probed.Outcome)
	result.SubReasons = probed.SubReasons
	result.ReacherVersion = probed.ReacherVersion
	return result, nil
}

// probeGap is the least time between two probe starts at a pace.
func probeGap(pacePerMinute int) time.Duration {
	if pacePerMinute <= 0 {
		pacePerMinute = domain.EmailValidationDefaultPacePerMinute
	}
	return time.Minute / time.Duration(pacePerMinute)
}

// ---- staging -------------------------------------------------------------------------------------

// stagedContactJSON is the contact as it is kept until its address is decided: the row the caller
// sent, read back by domain.FromJSON as an import reads it. A timestamp the row did not carry is
// left out (a zero time written out is a date FromJSON refuses), and so are the memberships, which
// an import row does not hold.
func stagedContactJSON(contact *domain.Contact) (json.RawMessage, error) {
	raw, err := json.Marshal(contact)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	delete(fields, "contact_lists")
	delete(fields, "contact_segments")
	if contact.CreatedAt.IsZero() {
		delete(fields, "created_at")
	}
	if contact.UpdatedAt.IsZero() {
		delete(fields, "updated_at")
	}
	return json.Marshal(fields)
}

// contentHash is the sha256 of the sorted, normalised addresses: the same list of addresses has the
// same hash whatever the file is called, however its rows are ordered, and whatever its other columns hold.
func contentHash(emails []string) string {
	sorted := append([]string(nil), emails...)
	sort.Strings(sorted)
	sum := sha256.New()
	for _, email := range sorted {
		_, _ = io.WriteString(sum, email)
		_, _ = io.WriteString(sum, "\n")
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// StageAuthorized stages the rows of an upload or a check. The caller has authenticated the user
// and checked the permissions. It never writes an address to a log.
func (s *EmailValidationService) StageAuthorized(ctx context.Context, workspaceID string, in VerifiedStageInput) (*domain.EmailValidationStageResult, error) {
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	kind := in.Kind
	if kind == "" {
		kind = domain.EmailValidationJobUpload
	}
	if kind == domain.EmailValidationJobUpload && s.listRepo != nil {
		for _, listID := range in.ListIDs {
			if _, err := s.listRepo.GetListByID(ctx, workspaceID, listID); err != nil {
				return nil, domain.NewValidationError(fmt.Sprintf("list %q was not found", listID))
			}
		}
	}

	now := s.now()
	// Rows: the last occurrence of an address wins (the import's rule), repeats are counted.
	byEmail := map[string]int{}
	var rows []domain.EmailValidationNewRow
	// What protects a person is kept from every row of theirs: when a file holds somebody twice,
	// the strict row wins, whichever comes last.
	protection := vc.workspace.Settings.EffectiveSendingRules().ContactProtection()
	held := map[string]*domain.Contact{}
	strict := map[string]map[string]string{}
	result := &domain.EmailValidationStageResult{DryRun: in.DryRun}
	add := func(number int, email string, contact *domain.Contact) {
		email = domain.NormalizeEmail(email)
		if email == "" {
			result.Unusable++
			return
		}
		result.TotalRows++
		row := domain.EmailValidationNewRow{RowNumber: number, Email: email, CheckedAt: now, Day: vc.day(now), ProviderGroup: domain.EmailValidationGroupOf(email, nil)}
		if !storable(email) {
			// A NUL byte or bytes that are not UTF-8 cannot be written to the database: one such
			// row must not fail the whole stage, so it is kept under a cleaned-up spelling and
			// refused on its own.
			email = cleanText(email)
			if email == "" {
				result.TotalRows--
				result.Unusable++
				return
			}
			row.Email = email
			row.RejectedCode, row.RejectedReason = "syntax", "The address holds a character that cannot be stored"
		} else if contact != nil {
			protection.Settle(contact)
			if before := held[email]; before != nil {
				protection.KeepStrict(before, contact)
			}
			held[email] = contact
			if values := protection.StrictValues(contact); len(values) > 0 {
				strict[email] = values
			}
			if err := contact.Validate(); err != nil {
				row.RejectedCode = domain.EmailValidationReasonInvalidContact
				if strings.Count(email, "@") != 1 {
					row.RejectedCode = "syntax"
				}
				row.RejectedReason = capitalizeFirst(err.Error())
			} else if raw, err := stagedContactJSON(contact); err != nil {
				// A contact that cannot be turned into JSON (a value that cannot be written out) could
				// never be inserted: it is refused here, with no value of it in the reason.
				row.RejectedCode, row.RejectedReason = domain.EmailValidationReasonInvalidContact, "A field holds a value that cannot be stored"
			} else if hasNULEscape(raw) {
				row.RejectedCode, row.RejectedReason = domain.EmailValidationReasonInvalidContact, "A field holds a character that cannot be stored"
			} else {
				row.Contact = raw
			}
		}
		if at, seen := byEmail[email]; seen {
			result.DuplicatesInFile++
			rows[at] = row
			return
		}
		byEmail[email] = len(rows)
		rows = append(rows, row)
	}
	if kind == domain.EmailValidationJobUpload {
		for i, contact := range in.Contacts {
			if contact == nil {
				result.Unusable++
				continue
			}
			add(i+1, contact.Email, contact)
		}
	} else {
		for i, email := range in.Emails {
			add(i+1, email, nil)
		}
	}
	if len(rows) > emailValidationMaxRows {
		return nil, domain.NewValidationError(fmt.Sprintf("a request carries at most %d addresses: send the file in several calls with job_id", emailValidationMaxRows))
	}

	emails := make([]string, len(rows))
	for i, r := range rows {
		emails[i] = r.Email
	}
	result.ContentHash = in.ContentHash
	if result.ContentHash == "" {
		result.ContentHash = contentHash(emails)
	}

	if in.RowOffset != nil && *in.RowOffset < 0 {
		return nil, domain.NewValidationError("row_offset cannot be negative")
	}

	// What an upload does with an address that is already a contact: its own rule, or the rule of
	// the job the rows are appended to (one job, one rule).
	mode := in.ExistingContacts
	switch mode {
	case "", domain.ExistingContactsSkip:
		mode = domain.ExistingContactsSkip
	case domain.ExistingContactsUpdate:
	default:
		return nil, domain.NewValidationError(`existing_contacts must be "skip" or "update"`)
	}
	if in.JobID != "" && kind == domain.EmailValidationJobUpload {
		appended, err := s.repo.GetJob(ctx, workspaceID, in.JobID)
		if err != nil {
			return nil, err
		}
		mode = appended.ExistingContacts
	}

	// What an earlier upload already holds, and whether this is a file already uploaded.
	existing := map[string]struct{}{}
	if kind == domain.EmailValidationJobUpload && !in.ImportAllAnyway {
		if existing, err = s.repo.ExistingUploadAddresses(ctx, workspaceID, emails); err != nil {
			return nil, err
		}
	}
	if kind == domain.EmailValidationJobUpload && (in.JobID == "" || in.ContentHash != "") {
		// A later part of a file that names no hash of the whole file is not a file: its own rows say
		// nothing about a file uploaded before.
		same, err := s.repo.FindUploadByHash(ctx, workspaceID, result.ContentHash)
		if err != nil {
			return nil, err
		}
		if same != nil {
			result.SameFileJob = &domain.EmailValidationJobRef{ID: same.ID, Name: same.Name, State: same.State, CreatedAt: same.CreatedAt}
		}
	}

	// What the workspace already knows about these addresses, asked ONCE for the whole batch (one
	// query for the suppression list, one for the contacts): a suppressed address is refused
	// before any check, whatever the mode says, and counts once even when it is also a contact; an
	// address that is already a contact is left alone in skip mode.
	// A check asks the suppression list too (so its dry run counts the same people a real check
	// leaves alone), but never the contacts: it adds nobody.
	var knownContacts map[string]struct{}
	var suppressed map[string]string
	if knownContacts, suppressed, err = s.repo.StagingFacts(ctx, workspaceID, emails, kind == domain.EmailValidationJobUpload && mode == domain.ExistingContactsSkip); err != nil {
		return nil, err
	}

	var toStage []domain.EmailValidationNewRow
	for _, row := range rows {
		if _, held := existing[row.Email]; held {
			// An address (a refused one included) that an earlier upload holds is not staged again:
			// a file sent twice leaves no second job.
			result.AlreadyInJob++
			continue
		}
		switch {
		case row.RejectedCode != "":
			result.Unusable++
		case suppressed[row.Email] != "":
			// Left alone and counted apart from rejected, like a contact already in the CRM.
			row.SkippedCode, row.SkippedReason, row.Contact = domain.EmailValidationReasonSuppressed, suppressionReason(suppressed[row.Email]), nil
			result.Suppressed++
		case mode == domain.ExistingContactsSkip && kind == domain.EmailValidationJobUpload && hasKey(knownContacts, row.Email):
			row.SkippedCode, row.SkippedReason, row.Contact = domain.EmailValidationReasonAlreadyContact, alreadyContactReason, nil
			result.AlreadyInCRM++
		default:
			result.NewRows++
		}
		toStage = append(toStage, row)
	}
	if in.DryRun || len(toStage) == 0 {
		return result, nil
	}

	var written int
	var job *domain.EmailValidationJob
	if in.JobID != "" {
		offset := -1 // continue after the lines the job holds
		if in.RowOffset != nil {
			offset = *in.RowOffset
		}
		written, err = s.repo.AppendRows(ctx, workspaceID, in.JobID, toStage, offset)
		if err == nil && len(strict) > 0 {
			// A file sent in several calls: somebody an earlier call staged is not staged again,
			// so the strict values of this call are written to the row they have.
			err = s.repo.TightenJobRows(ctx, workspaceID, in.JobID, strict, protection)
		}
		if err == nil {
			job, err = s.repo.GetJob(ctx, workspaceID, in.JobID)
		}
	} else {
		name := cleanText(strings.TrimSpace(in.Name))
		if name == "" {
			label := "Upload"
			if kind == domain.EmailValidationJobCheck {
				label = "Check"
			}
			name = fmt.Sprintf("%s %s", label, now.In(vc.loc).Format("2006-01-02 15:04"))
		}
		job = &domain.EmailValidationJob{Kind: kind, Name: name, ContentHash: result.ContentHash, ListIDs: in.ListIDs, CreatedBy: in.CreatedBy, ExistingContacts: mode}
		if in.RowOffset != nil && *in.RowOffset > 0 {
			for i := range toStage {
				toStage[i].RowNumber += *in.RowOffset
			}
		}
		written, err = s.repo.CreateJob(ctx, workspaceID, job, toStage)
		if err == nil {
			job, err = s.repo.GetJob(ctx, workspaceID, job.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	// Rows another request staged first (a race between two uploads of the same file) are not new.
	if written < len(toStage) {
		result.NewRows -= len(toStage) - written
		if result.NewRows < 0 {
			result.NewRows = 0
		}
		result.AlreadyInJob += len(toStage) - written
	}
	result.JobID = job.ID
	view := s.jobView(job, nil)
	result.Job = &view
	// Counts only: no address is logged.
	s.logger.WithField("workspace_id", workspaceID).WithField("job_id", job.ID).WithField("rows", written).
		WithField("already_in_crm", result.AlreadyInCRM).WithField("suppressed", result.Suppressed).Info("Email validation rows staged")
	return result, nil
}

// storable reports whether a text can be written to the database: no NUL byte, and valid UTF-8.
func storable(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

// cleanText drops NUL bytes and replaces bytes that are not UTF-8 with U+FFFD.
func cleanText(text string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "\ufffd")
}

// hasNULEscape reports whether JSON text holds the escape of a NUL character (backslash, u, four
// zeros), which a jsonb column refuses. It follows the escapes, so a backslash that is itself
// escaped is not one.
func hasNULEscape(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		if i+5 < len(raw) && raw[i+1] == 'u' && string(raw[i+2:i+6]) == "0000" {
			return true
		}
		i++ // the escaped character
	}
	return false
}

// alreadyContactReason says, in words, why an address was left alone.
// capitalizeFirst starts a reason with a capital.
func capitalizeFirst(text string) string {
	first, size := utf8.DecodeRuneInString(text)
	if first == utf8.RuneError || unicode.IsUpper(first) {
		return text
	}
	return string(unicode.ToUpper(first)) + text[size:]
}

const alreadyContactReason = "This address is already a contact, so it was not checked and nothing about it was changed"

// suppressionReason says, in words, why an address on the suppression list is refused: its cause, or
// that a person blocked it, whatever cause it was stored under.
func suppressionReason(cause string) string {
	switch cause {
	case domain.EmailSuppressionSourceManualPrefix:
		return "This address was blocked by hand"
	case addresscheck.CauseComplained:
		return "This address complained about our email and stays suppressed"
	case addresscheck.CauseBounced:
		return "This address hard-bounced before and stays suppressed"
	default:
		return "This address is on the suppression list (it bounced or complained before)"
	}
}

func hasKey(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}

// Check stages the addresses of "check a list": pasted or from an uploaded CSV. Nothing is inserted.
func (s *EmailValidationService) Check(ctx context.Context, req domain.EmailValidationStageRequest) (*domain.EmailValidationStageResult, error) {
	if strings.TrimSpace(req.WorkspaceID) == "" {
		return nil, domain.NewValidationError("workspace_id is required")
	}
	ctx, user, err := s.authorize(ctx, req.WorkspaceID, true)
	if err != nil {
		return nil, err
	}
	emails := append([]string(nil), req.Emails...)
	if strings.TrimSpace(req.CSV) != "" {
		parsed, err := parseCheckCSV(req.CSV)
		if err != nil {
			return nil, domain.NewValidationError(err.Error())
		}
		emails = append(emails, parsed...)
	}
	if len(emails) == 0 {
		return nil, domain.NewValidationError("emails or csv is required")
	}
	createdBy := user.Email
	if createdBy == "" {
		createdBy = user.ID
	}
	return s.StageAuthorized(ctx, req.WorkspaceID, VerifiedStageInput{
		Kind: domain.EmailValidationJobCheck, Name: req.Name, Emails: emails, DryRun: req.DryRun, CreatedBy: createdBy,
	})
}

// parseCheckCSV reads the addresses of a pasted or uploaded file: the first column of each line
// (comma, semicolon or tab separated), a first line with no @ taken as a header, blank lines and
// quotes ignored.
func parseCheckCSV(text string) ([]string, error) {
	reader := csv.NewReader(strings.NewReader(strings.ReplaceAll(text, "\r\n", "\n")))
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true
	reader.TrimLeadingSpace = true
	first, _, _ := strings.Cut(text, "\n")
	switch {
	case strings.Count(first, ";") > strings.Count(first, ","):
		reader.Comma = ';'
	case strings.Count(first, "\t") > strings.Count(first, ","):
		reader.Comma = '\t'
	}
	var emails []string
	for line := 0; ; line++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the CSV could not be read at line %d", line+1)
		}
		if len(record) == 0 {
			continue
		}
		cell := strings.TrimSpace(record[0])
		if cell == "" || (line == 0 && !strings.Contains(cell, "@")) {
			continue
		}
		emails = append(emails, cell)
	}
	return emails, nil
}

// ---- jobs ----------------------------------------------------------------------------------------

// jobTiming is a job's ETA and the reason it is not moving.
type jobTiming struct {
	waiting string
	eta     *domain.EmailValidationETA
}

// jobView is a job as the API serves it; timing is nil for a job that has none.
func (s *EmailValidationService) jobView(job *domain.EmailValidationJob, timing *jobTiming) domain.EmailValidationJobView {
	rejects := job.RejectReasons
	if rejects == nil {
		rejects = map[string]int{}
	}
	listIDs := job.ListIDs
	if listIDs == nil {
		listIDs = []string{}
	}
	view := domain.EmailValidationJobView{
		ID: job.ID, Kind: job.Kind, Name: job.Name, ContentHash: job.ContentHash, ListIDs: listIDs, State: job.State,
		CreatedBy: job.CreatedBy, CreatedAt: job.CreatedAt, FinishedAt: job.FinishedAt, Counts: job.Counts(), Rejects: rejects, KeptStricter: job.KeptStricter, CheckedRecently: job.CheckedRecently, ReadyUnchecked: job.ReadyUnchecked,
	}
	if job.Kind == domain.EmailValidationJobUpload {
		view.ExistingContacts = job.ExistingContacts
	}
	if timing != nil {
		view.WaitingReason = timing.waiting
		view.ETA = timing.eta
	}
	return view
}

// validatorView is the validator side of the timing of every job of a workspace, read once.
type validatorView struct {
	vc        *validationContext
	gate      domain.EmailValidationGate
	pace      domain.EmailValidationPace
	now       time.Time
	reachable *reachEntry
	// servers, when more than one checker server is configured: one entry per server that can ask
	// now (in the settings, switched on, not blocked by a fault, not listed for an hour, not only
	// failures for an hour), with its own settings (its pace numbers), its own gate and pace
	// snapshot. The rates of the servers that can ask add up; a job says "waiting because ..." or
	// "stopped" only when NO server can go on. nil with one server configured: the fields above are
	// the whole truth then, exactly as they always were.
	servers []serverTiming
	// probesAll is the probes of today over ALL the servers' rows (the daily cap is one number over
	// all of them, R7); meaningful only with several servers.
	probesAll int
	// allResting says, with several servers, that none of the servers that are switched on can ask and at least one of them rests because its port 25
	// stalled (R14: the others may be blocked, listed or failing: the rest is what the job is waiting for, and the one thing that ends by itself), and
	// restUntil is the earliest end of the rests (nil once a try after a rest is due). With one server the gate says it.
	allResting bool
	restUntil  *time.Time
}

// serverTiming is one able server's contribution to the timing of every job.
type serverTiming struct {
	id        int
	settings  *domain.EmailValidationSettings
	gate      domain.EmailValidationGate
	pace      domain.EmailValidationPace
	reachable *reachEntry
}

func (s *EmailValidationService) validatorView(ctx context.Context, vc *validationContext) (*validatorView, error) {
	now := s.now()
	gate, err := s.repo.GateState(ctx, vc.workspace.ID, vc.day(now))
	if err != nil {
		return nil, err
	}
	pace, err := s.repo.PaceSnapshot(ctx, vc.workspace.ID, now, vc.settings.GroupWindows())
	if err != nil {
		return nil, err
	}
	view := &validatorView{vc: vc, gate: gate, pace: pace, now: now}
	if vc.settings != nil {
		s.cacheMu.Lock()
		if entry, ok := s.reachCache[reachKey(vc.workspace.ID, vc.settings)]; ok {
			copied := entry
			view.reachable = &copied
		}
		s.cacheMu.Unlock()
	}
	if vc.settings != nil && vc.settings.ServerCount() > 1 {
		s.readAbleServers(ctx, vc, view, now)
	}
	return view, nil
}

// readAbleServers fills the able servers of the view (see validatorView). The reads are cheap (one
// query for the facts, one gate and one pace snapshot per able server); when they fail the view says
// nothing about several servers and the timing falls back to the first server's own reading, which
// promises less than the truth and never more.
func (s *EmailValidationService) readAbleServers(ctx context.Context, vc *validationContext, view *validatorView, now time.Time) {
	settings := vc.settings
	facts, err := s.repo.ServerFacts(ctx, vc.workspace.ID)
	if err != nil {
		return
	}
	day := vc.day(now)
	for _, f := range facts {
		if f.Day == day {
			view.probesAll += f.ProbesToday
		}
	}
	byID := map[int]domain.EmailValidationServerFact{}
	for _, f := range facts {
		byID[f.Server] = f
	}
	resting, able := 0, 0
	var earliest *time.Time
	for _, id := range settings.ServerIDs() {
		if settings.Enabled && settings.ServerOn(id) {
			if r := byID[id].RestingUntil; r != nil {
				resting++
				if r.After(now) && (earliest == nil || r.Before(*earliest)) {
					earliest = r
				}
			}
		}
	}
	for _, id := range settings.ServerIDs() {
		if !settings.Enabled || !settings.ServerOn(id) {
			continue
		}
		f := byID[id]
		if f.Blocked || f.StrandedWhy(now) != "" {
			continue
		}
		able++
		bound := settings.ForServer(id)
		gate, err := s.repo.ForServer(id).GateState(ctx, vc.workspace.ID, day)
		if err != nil {
			continue
		}
		pace, err := s.repo.ForServer(id).PaceSnapshot(ctx, vc.workspace.ID, now, bound.GroupWindows())
		if err != nil {
			continue
		}
		st := serverTiming{id: id, settings: bound, gate: gate, pace: pace}
		s.cacheMu.Lock()
		if entry, ok := s.reachCache[reachKey(vc.workspace.ID, bound)]; ok {
			copied := entry
			st.reachable = &copied
		}
		s.cacheMu.Unlock()
		view.servers = append(view.servers, st)
	}
	// F9: the job waits for a rest when no server that is switched on can ask and at least one of them rests, not only when every one of them does: a
	// server that is blocked next to one at rest is not one that can go on, and saying "stopped" for it would hide the wait that ends by itself.
	view.allResting, view.restUntil = resting > 0 && able == 0, earliest
}

func reachKey(workspaceID string, settings *domain.EmailValidationSettings) string {
	return workspaceID + "|" + settings.EndpointURL + "|" + settings.AccessClientID
}

// lastSuccess is the latest time anything showed the validator answering: a probe of the worker,
// a successful Test connection, or a successful reachability call.
func (v *validatorView) lastSuccess() *time.Time {
	var best *time.Time
	take := func(t *time.Time) {
		if t != nil && (best == nil || t.After(*best)) {
			c := *t
			best = &c
		}
	}
	take(v.gate.LastSuccessAt)
	if v.gate.LastTest != nil && v.gate.LastTest.OK {
		at := v.gate.LastTest.At
		take(&at)
	}
	if v.reachable != nil && v.reachable.ok {
		at := v.reachable.at
		take(&at)
	}
	return best
}

// unreachable: a probe or reachability call failed within the last 15 minutes and nothing has
// answered since. Any success at or after the failure (the worker's probe, a Test connection)
// clears it at once; the 15 minutes only bound how old a failure may be and still count.
func (v *validatorView) unreachable() bool {
	if len(v.servers) > 0 {
		// Every server that can ask has to be unreachable for the validator to be: one server's
		// outage holds nobody back (R13 asks its control inbox, and its people keep their tries).
		for i := range v.servers {
			if !v.serverUnreachable(&v.servers[i]) {
				return false
			}
		}
		return true
	}
	return v.serverUnreachable(&serverTiming{settings: v.vc.settings, gate: v.gate, reachable: v.reachable})
}

// serverUnreachable: a probe or reachability call of this server failed within the last 15 minutes
// and nothing of its has answered since.
func (v *validatorView) serverUnreachable(st *serverTiming) bool {
	var failedAt *time.Time
	if st.reachable != nil && !st.reachable.ok {
		at := st.reachable.at
		failedAt = &at
	}
	if g := st.gate; g.LastErrorAt != nil && (failedAt == nil || g.LastErrorAt.After(*failedAt)) {
		failedAt = g.LastErrorAt
	}
	if failedAt == nil || v.now.Sub(*failedAt) > 15*time.Minute {
		return false
	}
	var success *time.Time
	take := func(t *time.Time) {
		if t != nil && (success == nil || t.After(*success)) {
			c := *t
			success = &c
		}
	}
	take(st.gate.LastSuccessAt)
	if st.gate.LastTest != nil && st.gate.LastTest.OK {
		at := st.gate.LastTest.At
		take(&at)
	}
	if st.reachable != nil && st.reachable.ok {
		at := st.reachable.at
		take(&at)
	}
	return success == nil || success.Before(*failedAt)
}

// paceOf is the group's pace in force; nil settings, a group whose method is off and a group whose
// checks are stopped by the pause setting answer 0 (the group is never asked: its addresses are
// added as not checked, or wait while it is paused).
func (v *validatorView) paceOf(group string) int {
	if v.vc.settings == nil || v.vc.settings.PausedOf(group) || v.vc.settings.MethodOf(group) == domain.EmailValidationMethodOff {
		return 0
	}
	if len(v.servers) > 0 {
		// The rates of the servers that can ask add up: a provider's pace is per server (R9), and so
		// is the port-25 slot's ceiling.
		sum := 0
		for i := range v.servers {
			sum += v.servers[i].paceOf(group)
		}
		return sum
	}
	return v.singlePaceOf(v.vc.settings, group)
}

// singlePaceOf is paceOf for one server's settings.
func (v *validatorView) singlePaceOf(settings *domain.EmailValidationSettings, group string) int {
	if lanes := settings.MicrosoftLanes(); group == domain.EmailValidationGroupMicrosoft && len(lanes) == 1 && lanes[0] == domain.EmailValidationLaneMicrosoftMail {
		// Every Microsoft person is asked by the mail server: its own speed — never above the port-25
		// slot's mail_lane_per_minute it shares — not the browser's.
		return settings.MailSlotPaceOf()
	}
	return settings.GroupPaceOf(group)
}

// mailLaneOf is the port-25 ceiling in force: the first server's own with one server, the sum of the
// able servers' with several (each asks at its own ceiling, R9).
func (v *validatorView) mailLaneOf() int {
	if len(v.servers) == 0 {
		return v.vc.settings.MailLanePerMinuteOf()
	}
	sum := 0
	for i := range v.servers {
		sum += v.servers[i].settings.MailLanePerMinuteOf()
	}
	return sum
}

// probesToday is the day's probes over all the servers (the daily cap is one number over all of them, R7).
func (v *validatorView) probesToday() int {
	if len(v.servers) == 0 {
		used := v.gate.ProbesToday
		if v.gate.Day != "" && v.gate.Day != v.vc.day(v.now) {
			used = 0
		}
		return used
	}
	return v.probesAll
}

// paceOf is this server's own pace for a group (see validatorView.paceOf).
func (st serverTiming) paceOf(group string) int {
	settings := st.settings
	if settings.PausedOf(group) || settings.MethodOf(group) == domain.EmailValidationMethodOff {
		return 0
	}
	if lanes := settings.MicrosoftLanes(); group == domain.EmailValidationGroupMicrosoft && len(lanes) == 1 && lanes[0] == domain.EmailValidationLaneMicrosoftMail {
		return settings.MailSlotPaceOf()
	}
	return settings.GroupPaceOf(group)
}

// windowOf is the rolling window paceOf counts in.
func (v *validatorView) windowOf(group string) time.Duration {
	if lanes := v.vc.settings.MicrosoftLanes(); group == domain.EmailValidationGroupMicrosoft && len(lanes) == 1 && lanes[0] == domain.EmailValidationLaneMicrosoftMail {
		return time.Minute
	}
	return v.vc.settings.GroupWindowOf(group)
}

// timeFor is how long n checks of the group take at its pace (which must not be 0).
func (v *validatorView) timeFor(group string, n int) time.Duration {
	return time.Duration(n) * v.windowOf(group) / time.Duration(v.paceOf(group))
}

// nextStart is the earliest a probe of the job's own pending groups may start: the lane's lease,
// the port-25 ceiling and the groups' own windows all push it back.
func (v *validatorView) nextStart(pending map[string]int) time.Time {
	t := v.now
	// A day whose cap is spent opens again at 00:00 UTC. The cap is one number over all the servers (R7).
	if settings := v.vc.settings; settings != nil && settings.DailyCap > 0 && v.probesToday() >= settings.DailyCap {
		if midnight := v.vc.nextMidnight(v.now); midnight.After(t) {
			t = midnight
		}
	}
	if len(v.servers) == 0 {
		if v.gate.InFlightUntil != nil && v.gate.InFlightUntil.After(t) {
			t = *v.gate.InFlightUntil
		}
		if v.gate.WebInFlightUntil != nil && v.gate.WebInFlightUntil.After(t) {
			t = *v.gate.WebInFlightUntil
		}
		if v.pace.Port25Starts >= v.vc.settings.MailLanePerMinuteOf() && v.pace.Port25OldestStart != nil {
			if open := v.pace.Port25OldestStart.Add(time.Minute); open.After(t) {
				t = open
			}
		}
		// The checker's own gate is a bucket: the next start is the one the bucket allows (the same function AcquireProbeSlot asks).
		if open := domain.EmailValidationBucketOpensAt(v.pace.Port25StartTimes, v.vc.settings.MailLanePerMinuteOf(), v.now); open.After(t) {
			t = open
		}
		for group, n := range pending {
			if n <= 0 {
				continue
			}
			// The mail server has its own pace under its own key. With Microsoft asked two ways at once the group's key, the
			// browser's, is the one looked at.
			pace, key := v.paceOf(group), group
			if lanes := v.vc.settings.MicrosoftLanes(); group == domain.EmailValidationGroupMicrosoft && len(lanes) == 1 && lanes[0] == domain.EmailValidationLaneMicrosoftMail {
				key = domain.EmailValidationPaceMicrosoftMail
			}
			if pace <= 0 || v.pace.GroupStarts[key] < pace {
				continue
			}
			if oldest, ok := v.pace.OldestStartAt[key]; ok {
				if open := oldest.Add(v.windowOf(group)); open.After(t) {
					t = open
				}
			}
		}
		return t
	}
	// With several servers the next start is the earliest of the servers that can ask: one being
	// busy or held back pushes nobody behind the others.
	base := t
	var earliest time.Time
	for i := range v.servers {
		st := &v.servers[i]
		t := base // each server's own: one being busy or held back pushes nobody behind the others
		if st.gate.InFlightUntil != nil && st.gate.InFlightUntil.After(t) {
			t = *st.gate.InFlightUntil
		}
		if st.gate.WebInFlightUntil != nil && st.gate.WebInFlightUntil.After(t) {
			t = *st.gate.WebInFlightUntil
		}
		if st.pace.Port25Starts >= st.settings.MailLanePerMinuteOf() && st.pace.Port25OldestStart != nil {
			if open := st.pace.Port25OldestStart.Add(time.Minute); open.After(t) {
				t = open
			}
		}
		if open := domain.EmailValidationBucketOpensAt(st.pace.Port25StartTimes, st.settings.MailLanePerMinuteOf(), v.now); open.After(t) {
			t = open
		}
		for group, n := range pending {
			if n <= 0 {
				continue
			}
			pace, key := st.paceOf(group), group
			if lanes := st.settings.MicrosoftLanes(); group == domain.EmailValidationGroupMicrosoft && len(lanes) == 1 && lanes[0] == domain.EmailValidationLaneMicrosoftMail {
				key = domain.EmailValidationPaceMicrosoftMail
			}
			if pace <= 0 || st.pace.GroupStarts[key] < pace {
				continue
			}
			if oldest, ok := st.pace.OldestStartAt[key]; ok {
				if open := oldest.Add(v.windowOf(group)); open.After(t) {
					t = open
				}
			}
		}
		if earliest.IsZero() || t.Before(earliest) {
			earliest = t
		}
	}
	return earliest
}

// finishTime is when the job's last probe is expected to start. Each provider group drains at its own
// pace, behind the people of the SAME provider in earlier jobs: a provider's queue is its own, so an
// earlier job's thousands of slow Microsoft people hold nobody else. What every job shares is the
// port-25 lane's ceiling and the daily cap, so there the earlier jobs count whatever their provider.
func (v *validatorView) finishTime(ahead, pending map[string]int, byLane map[string]int) time.Time {
	settings := v.vc.settings
	whole, port25Total := 0, 0
	for _, n := range pending {
		whole += n
	}
	if whole == 0 {
		return v.now
	}
	start := v.nextStart(pending)
	finish := start
	usesPort25 := false
	for _, group := range domain.EmailValidationGroupsInOrder {
		whole += ahead[group]
		if v.paceOf(group) <= 0 {
			continue // never asked: the rules stage decides these without a probe
		}
		n := pending[group]
		if group == domain.EmailValidationGroupMicrosoft && n > 0 && len(byLane) > 1 {
			// Two ways at once: each lane at its own pace, the group's end is the later of the two, and only the lanes
			// that go through the port-25 slot share its ceiling.
			for lane, count := range laneShares(byLane, ahead[group]) {
				if lane != domain.EmailValidationLaneWeb {
					port25Total += count
					usesPort25 = usesPort25 || byLane[lane] > 0
				}
			}
			if groupFinish := start.Add(v.microsoftDuration(byLane, ahead[group])); groupFinish.After(finish) {
				finish = groupFinish
			}
			continue
		}
		if settings.UsesPort25(group) {
			port25Total += n + ahead[group]
			usesPort25 = usesPort25 || n > 0
		}
		if n <= 0 {
			continue
		}
		if groupFinish := start.Add(v.timeFor(group, n+ahead[group])); groupFinish.After(finish) {
			finish = groupFinish
		}
	}
	if usesPort25 {
		laneFinish := start.Add(time.Duration(port25Total) * time.Minute / time.Duration(v.mailLaneOf()))
		if laneFinish.After(finish) {
			finish = laneFinish
		}
	}
	if settings.DailyCap > 0 {
		used := v.probesToday()
		if over := used + whole - settings.DailyCap; over > 0 {
			// What today's cap has no room for runs from 00:00 UTC on, a cap's worth a day.
			fullDays := (over - 1) / settings.DailyCap
			at := v.vc.nextMidnight(v.now).AddDate(0, 0, fullDays).Add(v.spreadTime(over-fullDays*settings.DailyCap, pending))
			if at.After(finish) {
				finish = at
			}
		}
	}
	return finish
}

// spreadTime is how long n addresses take at the groups' rates (the ETA's overflow past a cap).
func (v *validatorView) spreadTime(n int, pending map[string]int) time.Duration {
	total := 0
	for _, count := range pending {
		total += count
	}
	rate := 0.0 // checks a minute
	for _, group := range domain.EmailValidationGroupsInOrder {
		if pace := v.paceOf(group); pace > 0 && (pending[group] > 0 || total == 0) {
			rate += float64(pace) / v.windowOf(group).Minutes()
		}
	}
	if rate <= 0 {
		rate = domain.EmailValidationDefaultGroupPacePerMinute
	}
	return time.Duration(float64(n) / rate * float64(time.Minute))
}

// checkable is the part of a count per provider group that needs a mailbox check: the groups whose
// method is off are added as "not checked" without asking, so they are in no ETA, and the groups
// whose checks are stopped by the pause setting wait, decided by nothing, so they are in no time
// either. It also answers how many addresses each of those left out: as one number for the groups
// that are off, and per group for the paused ones.
func (v *validatorView) checkable(counts map[string]int) (map[string]int, int, map[string]int) {
	out := map[string]int{}
	skipped := 0
	paused := map[string]int{}
	for group, n := range counts {
		if n <= 0 {
			continue
		}
		if v.vc.settings != nil && v.vc.settings.PausedOf(group) {
			paused[group] = n
			continue
		}
		if v.paceOf(group) <= 0 {
			skipped += n
			continue
		}
		out[group] = n
	}
	return out, skipped, paused
}

// hold says why nothing new is asked though the validator is on: zen.spamhaus.org lists the
// probe's IP, or the last control check failed less than five minutes ago (until says when it is
// tried again). Empty when neither holds.
func (v *validatorView) hold() (reason string, until *time.Time) {
	// R14: every server that is on rests because its port 25 stalled (with one server, the one there is). A job says it waits for this only then.
	if v.vc.settings != nil && v.vc.settings.ServerCount() > 1 {
		if v.allResting {
			return domain.EmailValidationWaitingPort25Stalls, v.restUntil
		}
	} else if v.gate.RestingUntil != nil {
		if v.gate.RestingUntil.After(v.now) {
			return domain.EmailValidationWaitingPort25Stalls, v.gate.RestingUntil
		}
		return domain.EmailValidationWaitingPort25Stalls, nil
	}
	if len(v.servers) == 0 {
		if v.gate.IPListedAt != nil {
			return domain.EmailValidationWaitingProbeIPListed, nil
		}
		if until := v.gate.ControlFailedUntil(v.now); until != nil {
			return domain.EmailValidationWaitingControlInbox, until
		}
		return "", nil
	}
	// With several servers the waiting reasons hold only when NO server can go on: one server's
	// listed address or failed control check holds its own asks back and nobody else's.
	reason, until = domain.EmailValidationWaitingProbeIPListed, nil
	anyListed := false
	for i := range v.servers {
		st := &v.servers[i]
		if st.gate.IPListedAt != nil {
			anyListed = true
			continue
		}
		if u := st.gate.ControlFailedUntil(v.now); u != nil {
			if until == nil || u.Before(*until) {
				until = u
			}
			continue
		}
		return "", nil
	}
	if anyListed {
		return reason, nil
	}
	if until != nil {
		return domain.EmailValidationWaitingControlInbox, until
	}
	return "", nil
}

// down reports whether the validator cannot ask anything now: the integration is off or missing, a
// fault stopped the worker, the last calls to it failed, or the worker holds back for a listed IP
// or a failed control check. No start or finish time is promised then.
func (v *validatorView) down() bool {
	settings := v.vc.settings
	if reason, _ := v.hold(); reason != "" {
		return true
	}
	if settings == nil || !settings.Ready() {
		return true
	}
	if len(v.servers) == 0 {
		return v.gate.BlockedReason != "" || v.unreachable()
	}
	// No server can go on: every one that could ask is blocked by a fault or unreachable.
	for i := range v.servers {
		if v.servers[i].gate.BlockedReason == "" && !v.serverUnreachable(&v.servers[i]) {
			return false
		}
	}
	return true
}

// timing is a job's ETA and why it waits. Only the addresses that need a mailbox check are in it,
// each provider group at its own pace (the ones the free rules have not decided yet are counted as
// if they would ask: the most it can take). While the validator is down there is no next start and
// no finish time, never "now".
func (v *validatorView) timing(job *domain.EmailValidationJob, aheadByGroup map[string]int, times *probeTimes, counted map[string]int) *jobTiming {
	timing := &jobTiming{}
	settings := v.vc.settings
	if job.State == domain.EmailValidationJobPaused {
		timing.waiting = domain.EmailValidationWaitingPaused
		return timing
	}
	if job.State != domain.EmailValidationJobRunning {
		return timing
	}
	shown, noCheck, pausedByGroup := v.checkable(job.PendingGroups)
	// The addresses of a stopped Microsoft lane wait, decided by nothing: they are shown as
	// pending, but they are in no start or finish time and never count as work to do.
	pending, stoppedPending := v.withoutStoppedLane(shown)
	byLane := v.microsoftByLane(shown[domain.EmailValidationGroupMicrosoft], counted)
	need := 0
	for _, n := range pending {
		need += n
	}
	pausedPending := 0
	for _, n := range pausedByGroup {
		pausedPending += n
	}
	// The people this job really waits behind are the earlier jobs' people of its own providers: the
	// worker asks the first due address of every provider, whatever job it is in. The job is queued
	// only when every provider it still needs has somebody of an earlier job in front.
	var aheadChecked map[string]int
	ahead, queued := 0, need > 0
	if settings != nil {
		aheadChecked, _, _ = v.checkable(aheadByGroup)
		aheadChecked, _ = v.withoutStoppedLane(aheadChecked)
	}
	for group, n := range pending {
		if n <= 0 {
			continue
		}
		ahead += aheadChecked[group]
		queued = queued && aheadChecked[group] > 0
	}
	switch {
	case settings == nil || !settings.Ready():
		timing.waiting = domain.EmailValidationWaitingValidatorOff
	case job.Staged > 0:
		// The free rules are still running: nothing waits on the validator yet.
		timing.waiting = domain.EmailValidationWaitingCheckingRules
	case v.allBlocked():
		// Every server that could ask is stopped by a fault: with several, one fault holds only its
		// own server back, and a job waits only when no server can go on.
		timing.waiting = domain.EmailValidationWaitingValidatorUnreachable
	case v.unreachable():
		timing.waiting = domain.EmailValidationWaitingValidatorUnreachable
	case need > 0 && v.holdReason() != "":
		timing.waiting = v.holdReason()
	case settings.DailyCap > 0 && v.probesToday() >= settings.DailyCap && need > 0:
		timing.waiting = domain.EmailValidationWaitingDailyCap
	case stoppedPending > 0 && need == 0:
		timing.waiting = domain.EmailValidationWaitingMicrosoftStopped
	case pausedPending > 0 && need == 0:
		// Everything left belongs to groups whose checks are stopped by the pause setting: the
		// people wait, decided by nothing, and no finish time is promised for them.
		timing.waiting = domain.EmailValidationWaitingProviderPaused
	case need > 0 && times.gated():
		timing.waiting = domain.EmailValidationWaitingRetry
	case queued:
		timing.waiting = domain.EmailValidationWaitingQueued
	}
	if settings == nil {
		return timing
	}
	eta := &domain.EmailValidationETA{
		RowsAhead:       ahead,
		SecondsPerProbe: int(time.Minute / time.Duration(v.mailLaneOf()) / time.Second),
		PacePerGroup:    map[string]int{},

		SecondsBetweenChecks: map[string]int{},
		PendingByGroup:       shown,
		MicrosoftByLane:      byLane,
		MicrosoftLanes:       v.microsoftLanes(byLane),
		NoCheck:              noCheck,
		PausedByGroup:        pausedByGroup,
		Groups:               map[string]domain.EmailValidationGroupETA{},
	}
	for _, group := range domain.EmailValidationGroupsInOrder {
		eta.PacePerGroup[group] = v.paceOf(group)
		if window := v.windowOf(group); window > time.Minute && v.paceOf(group) > 0 {
			eta.SecondsBetweenChecks[group] = int(window / time.Second)
		}
	}
	resets := v.vc.nextMidnight(v.now)
	eta.CapResetsAt = &resets
	for group, n := range shown {
		eta.Groups[group] = domain.EmailValidationGroupETA{Pending: n, PacePerMinute: v.paceOf(group)}
	}
	if need > 0 && !v.down() {
		next := v.nextStart(pending)
		// Every address still to ask waits for its own time (a retry, a doubted answer): nothing
		// starts before the first of them comes due, and everything after is that much later.
		var shift time.Duration
		if times.gated() && times.next.After(next) {
			shift = times.next.Sub(next)
			next = *times.next
		}
		eta.NextStartAt = &next
		finish := v.finishTime(aheadChecked, pending, byLane).Add(shift)
		if finish.Before(next) {
			finish = next
		}
		eta.FinishAt = &finish
		for group, n := range pending {
			entry := eta.Groups[group]
			entry.FinishAt = v.groupFinish(group, n, aheadChecked[group], next, byLane)
			eta.Groups[group] = entry
		}
		v.laneFinishes(eta.MicrosoftLanes, byLane, aheadChecked[domain.EmailValidationGroupMicrosoft], next)
		if pending[domain.EmailValidationGroupMicrosoft] > 0 && v.laneWithPeopleStopped(byLane) {
			// One of the two ways of Microsoft rests with people of this job in it: a stopped lane promises no time, and
			// the group's end is the later of its two, so it has none (the other lane's people still start).
			eta.FinishAt = nil
			entry := eta.Groups[domain.EmailValidationGroupMicrosoft]
			entry.FinishAt = nil
			eta.Groups[domain.EmailValidationGroupMicrosoft] = entry
		}
	}
	timing.eta = eta
	return timing
}

// microsoftStopped reports that every lane the Microsoft group's people are in stopped itself and has not been
// started again (a lane that goes on keeps the group's checks going). With several servers it takes
// every server that can ask: one server's stopped lane is its own, and the others go on asking.
func (v *validatorView) microsoftStopped() bool {
	if v.vc.settings == nil {
		return false
	}
	if len(v.servers) == 0 {
		return v.vc.settings.MicrosoftLanesStopped(v.gate)
	}
	for i := range v.servers {
		if !v.vc.settings.MicrosoftLanesStopped(v.servers[i].gate) {
			return false
		}
	}
	return true
}

// allBlocked says every server that can ask is stopped by a fault (with one server, the fault of the
// one there is).
func (v *validatorView) allBlocked() bool {
	if len(v.servers) == 0 {
		return v.gate.BlockedReason != ""
	}
	for i := range v.servers {
		if v.servers[i].gate.BlockedReason == "" {
			return false
		}
	}
	return true
}

// withoutStoppedLane leaves out of a count per provider group the groups whose lane is stopped, and
// says how many addresses that left out.
func (v *validatorView) withoutStoppedLane(counts map[string]int) (map[string]int, int) {
	if !v.microsoftStopped() {
		return counts, 0
	}
	out := map[string]int{}
	left := 0
	for group, n := range counts {
		if group == domain.EmailValidationGroupMicrosoft {
			left += n
			continue
		}
		out[group] = n
	}
	return out, left
}

// laneStop is the Microsoft browser lane's brake as the status shows it: nil while it never stopped.
func (v *validatorView) laneStop() *domain.EmailValidationLaneStop {
	return laneStopOf(v.gate, v.vc.settings)
}

// mailLaneStop is the same for the mail-server lane of Microsoft.
func (v *validatorView) mailLaneStop() *domain.EmailValidationLaneStop {
	return mailLaneStopOf(v.gate, v.vc.settings)
}

// webState is the browser lane's stop as the gate's flat fields hold it.
func webState(g domain.EmailValidationGate) domain.EmailValidationLaneState {
	return domain.EmailValidationLaneState{
		Stopped: g.WebStopped, StoppedAt: g.WebStoppedAt, StoppedSilent: g.WebStoppedSilent, StoppedOf: g.WebStoppedOf, StoppedWindow: g.WebStoppedWindow,
		ASilent: g.WebASilent, AOf: g.WebAOf, BSilent: g.WebBSilent, BOf: g.WebBOf, RestUntil: g.WebRestUntil, RestHours: g.WebRestHours,
		RestartedAt: g.WebRestartedAt, RestartedBy: g.WebRestartedBy, RestartReason: g.WebRestartReason,
		SecondAsked: g.WebSecondAsked, SecondAnswered: g.WebSecondAnswered,
	}
}

// laneStopOf reads the Microsoft browser lane's brake off the gate.
func laneStopOf(g domain.EmailValidationGate, settings *domain.EmailValidationSettings) *domain.EmailValidationLaneStop {
	inUse := settings != nil && slices.Contains(settings.MicrosoftLanes(), domain.EmailValidationLaneWeb)
	return laneStopFrom(webState(g), inUse, settings.WebStopLimits())
}

// mailLaneStopOf reads the mail-server lane's brake off the gate.
func mailLaneStopOf(g domain.EmailValidationGate, settings *domain.EmailValidationSettings) *domain.EmailValidationLaneStop {
	inUse := settings != nil && slices.Contains(settings.MicrosoftLanes(), domain.EmailValidationLaneMicrosoftMail)
	return laneStopFrom(g.Mail, inUse, settings.MailStopLimits())
}

// specialAnswerOf says whether Microsoft's special answer is trusted: nil while it is not read and never was
// distrusted. A distrust that an owner has ended by switching the setting off and on is over.
func specialAnswerOf(g domain.EmailValidationGate, settings *domain.EmailValidationSettings, now time.Time) *domain.EmailValidationSpecialAnswer {
	if g.MailControl.Distrusted(settings) {
		return &domain.EmailValidationSpecialAnswer{State: domain.EmailValidationSpecialAnswerDistrusted, Since: g.MailControl.Since, Text: domain.EmailValidationSpecialAnswerTextDistrusted}
	}
	if !settings.SpecialAnswerOn() {
		return nil
	}
	if g.MailControl.Unreliable(settings, now) {
		// The control did not get good again after the lane's rest: the special answer is read as an unknown, and the status says so.
		return &domain.EmailValidationSpecialAnswer{State: domain.EmailValidationSpecialAnswerUnconfirmed, Since: g.MailControl.UnreliableAt, Text: domain.EmailValidationSpecialAnswerTextUnconfirmed}
	}
	out := &domain.EmailValidationSpecialAnswer{State: domain.EmailValidationSpecialAnswerOK}
	if g.MailControl.State == domain.EmailValidationControlGood {
		out.Since = g.MailControl.Since
	}
	return out
}

// hotmailAnswerOf says when a "safe" at hotmail.com, hotmail.fr and hotmail.nl is read as at a server that accepts every address
// because its made-up control stays bad after a rest: nil otherwise.
func hotmailAnswerOf(g domain.EmailValidationGate, settings *domain.EmailValidationSettings, now time.Time) *domain.EmailValidationHotmailAnswer {
	if !settings.MailServerFor("a@"+domain.EmailValidationHotmailDomain) || !g.HotmailControl.Unreliable(settings, now) {
		return nil
	}
	return &domain.EmailValidationHotmailAnswer{State: domain.EmailValidationSpecialAnswerUnconfirmed, Since: g.HotmailControl.UnreliableAt,
		Text: domain.EmailValidationHotmailTextUnconfirmedWith(g.AcceptsAllPassedOn(now.UTC().Format("2006-01-02")))}
}

// laneStopFrom is the status of one lane's brake: nil while the lane is not in use and never stopped.
// Both windows are shown ({silent, of, max} each) whenever the lane is in use or ever stopped, and
// while it is stopped which one stopped it (window_a or window_b). One code for both lanes.
func laneStopFrom(st domain.EmailValidationLaneState, inUse bool, limits domain.EmailValidationLaneLimits) *domain.EmailValidationLaneStop {
	if !inUse && st.StoppedAt == nil && st.RestartedAt == nil && st.AOf == 0 && st.BOf == 0 {
		return nil
	}
	stop := &domain.EmailValidationLaneStop{
		Stopped: st.Stopped, Since: st.StoppedAt, Silent: st.StoppedSilent, Of: st.StoppedOf,
		RestartedAt: st.RestartedAt, RestartedBy: st.RestartedBy, RestartReason: st.RestartReason, RejectedBefore: st.RejectedBefore, RefusalPeople: st.RefusalPeople,
		WindowA: &domain.EmailValidationLaneWindowCount{Silent: st.ASilent, Of: st.AOf, Max: limits.A},
		WindowB: &domain.EmailValidationLaneWindowCount{Silent: st.BSilent, Of: st.BOf, Max: limits.B},
	}
	if st.Stopped {
		if st.StoppedWindow != "" {
			stop.StoppedBy = "window_" + st.StoppedWindow
		}
		stop.ResumesAt = st.RestUntil
		if stop.RestHours = st.RestHours; stop.RestHours == 0 {
			stop.RestHours = limits.Rests.Normal().FirstHours // stopped by a version that kept no rest: the first rest in force
		}
	}
	if st.SecondAsked > 0 {
		stop.SecondTries = &domain.EmailValidationLaneSecondTries{Asked: st.SecondAsked, Answered: st.SecondAnswered}
	}
	switch {
	case st.Stopped && st.StopReason != "":
		// A stop that is no count of checks without an answer says its own reason.
		stop.Text = st.StopReason
	case st.StoppedOf > 0:
		stop.Text = fmt.Sprintf("%d of the last %d checks got no answer", st.StoppedSilent, st.StoppedOf)
	}
	return stop
}

// brakesOf is the groups whose trust brake holds right now; never nil, so the answer says [] when none does.
func brakesOf(g domain.EmailValidationGate) []domain.EmailValidationBrake {
	if len(g.Brakes) == 0 {
		return []domain.EmailValidationBrake{}
	}
	return g.Brakes
}

// probeTimes is what a job's rows say about time: whether one is due for a probe now, and the
// first moment one that is not becomes due.
type probeTimes struct {
	due  bool
	next *time.Time
}

// gated reports that nothing of the job can be asked yet: no row is due and one waits for its time.
func (t *probeTimes) gated() bool { return t != nil && !t.due && t.next != nil }

// groupFinish is when the group's own addresses of the job are expected to have all started: its pace,
// behind the people of the same provider in earlier jobs.
func (v *validatorView) groupFinish(group string, n, ahead int, start time.Time, byLane map[string]int) *time.Time {
	if v.paceOf(group) <= 0 || n <= 0 {
		return nil
	}
	if group == domain.EmailValidationGroupMicrosoft && len(byLane) > 1 {
		finish := start.Add(v.microsoftDuration(byLane, ahead))
		return &finish
	}
	finish := start.Add(v.timeFor(group, n+ahead))
	return &finish
}

// microsoftByLane is the job's undecided Microsoft people per lane: with one lane in use they all are in it (what the
// job's counters say), with two it is what the one count over the job's rows said (nil when it was not made). nil when
// the job has no Microsoft person to ask.
func (v *validatorView) microsoftByLane(total int, counted map[string]int) map[string]int {
	settings := v.vc.settings
	if total <= 0 || settings == nil {
		return nil
	}
	if lanes := settings.MicrosoftLanes(); len(lanes) == 1 {
		return map[string]int{lanes[0]: total}
	}
	return counted
}

// laneShares gives each lane its own people and its share of the Microsoft people of the jobs ahead, whom only the
// group's counter knows: they are shared out in the proportion of this job's own.
func laneShares(byLane map[string]int, ahead int) map[string]int {
	total := 0
	for _, n := range byLane {
		total += n
	}
	out := map[string]int{}
	for lane, n := range byLane {
		out[lane] = n
		if total > 0 && ahead > 0 {
			out[lane] += (ahead*n + total - 1) / total
		}
	}
	return out
}

// timeForLane is how long n Microsoft checks take in one of its lanes at that lane's own pace: the mail server's
// checks_per_minute, never above the port-25 slot's mail_lane_per_minute it shares (MailSlotPaceOf), or the
// group's pace (the browser's) for the others.
func (v *validatorView) timeForLane(lane string, n int) time.Duration {
	if lane == domain.EmailValidationLaneMicrosoftMail {
		return time.Duration(n) * time.Minute / time.Duration(v.vc.settings.MailSlotPaceOf())
	}
	return v.timeFor(domain.EmailValidationGroupMicrosoft, n)
}

// microsoftDuration is how long the job's Microsoft people take with two lanes at once: the longest of the lanes that
// have somebody, each at its own pace.
func (v *validatorView) microsoftDuration(byLane map[string]int, ahead int) time.Duration {
	var longest time.Duration
	for lane, n := range laneShares(byLane, ahead) {
		if byLane[lane] <= 0 {
			continue
		}
		if d := v.timeForLane(lane, n); d > longest {
			longest = d
		}
	}
	return longest
}

// microsoftLanes is the job's Microsoft people per lane with each lane's own pace (no end yet): a key for each lane that
// has people, also when it is the only one. nil when there are none.
func (v *validatorView) microsoftLanes(byLane map[string]int) map[string]domain.EmailValidationLaneETA {
	var out map[string]domain.EmailValidationLaneETA
	for lane, n := range byLane {
		if n <= 0 {
			continue
		}
		if out == nil {
			out = map[string]domain.EmailValidationLaneETA{}
		}
		entry := domain.EmailValidationLaneETA{Pending: n}
		if lane == domain.EmailValidationLaneMicrosoftMail {
			entry.PacePerMinute = v.vc.settings.MailSlotPaceOf()
		} else {
			entry.PacePerMinute = v.paceOf(domain.EmailValidationGroupMicrosoft)
			if window := v.windowOf(domain.EmailValidationGroupMicrosoft); window > time.Minute {
				entry.SecondsBetweenChecks = int(window / time.Second)
			}
		}
		out[lane] = entry
	}
	return out
}

// laneFinishes sets the end of each lane of Microsoft: from the group's start, at the lane's own pace, behind its share
// of the Microsoft people of earlier jobs. A stopped lane has none.
func (v *validatorView) laneFinishes(lanes map[string]domain.EmailValidationLaneETA, byLane map[string]int, ahead int, start time.Time) {
	for lane, share := range laneShares(byLane, ahead) {
		entry, ok := lanes[lane]
		if !ok || v.laneStopped(lane) || v.paceOf(domain.EmailValidationGroupMicrosoft) <= 0 {
			continue
		}
		finish := start.Add(v.timeForLane(lane, share))
		entry.FinishAt = &finish
		lanes[lane] = entry
	}
}

// laneStopped says whether the lane is stopped (resting).
func (v *validatorView) laneStopped(lane string) bool {
	return (lane == domain.EmailValidationLaneWeb && v.gate.WebStopped) || (lane == domain.EmailValidationLaneMicrosoftMail && v.gate.Mail.Stopped)
}

// laneWithPeopleStopped says whether a lane that has people of the job in it is stopped (resting).
func (v *validatorView) laneWithPeopleStopped(byLane map[string]int) bool {
	for lane, n := range byLane {
		if n <= 0 {
			continue
		}
		if v.laneStopped(lane) {
			return true
		}
	}
	return false
}

func (v *validatorView) holdReason() string {
	reason, _ := v.hold()
	return reason
}

func (v *validatorView) summary() domain.EmailValidationValidatorSummary {
	summary := domain.EmailValidationValidatorSummary{ProbesToday: v.gate.ProbesToday}
	if settings := v.vc.settings; settings != nil {
		summary.Configured = true
		summary.On = settings.Ready()
		summary.DailyCapacity = settings.DailyCapacity()
		summary.PacePerMinute = settings.MailLanePerMinuteOf()
		if settings.DailyCap > 0 {
			cap := settings.DailyCap
			summary.DailyCap = &cap
		}
	}
	if v.reachable != nil {
		ok, at := v.reachable.ok, v.reachable.at
		summary.Reachable, summary.CheckedAt = &ok, &at
		if !ok {
			// A failed call counts only until something answers after it.
			if success := v.lastSuccess(); success == nil || success.Before(at) {
				summary.LastError = v.reachable.errText
			}
		}
	}
	g := v.gate
	if summary.LastError == "" && g.LastError != "" && g.LastErrorAt != nil {
		if success := v.lastSuccess(); success == nil || success.Before(*g.LastErrorAt) {
			summary.LastError = g.LastError
		}
	}
	summary.Blocked = g.BlockedReason
	summary.Hold, summary.HoldUntil = v.hold()
	summary.MicrosoftLane = v.laneStop()
	summary.MicrosoftMailLane = v.mailLaneStop()
	summary.SpecialAnswer = specialAnswerOf(g, v.vc.settings, v.now)
	summary.HotmailAnswer = hotmailAnswerOf(g, v.vc.settings, v.now)
	summary.Brakes = brakesOf(g)
	summary.LastTest = g.LastTest
	return summary
}

// ListJobs is the job history of the workspace, newest first, with each running job's ETA.
func (s *EmailValidationService) ListJobs(ctx context.Context, workspaceID, kind string, limit int) ([]domain.EmailValidationJobView, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	jobs, err := s.repo.ListJobs(ctx, workspaceID, kind, limit)
	if err != nil {
		return nil, err
	}
	view, err := s.validatorView(ctx, vc)
	if err != nil {
		return nil, err
	}
	out := make([]domain.EmailValidationJobView, 0, len(jobs))
	for _, job := range jobs {
		timing, err := s.timingOf(ctx, workspaceID, view, job)
		if err != nil {
			return nil, err
		}
		out = append(out, s.jobView(job, timing))
	}
	return out, nil
}

// timingOf is a job's timing: only a running or paused job has one. It reads the counters of the
// job and of the jobs ahead of it, never their rows.
func (s *EmailValidationService) timingOf(ctx context.Context, workspaceID string, view *validatorView, job *domain.EmailValidationJob) (*jobTiming, error) {
	switch job.State {
	case domain.EmailValidationJobPaused:
		return view.timing(job, nil, nil, nil), nil
	case domain.EmailValidationJobRunning:
		ahead, err := s.repo.PendingAhead(ctx, workspaceID, job)
		if err != nil {
			return nil, err
		}
		var times *probeTimes
		if job.Waiting+job.Retry > 0 {
			due, next, err := s.repo.ProbeTimes(ctx, workspaceID, job.ID, view.now)
			if err != nil {
				return nil, err
			}
			times = &probeTimes{due: due, next: next}
		}
		counted, err := s.microsoftCounted(ctx, workspaceID, view, job)
		if err != nil {
			return nil, err
		}
		return view.timing(job, ahead, times, counted), nil
	}
	return nil, nil
}

// microsoftCounted is the job's undecided Microsoft people per lane, counted over its rows (one query), and only when
// the people of the group are asked two ways at once (hotmail.com by the mail server, the others by the browser, or
// the other way round): with one lane they all follow from the job's counters. nil when there is nothing to count.
func (s *EmailValidationService) microsoftCounted(ctx context.Context, workspaceID string, view *validatorView, job *domain.EmailValidationJob) (map[string]int, error) {
	settings := view.vc.settings
	group := domain.EmailValidationGroupMicrosoft
	if settings == nil || len(settings.MicrosoftLanes()) < 2 || job.PendingGroups[group] <= 0 || view.paceOf(group) <= 0 || settings.PausedOf(group) {
		return nil, nil
	}
	hotmail, others, err := s.repo.PendingMicrosoftByDomain(ctx, workspaceID, job.ID)
	if err != nil {
		return nil, err
	}
	if hotmail+others == 0 {
		return nil, nil
	}
	return map[string]int{
		settings.LaneOf(group, "a@"+domain.EmailValidationHotmailDomain): hotmail,
		settings.LaneOf(group, "a@outlook.com"):                          others,
	}, nil
}

// GetJob is the small status of one job a page polls every few seconds: the counters, the state,
// the ETA and the next start, and the validator's status. It reads the job's counters and the
// gate, never a count over rows.
func (s *EmailValidationService) GetJob(ctx context.Context, workspaceID, jobID string) (*domain.EmailValidationJobStatus, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	job, err := s.repo.GetJob(ctx, workspaceID, jobID)
	if err != nil {
		return nil, err
	}
	view, err := s.validatorView(ctx, vc)
	if err != nil {
		return nil, err
	}
	timing, err := s.timingOf(ctx, workspaceID, view, job)
	if err != nil {
		return nil, err
	}
	return &domain.EmailValidationJobStatus{Job: s.jobView(job, timing), Validator: view.summary()}, nil
}

// JobRows pages the rows of a job in order (the live results of "check a list").
func (s *EmailValidationService) JobRows(ctx context.Context, workspaceID, jobID string, afterID int64, limit int, states, results []string) ([]domain.EmailValidationRowView, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetJob(ctx, workspaceID, jobID); err != nil {
		return nil, err
	}
	return s.repo.ListRows(ctx, workspaceID, jobID, afterID, limit, states, results)
}

// Feed is the last validations of a job that is still running. It is not kept afterwards: a
// finished or cancelled job answers an empty feed, and its rows live on in the report only.
func (s *EmailValidationService) Feed(ctx context.Context, workspaceID, jobID string) ([]domain.EmailValidationFeedEntry, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	job, err := s.repo.GetJob(ctx, workspaceID, jobID)
	if err != nil {
		return nil, err
	}
	if job.State != domain.EmailValidationJobRunning && job.State != domain.EmailValidationJobPaused {
		return []domain.EmailValidationFeedEntry{}, nil
	}
	return s.repo.Feed(ctx, workspaceID, jobID, emailValidationFeedSize)
}

// PauseJob stops a running job from taking probe slots; ResumeJob lets it go on.
func (s *EmailValidationService) PauseJob(ctx context.Context, workspaceID, jobID string) error {
	ctx, _, err := s.authorize(ctx, workspaceID, true)
	if err != nil {
		return err
	}
	return s.repo.PauseJob(ctx, workspaceID, jobID)
}

// ResumeJob lets a paused job go on.
func (s *EmailValidationService) ResumeJob(ctx context.Context, workspaceID, jobID string) error {
	ctx, _, err := s.authorize(ctx, workspaceID, true)
	if err != nil {
		return err
	}
	return s.repo.ResumeJob(ctx, workspaceID, jobID)
}

// CancelJob ends a job. The contacts it already inserted stay; what was not decided is cancelled.
func (s *EmailValidationService) CancelJob(ctx context.Context, workspaceID, jobID string) error {
	ctx, _, err := s.authorize(ctx, workspaceID, true)
	if err != nil {
		return err
	}
	return s.repo.CancelJob(ctx, workspaceID, jobID, s.now())
}

// RestartMicrosoftLane starts a Microsoft lane before its rest is over. lane is "web" (the browser lane), "ms_mail" (the
// mail-server lane) or "" (every Microsoft lane that is stopped); anything else is refused. "Not stopped" is answered only
// when the lane named is not stopped, or when none is and none was named. Only a workspace owner may: an API key may not,
// whatever its permissions, and neither does a successful Test connection. The reason (at least ten characters), who and
// when are kept on the stop's own record of each lane started, and only that lane's checks after this moment count.
func (s *EmailValidationService) RestartMicrosoftLane(ctx context.Context, workspaceID, reason, lane string, server int) error {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to authenticate user: %w", err)
	}
	if user.Type == domain.UserTypeAPIKey || userWorkspace.Role != "owner" {
		return &domain.ErrUnauthorized{Message: "only a workspace owner can start the Microsoft lane again"}
	}
	lanes := []string{domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail}
	switch lane {
	case "":
	case domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail:
		lanes = []string{lane}
	default:
		return domain.NewValidationError(fmt.Sprintf("lane must be %q or %q when it is given", domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail))
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) < domain.EmailValidationRestartReasonMin {
		return domain.NewValidationError(fmt.Sprintf("a reason of at least %d characters is required", domain.EmailValidationRestartReasonMin))
	}
	by := user.Email
	if by == "" {
		by = user.ID
	}
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return err
	}
	settings := vc.settings // nil when the workspace has no validator: the default rests
	if server > domain.EmailValidationFirstServerID {
		// A start by hand of one server of the list: its own lanes, its own row, and the fact whether
		// another server can ask is that of the others, not of the first (R6).
		if _, ok := settings.ServerEntry(server); !ok {
			return domain.NewValidationError(fmt.Sprintf("there is no server %d", server))
		}
	}
	// A start by hand of one server of the list works on that server's own row (the first when nobody
	// names one); with another server able to ask it moves no second check (R6): the one that rested
	// waits before asking them itself.
	repo := s.repo
	if server > domain.EmailValidationFirstServerID {
		repo = s.repo.ForServer(server)
	}
	if settings != nil && settings.ServerCount() > 1 {
		repo = repo.WithPeers(s.othersAbleNow(ctx, workspaceID, settings, server))
	}
	started := 0
	for _, each := range lanes {
		// What the made-up controls of the mail-server lane had learned is forgotten by a start by hand (RestartLane): said once if a
		// reading of the answers for what they are worth was going on.
		var specialBegun, hotmailBegun bool
		if each == domain.EmailValidationLaneMicrosoftMail {
			if gate, gateErr := repo.GateState(ctx, workspaceID, s.now().UTC().Format("2006-01-02")); gateErr == nil {
				specialBegun, hotmailBegun = gate.MailControl.UnreliableAt != nil, gate.HotmailControl.UnreliableAt != nil
			}
		}
		// Each lane has its own rests: the mail-server lane's are the settings', the browser's are the zero value.
		rests := domain.EmailValidationLaneRests{}
		if each == domain.EmailValidationLaneMicrosoftMail {
			rests = settings.MailRestsOf()
		}
		err := repo.RestartLane(ctx, workspaceID, each, by, reason, s.now(), rests)
		if errors.Is(err, domain.ErrEmailValidationLaneNotStopped) {
			continue // with no lane named, the ones that run are left as they are
		}
		if err != nil {
			return err
		}
		started++
		s.logger.WithField("workspace_id", workspaceID).WithField("user_id", user.ID).WithField("lane", each).Info("Email validation: the Microsoft lane was started again by a workspace owner")
		if specialBegun {
			s.logger.WithField("workspace_id", workspaceID).WithField("lane", each).Info("Email validation: Microsoft's special answer is no longer read as an unknown because its control stayed bad: the lane was started by hand; one rest comes first again")
		}
		if hotmailBegun {
			s.logger.WithField("workspace_id", workspaceID).WithField("lane", each).Info("Email validation: a safe at hotmail.com, hotmail.fr and hotmail.nl is no longer read as at a server that accepts every address: the lane was started by hand; one rest comes first again")
		}
	}
	if started == 0 {
		return domain.ErrEmailValidationLaneNotStopped
	}
	return nil
}

// ---- the report ----------------------------------------------------------------------------------

// csvSafe keeps a spreadsheet from running an address as a formula.
func csvSafe(value string) string {
	if value != "" && strings.ContainsRune("=+-@\t\r", rune(value[0])) {
		return "'" + value
	}
	return value
}

// Report writes the CSV report of a job: email, outcome (passed, rejected, or cancelled / pending
// for what is not decided), reason, checked_at, then the reason code, the result, the suggestion
// and the stage. It returns the file name to offer.
func (s *EmailValidationService) Report(ctx context.Context, workspaceID, jobID string, w io.Writer) (string, error) {
	return s.ReportOnly(ctx, workspaceID, jobID, "", w)
}

// ReportOnly is Report narrowed to one outcome. Only "rejected" is known: the same columns, the
// rejected rows alone (the addresses left alone because they are contacts or suppressed are their
// own outcomes and are not in it).
func (s *EmailValidationService) ReportOnly(ctx context.Context, workspaceID, jobID, only string, w io.Writer) (string, error) {
	if only != "" && only != domain.EmailValidationRowRejected {
		return "", domain.ValidationError{Message: "only must be rejected, or left out"}
	}
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return "", err
	}
	job, err := s.repo.GetJob(ctx, workspaceID, jobID)
	if err != nil {
		return "", err
	}
	out := csv.NewWriter(w)
	if err := out.Write([]string{"email", "outcome", "reason", "checked_at", "reason_code", "result", "suggestion", "stage"}); err != nil {
		return "", err
	}
	err = s.repo.StreamRows(ctx, workspaceID, jobID, func(row domain.EmailValidationRowView) error {
		if only != "" && row.State != only {
			return nil
		}
		checked := ""
		if row.CheckedAt != nil {
			checked = row.CheckedAt.UTC().Format(time.RFC3339)
		}
		reason := row.Reason
		if reason == "" && row.Detail != "" {
			reason = row.Detail
		}
		return out.Write([]string{csvSafe(row.Email), row.Outcome, csvSafe(reason), checked, row.ReasonCode, row.Result, csvSafe(row.Suggestion), row.Stage})
	})
	if err != nil {
		return "", err
	}
	out.Flush()
	// The name of a job made from a file is often the file's own name: its .csv is not doubled.
	name := strings.NewReplacer(" ", "-", "/", "-", "\\", "-", "\"", "", ":", "-").Replace(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(job.Name)), ".csv"))
	if name == "" {
		name = job.ID
	}
	if only != "" {
		name += "-" + only
	}
	return fmt.Sprintf("email-validation-%s.csv", name), out.Error()
}

// ---- totals --------------------------------------------------------------------------------------

// Totals is the roll-up of the last N days (30 by default): what passed (safe, risky, skipped as
// already delivered) and what was rejected, by reason.
func (s *EmailValidationService) Totals(ctx context.Context, workspaceID string, days int) (*domain.EmailValidationTotals, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	if days <= 0 || days > 365 {
		days = 30
	}
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	from := vc.day(s.now().AddDate(0, 0, -(days - 1)))
	cells, err := s.repo.Totals(ctx, workspaceID, from)
	if err != nil {
		return nil, err
	}
	totals := &domain.EmailValidationTotals{Days: days, RejectsByReason: map[string]int{}, ByDay: []domain.EmailValidationDayTotals{}}
	byDay := map[string]*domain.EmailValidationDayTotals{}
	var order []string
	for _, cell := range cells {
		day := byDay[cell.Day]
		if day == nil {
			day = &domain.EmailValidationDayTotals{Day: cell.Day}
			byDay[cell.Day] = day
			order = append(order, cell.Day)
		}
		switch cell.Outcome {
		case "safe":
			totals.PassedSafe += cell.N
			day.PassedSafe += cell.N
		case "risky":
			totals.PassedRisky += cell.N
			day.PassedRisky += cell.N
		case "skipped":
			totals.SkippedDelivered += cell.N
			day.SkippedDelivered += cell.N
		case "not_checked":
			totals.NotChecked += cell.N
			day.NotChecked += cell.N
		case "already_in_crm":
			totals.AlreadyInCRM += cell.N
			day.AlreadyInCRM += cell.N
		case "suppressed":
			totals.Suppressed += cell.N
			day.Suppressed += cell.N
		case "rejected":
			totals.Rejected += cell.N
			day.Rejected += cell.N
			totals.RejectsByReason[cell.Code] += cell.N
		}
	}
	totals.Passed = totals.PassedSafe + totals.PassedRisky + totals.SkippedDelivered
	for _, key := range order {
		totals.ByDay = append(totals.ByDay, *byDay[key])
	}
	return totals, nil
}

// ---- status --------------------------------------------------------------------------------------

// Status is the validator's status block, the one implementation the dashboard (and crm-verify,
// later) reads: whether it is on, whether the endpoint answers through the integration (a cheap
// call, kept five minutes), the probe's IP on the block lists with a canary per list, the day's
// probes against its capacity, and the last error.
func (s *EmailValidationService) Status(ctx context.Context, workspaceID string) (*domain.EmailValidationStatus, error) {
	ctx, _, err := s.authorize(ctx, workspaceID, false)
	if err != nil {
		return nil, err
	}
	vc, err := s.validationContext(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	gate, err := s.repo.GateState(ctx, workspaceID, vc.day(now))
	if err != nil {
		return nil, err
	}
	status := &domain.EmailValidationStatus{
		DNSBL: []domain.DNSBLVerdict{}, ProbesToday: gate.ProbesToday, Timezone: "UTC", LastTest: gate.LastTest,
		LastSuccessAt: gate.LastSuccessAt, ProbeIP: DefaultProbeIP,
	}
	resets := vc.nextMidnight(now)
	status.CapResetsAt = &resets
	if gate.LastError != "" {
		status.LastError, status.LastErrorAt = gate.LastError, gate.LastErrorAt
	}
	status.MicrosoftLane = laneStopOf(gate, vc.settings)
	status.MicrosoftMailLane = mailLaneStopOf(gate, vc.settings)
	status.SpecialAnswer = specialAnswerOf(gate, vc.settings, now)
	status.HotmailAnswer = hotmailAnswerOf(gate, vc.settings, now)
	status.Brakes = brakesOf(gate)
	status.PausedGroups = []string{}
	// The waiting people of the uploads, per group: the number the console's warning shows. It is
	// read whatever the settings say (also with no integration at all, while jobs wait).
	status.WaitingByGroup = map[string]int{}
	if waiting, err := s.repo.UploadsWaitingByGroup(ctx, workspaceID); err == nil {
		for _, group := range domain.EmailValidationGroupsInOrder {
			status.WaitingByGroup[group] = waiting[group]
		}
	} else {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Email validation could not sum the waiting people of the uploads")
	}
	if gate.BlockedReason != "" {
		status.Blocked = gate.BlockedReason
		if status.LastError == "" {
			status.LastError, status.LastErrorAt = gate.BlockedReason, gate.BlockedAt
		}
	}
	if vc.settings == nil {
		return status, nil
	}
	settings := vc.settings
	for _, group := range domain.EmailValidationGroupsInOrder {
		if settings.PausedOf(group) {
			status.PausedGroups = append(status.PausedGroups, group)
		}
	}
	status.Configured = true
	status.On = settings.Ready()
	status.DailyCapacity = settings.DailyCapacity()
	status.PacePerMinute = settings.MailLanePerMinuteOf()
	// The servers, one entry each: the overall numbers above become the numbers of all servers
	// together (the probes of today, the capacity and the pace of the switched-on ones), and what
	// each server is and does today is in `servers`. With one server configured the sums are the
	// numbers there always were.
	servers, probesToday, capacity := s.serverStatuses(ctx, vc, now)
	status.Servers = servers
	if len(servers) > 0 {
		status.ProbesToday = probesToday
		status.DailyCapacity = capacity
		status.PacePerMinute = 0
		for _, entry := range servers {
			if entry.On {
				status.PacePerMinute += entry.ChecksPerMinute
			}
		}
	}
	if settings.DailyCap > 0 {
		cap := settings.DailyCap
		status.DailyCap = &cap
	}
	if settings.ProbeIP != "" {
		status.ProbeIP = settings.ProbeIP
	}

	if strings.TrimSpace(settings.EndpointURL) != "" {
		entry := s.reachability(ctx, workspaceID, settings)
		ok, at := entry.ok, entry.at
		status.Reachable, status.CheckedAt = &ok, &at
		status.ReacherVersion = entry.version
		if !ok {
			status.ReachableError = entry.errText
		}
	}
	status.DNSBL = s.blocklists(ctx, status.ProbeIP)
	return status, nil
}

// reachability asks the probe for its version through the integration, at most once in five minutes.
func (s *EmailValidationService) reachability(ctx context.Context, workspaceID string, settings *domain.EmailValidationSettings) reachEntry {
	key := reachKey(workspaceID, settings)
	s.cacheMu.Lock()
	// An entry a probe call made carries no version: ask once for it (the cheap /version call).
	if entry, ok := s.reachCache[key]; ok && s.now().Sub(entry.at) < emailValidationStatusTTL && (!entry.ok || entry.version != "") {
		s.cacheMu.Unlock()
		return entry
	}
	s.cacheMu.Unlock()

	entry := reachEntry{at: s.now()}
	version, err := s.reacherClient(settings).Ping(ctx)
	if err != nil {
		_, entry.errText, _ = classifyProbeError(err)
	} else {
		entry.ok, entry.version = true, version
	}
	s.cacheMu.Lock()
	s.reachCache[key] = entry
	s.cacheMu.Unlock()
	return entry
}

// noteReachability records what a probe call just showed, so the status of every job can say the
// validator is unreachable (or back) without asking again.
func (s *EmailValidationService) noteReachability(workspaceID string, settings *domain.EmailValidationSettings, ok bool, errText string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	key := reachKey(workspaceID, settings)
	// What the probe's own version was the last time it was asked is kept: a probe call does not say it.
	s.reachCache[key] = reachEntry{at: s.now(), ok: ok, errText: errText, version: s.reachCache[key].version}
}

// blocklists asks each block list about the probe's IP, with a canary: 127.0.0.2 is on every
// list as a test entry, so a resolver that cannot answer for the list (Spamhaus refuses public
// resolvers) says "can't tell" instead of "not listed".
func (s *EmailValidationService) blocklists(ctx context.Context, ip string) []domain.DNSBLVerdict {
	s.cacheMu.Lock()
	if entry, ok := s.dnsblCache[ip]; ok && s.now().Sub(entry.at) < emailValidationStatusTTL {
		verdicts := entry.verdicts
		s.cacheMu.Unlock()
		return verdicts
	}
	s.cacheMu.Unlock()

	verdicts := make([]domain.DNSBLVerdict, 0, len(dnsblZones))
	for _, zone := range dnsblZones {
		verdicts = append(verdicts, s.checkBlocklist(ctx, zone, ip))
	}
	s.cacheMu.Lock()
	s.dnsblCache[ip] = dnsblEntry{at: s.now(), verdicts: verdicts}
	s.cacheMu.Unlock()
	return verdicts
}

func reverseIPv4(ip string) (string, bool) {
	parsed := net.ParseIP(ip).To4()
	if parsed == nil {
		return "", false
	}
	return fmt.Sprintf("%d.%d.%d.%d", parsed[3], parsed[2], parsed[1], parsed[0]), true
}

// listedAnswer reads a block list's answer: listed, or an error code of the list itself (Spamhaus
// answers 127.255.255.x to a resolver it refuses).
func listedAnswer(addrs []string) (listed bool, refused bool) {
	for _, addr := range addrs {
		parsed := net.ParseIP(addr).To4()
		if parsed == nil || parsed[0] != 127 {
			continue
		}
		if parsed[1] == 255 && parsed[2] == 255 {
			refused = true
			continue
		}
		listed = true
	}
	return listed, refused && !listed
}

// zenVerdict is the Spamhaus answer about the probe's IP, with the canary the guard needs: a
// definite not-listed, a definite listed, or can't tell (the resolver refused or stayed silent).
func (s *EmailValidationService) zenVerdict(ctx context.Context, ip string) domain.DNSBLVerdict {
	for _, verdict := range s.blocklists(ctx, ip) {
		if verdict.Zone == "zen.spamhaus.org" {
			return verdict
		}
	}
	return domain.DNSBLVerdict{Zone: "zen.spamhaus.org", CantTell: true, Detail: "the list was not asked"}
}

func (s *EmailValidationService) checkBlocklist(ctx context.Context, zone, ip string) domain.DNSBLVerdict {
	verdict := domain.DNSBLVerdict{Zone: zone}
	reversed, ok := reverseIPv4(ip)
	if !ok {
		verdict.CantTell, verdict.Detail = true, "the probe IP is not an IPv4 address"
		return verdict
	}
	lookup := func(name string) ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		return s.dnsbl.LookupHost(ctx, name)
	}
	// The canary: the list's own test entry must read as listed, or this resolver's answers mean nothing.
	canary, err := lookup("2.0.0.127." + zone)
	if listed, _ := listedAnswer(canary); err != nil || !listed {
		verdict.CantTell, verdict.Detail = true, "the resolver does not answer for this list"
		return verdict
	}
	answers, err := lookup(reversed + "." + zone)
	var dnsErr *net.DNSError
	switch {
	case err == nil:
		listed, refused := listedAnswer(answers)
		if refused {
			verdict.CantTell, verdict.Detail = true, "the list refused the question"
			return verdict
		}
		verdict.Listed = &listed
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		notListed := false
		verdict.Listed = &notListed
	default:
		verdict.CantTell, verdict.Detail = true, "the lookup failed"
	}
	return verdict
}
