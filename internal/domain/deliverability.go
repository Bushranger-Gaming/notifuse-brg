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
	Limit  int
}

// FromQuery fills the params from the request's query string.
func (p *SuppressedListParams) FromQuery(query url.Values) error {
	p.WorkspaceID = query.Get("workspace_id")
	p.Status = query.Get("status")
	p.Search = strings.TrimSpace(query.Get("search"))
	p.Cursor = query.Get("cursor")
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

// ReenableSuppressedRequest is the deliberately narrow command behind the
// Deliverability page's row action. It carries no target status because the
// only permitted transition is bounced -> active.
type ReenableSuppressedRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	ListID      string `json:"list_id"`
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
	if r.ListID == "" {
		return fmt.Errorf("list_id is required")
	}
	return nil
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

	// ReenableBounced authenticates and performs the narrow bounced -> active transition.
	ReenableBounced(ctx context.Context, workspaceID, email, listID string) error
}
