package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

//go:generate mockgen -destination mocks/mock_email_validation_service.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailValidationService

// EmailValidationService is what the email validation routes call.
type EmailValidationService interface {
	// TestConnection runs ONE probe of the fixed test address through the endpoint and token it is
	// given, and answers what happened. A failed test is an answer, not an error.
	TestConnection(ctx context.Context, req TestEmailValidationRequest) (*TestEmailValidationResult, error)

	// Status is the validator's status block: on, reachable, the probe IP on the block lists, the
	// day's probes against its capacity, the last error and the last test.
	Status(ctx context.Context, workspaceID string) (*EmailValidationStatus, error)
	// Check stages the addresses of "check a list": the same pipeline as an upload, nothing inserted.
	Check(ctx context.Context, req EmailValidationStageRequest) (*EmailValidationStageResult, error)
	// ListJobs is the job history, newest first, with each running job's ETA.
	ListJobs(ctx context.Context, workspaceID, kind string, limit int) ([]EmailValidationJobView, error)
	// GetJob is the small status of one job, cheap enough to poll every few seconds.
	GetJob(ctx context.Context, workspaceID, jobID string) (*EmailValidationJobStatus, error)
	// JobRows pages the rows of a job.
	JobRows(ctx context.Context, workspaceID, jobID string, afterID int64, limit int, states, results []string) ([]EmailValidationRowView, error)
	// Feed is the last 50 validations of a job that is still running.
	Feed(ctx context.Context, workspaceID, jobID string) ([]EmailValidationFeedEntry, error)
	PauseJob(ctx context.Context, workspaceID, jobID string) error
	ResumeJob(ctx context.Context, workspaceID, jobID string) error
	// CancelJob ends a job; the contacts it already inserted stay.
	CancelJob(ctx context.Context, workspaceID, jobID string) error
	// Report writes the job's CSV report and returns the file name to offer.
	Report(ctx context.Context, workspaceID, jobID string, w io.Writer) (string, error)
	// ReportOnly is Report narrowed to one outcome: only "rejected" is known (same columns, only
	// the rejected rows; the addresses left alone, as already contacts or suppressed, are not in it).
	ReportOnly(ctx context.Context, workspaceID, jobID, only string, w io.Writer) (string, error)
	// Totals is the roll-up of the last N days.
	Totals(ctx context.Context, workspaceID string, days int) (*EmailValidationTotals, error)
	// RestartMicrosoftLane starts a Microsoft lane again after it stopped itself. lane is "web" (the browser), "ms_mail"
	// (the mail server) or "" (every stopped Microsoft lane); anything else is refused. Only a workspace owner may (an API
	// key may not), with a reason of at least ten characters; who and when are kept on the stop's own record of each lane
	// started, and only checks after it count. ErrEmailValidationLaneNotStopped when the lane named is not stopped, or when
	// none is stopped and none was named.
	// RestartMicrosoftLane starts a Microsoft lane before its rest is over, of the checker server named
	// (the first when server is 0 or 1; a server that is not in the settings is refused). Who may is who
	// may today: only a workspace owner, never an API key.
	RestartMicrosoftLane(ctx context.Context, workspaceID, reason, lane string, server int) error
}

// TestEmailValidationRequest is the body of emailValidation.testConnection. The form may test
// what was just typed before saving it: every field left out falls back to the stored
// integration named by IntegrationID, so the secret never has to leave the server to be tested.
type TestEmailValidationRequest struct {
	WorkspaceID        string `json:"workspace_id"`
	IntegrationID      string `json:"integration_id,omitempty"`
	EndpointURL        string `json:"endpoint_url,omitempty"`
	AccessClientID     string `json:"access_client_id,omitempty"`
	AccessClientSecret string `json:"access_client_secret,omitempty"`
	// ServerID names the checker server the test is for (see EmailValidationServer); 0 or 1 is the first. A successful test of a server clears the
	// fault that blocked it, as it always did for the first.
	ServerID int `json:"server_id,omitempty"`
	// NewServer says the test is for a server that is not saved yet (the form of a new entry): it asks through the typed address and token ONLY
	// (endpoint_url, and access_client_id with access_client_secret), never sends a stored token, and records nothing on any server's row — no
	// last test, no fault cleared, no slot or pace of any server. It has no server_id.
	NewServer bool `json:"new_server,omitempty"`
}

// Validate checks the request is usable.
func (r *TestEmailValidationRequest) Validate() error {
	if r.ServerID < 0 {
		return fmt.Errorf("server_id must be a whole number from 1")
	}
	if strings.TrimSpace(r.WorkspaceID) == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if strings.TrimSpace(r.IntegrationID) == "" && strings.TrimSpace(r.EndpointURL) == "" {
		return fmt.Errorf("endpoint_url or integration_id is required")
	}
	if r.NewServer {
		// A server that is not saved has no id and nothing stored: everything it is asked through is typed.
		if r.ServerID != 0 {
			return fmt.Errorf("a new server has no server_id")
		}
		if err := ValidateEmailValidationEndpoint(r.EndpointURL); err != nil {
			return err
		}
		if (strings.TrimSpace(r.AccessClientID) == "") != (r.AccessClientSecret == "") {
			return fmt.Errorf("a new server needs its access client id and its access client secret together")
		}
	}
	return nil
}

// Error codes of a failed connection test, for the console to word.
const (
	EmailValidationErrorAccessRejected = "access_rejected"
	EmailValidationErrorUnreachable    = "unreachable"
	EmailValidationErrorBadEndpoint    = "bad_endpoint"
	EmailValidationErrorHTTPStatus     = "http_status"
	EmailValidationErrorBadAnswer      = "bad_answer"
	EmailValidationErrorBusy           = "busy"
	EmailValidationErrorNotConfigured  = "not_configured"
	// EmailValidationErrorSecretRequired: the endpoint address changed and the access secret was
	// left blank, so the stored secret was not sent anywhere and the caller must type it again.
	EmailValidationErrorSecretRequired = "secret_required"
	// EmailValidationErrorServerSaved: the address typed for a new server is the address of a server that is saved, so nothing was asked: that server is
	// tested where it is (its own test, which takes its place in the gate).
	EmailValidationErrorServerSaved = "server_saved"
)

// EmailValidationServerSavedMessage is what a test of a new server is answered with when the typed address is a saved server's.
const EmailValidationServerSavedMessage = "this server is saved: test it there"

// TestEmailValidationResult is what Test connection found.
type TestEmailValidationResult struct {
	// Reachable is true when the probe answered a check with a verdict.
	Reachable bool `json:"reachable"`
	// Status is the verdict for the test address: safe, risky, invalid or unknown. Empty when
	// the probe was not reached.
	Status string `json:"status,omitempty"`
	// SubReasons are the probe's sub-reasons for the verdict.
	SubReasons []string `json:"sub_reasons,omitempty"`
	// ReacherVersion is the probe's own version.
	ReacherVersion string `json:"reacher_version,omitempty"`
	// ErrorCode is one of the EmailValidationError constants when the probe was not reached.
	ErrorCode string `json:"error_code,omitempty"`
	// Error says it in plain words ("Access token rejected").
	Error string `json:"error,omitempty"`
	// HTTPStatus is the status of an answer that was not a verdict.
	HTTPStatus int `json:"http_status,omitempty"`
	// DurationMS is how long the call took.
	DurationMS int64 `json:"duration_ms"`
	// TestAddress is the fixed address that was checked.
	TestAddress string `json:"test_address"`
}

// ---- The verified (cold) upload pipeline and the "check a list" page ----------------------------

// Job kinds.
const (
	// EmailValidationJobUpload stages contacts and inserts the ones that pass.
	EmailValidationJobUpload = "upload"
	// EmailValidationJobCheck only checks: nothing is inserted.
	EmailValidationJobCheck = "check"
)

// Job states. A job that runs may still be waiting (for the validator, for a pace slot, for the
// jobs ahead of it): that is WaitingReason, derived, never stored.
const (
	EmailValidationJobRunning   = "running"
	EmailValidationJobPaused    = "paused"
	EmailValidationJobCancelled = "cancelled"
	EmailValidationJobFinished  = "finished"
)

// Row states.
const (
	// EmailValidationRowStaged: waiting for the rules stage.
	EmailValidationRowStaged = "staged"
	// EmailValidationRowWaiting: passed the rules, waiting for a probe slot.
	EmailValidationRowWaiting = "waiting"
	// EmailValidationRowRetry: the probe could not tell; waiting for its one retry.
	EmailValidationRowRetry = "retry"
	// EmailValidationRowApproved: decided pass, waiting to be inserted (uploads only).
	EmailValidationRowApproved = "approved"
	// EmailValidationRowPassed: decided pass (and inserted, for an upload).
	EmailValidationRowPassed = "passed"
	// EmailValidationRowRejected: decided reject.
	EmailValidationRowRejected = "rejected"
	// EmailValidationRowSkipped: an address left alone and counted apart from rejected: it is
	// already a contact of the workspace (reason code already_contact: not checked, not added to
	// the job's lists, not changed in any field), or it is on the suppression list (reason code
	// suppressed: refused before any check, whatever existing_contacts says).
	EmailValidationRowSkipped = "skipped"
	// EmailValidationRowCancelled: the job was cancelled before the address was decided.
	EmailValidationRowCancelled = "cancelled"
)

// Results of a pass.
const (
	EmailValidationResultSafe      = "safe"
	EmailValidationResultRisky     = "risky"
	EmailValidationResultDelivered = "delivered"
	// EmailValidationResultNotChecked: the address was inserted (an upload) without a mailbox
	// check - its provider's method is off, or its group's unknown policy adds it as not
	// checked. Its own result and reason code are both "not_checked".
	EmailValidationResultNotChecked = "not_checked"
)

// Stages that decide a row.
const (
	EmailValidationStageRules = "rules"
	EmailValidationStageProbe = "probe"
)

// The trust brake of a provider group: when at least EmailValidationBrakeMin of the group's last
// EmailValidationBrakeWindow real answers (safe, risky, or rejected as invalid) were invalid and
// they are at least EmailValidationBrakeShare of them, an "invalid" of that group is not acted on.
const (
	EmailValidationBrakeWindow = 50
	EmailValidationBrakeMin    = 5
	EmailValidationBrakeShare  = 0.4
)

// EmailValidationBrake is one provider group whose trust brake holds right now: "21 of the last 50"
// answers of the group were invalid, since the moment it began to hold.
type EmailValidationBrake struct {
	ProviderGroup string    `json:"provider_group"`
	Invalid       int       `json:"invalid"`
	Of            int       `json:"of"`
	Since         time.Time `json:"since"`
}

// EmailValidationDoubtLimit is how many times an "invalid" answer may be doubted for the group's
// brake before the row ends as in_doubt: its waits are 15 minutes doubling to 6 hours, so the
// seventh asking, about 14 hours after the first, is the one that ends it.
const EmailValidationDoubtLimit = 6

// EmailValidationUnconfirmedReason is what an in_doubt row says when Microsoft's mail server refused it and, over two tries,
// no good answer showed that the server was not refusing us.
const EmailValidationUnconfirmedReason = "Microsoft's mail server said this mailbox doesn't exist, but we couldn't confirm it"

// EmailValidationUnconfirmedAddedReason is what a row says when the same refusal, twice and never confirmed, was added
// without a check because the setting microsoft_mail_server.unconfirmed is add_unchecked.
const EmailValidationUnconfirmedAddedReason = "Microsoft's mail server said this mailbox doesn't exist, but we couldn't confirm it, so it was added without a check"

// EmailValidationInDoubtReason is what an in_doubt row says in words.
const EmailValidationInDoubtReason = "The checker said this mailbox doesn't exist, but too many of its answers did, so we couldn't confirm it"

// Reason codes of the probe stage (the rules stage's are pkg/addresscheck's).
const (
	// EmailValidationReasonInvalid: the probe says the mailbox does not exist.
	EmailValidationReasonInvalid = "invalid"
	// EmailValidationReasonUnknown: the probe could not tell, twice.
	EmailValidationReasonUnknown = "unknown"
	// EmailValidationReasonNoAnswer: the checker gave no answer about this address, twice (its
	// check timed out, the probe could not reach the mail server or its browser crashed, with the
	// checker itself proven good by the control inbox): the group's unknown policy ended it.
	EmailValidationReasonNoAnswer = "no_answer"
	// EmailValidationReasonNotChecked: the address was added without a mailbox check, and the
	// reason says why in words ("We can't check Yahoo mailboxes").
	EmailValidationReasonNotChecked = "not_checked"
	// EmailValidationReasonAcceptsAll: the provider's mail server accepts every address, so a
	// "safe" answer proves nothing; the address passed as risky.
	EmailValidationReasonAcceptsAll = "accepts_all"
	// EmailValidationReasonAlreadyContact: the address is already a contact of the workspace and
	// the upload leaves such contacts alone (existing_contacts "skip"): row state skipped.
	EmailValidationReasonAlreadyContact = "already_contact"
	// EmailValidationReasonSuppressed: the address is on the suppression list (it bounced or its
	// owner complained): refused before any mailbox check, whatever existing_contacts says.
	EmailValidationReasonSuppressed = "suppressed"
	// EmailValidationReasonNotImported: the address passed, and its contact could not be written.
	EmailValidationReasonNotImported = "not_imported"
	// EmailValidationReasonInsertFailed: the address passed, and the database refused its contact
	// (a value no column can hold) when the batch was written again row by row. The reason says
	// the code of the refusal, never a value of the contact.
	EmailValidationReasonInsertFailed = "insert_failed"
	// EmailValidationReasonInDoubt: the checker said the mailbox does not exist, but too many of
	// its answers for the provider group did (the trust brake held), and six doubts in a row, about
	// 14 hours, never settled it. Rejected, never `invalid` and never added as not checked; such a
	// row does not hold its address, so the person can be uploaded again.
	EmailValidationReasonInDoubt = "in_doubt"
	// EmailValidationReasonFullMailbox: the mailbox exists and is full. Mail to it bounces, so the
	// person is rejected (Adrian, 12 Dec 2026), and an upload also remembers the address as
	// bounced, with this word as its source, so these can be found and released later.
	EmailValidationReasonFullMailbox = "full_mailbox"
	// EmailValidationReasonInvalidContact: the row's contact fields are not valid.
	EmailValidationReasonInvalidContact = "invalid_contact"
	// EmailValidationReasonMSRegion: Microsoft's mail server gave its special answer (a temporary error
	// that says the recipients belong to multiple regions), which for a consumer mailbox of "others" is
	// read as "exists" when the setting says so and the made-up control is good and fresh. It is the
	// reason code of the passed row, so these people can be counted.
	EmailValidationReasonMSRegion = "ms_region"
	// EmailValidationReasonMSInvalidWaiting marks a waiting row of the mail-server lane whose "invalid"
	// answer is not acted on yet: Microsoft's server answers a refusal of OUR server with "invalid" and no
	// text, exactly as it answers a dead mailbox, so it is acted on only once a later good answer of the
	// lane shows that the server still answers us. EmailValidationReasonMSInvalidConfirmed marks the row
	// once one came: it is decided at once, without being asked again, through the trust guard.
	EmailValidationReasonMSInvalidWaiting   = "ms_invalid_waiting"
	EmailValidationReasonMSInvalidConfirmed = "ms_invalid_confirmed"
	// EmailValidationReasonMSInvalidOnce marks a row of the mail-server lane whose "invalid" answer was confirmed ONCE:
	// a spell of refusals shorter than five checks can't be seen, so nobody is rejected on one refusal. The row is a
	// second check (state retry) due ask_again_hours later (EmailValidationMailAskAgainAfter, 12 hours, without the setting), with its tries kept, and the fact that it
	// was refused once is this code. EmailValidationReasonMSInvalidWaitingAgain and ...ConfirmedAgain are the
	// waiting and the confirmed marker of that second round: a row with them is the second time "invalid" (and the
	// confirmed one is the only one that is rejected). A first refusal that was confirmed stays true through a stop by
	// silence or by the made-up control at hotmail.com, a pause, a start by hand and the end of a rest (a second refusal that
	// still waits for its confirmation is a second check again, with this code), unless the confirmation is younger than
	// ask_again_hours when a stop that proves a spell of refusals comes (refusals in a row, a refusal text, or a mailbox that
	// was refused as proof and the next one answered): then the code is taken back, the row stays a second check, and a
	// refusal it gets is the first again. A second confirmation that is not decided yet at such a moment is a second check again, with
	// this code. Forgotten are also the answers that wait for their confirmation, a move to another
	// lane (the browser decides there alone) and every other answer of the second check.
	EmailValidationReasonMSInvalidOnce           = "ms_invalid_once"
	EmailValidationReasonMSInvalidWaitingAgain   = "ms_invalid_waiting_again"
	EmailValidationReasonMSInvalidConfirmedAgain = "ms_invalid_confirmed_again"
)

// EmailValidationReasonTextMSInvalidOnce is what the reason of a row with ms_invalid_once says (in the rows the API lists).
const EmailValidationReasonTextMSInvalidOnce = "Microsoft said this mailbox doesn't exist; it is asked once more before anybody is left out"

// EmailValidationRecentCheck is how long a mailbox check on record answers for an upload: a person
// of the CRM whose mailbox was asked less than this ago is not asked again, and passes or is
// rejected with that answer.
const EmailValidationRecentCheck = 30 * 24 * time.Hour

// EmailValidationDetailRecentCheck is the detail of a row decided by such an answer.
const EmailValidationDetailRecentCheck = "recent_check"

// What the contact's email_check_source says about a probed address.
const EmailCheckSourceSMTPProbe = "smtp_probe"

// Waiting reasons of a running job.
const (
	EmailValidationWaitingValidatorOff         = "validator_off"
	EmailValidationWaitingValidatorUnreachable = "validator_unreachable"
	EmailValidationWaitingDailyCap             = "daily_cap"
	EmailValidationWaitingQueued               = "queued"
	EmailValidationWaitingPaused               = "paused"
	// EmailValidationWaitingCheckingRules: the free rules of the job are still running (nothing
	// waits on the validator yet).
	EmailValidationWaitingCheckingRules = "checking_rules"
	// EmailValidationWaitingMicrosoftStopped: everything still to check is Microsoft's and the
	// Microsoft lane stopped itself (too many checks without an answer); nothing about those
	// addresses is decided, and a workspace owner starts the lane again.
	EmailValidationWaitingMicrosoftStopped = "microsoft_stopped"

	// EmailValidationWaitingProviderPaused: everything still to check belongs to provider groups
	// whose checks are stopped (the group's paused setting): its people wait, decided by nothing,
	// and unpausing goes on where it stopped.
	EmailValidationWaitingProviderPaused = "provider_paused"

	// EmailValidationWaitingRetry: every address still to check waits for its time (a retry, or
	// an answer the trust guard doubted); the job's next start says when.
	EmailValidationWaitingRetry = "waiting_for_retry"

	// EmailValidationWaitingProbeIPListed: zen.spamhaus.org lists the probe's IP; nothing new is asked.
	EmailValidationWaitingProbeIPListed = "probe_ip_listed"

	// EmailValidationWaitingControlInbox: the last control check failed less than five minutes ago;
	// nothing new is asked until they have passed.
	EmailValidationWaitingControlInbox = "control_inbox_failed"

	// EmailValidationWaitingPort25Stalls: every server that is on rests, or is asked once more, because its port 25 stalled (R14); nothing is
	// asked until the first of them is tried again.
	EmailValidationWaitingPort25Stalls = "port_25_stalls"
)

// EmailValidationJob is a job as stored.
type EmailValidationJob struct {
	ID          string
	Kind        string
	Name        string
	ContentHash string
	ListIDs     []string
	State       string
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	FinishedAt  *time.Time

	Total        int
	Staged       int
	Waiting      int
	Retry        int
	Approved     int
	PassedSafe   int
	PassedRisky  int
	Skipped      int
	NotChecked   int
	Rejected     int
	Cancelled    int
	AlreadyInCRM int
	// Suppressed is the addresses on the suppression list (row state skipped, reason suppressed).
	Suppressed    int
	RejectReasons map[string]int
	// KeptStricter is how many existing contacts kept a stricter protection than their row had.
	KeptStricter int
	// CheckedRecently is how many people were decided by a mailbox check already on record.
	CheckedRecently int
	// ReadyUnchecked is how many people without a check wait to join with the others (read for one job).
	ReadyUnchecked int
	// PendingGroups is the job's undecided addresses (staged, waiting, retry) per provider group.
	PendingGroups map[string]int
	// ExistingContacts is what an upload does with an address that is already a contact: "skip"
	// (default) or "update".
	ExistingContacts string
}

// EmailValidationCounts is the progress of a job, in the words the page uses.
type EmailValidationCounts struct {
	Total int `json:"total"`
	// Staged: waiting for a check (the rules or a probe slot), unknown retries not included.
	Staged int `json:"staged"`
	// Checked: decided - passed, not checked or rejected.
	Checked int `json:"checked"`
	// Passed is PassedSafe + PassedRisky + SkippedDelivered. NotChecked is NOT part of it.
	Passed int `json:"passed"`
	// PassedSafe: the probe said safe.
	PassedSafe int `json:"passed_safe"`
	// PassedRisky: passed with a caveat (catch-all domain, mailbox unconfirmed, a server that
	// accepts every address).
	PassedRisky int `json:"passed_risky"`
	// SkippedDelivered: passed without a probe because an earlier email to the address was delivered.
	SkippedDelivered int `json:"skipped_delivered"`
	// NotChecked: added without a mailbox check (their provider's method is off, or their
	// group's unknown policy adds them). Part of Inserted, never of Passed.
	NotChecked int `json:"not_checked"`
	Rejected   int `json:"rejected"`
	// UnknownRetrying: the probe could not tell once; waiting for the one retry.
	UnknownRetrying int `json:"unknown_retrying"`
	// Cancelled: left undecided by a cancelled job.
	Cancelled int `json:"cancelled"`
	// Inserted: passed and not-checked rows already written to the contacts (uploads).
	Inserted int `json:"inserted"`
	// AlreadyInCRM: addresses that were already contacts of the workspace, left alone (not
	// checked, not added to the lists, not changed). Not part of Checked or Passed.
	AlreadyInCRM int `json:"already_in_crm"`
	// Suppressed: addresses on the suppression list, refused before any check. Counted apart:
	// never inside Rejected, and never among its reasons.
	Suppressed int `json:"suppressed"`
	// Approved: decided to pass and waiting to be inserted (uploads). Neither inserted yet nor
	// still to be checked, so it has its own place in the sum below.
	Approved int `json:"approved"`
}

// Sum is every address of the job by what became of it: Inserted + Rejected + AlreadyInCRM +
// Suppressed + Cancelled + everything still waiting (Staged, UnknownRetrying and Approved). It
// equals Total at every stage of a job, and NotChecked is part of Inserted.
func (c EmailValidationCounts) Sum() int {
	return c.Inserted + c.Rejected + c.AlreadyInCRM + c.Suppressed + c.Cancelled + c.Staged + c.UnknownRetrying + c.Approved
}

// Counts reads the job's counters.
func (j *EmailValidationJob) Counts() EmailValidationCounts {
	passed := j.PassedSafe + j.PassedRisky + j.Skipped
	return EmailValidationCounts{
		Total:            j.Total,
		Staged:           j.Staged + j.Waiting,
		Checked:          passed + j.NotChecked + j.Rejected,
		Passed:           passed,
		PassedSafe:       j.PassedSafe,
		PassedRisky:      j.PassedRisky,
		SkippedDelivered: j.Skipped,
		NotChecked:       j.NotChecked,
		Rejected:         j.Rejected,
		UnknownRetrying:  j.Retry,
		Cancelled:        j.Cancelled,
		Inserted:         passed + j.NotChecked - j.Approved,
		AlreadyInCRM:     j.AlreadyInCRM,
		Suppressed:       j.Suppressed,
		Approved:         j.Approved,
	}
}

// EmailValidationETA says when the job's probes can start and finish, computed from the paces
// in force: each provider group drains at its own pace, everything over port 25 shares that
// lane's ceiling, and the daily cap and the jobs ahead (first in, first out) push it back.
type EmailValidationETA struct {
	// RowsAhead is the addresses of earlier jobs that will be probed first: those of the providers
	// this job still needs. Another provider's people hold nobody here.
	RowsAhead int `json:"rows_ahead"`
	// SecondsPerProbe is the gap the port-25 lane's ceiling imposes between two starts.
	SecondsPerProbe int `json:"seconds_per_probe"`
	// PacePerGroup is the checks a minute per provider group (0: the group is not asked). A group
	// asked less than once a minute shows 1 here and its real pace in SecondsBetweenChecks.
	PacePerGroup map[string]int `json:"pace_per_group"`
	// SecondsBetweenChecks holds the groups asked less than once a minute, with the seconds
	// between two of their checks; empty when there is none.
	SecondsBetweenChecks map[string]int `json:"seconds_between_checks"`
	// PendingByGroup is this job's own undecided addresses that need a mailbox check, per group (the
	// rows ahead not included; the groups whose method is off are in NoCheck instead).
	PendingByGroup map[string]int `json:"pending_by_group"`
	// MicrosoftByLane is this job's undecided Microsoft people per lane they are asked in ({"web": n, "ms_mail": m}): the
	// first days hotmail.com may go by the mail server and every other Microsoft domain by the browser, each lane at its
	// own pace and with its own stop, so the Microsoft group's time is the later of the two. Absent when the job has no
	// undecided Microsoft person (the same people as PendingByGroup's "microsoft").
	MicrosoftByLane map[string]int `json:"microsoft_by_lane,omitempty"`
	// MicrosoftLanes is the same lanes with their own pace and end, a key for each lane that has undecided Microsoft
	// people of the job (also when only one is in use; "port25" is a lane too). Absent when Microsoft is paused, its
	// method is off or the job has no undecided Microsoft person.
	MicrosoftLanes map[string]EmailValidationLaneETA `json:"microsoft_lanes,omitempty"`
	// NoCheck is the job's undecided addresses that need no mailbox check (their provider's method
	// is off: they are added as not checked), left out of every number here.
	NoCheck int `json:"no_check"`
	// PausedByGroup is the job's undecided addresses per provider group whose checks are stopped
	// (the group's paused setting): they wait, decided by nothing, so they are left out of every
	// time here and FinishAt stays absent while any of them waits.
	PausedByGroup map[string]int `json:"paused_by_group"`
	// Groups is the ETA of each provider group on its own, since each has its own pace.
	Groups map[string]EmailValidationGroupETA `json:"groups"`
	// NextStartAt is when the job's next probe can start; empty when nothing is waiting for one
	// or the validator cannot run.
	NextStartAt *time.Time `json:"next_start_at,omitempty"`
	// FinishAt is when the last probe of the job is expected to start.
	FinishAt *time.Time `json:"finish_at,omitempty"`
	// CapResetsAt is the next 00:00 UTC, when the daily count starts again.
	CapResetsAt *time.Time `json:"cap_resets_at,omitempty"`
}

// EmailValidationGroupETA is one provider group's part of a job's ETA.
type EmailValidationGroupETA struct {
	// Pending is the group's addresses of the job still to be asked.
	Pending int `json:"pending"`
	// PacePerMinute is the group's pace in force.
	PacePerMinute int `json:"pace_per_minute"`
	// FinishAt is when the group's last address is expected to start; absent while the validator is down.
	FinishAt *time.Time `json:"finish_at,omitempty"`
}

// EmailValidationLaneETA is one of Microsoft's ways of asking, in a job's ETA.
type EmailValidationLaneETA struct {
	// Pending is the job's undecided Microsoft people asked in this lane.
	Pending int `json:"pending"`
	// PacePerMinute is the lane's pace in force: the mail server's checks per minute, for the others the group's pace
	// (1 for a lane asked less than once a minute).
	PacePerMinute int `json:"pace_per_minute"`
	// SecondsBetweenChecks is the seconds between two checks of a lane asked less than once a minute; absent otherwise.
	SecondsBetweenChecks int `json:"seconds_between_checks,omitempty"`
	// FinishAt is when the lane's people of the job are expected to have started, at the lane's own pace and behind its
	// share of the people of earlier jobs; absent while the lane is stopped or nothing is asked (validator down).
	FinishAt *time.Time `json:"finish_at,omitempty"`
}

// EmailValidationJobView is a job as the API serves it.
type EmailValidationJobView struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	ContentHash string   `json:"content_hash,omitempty"`
	ListIDs     []string `json:"list_ids"`
	// ExistingContacts is skip or update (uploads).
	ExistingContacts string `json:"existing_contacts,omitempty"`
	State            string `json:"state"`
	// WaitingReason is set while a running job is not progressing: the validator is off or
	// unreachable, the daily cap is reached, or it is queued behind an earlier job.
	WaitingReason string                `json:"waiting_reason,omitempty"`
	CreatedBy     string                `json:"created_by,omitempty"`
	CreatedAt     time.Time             `json:"created_at"`
	FinishedAt    *time.Time            `json:"finished_at,omitempty"`
	Counts        EmailValidationCounts `json:"counts"`
	// Rejects counts the rejected addresses by reason code.
	Rejects map[string]int `json:"rejects"`
	// KeptStricter is how many people already in the CRM kept a stricter protection (self-excluded,
	// account disabled, no marketing) than the file carried. They are inserted like the others.
	KeptStricter int `json:"kept_stricter"`
	// CheckedRecently is how many people already in the CRM were not asked again, because their
	// mailbox was checked less than 30 days ago: they passed or were rejected with that answer, and
	// are counted there too.
	CheckedRecently int `json:"checked_recently"`
	// ReadyUnchecked is how many people without a mailbox check are ready and join the lists with the
	// checked ones. They are in counts.approved and counts.not_checked, not yet in counts.inserted. Only
	// emailValidation.job says it.
	ReadyUnchecked int                 `json:"ready_unchecked,omitempty"`
	ETA            *EmailValidationETA `json:"eta,omitempty"`
}

// EmailValidationValidatorSummary is the part of the validator's status a job poll carries.
type EmailValidationValidatorSummary struct {
	// Configured: the workspace has an email validation integration.
	Configured bool `json:"configured"`
	// On: the integration is enabled.
	On bool `json:"on"`
	// Reachable is the cached answer of the reachability call; absent when it was never asked.
	Reachable *bool      `json:"reachable,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// LastError is the last failure of a probe or of the reachability call, in words, with no address.
	LastError string `json:"last_error,omitempty"`
	// Blocked says the worker stopped asking on purpose and why (an answer came back by a
	// method that was not chosen): only a person's successful Test connection clears it.
	Blocked string `json:"blocked,omitempty"`
	// Hold says why nothing new is asked right now though the validator is on: probe_ip_listed
	// (zen.spamhaus.org lists the probe's IP) or control_inbox_failed (the last control check
	// failed). HoldUntil is when the control inbox is tried again.
	Hold      string     `json:"hold,omitempty"`
	HoldUntil *time.Time `json:"hold_until,omitempty"`
	// MicrosoftLane is the brake of the Microsoft (web) lane; absent while it never stopped.
	MicrosoftLane *EmailValidationLaneStop `json:"microsoft_lane,omitempty"`
	// MicrosoftMailLane is the same for the mail-server lane of Microsoft (setting microsoft_mail_server),
	// counted apart; absent while that way is not in use and never stopped.
	MicrosoftMailLane *EmailValidationLaneStop `json:"microsoft_mail_lane,omitempty"`
	// SpecialAnswer says whether Microsoft's special answer can be trusted to mean "exists": ok, or distrusted since
	// the made-up control got it. Absent while the special answer is not read and never was distrusted.
	SpecialAnswer *EmailValidationSpecialAnswer `json:"special_answer,omitempty"`
	// HotmailAnswer says when a "safe" at hotmail.com, hotmail.fr and hotmail.nl is read as at a server that accepts every address
	// because the made-up control at hotmail.com stays bad after a rest; absent otherwise.
	HotmailAnswer *EmailValidationHotmailAnswer `json:"hotmail_answer,omitempty"`
	// Brakes is one entry per provider group whose trust brake holds right now; empty when none.
	Brakes []EmailValidationBrake `json:"brakes"`
	// LastTest is the last Test connection.
	LastTest *EmailValidationLastTest `json:"last_test,omitempty"`
	// ProbesToday counts the probes started today (the workspace's day) against DailyCapacity.
	ProbesToday   int `json:"probes_today"`
	DailyCapacity int `json:"daily_capacity"`
	// DailyCap is the integration's cap of probes a day, beside ProbesToday; null when the
	// integration has none.
	DailyCap *int `json:"daily_cap"`
	// PacePerMinute is the checks a minute in all: MailLanePerMinuteOf, the starts a minute of the
	// port-25 slot.
	PacePerMinute int `json:"pace_per_minute"`
}

// EmailValidationLastTest is the outcome of the last Test connection.
type EmailValidationLastTest struct {
	At     time.Time `json:"at"`
	OK     bool      `json:"ok"`
	Status string    `json:"status,omitempty"`
	Error  string    `json:"error,omitempty"`
}

// EmailValidationJobStatus is what the page polls every few seconds for one job: small, and read
// from counters, never from a count over rows.
type EmailValidationJobStatus struct {
	Job       EmailValidationJobView          `json:"job"`
	Validator EmailValidationValidatorSummary `json:"validator"`
}

// EmailValidationRowView is one address of a job as the API serves it (only through the
// authenticated routes: addresses are in no log).
type EmailValidationRowView struct {
	ID         int64  `json:"id"`
	Row        int    `json:"row"`
	Email      string `json:"email"`
	State      string `json:"state"`
	Outcome    string `json:"outcome"`
	Result     string `json:"result,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
	Stage      string `json:"stage,omitempty"`
	// ProviderGroup is the address's provider group (gmail, apple, microsoft, yahoo, other).
	ProviderGroup string     `json:"provider_group,omitempty"`
	Attempts      int        `json:"attempts,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
	// AskedAgainAt is when a row in state retry is asked again (its retry_at): the second check of a person whose first "invalid" answer was
	// confirmed (reason code ms_invalid_once) is due then.
	AskedAgainAt *time.Time `json:"asked_again_at,omitempty"`
	// Asked is how often this person was asked, per checker server (e.g. {"1":2,"2":1}): counted with every answer or silence that was about
	// this person and written with the decision. A server that is down never uses up a person's try and counts nowhere (R13).
	Asked map[string]int `json:"asked,omitempty"`
}

// EmailValidationOutcomeOfKind is the outcome word of a row of a job of the given kind. In a job of
// kind check an address of a provider the checker does not ask is "not checked" (nothing is added
// anywhere); in an upload it stays "added, not checked".
func EmailValidationOutcomeOfKind(kind, state, result, reasonCode string) string {
	word := EmailValidationOutcomeOf(state, result, reasonCode)
	if kind == EmailValidationJobCheck && word == "added, not checked" {
		return "not checked"
	}
	return word
}

// OutcomeOf is the outcome word of a row in the report and the feed: passed, rejected, or
// pending / cancelled while it is undecided; a row added without a check is "added, not checked".
func EmailValidationOutcomeOf(state, result, reasonCode string) string {
	if (state == EmailValidationRowPassed || state == EmailValidationRowApproved) && result == EmailValidationResultNotChecked {
		return "added, not checked"
	}
	switch state {
	case EmailValidationRowPassed, EmailValidationRowApproved:
		return "passed"
	case EmailValidationRowRejected:
		return "rejected"
	case EmailValidationRowSkipped:
		// Each of the two kinds of skipped row has its own outcome word.
		if reasonCode == EmailValidationReasonSuppressed {
			return "suppressed"
		}
		return "already in CRM"
	case EmailValidationRowCancelled:
		return "cancelled"
	default:
		return "pending"
	}
}

// EmailValidationStageRequest stages the addresses of an upload (Contacts) or a check (Emails).
type EmailValidationStageRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name,omitempty"`
	// ListIDs are the lists the contacts that pass are subscribed to (uploads).
	ListIDs  []string        `json:"list_ids,omitempty"`
	Contacts json.RawMessage `json:"contacts,omitempty"`
	Emails   []string        `json:"emails,omitempty"`
	// CSV is an alternative to Emails for a check: the text of a pasted or uploaded file, one
	// address per line or the first column of a CSV.
	CSV string `json:"csv,omitempty"`
	// ImportAllAnyway stages addresses that are already in an earlier upload too.
	ImportAllAnyway bool `json:"import_all_anyway,omitempty"`
	// DryRun answers the new / already-in-a-job split and stages nothing.
	DryRun bool `json:"dry_run,omitempty"`
	// JobID appends to an upload that is still running (a file sent in several requests).
	JobID string `json:"job_id,omitempty"`
	// ContentHash is the hash of the whole file when it is sent in several requests; absent,
	// the hash of this request's rows is used.
	ContentHash string `json:"content_hash,omitempty"`
	// RowOffset is how many lines of the file come before this part (a file sent in several
	// requests, in any order): the rows are worked in the file's order, so a part that names
	// its offset keeps its place. Absent, a part of a running job continues after the lines
	// the job already holds, and the first part starts at line 1.
	RowOffset *int `json:"row_offset,omitempty"`
	// ExistingContacts is "skip" (the default for an upload: an address that is already a
	// contact of the workspace is not checked, not added to the lists and not changed, and is
	// counted on its own) or "update" (it is checked and upserted into the lists).
	ExistingContacts string `json:"existing_contacts,omitempty"`
}

// EmailValidationJobRef names a job in an answer.
type EmailValidationJobRef struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// EmailValidationStageResult is the answer of a stage or check, a dry run included.
type EmailValidationStageResult struct {
	DryRun bool   `json:"dry_run"`
	JobID  string `json:"job_id,omitempty"`
	// ContentHash is the sha256 of the sorted, normalised addresses of the request.
	ContentHash string `json:"content_hash"`
	// TotalRows is the rows of the request that carry an address.
	TotalRows int `json:"total_rows"`
	// NewRows are staged (or would be).
	NewRows int `json:"new_rows"`
	// AlreadyInJob are skipped because an earlier upload holds them.
	AlreadyInJob int `json:"already_in_job"`
	// AlreadyInCRM are skipped because they are already contacts of the workspace (existing_contacts
	// "skip"): not checked, not added, not changed.
	AlreadyInCRM int `json:"already_in_crm"`
	// Suppressed are refused because they are on the suppression list.
	Suppressed int `json:"suppressed"`
	// DuplicatesInFile are the repeats of an address inside the request.
	DuplicatesInFile int `json:"duplicates_in_file"`
	// Unusable are staged as rejected at once: no usable address or contact fields.
	Unusable int `json:"unusable"`
	// SameFileJob is the earlier upload with the same content hash.
	SameFileJob *EmailValidationJobRef  `json:"same_file_job,omitempty"`
	Job         *EmailValidationJobView `json:"job,omitempty"`
}

// EmailValidationFeedEntry is one of the latest validations of a running job.
type EmailValidationFeedEntry = EmailValidationRowView

// EmailValidationTotals are the day-by-day roll-up of the last N days.
type EmailValidationTotals struct {
	Days int `json:"days"`
	// Passed is PassedSafe + PassedRisky + SkippedDelivered (NotChecked is not part of it).
	Passed           int `json:"passed"`
	PassedSafe       int `json:"passed_safe"`
	PassedRisky      int `json:"passed_risky"`
	SkippedDelivered int `json:"skipped_delivered"`
	NotChecked       int `json:"not_checked"`
	// AlreadyInCRM counts the addresses left alone because they were contacts already.
	AlreadyInCRM int `json:"already_in_crm"`
	// Suppressed counts the addresses refused because they are on the suppression list; they are
	// not part of Rejected, nor of its reasons.
	Suppressed int `json:"suppressed"`
	Rejected   int `json:"rejected"`
	// RejectsByReason maps a reason code to its count.
	RejectsByReason map[string]int `json:"rejects_by_reason"`
	// ByDay is one entry per day with anything checked, newest first.
	ByDay []EmailValidationDayTotals `json:"by_day"`
}

// EmailValidationDayTotals is one day of the roll-up.
type EmailValidationDayTotals struct {
	Day              string `json:"day"`
	PassedSafe       int    `json:"passed_safe"`
	PassedRisky      int    `json:"passed_risky"`
	SkippedDelivered int    `json:"skipped_delivered"`
	NotChecked       int    `json:"not_checked"`
	AlreadyInCRM     int    `json:"already_in_crm"`
	Suppressed       int    `json:"suppressed"`
	Rejected         int    `json:"rejected"`
}

// DNSBLVerdict is one block list's answer about the probe's IP.
type DNSBLVerdict struct {
	Zone string `json:"zone"`
	// Listed is true, false, or absent when the list cannot be read from here.
	Listed *bool `json:"listed,omitempty"`
	// CantTell is set when the resolver's answer cannot be trusted: its canary entry (127.0.0.2)
	// did not answer as a listed address.
	CantTell bool   `json:"cant_tell"`
	Detail   string `json:"detail,omitempty"`
}

// EmailValidationStatus is the validator's status block: the one shared implementation behind
// the dashboard (and, later, crm-verify).
type EmailValidationStatus struct {
	Configured bool `json:"configured"`
	On         bool `json:"on"`
	// Reachable is the cached result of the reachability call through the integration.
	Reachable *bool `json:"reachable,omitempty"`
	// ReachableError says why it was not reached, with no address and no token.
	ReachableError string     `json:"reachable_error,omitempty"`
	ReacherVersion string     `json:"reacher_version,omitempty"`
	CheckedAt      *time.Time `json:"checked_at,omitempty"`
	// ProbeIP is the address the block lists were asked about.
	ProbeIP string         `json:"probe_ip,omitempty"`
	DNSBL   []DNSBLVerdict `json:"dnsbl"`
	// ProbesToday is the probes started in the workspace's day; DailyCapacity what the mail lane's
	// pace and the daily cap allow in a day.
	ProbesToday   int `json:"probes_today"`
	DailyCapacity int `json:"daily_capacity"`
	// PacePerMinute is the checks a minute in all: MailLanePerMinuteOf, the starts a minute of the
	// port-25 slot.
	PacePerMinute int `json:"pace_per_minute"`
	// DailyCap is the integration's cap of probes a day; null when it has none (as in a job's
	// validator summary).
	DailyCap    *int       `json:"daily_cap"`
	CapResetsAt *time.Time `json:"cap_resets_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	// Blocked says the worker stopped asking on purpose and why (an answer came back by a
	// method that was not chosen): only a person's successful Test connection clears it.
	Blocked       string                   `json:"blocked,omitempty"`
	LastErrorAt   *time.Time               `json:"last_error_at,omitempty"`
	LastSuccessAt *time.Time               `json:"last_success_at,omitempty"`
	LastTest      *EmailValidationLastTest `json:"last_test,omitempty"`
	// MicrosoftLane is the brake of the Microsoft (web) lane; absent while it never stopped.
	MicrosoftLane *EmailValidationLaneStop `json:"microsoft_lane,omitempty"`
	// MicrosoftMailLane is the same for the mail-server lane of Microsoft (setting microsoft_mail_server),
	// counted apart; absent while that way is not in use and never stopped.
	MicrosoftMailLane *EmailValidationLaneStop `json:"microsoft_mail_lane,omitempty"`
	// SpecialAnswer says whether Microsoft's special answer can be trusted to mean "exists": ok, or distrusted since
	// the made-up control got it. Absent while the special answer is not read and never was distrusted.
	SpecialAnswer *EmailValidationSpecialAnswer `json:"special_answer,omitempty"`
	// HotmailAnswer says when a "safe" at hotmail.com, hotmail.fr and hotmail.nl is read as at a server that accepts every address
	// because the made-up control at hotmail.com stays bad after a rest; absent otherwise.
	HotmailAnswer *EmailValidationHotmailAnswer `json:"hotmail_answer,omitempty"`
	// Brakes is one entry per provider group whose trust brake holds right now; empty when none.
	Brakes []EmailValidationBrake `json:"brakes"`
	// PausedGroups are the provider groups whose checks are stopped (the groups' paused setting):
	// their people wait, decided by nothing, whatever the group's method says.
	PausedGroups []string `json:"paused_groups"`
	// WaitingByGroup is the people of every running AND paused upload not decided yet (staged,
	// waiting, retry), per provider group, whatever the group's method or pause: the number the
	// console's warning shows. Uploads only - a check adds nobody. A staged person's group is read
	// from the domain name until the rules stage has looked up the mail server, so the number can
	// still move a little while the rules run.
	WaitingByGroup map[string]int `json:"waiting_by_group"`
	// Timezone is the workspace's, the one the daily count resets in.
	Timezone string `json:"timezone"`
	// Servers is one entry per checker server, the first one included. The fields above are what they
	// were: overall numbers where they are numbers (the probes of today over all servers, the capacity
	// and the pace of the switched-on ones together, the daily cap one number) and the first server's
	// reading where they are one server's. No secret and no endpoint path beyond the host is in an entry.
	Servers []EmailValidationServerStatus `json:"servers,omitempty"`
}

// EmailValidationServerStatus is one checker server in the status: what it is (id, name, its own
// switch, its address on the block lists), whether it can ask now and why not, its own numbers (the
// checks of today, its pace, its last success and error), its stopped lanes with their until, its
// controls, and the numbers of today per provider: the split is judged on STARTS (a server that asks
// and gets silence is not one that asks less), the answers beside them. WaitingForSecondCheck is how
// many people wait for an answer of exactly this server (a second check by it: they are given back
// when it is switched off or taken out); everybody else who waits belongs to no server.
type EmailValidationServerStatus struct {
	ID   int    `json:"id"`
	Name string `json:"name,omitempty"`
	// On is the server's own switch; the validator's own switch (enabled) is the whole validator's.
	On bool `json:"on"`
	// CanAsk says the server could ask now: it is in the settings, switched on, not blocked by a
	// fault, its address not on the block list for more than an hour, and not only failures for an
	// hour. WhyNot says why not, in words, with no address and no token.
	CanAsk bool   `json:"can_ask"`
	WhyNot string `json:"why_not,omitempty"`
	// ChecksToday is the probes this server started today, every lane together; ChecksPerMinute its own pace.
	ChecksToday     int `json:"checks_today"`
	ChecksPerMinute int `json:"checks_per_minute"`
	// NoesToday is this server's final noes of today (rejects for invalid), every provider together:
	// the per-provider numbers are in Providers. Counts only, so that bounces can be split by server later.
	NoesToday     int        `json:"noes_today"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`
	// MicrosoftLane and MicrosoftMailLane are this server's stopped lanes with their until; absent
	// while a lane is not in use and never stopped.
	MicrosoftLane     *EmailValidationLaneStop `json:"microsoft_lane,omitempty"`
	MicrosoftMailLane *EmailValidationLaneStop `json:"microsoft_mail_lane,omitempty"`
	// Controls are the two made-up controls of the mail-server way, as the status shows them.
	Controls *EmailValidationServerControls `json:"controls,omitempty"`
	// ListedAt is since when the block lists have named this server's IP (the first look of this listing); absent while they do not.
	ListedAt *time.Time `json:"listed_at,omitempty"`
	// RestingUntil is when the rest of this server ends, because its port 25 stalled (R14); absent while it does not rest. It stays (in the past)
	// until the one question asked after the rest, the control inbox, was answered safe within 12 seconds. BadTries is how many such tries in a
	// row were not good.
	RestingUntil *time.Time `json:"resting_until,omitempty"`
	BadTries     int        `json:"bad_tries,omitempty"`
	// ProbeIP is the address the block lists are asked about for this server.
	ProbeIP string `json:"probe_ip,omitempty"`
	// Providers are today's numbers per provider (the pace keys): starts, answers, noes, and the
	// servers this one waits for on that provider (R12: it leaves the provider aside while its starts
	// are 3 or more ahead of theirs — "waits for the other servers", never "the slower one").
	Providers map[string]EmailValidationServerProviderDay `json:"providers,omitempty"`
	// AvgSecondsPerCheckLastHour is the average seconds between this server's starts of the last
	// hour: a server that is only slow holds the pair at twice its own rate (the fast one waits at 3
	// ahead), and this is where that shows. Omitted when it started nothing in the hour.
	AvgSecondsPerCheckLastHour int `json:"avg_seconds_per_check_last_hour,omitempty"`
	// WaitingForSecondCheck is how many people wait for an answer of exactly this server: their check
	// is this server's and its answer waits for this server's good one. They are given back when it
	// is switched off or taken out; everybody else who waits belongs to no server.
	WaitingForSecondCheck int `json:"waiting_for_second_check"`
}

// EmailValidationServerControls are the made-up controls of the mail-server way of one server: the
// control inbox of the special answer and the one at hotmail.com.
type EmailValidationServerControls struct {
	MailControl    *EmailValidationServerControl `json:"mail_control,omitempty"`
	HotmailControl *EmailValidationServerControl `json:"hotmail_control,omitempty"`
}

// EmailValidationServerControl is one made-up control as the status shows it.
type EmailValidationServerControl struct {
	State string     `json:"state,omitempty"`
	Since *time.Time `json:"since,omitempty"`
	// Unreliable, when set, is when the control began to be read for what it is worth (its answers
	// stopped being trusted).
	UnreliableAt *time.Time `json:"unreliable_at,omitempty"`
}

// EmailValidationServerProviderDay is one provider's numbers of today for one server.
type EmailValidationServerProviderDay struct {
	// Starts is the checks this server started on the provider today: the equal split is judged on
	// starts, not answers. Answers are the checks that got an answer about the person; Noes the
	// final noes (rejects for invalid).
	Starts  int `json:"starts"`
	Answers int `json:"answers"`
	Noes    int `json:"noes,omitempty"`
	// WaitsFor are the ids of the other servers this one waits for on this provider (there may be
	// more than one): while its starts are 3 or more ahead of theirs it leaves the provider aside.
	WaitsFor []int `json:"waits_for,omitempty"`
}

// ---- Repository ---------------------------------------------------------------------------------

//go:generate mockgen -destination mocks/mock_email_validation_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailValidationRepository

// ErrEmailValidationJobNotFound is returned when a job does not exist.
var ErrEmailValidationJobNotFound = errors.New("email validation job not found")

// ErrEmailValidationLaneNotStopped is returned when the lane asked to start again is not stopped.
var ErrEmailValidationLaneNotStopped = errors.New("the Microsoft lane is not stopped")

// The Microsoft lane's brake, like the box script's (brg-crm #94) but in two windows, because
// about 1 in 5 outlook.com accounts show the checker a page it doesn't know while the other
// Microsoft domains do so about 1 in 60, and a limit on our IP hits all of them. Over the 298 real
// Microsoft checks of 12 Dec (01:44Z-05:50Z): the other domains 3 of 217 without an answer (1.4%),
// the worst 30 in a row had 1; outlook.com 13 of 81 (16%), the worst 30 had 8. Over 5,400 checks at
// 1.4% "more than 3 of 30" stops by chance in 39% of runs, "more than 5" in 1%. If outlook.com's
// rate ever nears 30%, its limit has to be looked at again.
//
//   - Window A: every Microsoft domain EXCEPT outlook.com. More than web_stop_max (default 5) of
//     its last 30 checks without an answer stops the lane.
//   - Window B: outlook.com only (the domain, by exact match, case-insensitive: outlook.com.au and
//     every other Microsoft domain, company domains on consumer Microsoft servers included, belong
//     to window A). More than web_stop_outlook_max (default 15) of its last 30 stops the WHOLE lane.
//
// A check without an answer is: the probe's browser met a page it doesn't know (or crashed), a
// timeout, or no connection to the mail server. A 429 and a checker that is down count nowhere.
// A clear refusal or a captcha is no shape of its own: the checker reports both as the same
// HeadlessError it reports for a page it doesn't know (pkg/reacher's recorded replies hold no
// other), so they are simply unanswered, in the window of their domain; a block on our IP is then
// caught through hotmail.com and the other domains of window A.
const (
	EmailValidationLaneWindow = 30
	// EmailValidationLaneWindowA and EmailValidationLaneWindowB name the two windows.
	EmailValidationLaneWindowA = "a"
	EmailValidationLaneWindowB = "b"
	// EmailValidationOutlookDomain is the one domain of window B.
	EmailValidationOutlookDomain = "outlook.com"
	// EmailValidationDefaultWebStopMax and EmailValidationDefaultWebStopOutlookMax are the limits
	// of the two windows; EmailValidationMaxWebStop is the most either may be set to (a window
	// holds 30 checks, so a limit of 30 could never be passed).
	EmailValidationDefaultWebStopMax        = 5
	EmailValidationDefaultWebStopOutlookMax = 15
	EmailValidationMaxWebStop               = 29
	// EmailValidationRestartReasonMin is the least a reason for starting the lane again may be.
	EmailValidationRestartReasonMin = 10
)

// A stopped Microsoft lane rests and then goes on by itself (Adrian, 13 Dec 2026). Nobody has
// measured which rest is enough: about six hours were not, so the first is 12 hours, and a lane that
// stops again before EmailValidationLaneProofChecks checks were made since its rest takes twice as
// long the next time, up to 48. A lane that made them, or that a workspace owner started by hand,
// begins at 12 again.
const (
	EmailValidationLaneRestHours    = 12
	EmailValidationLaneRestHoursMax = 48
	EmailValidationLaneProofChecks  = 30
	// EmailValidationLaneRetryWait is how long somebody of the Microsoft lane whose first check got no
	// answer waits for the second: long enough not to fall into the same bad spell.
	EmailValidationLaneRetryWait = 12 * time.Hour
	// EmailValidationLaneRetryAfterRest is how long after a rest the second checks begin: the first
	// checks after it are of people never asked before, and they show whether Microsoft answers again.
	// The lane's resume (and a start by hand) moves every second check that would come earlier to this
	// time, whoever left it where it is: a stop of the version before, a server that was down, a pause.
	EmailValidationLaneRetryAfterRest = 2 * time.Hour
	// EmailValidationLaneRetryProofChecks: a second check of the Microsoft lane is asked only when at
	// least this many first checks got an answer in EmailValidationLaneRetryProofWindow, or when no first
	// check is due at all. Time alone is no proof: after a pause or a long outage the second checks are
	// due while Microsoft may still be silent, and each would spend a person's last chance on it. First
	// checks that get an answer show that it answers: one without an answer proves nothing, however many
	// the stop's limit allows (15 of 30 at outlook.com). Second checks do not count as proof,
	// though they count for the stop (a silent Microsoft stops the lane on second checks too).
	EmailValidationLaneRetryProofChecks = 5
	// EmailValidationLaneRetryProofWindow is how far back those answers are counted.
	EmailValidationLaneRetryProofWindow = 2 * time.Hour
	// EmailValidationLaneRestartedBySelf is who started the lane when its rest was over.
	EmailValidationLaneRestartedBySelf = "automatic"
)

// EmailValidationNextRestHours is how long a lane with the browser lane's rests (12, 24, 48) that stops now rests.
// last is the rest before this stop, 0 when there was none or an owner started the lane by hand since; checks is how
// many were made since the lane was last started, the one that stopped it included.
func EmailValidationNextRestHours(last, checks int) int {
	return EmailValidationLaneRests{}.NextRestHours(last, checks)
}

// NextRestHours is the same for these rests: the first rest, or twice the last one up to the longest.
func (r EmailValidationLaneRests) NextRestHours(last, checks int) int {
	r = r.Normal()
	if last <= 0 || checks > EmailValidationLaneProofChecks {
		return r.FirstHours
	}
	return max(r.FirstHours, min(last*2, r.LongestHours))
}

// EmailValidationLaneWindowOf is the window an address's check of the Microsoft lane counts in.
func EmailValidationLaneWindowOf(email string) string {
	at := strings.LastIndex(email, "@")
	if at >= 0 && strings.EqualFold(strings.TrimSpace(email[at+1:]), EmailValidationOutlookDomain) {
		return EmailValidationLaneWindowB
	}
	return EmailValidationLaneWindowA
}

// EmailValidationLaneWindowCount is one window as the status shows it: checks without an answer
// among the last Of (at most 30) since the lane was last started, and the limit that stops it.
type EmailValidationLaneWindowCount struct {
	Silent int `json:"silent"`
	Of     int `json:"of"`
	Max    int `json:"max"`
}

// EmailValidationLaneLimits are the two windows' limits in force, and the rests a stop of the lane begins.
type EmailValidationLaneLimits struct {
	A, B int
	// Rests are the lane's rests; the zero value is the browser lane's (12, 48, 12).
	Rests EmailValidationLaneRests
}

// EmailValidationLaneRests are the numbers of a lane's rests, in hours: the first rest after a stop (it doubles up to
// the longest while the lane stops again before EmailValidationLaneProofChecks checks), and how long the second check
// of a person whose first got no answer waits. The zero value is the browser lane's: 12, 48 and 12.
type EmailValidationLaneRests struct {
	FirstHours, LongestHours, SecondTryHours int
}

// Normal is the rests with every zero or below-range number read as its default; the longest is never below the first.
func (r EmailValidationLaneRests) Normal() EmailValidationLaneRests {
	if r.FirstHours < 1 {
		r.FirstHours = EmailValidationLaneRestHours
	}
	if r.LongestHours < r.FirstHours {
		r.LongestHours = max(EmailValidationLaneRestHoursMax, r.FirstHours)
	}
	if r.SecondTryHours < 1 {
		r.SecondTryHours = int(EmailValidationLaneRetryWait / time.Hour)
	}
	return r
}

// SecondTry is how long the second check of a person whose first got no answer waits, at least.
func (r EmailValidationLaneRests) SecondTry() time.Duration {
	return time.Duration(r.Normal().SecondTryHours) * time.Hour
}

// EmailValidationLaneCheckResult is what recording one check of the lane came to.
type EmailValidationLaneCheckResult struct {
	// Stopped: this check stopped the lane; StoppedBy is the window that did (a or b).
	Stopped   bool
	StoppedBy string
	// RestUntil and RestHours are the rest a stop begins: the lane goes on by itself after it.
	RestUntil time.Time
	RestHours int
	// RejectedBefore is how many people were rejected as invalid in the hours before the spell of refusals that this stop proves (0 for a stop
	// that proves none): see EmailValidationMailRejectedLookBack.
	RejectedBefore int
	// RefusalPeople is how many different people the refusals in a row came from, when this stop is for them ("6 refusals from 5 people").
	RefusalPeople int
	A, B          EmailValidationLaneWindowCount
}

// EmailValidationLaneCheck is one check of the Microsoft lane: the window of its address and whether
// it was answered.
type EmailValidationLaneCheck struct {
	Window   string
	Answered bool
}

// EmailValidationLaneStopAt is the stop rule as a pure function: it walks the checks in order, keeps
// the last EmailValidationLaneWindow of each window, and answers the position (1-based) at which
// the lane stops and by which window, 0 when it never does. More than the window's limit of its
// last 30 checks without an answer stops it; either window stops the whole lane.
func EmailValidationLaneStopAt(checks []EmailValidationLaneCheck, limits EmailValidationLaneLimits) (int, string) {
	last := map[string][]bool{}
	for i, c := range checks {
		window := append(last[c.Window], c.Answered)
		if len(window) > EmailValidationLaneWindow {
			window = window[1:]
		}
		last[c.Window] = window
		silent := 0
		for _, answered := range window {
			if !answered {
				silent++
			}
		}
		limit := limits.A
		if c.Window == EmailValidationLaneWindowB {
			limit = limits.B
		}
		if silent > limit {
			return i + 1, c.Window
		}
	}
	return 0, ""
}

// EmailValidationLaneStop is the status of the Microsoft lane's brake.
type EmailValidationLaneStop struct {
	// Stopped: the lane is stopped and rests. It goes on by itself at ResumesAt, after RestHours, or
	// when a workspace owner starts it before that. Both are set only while it is stopped. A pause of
	// the group in the settings is apart from this and stays until a person ends it.
	Stopped   bool       `json:"stopped"`
	ResumesAt *time.Time `json:"resumes_at,omitempty"`
	RestHours int        `json:"rest_hours,omitempty"`
	// Since is when it stopped; Silent of Of the count it stopped with ("6 of the last 25").
	Since  *time.Time `json:"since,omitempty"`
	Silent int        `json:"silent,omitempty"`
	Of     int        `json:"of,omitempty"`
	// Text says the count in words, "6 of the last 25 checks got no answer".
	Text string `json:"text,omitempty"`
	// WindowA is the Microsoft domains except outlook.com, WindowB outlook.com: each with its count
	// since the lane was last started and the limit that stops it. StoppedBy is the window that
	// stopped the lane (window_a or window_b), set while it is stopped.
	WindowA   *EmailValidationLaneWindowCount `json:"window_a,omitempty"`
	WindowB   *EmailValidationLaneWindowCount `json:"window_b,omitempty"`
	StoppedBy string                          `json:"stopped_by,omitempty"`
	// SecondTries is how many people were asked a second time after a check without an answer, and how
	// many of them got one then. They are not part of the windows.
	SecondTries *EmailValidationLaneSecondTries `json:"second_tries,omitempty"`
	// RestartedAt, RestartedBy and RestartReason are the last time it was started again: by a workspace
	// owner, or by itself after its rest ("automatic").
	RestartedAt   *time.Time `json:"restarted_at,omitempty"`
	RestartedBy   string     `json:"restarted_by,omitempty"`
	RestartReason string     `json:"restart_reason,omitempty"`
	// RejectedBefore is how many people were rejected as invalid, every one of them on a second confirmation, in the 12 hours before the last
	// spell of refusals was proven (mail-server lane only; omitted at 0, and 0 after a stop of another kind). Their refusals may have been the
	// spell's: somebody looks at them. No address is in the status.
	RejectedBefore int `json:"rejected_before,omitempty"`
	// RefusalPeople is how many different people the refusals in a row came from, when the lane stopped for refusals ("6 refusals from 5
	// people"): a spell that kept asking the same few is not read as a wide one. Omitted at 0.
	RefusalPeople int `json:"refusal_people,omitempty"`
}

// The state of Microsoft's special answer as the status shows it.
const (
	EmailValidationSpecialAnswerOK         = "ok"
	EmailValidationSpecialAnswerDistrusted = "distrusted"
	// EmailValidationSpecialAnswerUnconfirmed: the made-up control did not get good again after the lane rested for it, so the
	// special answer is read as an unknown, as when the setting is off, until a control is good.
	EmailValidationSpecialAnswerUnconfirmed = "unconfirmed"
)

// EmailValidationSpecialAnswer is whether Microsoft's special answer is trusted: State is ok or distrusted, and Since
// when the made-up control last said so.
type EmailValidationSpecialAnswer struct {
	State string     `json:"state"`
	Since *time.Time `json:"since,omitempty"`
	// Text says why it is distrusted and what an owner does about it; absent while it is trusted.
	Text string `json:"text,omitempty"`
}

// The words the status gives for a distrusted special answer (EmailValidationSpecialAnswer.Text).
const (
	EmailValidationSpecialAnswerTextDistrusted = "The made-up control got Microsoft's special answer, so that answer says nothing about a mailbox. An owner switches special_answer_exists off and on again to read it again."
)

// The words the status gives for a special answer that is read as unknown because its control stays bad after a rest, and for
// the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl that are read as accepts-all for the same reason.
const (
	EmailValidationSpecialAnswerTextUnconfirmed = "The made-up control at outlook.com got no good answer again after the lane's rest, so Microsoft's special answer is read as an unknown, as when special_answer_exists is off: the person's try is used and the group's unknown policy ends it. The control is asked again when this has run out (50 checks of the lane or 12 hours); a good one ends it at once, and so does a pause or a start by hand."
	EmailValidationHotmailTextUnconfirmed       = "A made-up address at hotmail.com was taken three times in a row, or got no good answer as often as stopped the lane, again after the lane's rest, so Microsoft accepts every address there: a safe at hotmail.com, hotmail.fr or hotmail.nl is read as at any server that accepts every address (passed as risky, accepts_all). It confirms nobody's refusal, starts no count over and proves nothing. The control is asked again when this has run out (50 checks of the lane or 12 hours); a good one ends it at once, and so does a pause or a start by hand."
)

// EmailValidationHotmailTextUnconfirmedWith is the status text of that reading with how many people were passed by it today: at most
// EmailValidationAcceptsAllPerDay a day are, and the lane rests when one more would be.
func EmailValidationHotmailTextUnconfirmedWith(passedToday int) string {
	return EmailValidationHotmailTextUnconfirmed + " " + strconv.Itoa(passedToday) + " of the " + strconv.Itoa(EmailValidationAcceptsAllPerDay) +
		" people a day that this reading passes have been passed today; a person beyond that is not decided, and the lane rests as the first time."
}

// EmailValidationHotmailAnswer is how the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl are read when their made-up control
// stays bad: State is unconfirmed, Since when they began to be read so. It is absent while they are believed or wait for the control.
type EmailValidationHotmailAnswer struct {
	State string     `json:"state"`
	Since *time.Time `json:"since,omitempty"`
	Text  string     `json:"text,omitempty"`
}

// EmailValidationLaneSecondTries counts the second checks of the Microsoft lane.
type EmailValidationLaneSecondTries struct {
	Asked    int `json:"asked"`
	Answered int `json:"answered"`
}

// ErrEmailValidationJobState is returned when a job is not in a state the action applies to.
var ErrEmailValidationJobState = errors.New("email validation job is not in a state this applies to")

// EmailValidationNewRow is an address to stage.
type EmailValidationNewRow struct {
	RowNumber int
	Email     string
	// Contact is the whole import row (uploads), kept until the contact is inserted.
	Contact json.RawMessage
	// Rejected, when set, stages the row as rejected at once with this reason (an address or a
	// contact that cannot be used).
	RejectedCode   string
	RejectedReason string
	// SkippedCode, when set, stages the row as skipped at once (an address that is already a
	// contact): nothing is checked, and the contact is not kept.
	SkippedCode   string
	SkippedReason string
	// ProviderGroup is the group the address's domain NAME tells (the MX answer refines it later).
	ProviderGroup string
	CheckedAt     time.Time
	// Day is the UTC day (YYYY-MM-DD) the rows staged as decided are rolled up under.
	Day string
}

// EmailValidationClaimedRow is a row a worker claimed.
type EmailValidationClaimedRow struct {
	ID      int64
	JobID   string
	JobKind string
	ListIDs []string
	// ExistingContacts is the job's rule for an address that is already a contact.
	ExistingContacts string
	RowNumber        int
	Email            string
	Contact          json.RawMessage
	State            string
	// ProviderGroup and Lane are the address's provider group and the lane its probe runs in.
	ProviderGroup string
	Lane          string
	// Result is the pass result an approved row carries (safe, risky, delivered or not checked),
	// and ReasonCode the caveat of a risky one.
	Result     string
	ReasonCode string
	Attempts   int
	// Doubts is how many times the trust guard doubted this row's "invalid".
	Doubts     int
	Suggestion string
	// LastError is what the row's last check that decided nothing said.
	LastError string
	// CheckedAt is when the row was decided last (nil if never): the moment an approved row passed.
	CheckedAt *time.Time
	// Detail is what the row was decided on (the probe's sub-reasons, or recent_check).
	Detail string
	// Server is the checker server that gave the row's last answer (1 for a row from before there were several); FirstServer the server whose
	// refusal became the note ms_invalid_once the row carries (0: none, or a note from before: server 1).
	Server      int
	FirstServer int
	// OwedAt is when the proof of this row's timeout was marked as owed (nil: it is not): the control inbox's safe answer that is its proof must be
	// younger than that (B3).
	OwedAt *time.Time
}

// Outcomes of the insert of an approved row, other than "written".
const (
	// EmailValidationInsertFailed: the contact could not be written (Reason says why).
	EmailValidationInsertFailed = "failed"
	// EmailValidationInsertRefused: the database refused this one contact when the batch was
	// written again row by row (Reason names the refusal's code, never a value).
	EmailValidationInsertRefused = "refused"
	// EmailValidationInsertAlreadyContact: the address became a contact since it was staged.
	EmailValidationInsertAlreadyContact = "already_contact"
	// EmailValidationInsertSuppressed: the address is on the suppression list.
	EmailValidationInsertSuppressed = "suppressed"
	// EmailValidationInsertKeptStricter: written, and the contact kept a stricter protection than
	// the row had.
	EmailValidationInsertKeptStricter = "kept_stricter"
)

// EmailValidationInsertOutcome is what became of an approved row at its insert.
type EmailValidationInsertOutcome struct {
	Kind   string
	Reason string
}

// EmailValidationDecision is what a worker decided about a claimed row.
type EmailValidationDecision struct {
	RowID int64
	// State is the new state: waiting, retry, approved, passed or rejected. Empty leaves the row
	// as it is (a transport error: only LastError is recorded).
	State      string
	Result     string
	ReasonCode string
	Reason     string
	Detail     string
	Suggestion string
	Stage      string
	// ProviderGroup and Lane are written when the rules stage sends a row on to the probe.
	ProviderGroup string
	Lane          string
	Attempts      int
	// Doubts is the row's count of doubted "invalid" answers; RetryAt on a waiting row is the
	// time it is not asked before.
	Doubts    int
	RetryAt   *time.Time
	LastError string
	// ClearResult empties the row's result (a row that passed, then turned out to be already a contact).
	ClearResult bool
	// ClearReasonCode empties the row's reason code (a row that waited for a good answer of the mail-server
	// lane and is an ordinary waiting row again).
	ClearReasonCode bool
	CheckedAt       time.Time
	// KeptStricter marks an inserted row whose contact kept a stricter protection.
	KeptStricter bool
	// Day is the UTC day the decision is rolled up under (YYYY-MM-DD).
	Day string
	// Server, when above 0, is the checker server whose check this decision comes from: it is written to the row (rows.server). A housekeeping
	// decision (a confirmation, a release) leaves it 0 and changes nothing there. FirstServer, when above 0, is the server whose refusal made
	// the note ms_invalid_once the decision gives the row; the repository clears it whenever the row has no note.
	Server      int
	FirstServer int
	// Answered says the check this decision comes from was an answer about this person (or a documented silence of the provider): it counts in
	// the day's answers and in the row's asked (how often the person was asked, per server). A server that is down answers nothing, uses up
	// nobody's try (R13) and counts nowhere.
	Answered bool
	// Refusal, when set, is a refusal of the mail-server lane this decision notes: the streak (and the stop, when this refusal reaches the
	// limit) is written in the SAME transaction as the row's own write, so the count never runs ahead of the rows — a refusal stored by a
	// worker that died before its row was committed would make a stop out of nobody (a real case of the day-1 script, 13 Dec).
	Refusal *EmailValidationDecisionRefusal
	// OwedServer, with OwedAt, says the row is left as it is because a check of this server timed out or failed while that server's control inbox
	// could not be asked: the proof is owed (C2, C3). Only that server reads it as its own, and for a while (EmailValidationOwedHold) no other
	// server takes the person. Both are cleared by any other decision of the row.
	OwedServer int
	OwedAt     time.Time
	// StalledAt, on a decision that leaves the row as it is (no State), says the check of the row stalled (R14, G1): the row goes to the back of its line until
	// it is decided, so that one address whose check always stalls is never the first again right after a rest. Any decision with a State clears it.
	StalledAt time.Time
}

// EmailValidationDecisionRefusal is what a decision that notes a refusal of the mail-server lane carries: the limit of refusals in a row the
// settings allow and the lane's own rests, for the write that rides with the decision.
type EmailValidationDecisionRefusal struct {
	Limit int
	Rests EmailValidationLaneRests
}

// The domain scope of a move to another lane: every domain of the group, hotmail.com only, or every domain
// of the group except hotmail.com.
const (
	EmailValidationScopeAll     = ""
	EmailValidationScopeHotmail = "hotmail"
	EmailValidationScopeOthers  = "others"
)

// EmailValidationMix says how an upload's people without a mailbox check join its lists mixed in with
// the checked ones (Adrian, 12 Dec 2026): never a larger share of them than of the people who need a
// check. They stay approved, ready to join, until their turn.
type EmailValidationMix struct {
	// Off are the provider groups whose checks are off: their people are not going to be checked.
	Off []string
	// Still are the groups whose checks stand still (paused in the settings, or the stopped Microsoft
	// lane): their undecided people don't hold the others back.
	Still []string
}

// EmailValidationMixCounts is one upload as the rule reads it.
type EmailValidationMixCounts struct {
	// Decided are the people a mailbox check has decided, passed or rejected; Pending those who still
	// wait for one at a provider whose checks go on; Still those at one whose checks stand still.
	Decided, Pending, Still int
	// Unchecked are the people without a check so far, Ready those of them who have not joined yet.
	Unchecked, Ready int
}

// Allowed is how many of the ready people may join now: the share of the unchecked people who have
// joined never passes the share of the people who need a check and are decided. When nobody is left to
// check the rest join. While nobody has been checked yet and everybody who needs a check stands still,
// none joins: adding people cannot be undone, and they would be all there is on the list.
func (c EmailValidationMixCounts) Allowed() int {
	if c.Ready <= 0 {
		return 0
	}
	if c.Pending <= 0 {
		if c.Decided == 0 && c.Still > 0 {
			return 0
		}
		return c.Ready
	}
	joined := c.Unchecked - c.Ready
	allowed := c.Unchecked*c.Decided/(c.Decided+c.Pending) - joined
	return min(max(allowed, 0), c.Ready)
}

// EmailValidationGate is the pace gate's state: the shared day counter, the two lanes' leases,
// the trust guard's memory (the control inbox, the streak without an answer) and the fault that
// stops the worker until a person's Test connection clears it.
type EmailValidationGate struct {
	Day           string
	ProbesToday   int
	LastStartedAt *time.Time
	// InFlightUntil is the port-25 lane's lease; WebInFlightUntil the web lane's.
	InFlightUntil    *time.Time
	WebInFlightUntil *time.Time
	LastSuccessAt    *time.Time
	LastError        string
	LastErrorAt      *time.Time
	LastTest         *EmailValidationLastTest
	// BlockedReason, set, stops every probe until a successful Test connection clears it.
	BlockedReason string
	BlockedAt     *time.Time
	// CanaryAt/CanaryOK: when the control inbox last answered and what it said.
	CanaryAt *time.Time
	CanaryOK *bool
	// WebStopped: the Microsoft (web) lane stopped itself and stays stopped, also after a restart
	// of the server, until its rest is over (WebRestUntil) or a workspace owner starts it again; the
	// other fields are that stop's own record: when, with how many checks without an answer of how
	// many, and who started the lane again last, when and why. WebRestHours is the length of the last
	// rest, 0 after a start by hand.
	WebStopped   bool
	WebRestUntil *time.Time
	WebRestHours int
	// WebSecondAsked and WebSecondAnswered count the lane's second checks.
	WebSecondAsked    int
	WebSecondAnswered int
	WebStoppedAt      *time.Time
	WebStoppedSilent  int
	WebStoppedOf      int
	// WebStoppedWindow is the window (a or b) whose count stopped the lane; WebASilent/WebAOf and
	// WebBSilent/WebBOf are the two windows' counts since the lane was last started.
	WebStoppedWindow string
	WebASilent       int
	WebAOf           int
	WebBSilent       int
	WebBOf           int
	WebRestartedAt   *time.Time
	WebRestartedBy   string
	WebRestartReason string
	// Brakes are the provider groups whose trust brake holds right now, with the window's numbers
	// at the answer that moved it and the moment the brake began to hold, in group order.
	Brakes []EmailValidationBrake
	// CanaryWanted: a control check is owed (an answer needed the control inbox and no slot was to
	// be had), so the lane's next slot goes to it before any address.
	CanaryWanted bool
	// IPListedAt is when the worker FIRST saw the probe's IP on zen.spamhaus.org in this listing: a look that finds it still there keeps the
	// moment, a look that finds it clean clears it; nil while it is not listed.
	IPListedAt *time.Time
	// NoAnswerStreak is the probe attempts in a row that gave no answer (Build B's STREAK rule:
	// after five, the control inbox is asked before anything else is).
	NoAnswerStreak int
	// Mail is the stop of the mail-server lane of Microsoft (ms_mail): the same record as the Web*
	// fields hold for the browser lane, counted apart. MailControl is the made-up control that guards
	// Microsoft's special answer, MailInvalidStreak the "invalid" answers of that lane in a row without
	// a good answer between them, MailConfirmAskedAt when the mailbox that confirms them was last asked for.
	Mail        EmailValidationLaneState
	MailControl EmailValidationMailControl
	// HotmailControl is the made-up control of the "safe" answers at hotmail.com, hotmail.fr and hotmail.nl
	// (EmailValidationHotmailControlDomain), in a state of its own beside MailControl: its Accepted counts the answers
	// "safe" or "risky" (not refused) in a row.
	HotmailControl     EmailValidationMailControl
	MailInvalidStreak  int
	MailConfirmAskedAt *time.Time
	// MailProofCatchAll is how many answers "risky, catch-all" (or a plain "safe" at a name that proves nothing) in a row the mailbox that proves
	// the lane gave, and MailProofCatchAllAt when the last came (C13: the proof stays owed, see ProofCatchAllWaits and ProofCatchAllCount).
	MailProofCatchAll   int
	MailProofCatchAllAt *time.Time
	// RestingUntil is when the rest of this server ends (R14: its port 25 stalled; it stays set, in the past, until the try after the rest is good)
	// and RestBadTries how many tries after a rest were not good in a row.
	RestingUntil *time.Time
	RestBadTries int
	// RestRowID and RestRowTries (F4) are the person whose check began the rest, when that check was no answer about him, and his tries then; zero
	// when there is none. The first question after the rest, when port 25 answers it well, charges him that check as one try (ChargeRestRow).
	RestRowID    int64
	RestRowTries int
	// AskedHost is the address (EmailValidationEndpointKey) the server's row last asked through: an answer of a check that was asked through another one is
	// from the old address, and counts for nothing (F8, B2).
	AskedHost string
	// AcceptsAllDay (the day of the gate, YYYY-MM-DD, "" when nobody was passed so yet) and AcceptsAllPassed are how many people the
	// reading "Microsoft accepts every address at hotmail.com" passed on that day (EmailValidationAcceptsAllPerDay is the most).
	AcceptsAllDay    string
	AcceptsAllPassed int
	// MailProofRefused is the mailbox that passed before and was refused when it was asked as proof, and MailProofRefusedAt when: it is not
	// asked again as proof for EmailValidationMailProofRefusedFor if another exists. MailProofPending says that was the first refusal and the
	// next mailbox's answer is still to come: a second refusal stops the lane, an answer that is good does not confirm the people who wait.
	MailProofRefused   string
	MailProofRefusedAt *time.Time
	MailProofPending   bool
}

// LaneStopped says whether a lane of the Microsoft checks (web or ms_mail) is stopped, and the hours of its
// last rest.
func (g EmailValidationGate) LaneStopped(lane string) (bool, int) {
	switch lane {
	case EmailValidationLaneWeb:
		return g.WebStopped, g.WebRestHours
	case EmailValidationLaneMicrosoftMail:
		return g.Mail.Stopped, g.Mail.RestHours
	}
	return false, 0
}

// EmailValidationLaneHasStop says whether a lane has a stop and rests of its own (the Microsoft lanes do; the
// port-25 lane does not).
func EmailValidationLaneHasStop(lane string) bool {
	return lane == EmailValidationLaneWeb || lane == EmailValidationLaneMicrosoftMail
}

// EmailValidationLaneState is the stop of one lane of the Microsoft checks as the gate's row keeps it:
// stopped (and, once it is, since when, with how many checks without an answer of how many, and the
// window whose count did it), until when it rests and for how many hours (0 after a start by hand), the
// two windows' counts since the lane was last started, who started it again last, when and why, the
// second checks it made and answered, and the words of the reason it stopped when it was not a count.
type EmailValidationLaneState struct {
	Stopped        bool
	StoppedAt      *time.Time
	StoppedSilent  int
	StoppedOf      int
	StoppedWindow  string
	ASilent, AOf   int
	BSilent, BOf   int
	RestUntil      *time.Time
	RestHours      int
	RestartedAt    *time.Time
	RestartedBy    string
	RestartReason  string
	SecondAsked    int
	SecondAnswered int
	StopReason     string
	// RejectedBefore is how many people housekeeping had rejected as invalid in the EmailValidationMailRejectedLookBack before the last spell of
	// refusals was proven (the mail-server lane only); 0 after a stop of another kind.
	RejectedBefore int
	// RefusalPeople is how many different people the refusals in a row came from, at the stop for them (the mail-server lane only): set while it
	// rests, cleared when the lane goes on again.
	RefusalPeople int
}

// The state of the made-up control (EmailValidationMailControl.State).
const (
	// EmailValidationControlGood: the control was asked and did not get the special answer.
	EmailValidationControlGood = "good"
	// EmailValidationControlDistrusted: the control got the special answer, so that answer says nothing
	// about a mailbox until an owner switches special_answer_exists off and on again.
	EmailValidationControlDistrusted = "distrusted"
	// EmailValidationMailControlEvery is how many checks of the mail lane a good control stays fresh for.
	EmailValidationMailControlEvery = 50
	// EmailValidationMailControlMaxAge is how long a good control stays fresh whatever the number of checks: a lane that
	// made few checks for a long time still asks it again before the special answer is read.
	EmailValidationMailControlMaxAge = 12 * time.Hour
)

// EmailValidationMailControl is the state of the made-up control: when it was asked, its verdict ("",
// good or distrusted), since when that verdict stands, how many checks of the lane were made since it
// was asked (nil: not fresh, a rest, a pause or a restart by hand, or never asked) and whether it is owed.
type EmailValidationMailControl struct {
	At          *time.Time
	State       string
	Since       *time.Time
	ChecksSince *int
	Wanted      bool
	// Accepted is, for the control of hotmail.com only, how many made-up addresses in a row were not refused ("safe" or "risky").
	Accepted int
	// Rested says the lane rested for this control (three made-up addresses at hotmail.com in a row accepted, or the silent or
	// "risky" answers of the one at outlook.com that made the lane stop) and the control was not good since: when it fails
	// again it does not stop the lane a second time, the answers that need it are read for what they are worth (Unreliable).
	Rested bool
	// Failed is, for the control of outlook.com only, its silent or "risky" answers since the lane's last rest while Rested: they
	// count instead of the lane's window, and as many as made the lane stop before begin the state of Unreliable.
	Failed int
	// UnreliableAt and UnreliableChecks are when the answers that need the control began to be read for what they are worth, and
	// how many checks of the lane were made since (nil: it ran out, or a stop or a rest made the control be asked again).
	UnreliableAt     *time.Time
	UnreliableChecks *int
}

// Unreliable says the control failed again after a rest without having been good in between, and the answers that need it
// are read for what they are worth: a "safe" at hotmail.com, hotmail.fr and hotmail.nl as at a server that accepts every
// address, the special answer as an unknown. It holds for as long as a good control would (Fresh): the setting's
// control_every checks (50 without one) and EmailValidationMailControlMaxAge; then the control is asked again.
func (c EmailValidationMailControl) Unreliable(settings *EmailValidationSettings, now time.Time) bool {
	return c.UnreliableChecks != nil && *c.UnreliableChecks < settings.MailControlEveryOf() &&
		c.UnreliableAt != nil && now.Sub(*c.UnreliableAt) < EmailValidationMailControlMaxAge
}

// Fresh says the control is good, was asked less than the setting's control_every checks ago (50 without one) AND is
// younger than EmailValidationMailControlMaxAge at now (a control with no time is not fresh). The control at hotmail.com
// follows the same rule and the same setting.
func (c EmailValidationMailControl) Fresh(settings *EmailValidationSettings, now time.Time) bool {
	return c.State == EmailValidationControlGood && c.ChecksSince != nil && *c.ChecksSince < settings.MailControlEveryOf() &&
		c.At != nil && now.Sub(*c.At) < EmailValidationMailControlMaxAge
}

// Distrusted says the special answer is not to be read: the control got it and an owner has not switched
// the setting off and on since (settings' SpecialAnswerOnSince later than the distrust).
func (c EmailValidationMailControl) Distrusted(settings *EmailValidationSettings) bool {
	if c.State != EmailValidationControlDistrusted {
		return false
	}
	if on := settings.SpecialAnswerOnSince(); on != nil && c.Since != nil && on.After(*c.Since) {
		return false
	}
	return true
}

// EmailValidationLaneCeiling is how many starts a minute the port-25 slot allows for a LanePace: 1 to 16 as given,
// anything else (0, a negative, more than the most a save takes) is 4.
func EmailValidationLaneCeiling(pace int) int {
	if pace < EmailValidationMinMailLanePerMinute || pace > EmailValidationMaxMailLanePerMinute {
		return EmailValidationPort25LanePerMinute
	}
	return pace
}

// EmailValidationSlotRequest asks for the next probe slot of one lane.
type EmailValidationSlotRequest struct {
	Now time.Time
	// Lane is the lane the probe runs in (port25 or web); the group's own pace and the lane's
	// shared ceiling both apply on top of it.
	Lane string
	// LanePace is how many starts the port-25 slot allows in a minute, all providers and the control inbox together
	// (the setting mail_lane_per_minute). 0, and anything out of 1 to EmailValidationMaxMailLanePerMinute, is
	// EmailValidationPort25LanePerMinute (4): never "no limit", never more than a save takes.
	LanePace int
	// Group is the address's provider group, for its own pace.
	Group string
	// GroupPace is how many checks of the group may start in its window; 0 means the group may not ask.
	GroupPace int
	// GroupWindow is the rolling window GroupPace counts in; zero means a minute.
	GroupWindow time.Duration
	// Lease is how long the probe in flight holds its lane: its timeout plus a margin. A worker
	// that dies mid-probe frees the lane when the lease runs out.
	Lease time.Duration
	// Day is the UTC day; the count restarts when it changes.
	Day string
	// DailyCap is the most probes started in a day; zero means only the paces limit.
	DailyCap int
	// DontCount leaves the day's count alone (the control inbox's own check: paced, not counted).
	DontCount bool
	// Person says the start is a person's check of the worker: it never uses the gate's burst (EmailValidationBucketAllows). Every other start keeps the limit
	// it always had (EmailValidationBucketAllowsControl).
	Person bool
	// Borrow lets the start use the gate's burst up to the gate's own limit (EmailValidationBucketAllowsAtTheGate): the control inbox asked after a person's
	// "invalid". The burst is always free for it, and it pays it back by itself, the next person waiting until the bucket has drained.
	Borrow bool
	Token  string
}

// EmailValidationSlot is the answer to a slot request.
type EmailValidationSlot struct {
	Acquired bool
	// Previous is the gate before this slot took it.
	Previous EmailValidationGate
	// Current is the gate after the attempt.
	Current EmailValidationGate
}

// EmailValidationRepository stores the verified upload pipeline.
// EmailValidationServerFact is what one checker server's row of the gate says, for the rules that depend on whether a server can ask.
type EmailValidationServerFact struct {
	Server  int
	Blocked bool
	// IPListedAt is when the block lists FIRST named the server's address in this listing (it stays until a look finds the address clean), and
	// FailingSince when its failures began: the first failure after the last success (nil while it has none). Both are "since" moments: a look
	// or a failure that comes later never moves them, or "for more than an hour" would never be reached by a worker that looks every few seconds.
	IPListedAt, FailingSince                  *time.Time
	LastSuccessAt, LastErrorAt, LastStartedAt *time.Time
	// RestingUntil is when the rest of a server whose port 25 stalled ends (R14): set from the second stall until a try after the rest is good,
	// so it stays set (in the past) while the try is still to be made. RestBadTries is how many tries after a rest were not good in a row.
	RestingUntil            *time.Time
	RestBadTries            int
	MailStopped, WebStopped bool
	// DownUntil is the end of the wait of a server that was found down (R13, G4): its next question waits until then. Set by HoldServer, never cleared (it
	// is simply in the past once the wait is over).
	DownUntil *time.Time
	// Day and ProbesToday are the row's own count of the day (the day it counts, and how many probes it
	// started then); LastError its last error's text (no address, no token).
	Day         string
	ProbesToday int
	LastError   string
}

// EmailValidationServerDayCount is one provider's numbers of one day for one server (see the status).
type EmailValidationServerDayCount struct {
	Starts, Answers, Noes int
}

type EmailValidationRepository interface {
	// ForServer is the repository bound to checker server n: every statement on the gate is for that server's row, its pace starts and its lane
	// checks, and the statements on rows follow the rules of several servers (see the repository). n of 1 or less is the server there always was.
	ForServer(n int) EmailValidationRepository
	// WithPeers says, for the repository it returns, that another server can ask right now: a stop, a resume and a start by hand then do not
	// move the second checks.
	WithPeers(othersCanAsk bool) EmailValidationRepository
	// WithAbleServers says, for the repository it returns, which servers can ask right now (in the settings, on, not blocked, not at rest, not stranded):
	// the person whose timeout a server is owed the proof of (owed_server) is left to that server for EmailValidationOwedHold only while it is one of
	// them. When it can not ask any more any other server takes the person at once (B10). A repository never told is one that leaves the person
	// to its server for the whole hold.
	WithAbleServers(ids []int) EmailValidationRepository
	// WithAskedHost says, for the repository it returns, that what it writes is what a check ASKED THROUGH THIS ADDRESS (scheme, host and port, see
	// EmailValidationEndpointKey) learned. Another address is another sender: when another process has seen the server's new address and forgotten
	// what the row learned (ForgetAddress), an answer of a check that was in flight at the old address counts for nothing on the row. So a refusal
	// carried by a decision writes no wait, no count and no confirmation (the row stays as it was, no try used), and ConfirmMailInvalid,
	// ReleaseMailInvalidAfterProof, RecordMailControl, RecordHotmailControlGood and RecordCanary do nothing, when the row's asked_host is another. An
	// empty host, and a row that never asked, are never "another".
	WithAskedHost(host string) EmailValidationRepository
	// EnsureServer makes the bound server's row of the gate when it is not there.
	EnsureServer(ctx context.Context, workspaceID string) error
	// ServerFacts is what every server's row says about whether it can ask (blocked, listed, last success and error, last start, stops).
	ServerFacts(ctx context.Context, workspaceID string) ([]EmailValidationServerFact, error)
	// ProviderStarts is every start since the time, per server and per pace key, oldest first.
	ProviderStarts(ctx context.Context, workspaceID string, since time.Time) (map[int]map[string][]time.Time, error)
	// ServersLeftWithPeople answers the servers, other than those that can ask, that still have people waiting on an answer of theirs.
	ServersLeftWithPeople(ctx context.Context, workspaceID string, canAsk []int) ([]int, error)
	// ForgetAddress keeps the address (scheme, host and port) the bound server asks through, and when it is another than the one its row last asked
	// through forgets what the row learned (another address is another sender); true when something was forgotten.
	ForgetAddress(ctx context.Context, workspaceID, host string, at time.Time) (bool, error)
	// HoldServer holds the bound server's own lease until the time: its next question waits.
	HoldServer(ctx context.Context, workspaceID string, until time.Time) error
	// ServerDayCounts is the numbers of one day per server and provider (starts, answers, noes), for the status.
	ServerDayCounts(ctx context.Context, workspaceID, day string) (map[int]map[string]EmailValidationServerDayCount, error)
	// WaitingOnServers is how many people wait for an answer of exactly each server, for the status.
	WaitingOnServers(ctx context.Context, workspaceID string) (map[int]int, error)
	// ReleaseServer gives the bound server's people back (see the repository); returns how many.
	ReleaseServer(ctx context.Context, workspaceID string, at time.Time) (int, error)
	// TightenJobRows writes strict protecting values (by address, then field) to the people of an
	// upload that are in it already: to the row while it waits, to the contact once the row was
	// inserted. Nobody else is touched and nothing is made looser.
	TightenJobRows(ctx context.Context, workspaceID, jobID string, strict map[string]map[string]string, protection ContactProtection) error
	// ExistingUploadAddresses returns which of the addresses an upload job already holds (any row
	// not cancelled).
	ExistingUploadAddresses(ctx context.Context, workspaceID string, emails []string) (map[string]struct{}, error)
	// StagingFacts answers, for the addresses of one stage batch, which are already contacts of the
	// workspace (only when wantContacts) and which are on the suppression list (address to cause):
	// ONE query for each, never one per row.
	StagingFacts(ctx context.Context, workspaceID string, emails []string, wantContacts bool) (contacts map[string]struct{}, suppressed map[string]string, err error)
	// FindUploadByHash returns the latest upload with this content hash that was not cancelled, or nil.
	FindUploadByHash(ctx context.Context, workspaceID, hash string) (*EmailValidationJob, error)
	// CreateJob writes the job and its first rows in one transaction.
	CreateJob(ctx context.Context, workspaceID string, job *EmailValidationJob, rows []EmailValidationNewRow) (int, error)
	// AppendRows adds rows to a running upload; it returns how many were new. rowOffset is the
	// number of lines the part starts after (row_number = rowOffset + the row's own number); a
	// negative offset continues after the last line the job holds.
	AppendRows(ctx context.Context, workspaceID, jobID string, rows []EmailValidationNewRow, rowOffset int) (int, error)

	GetJob(ctx context.Context, workspaceID, jobID string) (*EmailValidationJob, error)
	ListJobs(ctx context.Context, workspaceID, kind string, limit int) ([]*EmailValidationJob, error)
	// RowsAhead is the undecided rows of the running jobs created before the job.
	RowsAhead(ctx context.Context, workspaceID string, job *EmailValidationJob) (int, error)
	// PendingAhead is the undecided addresses of the running jobs created before the job, per
	// provider group (from the jobs' counters).
	PendingAhead(ctx context.Context, workspaceID string, job *EmailValidationJob) (map[string]int, error)
	// PendingMicrosoftByDomain counts the job's own undecided (staged, waiting, retry) Microsoft people in one query over
	// its rows: the ones at hotmail.com and the ones at every other Microsoft domain, which may go by different lanes.
	PendingMicrosoftByDomain(ctx context.Context, workspaceID, jobID string) (hotmail, others int, err error)
	// RunningToDo is the undecided rows of every running job.
	RunningToDo(ctx context.Context, workspaceID string) (int, error)
	// results narrows the rows further by result (safe, risky, delivered, not_checked); both empty
	// lists mean every row.
	ListRows(ctx context.Context, workspaceID, jobID string, afterID int64, limit int, states, results []string) ([]EmailValidationRowView, error)
	Feed(ctx context.Context, workspaceID, jobID string, limit int) ([]EmailValidationRowView, error)
	StreamRows(ctx context.Context, workspaceID, jobID string, fn func(EmailValidationRowView) error) error
	Totals(ctx context.Context, workspaceID, fromDay string) ([]EmailValidationDailyTotal, error)

	// Pause, Resume and Cancel change a job's state. Cancel leaves the rows already passed or
	// rejected as they are and marks the undecided ones cancelled.
	PauseJob(ctx context.Context, workspaceID, jobID string) error
	ResumeJob(ctx context.Context, workspaceID, jobID string) error
	CancelJob(ctx context.Context, workspaceID, jobID string, at time.Time) error

	// ProcessStaged claims up to limit staged rows of running jobs (first job first), hands them to
	// decide, and applies what it returns, in one transaction. Rows another worker holds are skipped.
	ProcessStaged(ctx context.Context, workspaceID string, limit int, decide func([]EmailValidationClaimedRow) ([]EmailValidationDecision, error)) (int, error)

	// ProcessSwitchedOff does the same with the rows of running jobs that wait for a check (or for
	// its retry) of a provider group whose method is off now: nobody will ever ask about them.
	ProcessSwitchedOff(ctx context.Context, workspaceID string, groups []string, limit int, decide func([]EmailValidationClaimedRow) ([]EmailValidationDecision, error)) (int, error)

	// HasSwitchedOffWork reports whether a running job holds waiting or retry rows of one of the
	// groups: read from the jobs' own counters, never from their rows. It is what lets a job that
	// was resumed trigger the matching of its waiting rows at the next pass instead of the
	// reroute's own interval.
	HasSwitchedOffWork(ctx context.Context, workspaceID string, groups []string) (bool, error)

	// UploadsWaitingByGroup is the undecided people (staged, waiting, retry) of every running AND
	// paused upload, per provider group: one sum over the jobs' pending_groups, no rows read.
	// Uploads only - a check adds nobody.
	UploadsWaitingByGroup(ctx context.Context, workspaceID string) (map[string]int, error)

	// RunningPendingByGroup is the undecided people (staged, waiting, retry) of every running job, check or upload,
	// per provider group: one sum over the jobs' pending_groups, no rows read. It is what the fair turns of the
	// port-25 slot share the slot by (EmailValidationTurnIdleAfter, EmailValidationTurnShareWindow).
	RunningPendingByGroup(ctx context.Context, workspaceID string) (map[string]int, error)

	// RunningPendingInLane is the people of the running jobs who wait or retry in one lane (the lane of a row is
	// stored on the row): the mail-server lane's own number while Microsoft is asked two ways at once, where the group's
	// counter holds both lanes' people.
	RunningPendingInLane(ctx context.Context, workspaceID, lane string) (int, error)

	// MoveToLane moves up to limit rows of a provider group that wait for a check in another lane
	// to lane, and answers how many it moved. scope narrows the group's rows by their domain
	// (EmailValidationScopeAll, Hotmail or Others: the lane depends on the domain). A second check planned
	// for later than retryBy comes then (the Microsoft lanes' wait and rests are not the other lane's). A
	// marker of a mail-server answer that waits for a good one is dropped by the move. Everything else about
	// a row stays as it is: its tries, its place in the file, its state.
	MoveToLane(ctx context.Context, workspaceID, group, scope, lane string, retryBy time.Time, limit int) (int, error)
	// ProcessApproved claims up to limit approved rows of one upload job (file order) and hands them
	// to insert INSIDE the claiming transaction: insert writes the contacts and ALL the job's list
	// memberships on that transaction, and returns what became of the rows that did not simply
	// get written (could not be written, suppressed, already a contact). The rows' own state moves
	// in the same transaction, so the contact, every list and the row's state are all or nothing:
	// an error leaves the contacts unwritten and every row approved, to be tried again. at and day
	// (the workspace's) stamp the outcome; dayOf is the workspace's day of any moment, so a row that
	// passed on an earlier day and turns out to be a contact already, suppressed or refused takes
	// its -1 from the day it passed (the day of its checked_at), not from the insert's day.
	ProcessApproved(ctx context.Context, workspaceID string, limit int, mix EmailValidationMix, at time.Time, day string, dayOf func(time.Time) string, insert func(tx *sql.Tx, rows []EmailValidationClaimedRow) (map[int64]EmailValidationInsertOutcome, error)) (int, error)
	// ProcessNextProbe claims the next due row of one lane (first job first, the order staged
	// holding within a group, a retry only when due - on the web lane also only when the second checks
	// are allowed (EmailValidationLaneRetryProofChecks) - groups at their pace limit skipped), hands it
	// to probe and applies the decision, in one transaction. It returns false when there was no
	// row to claim.
	ProcessNextProbe(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string, probe func(EmailValidationClaimedRow) (EmailValidationDecision, error)) (bool, error)
	// NextProbeOrder is where the next row ProcessNextProbe would claim for the lane (and groups left aside)
	// stands in the order the rows are asked in: false when there is none. The fair turns of the port-25 slot
	// compare two of them to decide by the file's order.
	NextProbeOrder(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string) (EmailValidationProbeOrder, bool, error)
	// HasProbeWork reports whether a row of one lane waits for a probe (a retry only when due, and on the
	// web lane only when the second checks are allowed: see EmailValidationLaneRetryProofChecks).
	HasProbeWork(ctx context.Context, workspaceID string, now time.Time, lane string, skipGroups []string) (bool, error)

	// PaceSnapshot is the starts of the rolling minute, per group and per lane, and when each
	// lane is free: what picks the next address to ask and computes the ETA.
	PaceSnapshot(ctx context.Context, workspaceID string, now time.Time, windows map[string]time.Duration) (EmailValidationPace, error)
	// GroupAnswerWindow is the group's last real answers (safe, risky, invalid): how many and
	// how many of them were invalid - the share brake reads.
	GroupAnswerWindow(ctx context.Context, workspaceID, group string, window int) (answers, invalid int, err error)

	// RecentMailboxChecks answers, for the given addresses (lower-cased), the mailbox checks their
	// contacts carry since the moment: valid, risky or invalid, never one without an answer, what
	// the rules of an import said, or a check whose address an owner has unblocked since.
	RecentMailboxChecks(ctx context.Context, workspaceID string, emails []string, since time.Time) (map[string]EmailCheckWrite, error)
	// SetBlocked records the fault that stops the worker; a successful Test connection clears it.
	SetBlocked(ctx context.Context, workspaceID, reason string, at time.Time) error
	// RecordCanary writes what the control inbox answered and when.
	RecordCanary(ctx context.Context, workspaceID string, at time.Time, ok bool) error
	// NoteNoAnswer records that a probe attempt ended without an answer, and answers the streak.
	NoteNoAnswer(ctx context.Context, workspaceID string, at time.Time) (int, error)
	// NoteAnswered resets the streak without an answer.
	NoteAnswered(ctx context.Context, workspaceID string, at time.Time) error

	AcquireProbeSlot(ctx context.Context, workspaceID string, req EmailValidationSlotRequest) (EmailValidationSlot, error)
	// ReleaseProbeSlot frees the lane the token holds. refund takes the probe back off the day's
	// count (a call that never reached a mail server).
	ReleaseProbeSlot(ctx context.Context, workspaceID, token string, refund bool) error
	// HoldProbeSlot keeps the lane the token holds taken until the given time, and gives the
	// call back (when refund) to the day's count: the checker's own gate said "not now" (HTTP 429),
	// so no second check may start in the lane before the wait is over. Nothing sleeps for it.
	HoldProbeSlot(ctx context.Context, workspaceID, token string, until time.Time, refund bool) error
	// RecordLaneCheck records one check of the lane (only the web lane keeps this) in the window
	// of its address (EmailValidationLaneWindowOf) as answered or not, and stops the lane when more
	// than the window's limit of its last EmailValidationLaneWindow checks since the lane's last
	// restart got no answer. It answers whether this check stopped it and which window did, and
	// both windows' counts. A stop sets the lane's rest (EmailValidationNextRestHours) and moves the
	// second checks still to come behind it (the resume does the same, whoever stopped the lane).
	// second says the check was a second one (the address was asked before): it counts in the window
	// like a first check (13 Dec 2026), but is stored as such and is no proof that Microsoft answers
	// again (EmailValidationLaneRetryProofChecks counts first checks only).
	RecordLaneCheck(ctx context.Context, workspaceID, lane, window string, at time.Time, answered, second bool, limits EmailValidationLaneLimits) (EmailValidationLaneCheckResult, error)
	// RestartLane starts a stopped lane again: who, when and why are kept on the stop's record and
	// only the lane's checks after this one count. The second checks come between 2 and 12 hours from
	// now: later ones are brought forward, earlier ones moved back. ErrEmailValidationLaneNotStopped when
	// it is not.
	RestartLane(ctx context.Context, workspaceID, lane, by, reason string, at time.Time, rests EmailValidationLaneRests) error
	// RecordLaneSecondTry counts a second check of the lane (web or ms_mail), answered or not, for the
	// status. It only counts: the check itself goes into the windows through RecordLaneCheck.
	RecordLaneSecondTry(ctx context.Context, workspaceID, lane string, answered bool) error
	// ReadMailInvalid is the read before a decision that notes one more "invalid" answer of the mail-server lane in a row without a good
	// answer between them: what the server's row says (the streak, and whether the lane rests), what the refusal would come to (a stop, when
	// this is the one that reaches the limit: until when, resting how long, how many people the refusals in a row came from and how many were
	// rejected on their second confirmation before it). No lock, no write: the write rides with the row's decision, in ONE transaction, so the
	// count never runs ahead of the rows — a refusal stored by a worker that died before its row was committed would make a stop out of nobody.
	ReadMailInvalid(ctx context.Context, workspaceID string, at time.Time, limit int, rests EmailValidationLaneRests) (EmailValidationMailInvalid, error)
	// ConfirmMailInvalid is what a good answer of the mail-server lane does to the "invalid" answers that wait for
	// one: every such row becomes due at once, to be decided without being asked again; the streak starts
	// over. askedAt is when the check with the good answer began: an "invalid" that came in later is not confirmed by
	// it. It answers how many rows it freed.
	ConfirmMailInvalid(ctx context.Context, workspaceID string, askedAt time.Time) (int, error)
	// NewestMailInvalidAt is when the newest "invalid" answer that waits for a good one came in (nil: none waits).
	NewestMailInvalidAt(ctx context.Context, workspaceID string) (*time.Time, error)
	// HasMailInvalidWaiting reports whether a row of a running job waits for a good answer of the mail-server lane.
	HasMailInvalidWaiting(ctx context.Context, workspaceID string) (bool, error)
	// NewestMailSafe is the address that passed as safe through the mail-server lane most recently, in any job
	// (false: none): the mailbox that is asked again to show that the lane is answered. Only somebody who is still a
	// contact and is not on the block list: a deleted contact is never sent to the checker, and a mailbox that bounced
	// since would answer "invalid" and rest the lane.
	// skip is an address that is left out (the one that was refused as proof): "" for none.
	// Neither takes a server: the mailbox that proves a server may be one that ANOTHER server passed. A mailbox that exists and is refused by this
	// server shows just that: this server is refused (C7, written where it is read: provenMailbox in the worker).
	NewestMailSafe(ctx context.Context, workspaceID, skip string) (string, bool, error)
	// NewestHotmailSafe is NewestMailSafe among the addresses at hotmail.com only: its "safe" is a real answer of
	// Microsoft's mail server, never the special answer, which needs a fresh control to be read.
	NewestHotmailSafe(ctx context.Context, workspaceID, skip string) (string, bool, error)
	// NoteStall records a stall of the bound server's port 25 at the time (R14, EmailValidationStallAfter): when this is the
	// EmailValidationStallsToRest-th within EmailValidationStallWithin the server rests EmailValidationStallRest from the time (rested says so, and
	// the stalls are forgotten, the bad tries start at zero). A stall while it rests changes nothing.
	NoteStall(ctx context.Context, workspaceID string, at time.Time) (rested bool, until time.Time, err error)
	// NoteRestRow (F4) keeps with the rest that ends at until (the one NoteStall has just begun) the person whose check began it, and his tries then,
	// when that check was no answer about him. It writes only while that rest is the row's (compare and set on resting_until); the person it names
	// is charged by ChargeRestRow when the first question after the rest is good, and forgotten when the rest ends any other way.
	NoteRestRow(ctx context.Context, workspaceID string, until time.Time, rowID int64, tries int) error
	// ChargeRestRow (F4) charges the person whose check began a rest that has ended well (the first question after it was good) that check as one try:
	// charge is given the person's row, claimed and locked as a probe claims it (a row that is held by another worker, that is not waiting or retrying
	// any more, or whose tries are not the ones it had then, is nobody's to charge: it changes nothing and false is returned), and returns the decision
	// the person's try comes to.
	ChargeRestRow(ctx context.Context, workspaceID string, rowID int64, tries int, charge func(EmailValidationClaimedRow) (EmailValidationDecision, error)) (bool, error)
	// RestTried is the end of the one question asked after a rest: good (safe within 12 seconds) ends the rest and every count of it; not good
	// rests it again EmailValidationStallRest from the time. It answers the bad tries in a row. It is compare and set (F2): it writes only when the rest
	// of the row is still the one the pass read (readUntil); a second process, or a late result, changes nothing and is no bad try (applied false).
	//
	// answer says what the question came to (F3): EmailValidationRestAnswerGood is a safe answer within 12 seconds: the control inbox is recorded safe
	// (a fresh proof, the spell of failures ended) and the rest ends, all in the one write; EmailValidationRestAnswerNotSafe is an answer that was not safe, or
	// was safe but slower than 12 seconds: the control inbox is recorded as not good (no fresh proof, failing_since unchanged) and the server rests
	// again; EmailValidationRestAnswerNone is no answer at all (or an error on our side): it rests again and records nothing about the control inbox.
	RestTried(ctx context.Context, workspaceID string, readUntil time.Time, answer string, at time.Time) (badTries int, applied bool, err error)
	// NoteMailProofCatchAll counts one more answer of the mailbox that proves the lane that proved nothing and refused nothing ("risky, catch-all", or
	// a plain "safe" at a name that proves nothing) and says how many there are in a row now: the count starts at one when the last was older than
	// EmailValidationMailProofCatchAllStale. SetMailConfirmAsked (any other answer, or the third of these) starts it over. Round 3, C13.
	NoteMailProofCatchAll(ctx context.Context, workspaceID string, at time.Time) (int, error)
	// NoteMailProofRefused remembers that the mailbox that passed before was refused when it was asked as proof, and that this was the first
	// refusal (MailProofPending): until a proof is good or the lane stops, the next one is asked before the lane is stopped. In the same
	// transaction the notes of the second checks that are not due yet and the first confirmations that are no note yet are taken back, and the
	// second confirmations that housekeeping has not decided yet are second checks again, for this refusal may be the first sign of a spell of
	// refusals.
	NoteMailProofRefused(ctx context.Context, workspaceID, email string, at time.Time) error
	// ReleaseMailInvalidAfterProof is what a good answer of the mailbox asked after a first one was refused comes to: the lane goes on, but
	// that answer confirms nobody, for the first refusal may be the first sign of a spell of refusals. The people who wait are released as
	// at a stop (a first refusal that waits is an ordinary waiting row, a second one a second check that keeps its note, due at at plus
	// EmailValidationLaneRetryAfterRest), the notes of the second checks that are not due yet are taken back, the second confirmations not
	// decided yet are second checks again, the count of refusals in a row starts over and the first refusal is no longer pending. The people
	// rejected as invalid in the EmailValidationMailRejectedLookBack before are counted and kept (mail_rejected_before). It answers how many
	// were released and how many were rejected before.
	ReleaseMailInvalidAfterProof(ctx context.Context, workspaceID string, at time.Time) (released, rejectedBefore int, err error)
	// SetMailConfirmAsked records when the mailbox that confirms the waiting "invalid" answers was last asked for.
	SetMailConfirmAsked(ctx context.Context, workspaceID string, at time.Time) error
	// RecordMailControl writes the verdict of the made-up control of Microsoft's special answer: good (it was not given
	// the special answer: fresh for the next EmailValidationMailControlEvery checks of the mail lane) or distrusted
	// (it was: the special answer says nothing about a mailbox from then on). It clears what was owed.
	RecordMailControl(ctx context.Context, workspaceID, state string, at time.Time) error
	// SetMailControlWanted records that the made-up control is owed (a special answer came while it was not fresh), or no longer.
	SetMailControlWanted(ctx context.Context, workspaceID string, wanted bool) error
	// RecordHotmailControlGood writes that the made-up control at hotmail.com was refused ("invalid" from a mailbox that was
	// really asked): good, fresh for the next EmailValidationMailControlEvery checks of the mail lane and
	// EmailValidationMailControlMaxAge, the answers in a row that were not refused start over, and nothing is owed.
	RecordHotmailControlGood(ctx context.Context, workspaceID string, at time.Time) error
	// NoteHotmailControlAccepted counts one made-up address at hotmail.com that was not refused ("safe" or "risky"): the control
	// is not good, another one is owed at the next slot, and when limit of them came in a row the lane rests as after any stop,
	// with the rests it is given (the settings' in force)
	// with the reason EmailValidationMailStopHotmailAccepts (Stopped; Released when the lane rested already). When the lane rested for
	// this control before and it was not good since, it does not stop again: AcceptsAll, the "safe" answers are read as at any server
	// that accepts every address (see EmailValidationMailControl.Unreliable).
	NoteHotmailControlAccepted(ctx context.Context, workspaceID string, at time.Time, limit int, rests EmailValidationLaneRests) (EmailValidationHotmailAccepted, error)
	// PassAcceptsAll counts one person passed by the reading "Microsoft accepts every address at hotmail.com" on the day (the day of the
	// gate), at most limit of them a day. The one beyond the limit is not counted (Allowed false): the lane rests as the first time, with the
	// reason EmailValidationMailStopHotmailAccepts and the rests it is given (Stopped; Released when the lane rested already, so nothing is counted).
	// The rest ends not before the next 00:00 UTC, when the count starts anew (a rest of 12 hours that would end the same day is made longer up to
	// then; RestHours stays 12, 24 or 48, only RestUntil moves).
	PassAcceptsAll(ctx context.Context, workspaceID string, at time.Time, day string, limit int, rests EmailValidationLaneRests) (EmailValidationAcceptsAllPass, error)
	// NoteHotmailControlFailed counts one silent or unknown answer of the made-up control at hotmail.com while the lane rested for it already
	// and the control was not good since, as NoteMailControlFailed does for the one at outlook.com. When limit of them came since the lane's
	// last rest the reading of AcceptsAll begins (Began), and nothing is owed.
	NoteHotmailControlFailed(ctx context.Context, workspaceID string, at time.Time, limit int) (EmailValidationControlFailed, error)
	// SetHotmailControlRested records that the lane rested because of the made-up control at hotmail.com (its own silent answers stopped
	// it): its next failure after the rest does not stop the lane again.
	SetHotmailControlRested(ctx context.Context, workspaceID string) error
	// SetHotmailControlWanted records that the made-up control at hotmail.com is owed (a "safe" came while it was not good
	// and fresh), or no longer.
	SetHotmailControlWanted(ctx context.Context, workspaceID string, wanted bool) error
	// NoteMailControlFailed counts one silent or "risky" answer of the made-up control at outlook.com while the lane rested for it
	// already and the control was not good since (Counted: false when it did not, and the answer counts in the lane's window as any
	// silent check does). When limit of them came since the lane's last rest, the special answer is read as an unknown for as long as
	// a good control would be fresh (Began when it was not so before), and nothing is owed. Counted without more while the lane rests.
	NoteMailControlFailed(ctx context.Context, workspaceID string, at time.Time, limit int) (EmailValidationControlFailed, error)
	// SetMailControlRested records that the lane rested because of the made-up control at outlook.com (its own silent or "risky"
	// answers stopped it): its next failure after the rest does not stop the lane again.
	SetMailControlRested(ctx context.Context, workspaceID string) error
	// InvalidateMailControl makes a good control not fresh (a pause made it stale): it must be asked again before the
	// special answer is read, and the "invalid" answers that wait for a good one are from before the pause and are never
	// confirmed after it: a first refusal that waits is an ordinary waiting row again, a second one is a second check due at
	// at (the first refusal that was confirmed is still remembered). A distrust is left as it is.
	InvalidateMailControl(ctx context.Context, workspaceID string, at time.Time) error
	// StopLane stops a lane (web or ms_mail) at once for a reason that is no count of checks without an
	// answer, by the same rests (12, 24, 48 hours) as any stop; why says it in words for the status and the
	// log. Stopped is false when the lane was stopped already.
	StopLane(ctx context.Context, workspaceID, lane string, at time.Time, why string, rests EmailValidationLaneRests) (EmailValidationLaneCheckResult, error)
	// ResumeLane starts a stopped lane whose rest is over: only its checks after this one count. In the
	// same transaction every second check of the lane due before at + EmailValidationLaneRetryAfterRest is
	// moved to that time. It answers whether this call did it, so two workers start it once.
	ResumeLane(ctx context.Context, workspaceID, lane string, at time.Time, rests EmailValidationLaneRests) (bool, error)
	// SetCanaryWanted records that a control check is owed (or no longer).
	SetCanaryWanted(ctx context.Context, workspaceID string, wanted bool) error
	// ProbeTimes says whether a row of the job is due for a probe now (a waiting row with no time
	// or one that has come, a retry whose time has come), and the earliest time a row that is not
	// due yet waits for (nil when none).
	ProbeTimes(ctx context.Context, workspaceID, jobID string, now time.Time) (due bool, next *time.Time, err error)
	// SetIPListed records that the probe's IP is listed (at) or is not (nil).
	SetIPListed(ctx context.Context, workspaceID string, at *time.Time) error
	GateState(ctx context.Context, workspaceID, day string) (EmailValidationGate, error)
	RecordProbeResult(ctx context.Context, workspaceID string, at time.Time, errText string) error
	RecordTest(ctx context.Context, workspaceID string, test EmailValidationLastTest) error

	// FinishDoneJobs marks the running jobs with nothing left to do finished.
	FinishDoneJobs(ctx context.Context, workspaceID string, at time.Time) (int, error)
	// RecountJob recomputes a job's counters from its rows (used to prove the counters).
	RecountJob(ctx context.Context, workspaceID, jobID string) (*EmailValidationJob, error)
	// Purge deletes the finished and cancelled jobs older than the cut-off, and the roll-up older than rollupBefore.
	Purge(ctx context.Context, workspaceID string, jobsBefore time.Time, rollupBefore string) (int, error)
}

// EmailValidationDailyTotal is one cell of the day roll-up.
type EmailValidationDailyTotal struct {
	Day     string
	Kind    string
	Outcome string
	Code    string
	N       int
}

// EmailValidationMailInvalid is what counting an "invalid" answer of the mail-server lane came to.
type EmailValidationMailInvalid struct {
	// Streak is how many are in a row now.
	Streak int
	// Released: the answer came in while the lane rests (a check that began before the stop): it waits for nothing, and
	// RestUntil is when the rest is over. Stopped: this was the one that made six, none of them counts, and the lane
	// rests until RestUntil.
	Released  bool
	Stopped   bool
	RestUntil time.Time
	RestHours int
	// RejectedBefore: see EmailValidationLaneCheckResult.
	RejectedBefore int
	// RefusalPeople is how many different people the refusals in a row came from ("6 refusals from 5 people"): a stop's log line and the
	// status say it, so that a spell that kept asking the same few is not read as a wide one.
	RefusalPeople int
}

// EmailValidationControlFailed is what counting a silent or "risky" answer of the made-up control at outlook.com came to.
type EmailValidationControlFailed struct {
	// Counted: the lane rested for this control and it was not good since, so the answer was counted here and not in the
	// lane's window. Otherwise nothing was counted.
	Counted bool
	// Failed is how many there are since the lane's last rest.
	Failed int
	// Began: this was the last one needed, and the special answer is read as an unknown from now on (it was not before).
	Began bool
}

// EmailValidationAcceptsAllPass is what counting one person passed by the reading "Microsoft accepts every address at hotmail.com" came to.
type EmailValidationAcceptsAllPass struct {
	// Allowed: the person may be passed; Passed is how many were passed on the day with her.
	Allowed bool
	Passed  int
	// Stopped: the day's limit was reached, so she is not passed and the lane rests until RestUntil. Released: the lane rested already.
	Stopped   bool
	Released  bool
	RestUntil time.Time
	RestHours int
}

// EmailValidationHotmailAccepted is what counting a made-up address at hotmail.com that was not refused came to.
type EmailValidationHotmailAccepted struct {
	// Accepted is how many are in a row now.
	Accepted int
	// AcceptsAll: the lane rested for this control before and it was not good since, so it did not stop it again: the "safe"
	// answers at the three domains are read as at any server that accepts every address, for as long as a good control would
	// be fresh. Began: the reading begins now, whether it was running before or had run out (one log line each time).
	AcceptsAll bool
	Began      bool
	// Stopped: this was the last one, and the lane rests until RestUntil. Released: the lane rested already, so nothing was counted.
	Stopped   bool
	Released  bool
	RestUntil time.Time
	RestHours int
}

// The numbers of the "invalid" answers of the mail-server lane that wait for a good one (13 Dec 2026).
const (
	// EmailValidationMailInvalidInARow: this many "invalid" answers in a row without a good answer between them
	// count for nobody: Microsoft's server may be refusing us, and a refusal of OUR server comes back exactly
	// like a dead mailbox.
	EmailValidationMailInvalidInARow = 6
	// EmailValidationMailAskAgainAfter is the default of the setting ask_again_hours: how long after a first confirmation of an
	// "invalid" answer the person is asked once more (the second check that nobody is rejected without). Our choice, agreed with the day-1 script (one rule, one
	// number): nobody has seen how long a spell of refusals lasts; our lanes rest 12 hours for the same reason; a person
	// who waits half a day costs nothing, a real person rejected does.
	EmailValidationMailAskAgainAfter = 12 * time.Hour
	// EmailValidationMailInvalidWait is how long a person waits for a good answer to confirm an "invalid" one
	// before it is an ordinary waiting row again, with one try used.
	EmailValidationMailInvalidWait = 24 * time.Hour
	// EmailValidationMailConfirmEvery is the least between two askings of the mailbox that confirms them.
	EmailValidationMailConfirmEvery = time.Hour
	// A proving mailbox that comes back "risky, catch-all" (Microsoft takes every address for a moment: about 16 of 100 answers of real outlook.com
	// mailboxes on 13 December) is neither a good answer nor a refusal, so the proof stays owed: it is asked again at the lane's next turn, at most
	// EmailValidationMailProofCatchAllTries times in all and EmailValidationMailProofCatchAllEvery apart, before the next person is asked. After the
	// last the round goes on as before this rule (a silent check). An answer of the kind older than EmailValidationMailProofCatchAllStale is not counted.
	EmailValidationMailProofCatchAllTries = 3
	EmailValidationMailProofCatchAllEvery = time.Minute
	EmailValidationMailProofCatchAllStale = 10 * time.Minute
	// EmailValidationMailStopRefusals is what the status and the log say when the default six refusals in a row stopped
	// the lane; with another number (refusals_in_a_row) see EmailValidationMailStopRefusalsText.
	EmailValidationMailStopRefusals = "6 refusals in a row: Microsoft may be refusing us"
	// emailValidationMailStopRefusalsTail is what follows the number in that text.
	emailValidationMailStopRefusalsTail = " refusals in a row: Microsoft may be refusing us"
	// EmailValidationHotmailAcceptedInARow: this many made-up addresses at hotmail.com in a row that were not refused ("safe" or
	// "risky") stop the lane: Microsoft accepts every address, so its answers there say nothing. Three, not two: a single
	// accepted one happens for a made-up address (1 of 5 asked live on 13 December, 1 of 34 before), two in a row would meet one
	// by chance now and then; three in a row is a Microsoft that keeps accepting.
	EmailValidationHotmailAcceptedInARow = 3
	// EmailValidationMailStopHotmailAccepts is what the status and the log say when that stopped the lane.
	EmailValidationMailStopHotmailAccepts = "Microsoft accepts every address at hotmail.com, so its answers say nothing"
)

// The limits of the mail-server way that came with v62.
const (
	// EmailValidationAcceptsAllPerDay is the most people a day (the day of the gate) that the reading "Microsoft accepts every address at
	// hotmail.com" passes (as risky, accepts_all) once the lane has rested for that control. It reads as the made-up control is
	// bad again after the rest, which could go on for a whole import, so it has a limit: 50 is what one control vouches for (it holds for
	// 50 checks of the lane), and with every sixth mailbox dead (the worst rate seen at hotmail.com) it means at most about 8 bounces a
	// day. A person beyond it is not decided and keeps her try and place, and the lane rests as the first time.
	EmailValidationAcceptsAllPerDay = 50
	// EmailValidationMailRejectedLookBack is how far before a proven spell of refusals the people housekeeping rejected as invalid are counted:
	// 12 hours is our own guess of how long Microsoft refuses a sender, the same number as the shortest ask_again_hours.
	EmailValidationMailRejectedLookBack = 12 * time.Hour
	// EmailValidationMailProofRefusedFor is how long a mailbox that was refused when it was asked as proof is not asked again as proof,
	// as long as another mailbox that passed exists.
	EmailValidationMailProofRefusedFor = 30 * 24 * time.Hour
)

// AcceptsAllPassedOn is how many people the reading "Microsoft accepts every address at hotmail.com" passed on this day.
func (g EmailValidationGate) AcceptsAllPassedOn(day string) int {
	if g.AcceptsAllDay != day {
		return 0
	}
	return g.AcceptsAllPassed
}

// EmailValidationMailStopRefusalsText is what the status and the log say when n refusals in a row stopped the lane.
func EmailValidationMailStopRefusalsText(n int) string {
	return strconv.Itoa(n) + emailValidationMailStopRefusalsTail
}

// EmailValidationMailStopIsRefusals says whether a stop's reason is the one of refusals in a row, whatever the number.
func EmailValidationMailStopIsRefusals(why string) bool {
	number, ok := strings.CutSuffix(why, emailValidationMailStopRefusalsTail)
	if !ok || number == "" {
		return false
	}
	_, err := strconv.Atoi(number)
	return err == nil
}

// EmailValidationProbeOrder is a row's place in the order of asking: the job first (first in, first out), then the
// line of the uploaded file.
type EmailValidationProbeOrder struct {
	JobCreatedAt time.Time
	JobID        string
	RowNumber    int
	RowID        int64
}

// Before says this place comes before the other.
func (o EmailValidationProbeOrder) Before(other EmailValidationProbeOrder) bool {
	switch {
	case !o.JobCreatedAt.Equal(other.JobCreatedAt):
		return o.JobCreatedAt.Before(other.JobCreatedAt)
	case o.JobID != other.JobID:
		return o.JobID < other.JobID
	case o.RowNumber != other.RowNumber:
		return o.RowNumber < other.RowNumber
	}
	return o.RowID < other.RowID
}

// EmailValidationPace is the state of the two lanes' rolling windows: what was started of late, per
// group (each in its own window) and per lane (in the last minute), and when each lane's lease runs out.
type EmailValidationPace struct {
	// GroupStarts is the starts of the group's own window per provider group.
	GroupStarts map[string]int
	// Port25Starts and WebStarts are the starts of the last minute per lane.
	Port25Starts int
	WebStarts    int
	// Port25StartTimes are the starts of the port-25 slot in the last EmailValidationBucketLookback, oldest first: what the gate's bucket is
	// replayed over (EmailValidationBucketOpensAt), so that the next start the status and the estimates say is the one AcquireProbeSlot allows.
	Port25StartTimes []time.Time
	// Port25OldestStart is the oldest start of the port-25 lane's window (when the lane is at
	// its ceiling, its next slot opens as that start leaves the minute).
	Port25OldestStart *time.Time
	// OldestStartAt is when the oldest start of the window began, per group (when a group is at
	// its limit, its next slot opens as that start leaves the window).
	OldestStartAt map[string]time.Time
	// RecentStarts is the starts of the port-25 slot in the last EmailValidationTurnShareWindow per pace key
	// (the browser lane's are not in it): the fair turns weigh a class by them.
	RecentStarts map[string]int
	// LastStartAt is when the newest start of the port-25 slot began, per pace key, over the last hour
	// (the starts are stored, so it holds over a restart): the fair turns of the slot read it. The
	// browser lane's starts are not in it.
	LastStartAt map[string]time.Time
	// Port25FreeAt and WebFreeAt are when the lane's lease runs out (the earliest a new probe of
	// the lane may start).
	Port25FreeAt *time.Time
	WebFreeAt    *time.Time
}

// The fair turns of the port-25 slot while a mail-server person is due (13 Dec 2026): a class (Gmail, the mail server,
// Apple, every other group together) that has had no start for EmailValidationTurnIdleAfter goes first, so nobody who
// waits gets nothing; else the class with the most people still undecided per start of the last
// EmailValidationTurnShareWindow (plus one) goes first, so the slot is shared by the number of people who wait.
const (
	EmailValidationTurnIdleAfter   = 5 * time.Minute
	EmailValidationTurnShareWindow = 10 * time.Minute
)

// EmailValidationControlRetryAfter is how long after a failed control check nothing new is asked.
const EmailValidationControlRetryAfter = 5 * time.Minute

// ControlFailedUntil is when the hold of a failed control check ends; nil when the last control
// check did not fail, or the five minutes are over.
func (g EmailValidationGate) ControlFailedUntil(now time.Time) *time.Time {
	if g.CanaryOK == nil || *g.CanaryOK || g.CanaryAt == nil {
		return nil
	}
	until := g.CanaryAt.Add(EmailValidationControlRetryAfter)
	if !until.After(now) {
		return nil
	}
	return &until
}

// ProofCatchAllCount is how many answers "risky, catch-all" in a row the mailbox that proves the lane gave, not counting one older than
// EmailValidationMailProofCatchAllStale.
func (g EmailValidationGate) ProofCatchAllCount(now time.Time) int {
	if g.MailProofCatchAllAt == nil || now.Sub(*g.MailProofCatchAllAt) > EmailValidationMailProofCatchAllStale {
		return 0
	}
	return g.MailProofCatchAll
}

// ProofCatchAllWaits says the proof is owed again but the minute between its askings has not passed: the lane's turn goes to nobody until it has.
func (g EmailValidationGate) ProofCatchAllWaits(now time.Time) bool {
	n := g.ProofCatchAllCount(now)
	return n > 0 && n < EmailValidationMailProofCatchAllTries && now.Sub(*g.MailProofCatchAllAt) < EmailValidationMailProofCatchAllEvery
}
