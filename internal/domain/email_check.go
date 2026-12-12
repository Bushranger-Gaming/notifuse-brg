package domain

import (
	"context"
	"errors"
	"fmt"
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
}

// ErrEmailSuppressionNotFound is returned when the address has no suppression.
var ErrEmailSuppressionNotFound = errors.New("email suppression not found")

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
	Lift(ctx context.Context, workspaceID, email, reason, liftedBy string) (*EmailSuppressionLift, error)
}

// EmailSuppressionService lifts suppressions on behalf of an authenticated operator.
type EmailSuppressionService interface {
	Lift(ctx context.Context, workspaceID, email, reason string) (*EmailSuppressionLift, error)
}

// LiftEmailSuppressionRequest is the body of emailSuppressions.lift.
type LiftEmailSuppressionRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Reason      string `json:"reason"`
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
