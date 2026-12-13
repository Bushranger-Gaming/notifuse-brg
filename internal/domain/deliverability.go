package domain

import (
	"context"
	"encoding/base64"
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
	// RestoreStatus is set on a bounced row of a page grouped by address: the status
	// re-enabling it would restore (active, or pending for a double opt-in never
	// confirmed). Empty on a bounced row means its history does not show it was subscribed
	// before the bounce, so re-enabling it is refused.
	RestoreStatus string `json:"restore_status,omitempty"`
}

// DeliverabilityStatsParams is a date range, inclusive. From and To carry calendar dates
// (their clock is midnight UTC); Timezone says on whose calendar, and is UTC when empty.
type DeliverabilityStatsParams struct {
	WorkspaceID string
	From        time.Time
	To          time.Time
	Timezone    string
}

// Zone is the IANA name of the calendar the dates are read on.
func (p DeliverabilityStatsParams) Zone() string {
	if p.Timezone == "" {
		return "UTC"
	}
	return p.Timezone
}

// Bounds are the first instant of From and the first instant after To, on the calendar of the
// zone. A zone that cannot be loaded reads as UTC.
func (p DeliverabilityStatsParams) Bounds() (time.Time, time.Time) {
	loc, err := time.LoadLocation(p.Zone())
	if err != nil {
		loc = time.UTC
	}
	return time.Date(p.From.Year(), p.From.Month(), p.From.Day(), 0, 0, 0, 0, loc),
		time.Date(p.To.Year(), p.To.Month(), p.To.Day()+1, 0, 0, 0, 0, loc)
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
	if err := validateSuppressedCursor(p.Group, p.Cursor); err != nil {
		return err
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

// suppressedCursorPayload is the JSON a cursor of the suppressed table carries, in URL-safe
// base64: the address, and, for a page of single (address, list) rows, the list id of the
// last row. A page grouped by address ends on an address, so its cursor has no list id.
type suppressedCursorPayload struct {
	Email  string `json:"e"`
	ListID string `json:"l"`
}

// validateSuppressedCursor refuses a cursor that is not one this table issued for this
// kind of page, so a bad cursor is a 400 from the request, not a 500 from the query: it
// must be base64 of that JSON, name an address, and carry a list id exactly when the page
// is not grouped by address. A flat cursor handed to a grouped page would otherwise resume
// after the address and silently drop its remaining lists.
func validateSuppressedCursor(group, cursor string) error {
	if cursor == "" {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return fmt.Errorf("invalid cursor")
	}
	var payload suppressedCursorPayload
	if err := json.Unmarshal(decoded, &payload); err != nil || payload.Email == "" {
		return fmt.Errorf("invalid cursor")
	}
	grouped := group == SuppressedGroupByEmail
	if grouped && payload.ListID != "" {
		return fmt.Errorf("invalid cursor: it belongs to a page that is not grouped by address")
	}
	if !grouped && payload.ListID == "" {
		return fmt.Errorf("invalid cursor")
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
// only permitted transition is bounced -> the status the membership had before
// the bounce, which is active or pending (a double opt-in never confirmed).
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
	// ReenableOutcomeReenabled: the membership was bounced and is back at the status it
	// had before the bounce (active, or pending for a double opt-in never confirmed).
	ReenableOutcomeReenabled ReenableOutcome = "reenabled"
	// ReenableOutcomeRefused: the membership was left alone. It is not bounced any more (a
	// complaint, an unsubscribe or an earlier re-enable got there first), or it is bounced
	// but its history does not show it was active or pending before the bounce, so
	// re-enabling it could subscribe someone who opted out. Reason says which.
	ReenableOutcomeRefused ReenableOutcome = "refused"
	// ReenableOutcomeNotFound: the address has no live membership on the list.
	ReenableOutcomeNotFound ReenableOutcome = "not_found"
	// ReenableOutcomeFailed: the change could not be made because of a server error;
	// nothing was changed on this list. A request with such a list is answered 500.
	ReenableOutcomeFailed ReenableOutcome = "failed"
)

// ReenableListResult is the outcome for one list. Lists are judged one by one: a
// list that cannot be re-enabled never stops the others.
type ReenableListResult struct {
	ListID  string          `json:"list_id"`
	Outcome ReenableOutcome `json:"outcome"`
	// Status is the status the membership came back to when it was re-enabled, or the
	// status it has when it was refused.
	Status ContactListStatus `json:"status,omitempty"`
	// Reason says why a list was refused, in words an operator can act on.
	Reason string `json:"reason,omitempty"`
}

// ReenableSuppressedResponse answers a re-enable request. Success is true only when
// every requested list was re-enabled.
type ReenableSuppressedResponse struct {
	Success bool                 `json:"success"`
	Results []ReenableListResult `json:"results"`
}

// ReenableFailedError is returned with the results of a re-enable request in which at
// least one list failed on a server error rather than being refused. The lists that did
// go through are in the results and stay re-enabled.
type ReenableFailedError struct {
	Results []ReenableListResult
	Err     error
}

func (e *ReenableFailedError) Error() string {
	return fmt.Sprintf("failed to re-enable a bounced contact: %v", e.Err)
}

func (e *ReenableFailedError) Unwrap() error { return e.Err }

// SuppressionReenableRefused reports a membership that cannot take the narrow
// bounced -> previous status transition: either it is not bounced, or it is
// but the status it had before the bounce cannot be established.
type SuppressionReenableRefused struct {
	Status ContactListStatus
	// Reason, when set, is the whole message. It is set for a bounced membership
	// whose history does not say it was active or pending before the bounce.
	Reason string
}

func (e *SuppressionReenableRefused) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return fmt.Sprintf("only bounced contacts can be re-enabled; current status is %s", e.Status)
}

// SuppressionReenablePriorStatusUnknown is the refusal for a bounced membership
// that has no record of having been active or pending before the bounce. Older
// bounces overwrote an unsubscribe or an unconfirmed double opt-in with 'bounced',
// so making such a membership active could subscribe someone who opted out.
func SuppressionReenablePriorStatusUnknown() *SuppressionReenableRefused {
	return &SuppressionReenableRefused{
		Status: ContactListStatusBounced,
		Reason: "this contact is bounced, but its history does not show that it was subscribed " +
			"(active) or awaiting confirmation (pending) before the bounce, so it may have " +
			"unsubscribed: it is not re-enabled automatically. Ask the contact to subscribe again.",
	}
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

	// ReenableBounced atomically changes one live bounced membership back to the status
	// it had before the bounce (active, or pending for a double opt-in never confirmed)
	// and returns that status. It refuses a membership whose prior status it cannot
	// establish from the contact's timeline.
	ReenableBounced(ctx context.Context, workspaceID, email, listID string) (ContactListStatus, error)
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

	// ReenableBounced authenticates and moves each requested list from bounced back to the
	// status it had before the bounce, one by one, and reports each list's outcome. An error
	// is returned when the call as a whole is refused (permissions), or as a
	// *ReenableFailedError, with the results, when a list failed on a server error.
	ReenableBounced(ctx context.Context, workspaceID, email string, listIDs []string) ([]ReenableListResult, error)
}
