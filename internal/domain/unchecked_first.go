package domain

import (
	"context"
	"strings"
	"time"
)

//go:generate mockgen -destination mocks/mock_unchecked_first_store.go -package mocks github.com/Notifuse/notifuse/internal/domain UncheckedFirstStore

// UncheckedFirstSharePctDefault is the share of a sender domain's day that may be first emails
// to people without a good mailbox check, when the domain names none of its own
// (sender_domains.unchecked_share_pct is null). The one place the number is written.
const UncheckedFirstSharePctDefault = 5

// ShareClassUncheckedFirst is the class of a sender domain's day that first emails to people
// without a good check draw from, beside the destination groups.
const ShareClassUncheckedFirst ShareClass = "unchecked_first"

// UncheckedShareSource says where a sender domain's share comes from.
const (
	UncheckedShareSourceDomain  = "domain"
	UncheckedShareSourceDefault = "default"
)

// SilentDeliveryAfter is how old an email through an integration that reports no results
// (Postal) must be to count as delivered when it neither failed nor bounced.
const SilentDeliveryAfter = 3 * 24 * time.Hour

// acceptsAllReasons are the caveats a check carries when the receiving server accepts every
// address, so that a "valid" answer proves nothing: the code of the address check's result
// (EmailValidationReasonAcceptsAll) and the word the mailbox probe stores on a risky pass.
var acceptsAllReasons = []string{EmailValidationReasonAcceptsAll, "catch_all"}

// AcceptsAllReasons returns the reasons that say the server accepts every address.
func AcceptsAllReasons() []string {
	return append([]string(nil), acceptsAllReasons...)
}

// EmailCheck is the mailbox check an address has on its contact: the status and its reason.
// The zero value is an address with no contact, which has no good check.
type EmailCheck struct {
	Status string
	Reason string
}

// Good says the check is one to rely on: the address is valid and the check does not say that
// the server accepts every address. Risky, invalid, unchecked and empty are not good.
func (c EmailCheck) Good() bool {
	if strings.TrimSpace(c.Status) != EmailCheckStatusValid {
		return false
	}
	reason := strings.ToLower(strings.TrimSpace(c.Reason))
	for _, accepts := range acceptsAllReasons {
		if reason == accepts {
			return false
		}
	}
	return true
}

// PriorSend is one message_history row of an address, as far as a delivery is concerned.
// Silent says the row went out through an integration that reports no results (Postal).
type PriorSend struct {
	SentAt      time.Time
	DeliveredAt *time.Time
	FailedAt    *time.Time
	BouncedAt   *time.Time
	Silent      bool
}

// HasDelivery says whether anything of ours was ever delivered to the address: a row with
// delivered_at, or, for an integration that reports no results, a row sent more than
// SilentDeliveryAfter ago that neither failed nor bounced.
func HasDelivery(sends []PriorSend, now time.Time) bool {
	for _, send := range sends {
		if send.DeliveredAt != nil {
			return true
		}
		if send.Silent && send.FailedAt == nil && send.BouncedAt == nil && send.SentAt.Before(now.Add(-SilentDeliveryAfter)) {
			return true
		}
	}
	return false
}

// IsUncheckedFirst is the definition of the emails the unchecked share counts: a first email
// (delivered is false: nothing of ours was ever delivered to the address, see HasDelivery) to
// somebody with no good check (EmailCheck.Good), and not a flow of a left-out category
// (leftOut, see SendingRules.UncheckedShareLeavesOut). The SQL that marks the queue
// (repository.uncheckedFirstSQL) is tested against this function.
func IsUncheckedFirst(check EmailCheck, delivered, leftOut bool) bool {
	if leftOut || delivered {
		return false
	}
	return !check.Good()
}

// NormalizeUncheckedShareCategory is the form a category is compared in: trimmed, without capitals.
func NormalizeUncheckedShareCategory(category string) string {
	return strings.ToLower(strings.TrimSpace(category))
}

// UncheckedShareLeavesOut says whether the flows of the category are left out of the share
// under these rules (unchecked_share_skip_categories). A broadcast has no category: "" is
// never left out.
func (r SendingRules) UncheckedShareLeavesOut(category string) bool {
	category = NormalizeUncheckedShareCategory(category)
	if category == "" {
		return false
	}
	for _, skipped := range r.UncheckedShareSkipCategories {
		if NormalizeUncheckedShareCategory(skipped) == category {
			return true
		}
	}
	return false
}

// UncheckedFirstStore is what the queue worker reads and writes of the mark of the unchecked
// share besides the queue's own fetches; the email queue repository implements it. It is a
// worker dependency of its own (SetUncheckedFirstStore), so that a worker without it sends as
// it always did.
type UncheckedFirstStore interface {
	// RefreshUncheckedFirst looks at the next limit marked emails behind the id after ("" starts
	// from the first) and turns off the marks that are no longer true: a good check or a delivery
	// came in since the email was queued, or its flow's category is left out of the share now. It
	// answers how many it turned off and the id to go on from, "" when it has seen the last one. It
	// never turns a mark on, and it passes over a row somebody else holds: the next time takes it.
	RefreshUncheckedFirst(ctx context.Context, workspaceID string, skipCategories []string, after string, limit int) (changed int64, last string, err error)

	// ClearUncheckedFirst turns one row's mark off: the last look found it no longer true.
	ClearUncheckedFirst(ctx context.Context, workspaceID string, id string) error

	// UncheckedFirstFacts reads, right now, what IsUncheckedFirst needs of an address: its
	// check on the contact (the zero check when it has no contact) and its message_history rows.
	UncheckedFirstFacts(ctx context.Context, workspaceID string, email string) (EmailCheck, []PriorSend, error)
}
