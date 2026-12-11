package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

//go:generate mockgen -destination mocks/mock_sender_domain_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain SenderDomainRepository
//go:generate mockgen -destination mocks/mock_sender_domain_service.go -package mocks github.com/Notifuse/notifuse/internal/domain SenderDomainService

// The sender domain is the level between the workspace and the flow step: every sending
// domain of the workspace's email integrations gets one record, which holds the cap its
// sends are held to per day, the warm-up state that moves that cap day by day, and the
// blocklist verdicts of the domain checkers. The record is the one home of those numbers:
// the warm-up controller writes its decision through senderDomains.update, and the console
// reads (and edits what a person may edit) on the Sender domains page.

// SenderDomainCapWindow is the window a sender domain's daily cap is counted over: a
// sliding day, in the engine's existing destination throttle.
const SenderDomainCapWindow = 24 * time.Hour

// SenderDomainSeedDailyCap is the cap a domain is seeded with: today's effective
// per-domain pace, so the day the record appears changes no workspace's pace.
const SenderDomainSeedDailyCap = 480

// MaxSenderDomainReason is the most characters the free-text warm-up reason of a sender
// domain may hold, once trimmed.
const MaxSenderDomainReason = 500

// Warm-up statuses, the same words the warm-up controller uses for its senders.
const (
	SenderWarmupStatusWarming     = "warming"
	SenderWarmupStatusHeld        = "held"
	SenderWarmupStatusSteppedBack = "stepped_back"
	SenderWarmupStatusWarm        = "warm"
	SenderWarmupStatusOff         = "off"
)

// SenderWarmupStatuses is every status a sender domain's warm-up can be in.
var SenderWarmupStatuses = []string{
	SenderWarmupStatusWarming,
	SenderWarmupStatusHeld,
	SenderWarmupStatusSteppedBack,
	SenderWarmupStatusWarm,
	SenderWarmupStatusOff,
}

// Blocklist statuses: what the domain checkers (DBL, SURBL) last said about the domain.
const (
	SenderDomainBlocklistListed = "listed"
	SenderDomainBlocklistClear  = "clear"
)

// SenderDomain is one sending domain's pace and health. The warm-up and blocklist fields
// are NULL until the controller that owns them writes the first value; a domain with no
// record at all sends as it always did, uncapped by this table.
type SenderDomain struct {
	// Domain is the lower-cased mail domain after the "@" of the senders it covers.
	Domain string `json:"domain"`
	// DailyCap is the most emails the domain may send in any sliding
	// SenderDomainCapWindow. Zero stops its mail until the cap is raised.
	DailyCap int `json:"daily_cap"`
	// WarmupDay is which day of the ramp the domain is on, from 1.
	WarmupDay *int `json:"warmup_day,omitempty"`
	// WarmupStatus is one of SenderWarmupStatuses.
	WarmupStatus *string `json:"warmup_status,omitempty"`
	// WarmupGatesEnabled says whether the domain's cap grows only on a healthy day.
	WarmupGatesEnabled *bool `json:"warmup_gates_enabled,omitempty"`
	// WarmupHold says the controller asked for the cap to be held where it is.
	WarmupHold *bool `json:"warmup_hold,omitempty"`
	// WarmupStartDate is the Brisbane day the ramp started.
	WarmupStartDate *time.Time `json:"warmup_start_date,omitempty"`
	// LastReason is why the last warm-up decision was what it was.
	LastReason *string `json:"last_reason,omitempty"`
	// BlocklistStatus, BlocklistSince and BlocklistCheckedAt are the domain checkers'
	// verdict, when it was reached, and when it was last looked at. Written by the
	// blocklist check through the same route, read-only in the console: nobody "edits"
	// a listing.
	BlocklistStatus    *string    `json:"blocklist_status,omitempty"`
	BlocklistSince     *time.Time `json:"blocklist_since,omitempty"`
	BlocklistCheckedAt *time.Time `json:"blocklist_checked_at,omitempty"`
	// VendorInfo is what the provider's own API says about the domain (UniOne's limits,
	// for example), refreshed by the sync. Read-only everywhere in this app.
	VendorInfo json.RawMessage `json:"vendor_info,omitempty"`
	// UpdatedAt and UpdatedBy say who wrote the record last.
	UpdatedAt time.Time `json:"updated_at"`
	// UpdatedBy names the caller that wrote the record last: a user id or an API key id.
	UpdatedBy string `json:"updated_by"`
}

// SenderDomainStats is a domain's sends of one window, read from message_history.
type SenderDomainStats struct {
	Sent      int `json:"sent"`
	Delivered int `json:"delivered"`
	Deferred  int `json:"deferred"`
	Bounced   int `json:"bounced"`
}

// SenderDomainUse names one place a domain is sent from: the integration and the sender
// addresses of it that sit on the domain.
type SenderDomainUse struct {
	IntegrationID   string   `json:"integration_id"`
	IntegrationName string   `json:"integration_name"`
	SenderAddresses []string `json:"sender_addresses"`
}

// useOf returns the entry of the integration, or nil when it does not send from the
// domain.
func (v *SenderDomainView) UseOf(integrationID string) *SenderDomainUse {
	for i := range v.Integrations {
		if v.Integrations[i].IntegrationID == integrationID {
			return &v.Integrations[i]
		}
	}
	return nil
}

// SenderPoolKind says what kind of send holds a sender pool.
const (
	SenderPoolKindBroadcast  = "broadcast"
	SenderPoolKindAutomation = "automation"
)

// SenderDomainPool names one sender pool that sends from a domain: the broadcast or the
// automation whose pool has a sender on it.
type SenderDomainPool struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SenderPoolUser is a broadcast or an automation with a sender pool, and the ids of the
// senders in it, as the repository reads them.
type SenderPoolUser struct {
	Kind      string
	ID        string
	Name      string
	SenderIDs []string
}

// SenderDomainView is a record as the Sender domains page reads it: the stored fields,
// which integrations send from the domain, and its last 24 hours.
type SenderDomainView struct {
	SenderDomain
	// HasRecord says whether a sender_domains row holds the domain. A domain without one
	// is shown with the seed values but is not capped: it sends as it always did until
	// someone writes its first record.
	HasRecord bool `json:"has_record"`
	// Integrations is every email integration with a sender on the domain, so the page
	// can say what uses it.
	Integrations []SenderDomainUse `json:"integrations"`
	// Pools is every broadcast and automation, not finished or deleted, whose sender pool
	// has a sender on the domain.
	Pools []SenderDomainPool `json:"pools"`
	// Last24h is the domain's sends of the day behind now.
	Last24h SenderDomainStats `json:"last_24h"`
}

// senderDomainSpace is the whitespace trimmed off an address and off a domain: the ASCII
// set, which the SQL that reads the same From addresses out of the queue and message_history
// (repository.senderDomainOfSQL) trims too, so both read one domain out of one address.
const senderDomainSpace = " \t\r\n\v\f"

// SenderDomainOfEmail returns the lower-cased mail domain after the LAST "@" of an
// address, or "" for an address with none. The last "@" is the one that starts the domain:
// a quoted local part may hold others ("a@b"@example.com is mail for example.com). It is
// the one reading of a From address's domain: the sends are counted under it (the worker),
// the page and the restart read the day's sends by it (the repository's SQL mirrors it and a
// test pins the two together), and the seed of the migration takes it from the senders.
func SenderDomainOfEmail(email string) string {
	email = strings.Trim(email, senderDomainSpace)
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return strings.ToLower(email[at+1:])
}

// NormalizeSenderDomain is the key a mail domain is stored and counted under: trimmed and
// lower-cased, as SenderDomainOfEmail returns it.
func NormalizeSenderDomain(name string) string {
	return strings.ToLower(strings.Trim(name, senderDomainSpace))
}

// WarmupOn reports whether the record's warm-up is in force: a status is set and it names
// a domain still on the ramp. A domain that is warm, or was never added, is not on it.
func (r *SenderDomain) WarmupOn() bool {
	if r.WarmupStatus == nil {
		return false
	}
	switch *r.WarmupStatus {
	case SenderWarmupStatusWarming, SenderWarmupStatusHeld, SenderWarmupStatusSteppedBack:
		return true
	}
	return false
}

// UpdateSenderDomainRequest writes one sender domain's editable fields. A field left out
// is left as it is; the blocklist fields and vendor_info are written only by an API key
// (the blocklist check and the sync), never from the console.
type UpdateSenderDomainRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Domain      string `json:"domain"`

	DailyCap           *int       `json:"daily_cap,omitempty"`
	WarmupDay          *int       `json:"warmup_day,omitempty"`
	WarmupStatus       *string    `json:"warmup_status,omitempty"`
	WarmupGatesEnabled *bool      `json:"warmup_gates_enabled,omitempty"`
	WarmupHold         *bool      `json:"warmup_hold,omitempty"`
	WarmupStartDate    *time.Time `json:"warmup_start_date,omitempty"`
	LastReason         *string    `json:"last_reason,omitempty"`

	// WarmupTargetCap bounds DailyCap while the domain's warm-up is on. It is not
	// stored: the ramp's numbers live with the warm-up controller until they move into
	// the sending rules, so the caller that knows the target (the controller) passes it
	// and every other caller is not bound by a number this app does not have.
	WarmupTargetCap *int `json:"warmup_target_cap,omitempty"`

	BlocklistStatus    *string         `json:"blocklist_status,omitempty"`
	BlocklistSince     *time.Time      `json:"blocklist_since,omitempty"`
	BlocklistCheckedAt *time.Time      `json:"blocklist_checked_at,omitempty"`
	VendorInfo         json.RawMessage `json:"vendor_info,omitempty"`
}

// WritableOnlyByAPIKey reports whether the request touches a field the console may not
// write: the blocklist verdicts and the vendor's own view of the domain.
func (r *UpdateSenderDomainRequest) WritableOnlyByAPIKey() bool {
	return r.BlocklistStatus != nil || r.BlocklistSince != nil ||
		r.BlocklistCheckedAt != nil || len(r.VendorInfo) > 0
}

// Validate checks the request's own fields, whatever the stored record says.
func (r *UpdateSenderDomainRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	domain := NormalizeSenderDomain(r.Domain)
	if domain == "" || strings.ContainsAny(domain, "@ \t") {
		return fmt.Errorf("domain must be a mail domain, for example mail.example.com")
	}
	if r.DailyCap != nil && *r.DailyCap < 0 {
		return fmt.Errorf("daily_cap must be at least 0")
	}
	if r.WarmupDay != nil && *r.WarmupDay < 0 {
		return fmt.Errorf("warmup_day must be at least 0")
	}
	if r.WarmupTargetCap != nil && *r.WarmupTargetCap < 0 {
		return fmt.Errorf("warmup_target_cap must be at least 0")
	}
	if r.WarmupStatus != nil && !knownSenderWarmupStatus(*r.WarmupStatus) {
		return fmt.Errorf("warmup_status must be one of %s", strings.Join(SenderWarmupStatuses, ", "))
	}
	if r.BlocklistStatus != nil && !knownSenderBlocklistStatus(*r.BlocklistStatus) {
		return fmt.Errorf("blocklist_status must be %q or %q", SenderDomainBlocklistListed, SenderDomainBlocklistClear)
	}
	if r.LastReason != nil && utf8.RuneCountInString(strings.TrimSpace(*r.LastReason)) > MaxSenderDomainReason {
		return fmt.Errorf("last_reason must be at most %d characters", MaxSenderDomainReason)
	}
	if len(r.VendorInfo) > 0 && !json.Valid(r.VendorInfo) {
		return fmt.Errorf("vendor_info must be valid JSON")
	}
	return nil
}

func knownSenderWarmupStatus(status string) bool {
	for _, known := range SenderWarmupStatuses {
		if status == known {
			return true
		}
	}
	return false
}

func knownSenderBlocklistStatus(status string) bool {
	return status == SenderDomainBlocklistListed || status == SenderDomainBlocklistClear
}

// AppliedTo answers the record the request makes of existing: every field it names
// replaced, the ones it leaves out kept. A record that does not exist yet is seeded with
// today's pace, the same cap the migration seeds, so the first edit of a domain never
// changes its pace by accident.
func (r *UpdateSenderDomainRequest) AppliedTo(existing *SenderDomain, now time.Time, updatedBy string) SenderDomain {
	record := SenderDomain{
		Domain:   NormalizeSenderDomain(r.Domain),
		DailyCap: SenderDomainSeedDailyCap,
	}
	if existing != nil {
		record.DailyCap = existing.DailyCap
		record.WarmupDay = existing.WarmupDay
		record.WarmupStatus = existing.WarmupStatus
		record.WarmupGatesEnabled = existing.WarmupGatesEnabled
		record.WarmupHold = existing.WarmupHold
		record.WarmupStartDate = existing.WarmupStartDate
		record.LastReason = existing.LastReason
		record.BlocklistStatus = existing.BlocklistStatus
		record.BlocklistSince = existing.BlocklistSince
		record.BlocklistCheckedAt = existing.BlocklistCheckedAt
		record.VendorInfo = existing.VendorInfo
	}
	if r.DailyCap != nil {
		record.DailyCap = *r.DailyCap
	}
	if r.WarmupDay != nil {
		record.WarmupDay = r.WarmupDay
	}
	if r.WarmupStatus != nil {
		record.WarmupStatus = r.WarmupStatus
	}
	if r.WarmupGatesEnabled != nil {
		record.WarmupGatesEnabled = r.WarmupGatesEnabled
	}
	if r.WarmupHold != nil {
		record.WarmupHold = r.WarmupHold
	}
	if r.WarmupStartDate != nil {
		record.WarmupStartDate = r.WarmupStartDate
	}
	if r.LastReason != nil {
		reason := strings.TrimSpace(*r.LastReason)
		record.LastReason = &reason
	}
	if r.BlocklistStatus != nil {
		record.BlocklistStatus = r.BlocklistStatus
	}
	if r.BlocklistSince != nil {
		record.BlocklistSince = r.BlocklistSince
	}
	if r.BlocklistCheckedAt != nil {
		record.BlocklistCheckedAt = r.BlocklistCheckedAt
	}
	if len(r.VendorInfo) > 0 {
		record.VendorInfo = r.VendorInfo
	}
	record.UpdatedAt = now
	record.UpdatedBy = updatedBy
	return record
}

// CheckWarmupTarget refuses the record the request makes when its warm-up is on and its cap is
// over the warm-up target the caller passed. The target stays with the warm-up controller until
// its numbers move into the sending rules, so a request that does not pass one is not bound by
// a number this app does not have.
func (r *UpdateSenderDomainRequest) CheckWarmupTarget(record *SenderDomain) error {
	if r.WarmupTargetCap != nil && record.WarmupOn() && record.DailyCap > *r.WarmupTargetCap {
		return NewValidationError(fmt.Sprintf(
			"daily_cap must be at most the warm-up target %d while the domain is warming up", *r.WarmupTargetCap))
	}
	return nil
}

// SenderDomainRepository reads and writes the workspace's sender_domains table.
type SenderDomainRepository interface {
	// List returns every stored record, by domain.
	List(ctx context.Context, workspaceID string) ([]SenderDomain, error)
	// Get returns one record, or nil when the domain has none.
	Get(ctx context.Context, workspaceID, domain string) (*SenderDomain, error)
	// Patch writes the fields the request names of one domain's record, and only those, in
	// one transaction that holds the row's lock from the read of what is there to the commit:
	// two writers at once (the warm-up controller, the domain check, a person in the console)
	// each change their own fields on top of the other's, and none writes back a stale
	// copy of a field it did not name. A domain with no record is created at the seed cap in
	// the same transaction, so a refused request creates nothing. The request's warm-up target
	// is checked against the record it would make, under the lock. It answers the record as it
	// was just before (nil when there was none) and as it is committed, which is what the audit
	// log records.
	Patch(ctx context.Context, workspaceID string, req *UpdateSenderDomainRequest, now time.Time, updatedBy string) (before, after *SenderDomain, err error)
	// DailyCaps returns the cap of every domain that has a record. A domain absent from
	// the answer sends as it always did.
	DailyCaps(ctx context.Context, workspaceID string) (map[string]int, error)
	// PoolUsers returns every broadcast not yet finished and every automation not deleted
	// that has a sender pool, with the ids of the senders in it.
	PoolUsers(ctx context.Context, workspaceID string) ([]SenderPoolUser, error)
	// SendTimesSince returns, for each of the domains given, when its messages were sent
	// from the given moment on, oldest first, read from message_history by the From address.
	// It is what the destination throttle starts a domain's day from after a restart: its
	// history is kept in memory, and a day is longer than a process lives.
	SendTimesSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string][]time.Time, error)
	// StatsSince returns each domain's sends from the given moment on, read from
	// message_history by the From address of its messages.
	StatsSince(ctx context.Context, workspaceID string, since time.Time) (map[string]SenderDomainStats, error)
}

// SenderDomainService is the sender domains API.
type SenderDomainService interface {
	// List answers every sending domain of the workspace's email integrations: the
	// stored record where there is one, the seed values where there is not, with the
	// integrations that use the domain and its last 24 hours.
	List(ctx context.Context, workspaceID string) ([]SenderDomainView, error)
	// Update writes the request's fields of one domain and answers the record now in
	// force. The blocklist fields and vendor_info are refused unless the caller is an
	// API key.
	Update(ctx context.Context, req UpdateSenderDomainRequest) (*SenderDomain, error)
}
