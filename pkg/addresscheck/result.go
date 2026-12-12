// Package addresscheck decides, from the address alone, whether an email address is worth
// importing: invalid (never imported), risky (imported; the mailbox cannot be known from the
// outside) or valid (we already delivered to it).
//
// It never connects to the recipient's mail server. The only network traffic is a DNS lookup of
// the domain, cached and bounded. The rules run in a fixed order and the first one that fails
// decides; the reason codes are a contract with the console, the API callers and the segments
// that filter on them.
package addresscheck

// Status is the outcome of the check.
type Status string

const (
	StatusValid   Status = "valid"
	StatusRisky   Status = "risky"
	StatusInvalid Status = "invalid"
	// StatusUnchecked is what a contact has until a check ran (rows from before the check).
	StatusUnchecked Status = "unchecked"
)

// Reason codes, in rule order. These strings are stored on the contact (email_check_reason)
// and returned to API callers, so they never change.
const (
	ReasonSyntax              = "syntax"
	ReasonSuppressedBounced   = "suppressed_bounced"
	ReasonSuppressedComplaint = "suppressed_complained"
	ReasonTypoDomain          = "typo_domain"
	ReasonDisposable          = "disposable"
	ReasonNoMailDomain        = "no_mail_domain"
	ReasonDNSUnavailable      = "dns_unavailable"
	ReasonRole                = "role"
	ReasonMailboxUnknown      = "mailbox_unknown"
)

// Sources of a check result (email_check_source). The validator sources are written by the
// background job, not by this package.
const (
	SourceImportRules     = "import_rules"
	SourceDeliveryHistory = "delivery_history"
)

// Suppression causes, as stored in email_suppressions.cause.
const (
	CauseBounced    = "bounced"
	CauseComplained = "complained"
)

// Result is what the check says about one address.
type Result struct {
	// Email is the address as checked: trimmed and lower-cased.
	Email string `json:"email"`
	// Status is valid, risky or invalid.
	Status Status `json:"status"`
	// ReasonCode is one of the Reason constants; empty for a valid address.
	ReasonCode string `json:"reason_code,omitempty"`
	// Reason says it in plain words, for the failed-emails file.
	Reason string `json:"reason,omitempty"`
	// Suggestion is a corrected address for a typo domain, or empty.
	Suggestion string `json:"suggestion,omitempty"`
	// Source is what produced the result: import_rules or delivery_history.
	Source string `json:"source"`
	// Free is true when the domain is a free mailbox provider (informational: no rule rejects on it).
	Free bool `json:"free,omitempty"`
	// MXHosts are the mail-exchanger host names DNS answered for the domain, from this check's
	// own lookup (no second lookup happens anywhere): a caller tells a provider's hosted domains
	// apart by them. Empty when the domain has no MX records or was not looked up.
	MXHosts []string `json:"-"`
}

// Invalid reports whether the address must not be imported.
func (r Result) Invalid() bool { return r.Status == StatusInvalid }

// Known holds what the caller already learned from the workspace database about a batch of
// addresses. The package never reads a database itself.
type Known struct {
	// Suppressed maps an address to its suppression cause (CauseBounced or CauseComplained).
	Suppressed map[string]string
	// Delivered holds the addresses that already have a delivered message in message_history.
	Delivered map[string]bool
}
