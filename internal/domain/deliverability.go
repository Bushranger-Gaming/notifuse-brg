package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/asaskevich/govalidator"
)

// Deliverability: what the console's Deliverability page reads. Sent, delivered,
// hard-bounce and complaint counts come from message_history, whose columns the
// provider webhook path and the delivery-event ingest both write; soft bounces
// are recorded only as inbound_webhook_events, so their count is read from there.

// DeliverabilityDay is one day's delivery outcome. Days with no rows at all are
// absent from the result. The counts are whole messages, not rates: the console
// divides by Sent itself, so it can show a dash for a day that sent nothing.
type DeliverabilityDay struct {
	Date       string `json:"date"` // YYYY-MM-DD, UTC
	Sent       int    `json:"sent"`
	Delivered  int    `json:"delivered"`
	BounceHard int    `json:"bounce_hard"`
	BounceSoft int    `json:"bounce_soft"`
	Complaint  int    `json:"complaint"`
}

// BounceReasonCount is one distinct bounce explanation and how often it occurred.
type BounceReasonCount struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// SuppressedContact is one contact-list row a delivery outcome took out of the
// sending audience: bounced, complained, or unsubscribed.
type SuppressedContact struct {
	Email    string     `json:"email"`
	ListID   string     `json:"list_id"`
	ListName string     `json:"list_name,omitempty"`
	Status   string     `json:"status"`
	Reason   string     `json:"reason,omitempty"`
	Date     *time.Time `json:"date,omitempty"`
}

// DeliverabilityStatsParams is a date range, inclusive, in UTC dates.
type DeliverabilityStatsParams struct {
	WorkspaceID string
	From        time.Time
	To          time.Time
}

// SuppressedListParams filters and pages the suppressed table.
type SuppressedListParams struct {
	WorkspaceID string
	// Status selects the tab: "suppressed" (bounced or complained) or "unsubscribed".
	Status string
	Search string
	Cursor string
	// Limit is rows per page, or addresses per page when Group is "email".
	Limit int
	// Group is "" for one row per (address, list), or "email" for one entry per
	// address with its lists inside it, so an address on many lists is not split
	// across pages.
	Group string
}

// SuppressedGroupByEmail is the Group value that returns one entry per address.
const SuppressedGroupByEmail = "email"

// FromQuery fills the params from the request's query string.
func (p *SuppressedListParams) FromQuery(query url.Values) error {
	p.WorkspaceID = query.Get("workspace_id")
	p.Status = query.Get("status")
	p.Search = strings.TrimSpace(query.Get("search"))
	p.Cursor = query.Get("cursor")
	p.Group = query.Get("group")
	if limit := query.Get("limit"); limit != "" {
		var n int
		if err := json.Unmarshal([]byte(limit), &n); err != nil {
			return fmt.Errorf("invalid limit value: %s", limit)
		}
		p.Limit = n
	}
	return p.Validate()
}

func (p *SuppressedListParams) Validate() error {
	if p.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	switch p.Status {
	case "", "suppressed", "unsubscribed":
	default:
		return fmt.Errorf("invalid status: %s", p.Status)
	}
	switch p.Group {
	case "", SuppressedGroupByEmail:
	default:
		return fmt.Errorf("invalid group: %s", p.Group)
	}
	if p.Limit < 0 {
		return fmt.Errorf("limit cannot be negative")
	}
	if p.Limit > 100 {
		p.Limit = 100
	}
	if p.Limit == 0 {
		p.Limit = 20
	}
	return nil
}

// SuppressedListResult is a page of the suppressed table.
type SuppressedListResult struct {
	Contacts   []*SuppressedContact `json:"contacts"`
	NextCursor string               `json:"next_cursor,omitempty"`
	HasMore    bool                 `json:"has_more"`
}

// SuppressedAddress is one email address of the suppressed table with every list
// that put it there. A hard bounce marks every list the address is on, so the
// per-list rows of one address are shown together.
type SuppressedAddress struct {
	Email string `json:"email"`
	// Status is the one status every list of the address shares, or
	// SuppressedStatusMixed when they differ.
	Status    string `json:"status"`
	ListCount int    `json:"list_count"`
	// Reason is the most recent reason any of the lists recorded.
	Reason string `json:"reason,omitempty"`
	// Date is the most recent change among the lists.
	Date  *time.Time           `json:"date,omitempty"`
	Lists []*SuppressedContact `json:"lists"`
}

// SuppressedStatusMixed is the status of an address whose lists differ.
const SuppressedStatusMixed = "mixed"

// SuppressedAddressResult is a page of the table grouped by address. The cursor
// names the last address of the page, so an address is never split across pages.
type SuppressedAddressResult struct {
	Addresses  []*SuppressedAddress `json:"addresses"`
	NextCursor string               `json:"next_cursor,omitempty"`
	HasMore    bool                 `json:"has_more"`
}

// maxReenableLists bounds one re-enable call: an address is on a handful of lists,
// and a longer array is a mistake or an attempt to hold the row locks for long.
const maxReenableLists = 100

// ReenableSuppressedRequest is the deliberately narrow command behind the
// Deliverability page's row action. It carries no target status because the
// only permitted transition is bounced -> active.
type ReenableSuppressedRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	// ListIDs are the lists to re-enable the address on: one or many, each judged on
	// its own. ListID is the single-list form older callers send; Validate folds it
	// into ListIDs.
	ListIDs []string `json:"list_ids,omitempty"`
	ListID  string   `json:"list_id,omitempty"`
}

func (r *ReenableSuppressedRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	r.Email = NormalizeEmail(r.Email)
	if r.Email == "" {
		return fmt.Errorf("email is required")
	}
	if !govalidator.IsEmail(r.Email) {
		return fmt.Errorf("invalid email format: %s", r.Email)
	}
	seen := make(map[string]bool, len(r.ListIDs)+1)
	listIDs := make([]string, 0, len(r.ListIDs)+1)
	for _, listID := range append(append([]string{}, r.ListIDs...), r.ListID) {
		if listID == "" || seen[listID] {
			continue
		}
		seen[listID] = true
		listIDs = append(listIDs, listID)
	}
	if len(listIDs) == 0 {
		return fmt.Errorf("list_ids is required")
	}
	if len(listIDs) > maxReenableLists {
		return fmt.Errorf("at most %d lists can be re-enabled at once", maxReenableLists)
	}
	r.ListIDs = listIDs
	r.ListID = ""
	return nil
}

// ReenableOutcome is what happened to one list of a re-enable request.
type ReenableOutcome string

const (
	// ReenableOutcomeReenabled: the membership was bounced and is active again.
	ReenableOutcomeReenabled ReenableOutcome = "reenabled"
	// ReenableOutcomeRefused: the membership is not bounced any more (a complaint, an
	// unsubscribe or an earlier re-enable got there first), so it was left alone.
	ReenableOutcomeRefused ReenableOutcome = "refused"
	// ReenableOutcomeNotFound: the address has no live membership on the list.
	ReenableOutcomeNotFound ReenableOutcome = "not_found"
	// ReenableOutcomeFailed: the change could not be made; nothing was changed.
	ReenableOutcomeFailed ReenableOutcome = "failed"
)

// ReenableListResult is the outcome for one list. Lists are judged one by one: a
// list that cannot be re-enabled never stops the others.
type ReenableListResult struct {
	ListID  string          `json:"list_id"`
	Outcome ReenableOutcome `json:"outcome"`
	// Status is the membership's current status, given when the list was refused.
	Status ContactListStatus `json:"status,omitempty"`
}

// ReenableSuppressedResponse answers a re-enable request. Success is true only when
// every requested list was re-enabled.
type ReenableSuppressedResponse struct {
	Success bool                 `json:"success"`
	Results []ReenableListResult `json:"results"`
}

// SuppressionReenableRefused reports a membership whose current state cannot
// take the narrow bounced -> active transition.
type SuppressionReenableRefused struct {
	Status ContactListStatus
}

func (e *SuppressionReenableRefused) Error() string {
	return fmt.Sprintf("only bounced contacts can be re-enabled; current status is %s", e.Status)
}

// DeliverabilityRepository reads the deliverability queries' tables.
type DeliverabilityRepository interface {
	// DailyStats returns one row per UTC day in [from, to] that sent anything.
	DailyStats(ctx context.Context, workspaceID string, params DeliverabilityStatsParams) ([]DeliverabilityDay, error)

	// TopBounceReasons returns the most frequent bounce explanations of events in
	// the range, most frequent first.
	TopBounceReasons(ctx context.Context, workspaceID string, params DeliverabilityStatsParams, limit int) ([]BounceReasonCount, error)

	// ListSuppressed pages the suppressed contacts of the requested tab.
	ListSuppressed(ctx context.Context, workspaceID string, params SuppressedListParams) (*SuppressedListResult, error)

	// ListSuppressedByAddress pages the same rows one entry per address, paged by
	// address so an address is never split across two pages.
	ListSuppressedByAddress(ctx context.Context, workspaceID string, params SuppressedListParams) (*SuppressedAddressResult, error)

	// ReenableBounced atomically changes one live bounced membership to active.
	ReenableBounced(ctx context.Context, workspaceID, email, listID string) error
}

// DeliverabilityServiceInterface is what the HTTP handler consumes.
type DeliverabilityServiceInterface interface {
	// DailyStats authenticates the caller and returns the per-day counts.
	DailyStats(ctx context.Context, workspaceID string, params DeliverabilityStatsParams) ([]DeliverabilityDay, error)

	// TopBounceReasons authenticates the caller and returns the top reasons.
	TopBounceReasons(ctx context.Context, workspaceID string, params DeliverabilityStatsParams, limit int) ([]BounceReasonCount, error)

	// ListSuppressed authenticates the caller and pages the suppressed table.
	ListSuppressed(ctx context.Context, workspaceID string, params SuppressedListParams) (*SuppressedListResult, error)

	// ListSuppressedByAddress authenticates the caller and pages the suppressed table
	// one entry per address.
	ListSuppressedByAddress(ctx context.Context, workspaceID string, params SuppressedListParams) (*SuppressedAddressResult, error)

	// ReenableBounced authenticates and performs the narrow bounced -> active
	// transition on each requested list, one by one, and reports each list's outcome.
	// An error is returned only when the call as a whole is refused (permissions).
	ReenableBounced(ctx context.Context, workspaceID, email string, listIDs []string) ([]ReenableListResult, error)
}
