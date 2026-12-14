package domain

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

//go:generate mockgen -destination mocks/mock_email_suppression_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailSuppressionRepository
//go:generate mockgen -destination mocks/mock_email_suppression_service.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailSuppressionService

// EmailCheckMode says what an import does with an address the check calls invalid.
type EmailCheckMode string

const (
	// EmailCheckEnforce is the default: an invalid address is not imported and comes back in
	// the answer's rejected array.
	EmailCheckEnforce EmailCheckMode = ""
	// EmailCheckMarkOnly imports every row, marks an invalid address invalid on its contact and
	// never subscribes it to a list. It is for the casino sync and the bridge sign-up, whose
	// account and transactional mail must never be blocked by an address the check dislikes.
	EmailCheckMarkOnly EmailCheckMode = "mark_only"
	// EmailCheckVerified is the cold-upload mode of contacts.import: the rows are staged, not
	// inserted, and a background worker checks each address (the rules, then the mailbox probe of
	// the email validation integration) and inserts the ones that pass through the normal import
	// path. The call returns at once with the job. Only contacts.import accepts it.
	EmailCheckVerified EmailCheckMode = "verified"
)

// ParseEmailCheckMode reads the request's email_check field.
func ParseEmailCheckMode(value string) (EmailCheckMode, error) {
	switch strings.TrimSpace(value) {
	case "":
		return EmailCheckEnforce, nil
	case string(EmailCheckMarkOnly):
		return EmailCheckMarkOnly, nil
	default:
		return "", fmt.Errorf("invalid email_check: %q (use %q or leave it out)", value, EmailCheckMarkOnly)
	}
}

// ParseImportEmailCheckMode is ParseEmailCheckMode for contacts.import, which also takes the
// verified (cold) mode.
func ParseImportEmailCheckMode(value string) (EmailCheckMode, error) {
	if strings.TrimSpace(value) == string(EmailCheckVerified) {
		return EmailCheckVerified, nil
	}
	mode, err := ParseEmailCheckMode(value)
	if err != nil {
		return "", fmt.Errorf("invalid email_check: %q (use %q, %q or leave it out)", value, EmailCheckMarkOnly, EmailCheckVerified)
	}
	return mode, nil
}

// RejectedContact is one row an import did not take because of its address. It is what the
// console turns into the failed-emails file, and what API callers read straight from the answer.
type RejectedContact struct {
	// Row is the 1-based position of the row in the request's contacts array.
	Row int `json:"row"`
	// Email is the address as sent, trimmed and lower-cased.
	Email string `json:"email"`
	// ReasonCode is stable and for scripts: syntax, suppressed_bounced, suppressed_complained,
	// typo_domain, disposable or no_mail_domain.
	ReasonCode string `json:"reason_code"`
	// Reason says it in plain words.
	Reason string `json:"reason"`
	// Suggestion is a corrected address for a typo domain, or empty.
	Suggestion string `json:"suggestion"`
}

// Address check outcomes stored on contacts.email_check_status.
const (
	EmailCheckStatusUnchecked = "unchecked"
	EmailCheckStatusValid     = "valid"
	EmailCheckStatusRisky     = "risky"
	EmailCheckStatusInvalid   = "invalid"
)

// EmailCheckWrite is a check result to store on a contact.
type EmailCheckWrite struct {
	Email  string
	Status string
	// Reason is the reason code, empty for a valid address.
	Reason string
	Source string
	At     time.Time
}

// MaxEmailChecks is the most results one contacts.setEmailChecks call takes.
const MaxEmailChecks = 500

// emailCheckClockSkew is how far ahead of this server's clock a caller's check may be dated.
const emailCheckClockSkew = 5 * time.Minute

// emailCheckReasonPattern is what a reason code looks like: a word for scripts, never a sentence,
// an address or a server's answer.
var emailCheckReasonPattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// EmailCheckResult is one result of contacts.setEmailChecks.
type EmailCheckResult struct {
	Email string `json:"email"`
	// Status is valid, risky, invalid, or unchecked for a check that got no answer.
	Status string `json:"status"`
	// Reason is a code (mailbox_missing, full_mailbox, accepts_all, no_answer, ...). A valid
	// address has none.
	Reason string `json:"reason,omitempty"`
	// CheckedAt is when the mailbox was asked, not when the result is sent.
	CheckedAt time.Time `json:"checked_at"`
}

// SetEmailChecksRequest carries the results of a mailbox check that ran outside this server (the
// day-1 checks) onto the contacts they are about.
type SetEmailChecksRequest struct {
	WorkspaceID string             `json:"workspace_id"`
	Checks      []EmailCheckResult `json:"checks"`
}

// Validate answers the writes of the request, one per address: the newest when an address is
// named twice. An error names the position, never the address: it is logged by callers.
func (r *SetEmailChecksRequest) Validate(now time.Time) (string, []EmailCheckWrite, error) {
	if r.WorkspaceID == "" {
		return "", nil, errors.New("workspace_id is required")
	}
	if len(r.Checks) == 0 {
		return "", nil, errors.New("checks are required")
	}
	if len(r.Checks) > MaxEmailChecks {
		return "", nil, fmt.Errorf("too many checks: %d (max %d)", len(r.Checks), MaxEmailChecks)
	}
	index := make(map[string]int, len(r.Checks))
	writes := make([]EmailCheckWrite, 0, len(r.Checks))
	for i, check := range r.Checks {
		email := NormalizeEmail(check.Email)
		if email == "" || !strings.Contains(email, "@") {
			return "", nil, fmt.Errorf("invalid email at position %d", i+1)
		}
		switch check.Status {
		case EmailCheckStatusValid:
			if check.Reason != "" {
				return "", nil, fmt.Errorf("a valid address has no reason (position %d)", i+1)
			}
		case EmailCheckStatusRisky, EmailCheckStatusInvalid, EmailCheckStatusUnchecked:
			if !emailCheckReasonPattern.MatchString(check.Reason) {
				return "", nil, fmt.Errorf("a reason code is required at position %d (small letters, digits and _)", i+1)
			}
		default:
			return "", nil, fmt.Errorf("invalid status at position %d (use valid, risky, invalid or unchecked)", i+1)
		}
		if check.CheckedAt.IsZero() {
			return "", nil, fmt.Errorf("checked_at is required at position %d", i+1)
		}
		if check.CheckedAt.After(now.Add(emailCheckClockSkew)) {
			return "", nil, fmt.Errorf("checked_at is in the future at position %d", i+1)
		}
		write := EmailCheckWrite{Email: email, Status: check.Status, Reason: check.Reason, Source: EmailCheckSourceSMTPProbe, At: check.CheckedAt.UTC()}
		if at, twice := index[email]; twice {
			if write.At.After(writes[at].At) {
				writes[at] = write
			}
			continue
		}
		index[email] = len(writes)
		writes = append(writes, write)
	}
	return r.WorkspaceID, writes, nil
}

// SetEmailChecksResult says what became of the results of one call.
type SetEmailChecksResult struct {
	// Checks is how many different addresses the call named.
	Checks int `json:"checks"`
	// Updated is how many contacts took their result.
	Updated int `json:"updated"`
	// Unknown is how many addresses are no contact. The rest had a newer result already, are
	// blocked, or were being written by somebody else at that moment: a caller may send those again.
	Unknown int `json:"unknown"`
}

// Suppression causes, as stored in email_suppressions.cause.
const (
	EmailSuppressionCauseBounced    = "bounced"
	EmailSuppressionCauseComplained = "complained"
)

// Sources of the addresses the mailbox check of an upload put on the block list, as stored in
// email_suppressions.source, and the beginning of the source of those a person blocked.
const (
	EmailSuppressionSourceFullMailbox    = "full_mailbox"
	EmailSuppressionSourceMailboxMissing = "mailbox_missing"
	EmailSuppressionSourceManualPrefix   = "manual"
)

// EmailSuppression is an address that bounced or complained. It belongs to no contact: it is
// kept after the contact is deleted, and blocks a contact created later under the same address.
type EmailSuppression struct {
	Email     string    `json:"email"`
	Cause     string    `json:"cause"`
	Source    string    `json:"source"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// EmailSuppressionLift is the audit row of a suppression an operator lifted.
type EmailSuppressionLift struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	PriorCause  string    `json:"prior_cause"`
	PriorSource string    `json:"prior_source"`
	Reason      string    `json:"reason"`
	LiftedBy    string    `json:"lifted_by"`
	LiftedAt    time.Time `json:"lifted_at"`
	// RestoredLists are the lists the block had set to bounced and the lift set back to what they were.
	// BouncedLists are those still bounced, because nothing says what the person was on them before the
	// bounce. Neither is kept with the audit row.
	RestoredLists []LiftedList `json:"restored_lists"`
	BouncedLists  []string     `json:"bounced_lists"`
}

// LiftedList is one list a lift set back, with the status it has again (active, or pending).
type LiftedList struct {
	ListID string            `json:"list_id"`
	Status ContactListStatus `json:"status"`
}

// ErrEmailSuppressionNotFound is returned when the address has no suppression.
var ErrEmailSuppressionNotFound = errors.New("email suppression not found")

// ManualSuppressionSourcePrefix starts the source of a block an owner set by hand, on purpose. Any case.
const ManualSuppressionSourcePrefix = "manual"

// IsManualSuppressionSource reports whether a stored source names a block set by hand.
func IsManualSuppressionSource(source string) bool {
	return len(source) >= len(ManualSuppressionSourcePrefix) &&
		strings.EqualFold(source[:len(ManualSuppressionSourcePrefix)], ManualSuppressionSourcePrefix)
}

// EmailSuppressionSourceError is returned by a lift whose source does not match the block's: a block
// set by hand needs the request to name its source, and a source named for any other block must be the
// one it has. Nothing was changed. The handler answers 409 and carries Source, so a caller can show it
// and name it.
type EmailSuppressionSourceError struct {
	// Source is the stored source of the block.
	Source string
	// ByHand is true when the block was set by hand.
	ByHand bool
}

func (e *EmailSuppressionSourceError) Error() string {
	if e.ByHand {
		return fmt.Sprintf("This address was blocked by hand (%s). Name that source to lift it.", e.Source)
	}
	return fmt.Sprintf("The block on this address has the source %q, not the one named. Nothing was lifted.", e.Source)
}

// CheckLiftSource says whether a lift that names requested may lift a block with the stored source: a
// block set by hand only when the request names exactly its source, any other block when the request
// names none or exactly its source. It returns an *EmailSuppressionSourceError when not.
func CheckLiftSource(stored, requested string) error {
	byHand := IsManualSuppressionSource(stored)
	if requested == stored || (!byHand && requested == "") {
		return nil
	}
	return &EmailSuppressionSourceError{Source: stored, ByHand: byHand}
}

// SuppressionMeta describes where a suppression came from. Both fields are optional.
type SuppressionMeta struct {
	// Source names the system that reported it (bounce_sync, unione_validation, ...). Free text,
	// kept for the operator who reads the row later.
	Source string
	// SeenAt is when the bounce or complaint happened, so a backfill keeps the original date;
	// the zero value means now. first_seen only ever moves earlier.
	SeenAt time.Time
}

// MaxSuppressionSourceLen bounds SuppressionMeta.Source.
const MaxSuppressionSourceLen = 64

// MaxLiftReasonLen bounds the reason of a lift.
const MaxLiftReasonLen = 500

// EmailSuppressionRepository reads and lifts suppressions. Writing one goes through
// ContactListRepository.SuppressEmails, the guarded path, in the same transaction as the list
// statuses.
type EmailSuppressionRepository interface {
	// Get is one primary-key lookup: the send path asks it for every queued email. It returns
	// ErrEmailSuppressionNotFound when the address has no suppression.
	Get(ctx context.Context, workspaceID, email string) (*EmailSuppression, error)

	// GetMany maps each of the given addresses that is suppressed to its cause. The addresses
	// are lower-cased.
	GetMany(ctx context.Context, workspaceID string, emails []string) (map[string]string, error)

	// Lift deletes the suppression and writes the audit row (and, if a contact has the
	// address, a timeline entry and a reset of its check result) in one transaction. It
	// returns ErrEmailSuppressionNotFound when there is nothing to lift.
	//
	// source is what the request named: a block set by hand (a source that starts with "manual")
	// is lifted only when it is exactly the stored one, and any other block only when it is empty
	// or the stored one; else it returns an *EmailSuppressionSourceError and changes nothing. The
	// check and the delete are one transaction, under the address's lock.
	Lift(ctx context.Context, workspaceID, email, reason, liftedBy, source string) (*EmailSuppressionLift, error)
}

// EmailSuppressionService lifts suppressions on behalf of an authenticated operator.
type EmailSuppressionService interface {
	Lift(ctx context.Context, workspaceID, email, reason, source string) (*EmailSuppressionLift, error)
}

// LiftEmailSuppressionRequest is the body of emailSuppressions.lift.
type LiftEmailSuppressionRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Reason      string `json:"reason"`
	// Source names the source of the block being lifted. Optional, except for a block set by hand
	// (a source that starts with "manual"), which is lifted only when this is exactly its source.
	Source string `json:"source,omitempty"`
}

// Validate normalizes the address and requires a reason: the audit is the point of the call.
func (r *LiftEmailSuppressionRequest) Validate() (workspaceID, email, reason string, err error) {
	if r.WorkspaceID == "" {
		return "", "", "", fmt.Errorf("workspace_id is required")
	}
	email = NormalizeEmail(r.Email)
	if email == "" || strings.Count(email, "@") != 1 {
		return "", "", "", fmt.Errorf("a valid email is required")
	}
	reason = strings.TrimSpace(r.Reason)
	if reason == "" {
		return "", "", "", fmt.Errorf("reason is required")
	}
	if utf8.RuneCountInString(reason) > MaxLiftReasonLen {
		return "", "", "", fmt.Errorf("reason is too long (max %d characters)", MaxLiftReasonLen)
	}
	return r.WorkspaceID, email, reason, nil
}
