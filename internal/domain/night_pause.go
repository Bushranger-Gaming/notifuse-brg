package domain

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

//go:generate mockgen -destination mocks/mock_night_pause_repository.go -package mocks github.com/Notifuse/notifuse/internal/domain NightPauseRepository

// The night pause holds marketing mail (flows and broadcasts) inside the hours its owners
// named, so that nothing of it leaves at night. Three levels carry a setting — the campaign
// (a flow or a broadcast), the sender domain, the workspace — and the most specific one
// wins; a level without a setting of its own follows the level above. Transactional mail,
// the SMTP bridge, system mail and the console's test sends never go through the queue
// worker, so the pause never touches them.

// The kinds of their own setting a row of night_pauses is.
const (
	NightPauseKindSender     = "sender"
	NightPauseKindAutomation = "automation"
	NightPauseKindBroadcast  = "broadcast"
)

// The modes a setting takes. "follow" is a request's word only: it deletes the row, so the
// level follows the one above; no row ever stores it.
const (
	NightPauseModeHours  = "hours"
	NightPauseModeNever  = "never"
	NightPauseModeFollow = "follow"
)

// Which level's setting is in force.
const (
	NightPauseSourceCampaign  = "campaign"
	NightPauseSourceSender    = "sender"
	NightPauseSourceWorkspace = "workspace"
	// NightPauseSourceAll is the pause of all marketing (MarketingPause): it has no end of its own.
	NightPauseSourceAll = "all"
)

// NightPauseRule is the pause of the workspace, the sending rule "night_pause": the mode,
// the hours and the time zone they are read in. A sender's or a campaign's own hours are
// read in this rule's time zone, so the zone lives here alone.
type NightPauseRule struct {
	// Mode is "hours" (the pause holds inside From-To) or "never" (no pause at all).
	Mode string `json:"mode"`
	// From and To are "HH:MM". From may be later than To: the pause then runs over
	// midnight. From equal to To is refused, so a window always has a length.
	From string `json:"from"`
	To   string `json:"to"`
	// TimeZone is the IANA zone the hours are read in. The 5% stop, the warm-up and the
	// daily caps never read it: their day stays the UTC sending day.
	TimeZone string `json:"time_zone"`
	// AllPaused is set on the workspace rule while all marketing is paused
	// (SendingRules.MarketingPause): it holds every send, whatever any level's own setting says. It is
	// the answer of the moment, read by EffectiveSendingRules, and never stored or answered here.
	AllPaused bool `json:"-"`
}

// DefaultNightPauseRule is the pause a workspace runs on until its owners change it: no
// marketing mail between 01:00 and 08:00, Australia/Brisbane (Kanga's and Judge's zone; the
// zone has no summer time, so the hours never move).
func DefaultNightPauseRule() NightPauseRule {
	return NightPauseRule{Mode: NightPauseModeHours, From: "01:00", To: "08:00", TimeZone: "Australia/Brisbane"}
}

// parseClockTime reads "HH:MM" as hours and minutes of a day, 00:00 to 23:59. Anything but
// two digits, a colon and two digits that make a real time of day is refused, the way
// ParseSendingDayResetUTC refuses it: "01:0" and "1:00" must not pass for "01:00", or two
// texts would name one time and slip past the check that from and to differ.
func parseClockTime(v string) (int, int, error) {
	if len(v) != 5 || v[2] != ':' {
		return 0, 0, fmt.Errorf("%q is not a time of day written as HH:MM", v)
	}
	parsed, err := time.Parse("15:04", v)
	if err != nil {
		return 0, 0, fmt.Errorf("%q is not a time of day written as HH:MM", v)
	}
	return parsed.Hour(), parsed.Minute(), nil
}

// Validate holds the rule to what can be stored. "never" needs no hours; "hours" needs two
// times of day that are not the same. The time zone is required and checked in both modes:
// a sender's and a campaign's own hours are read in it, so a rule without one cannot say
// what its windows are even while it pauses nothing. A document that leaves the zone out
// gets the default through the defaults (SendingRules.UnmarshalJSON), never through here.
func (r NightPauseRule) Validate() error {
	switch r.Mode {
	case NightPauseModeNever:
	case NightPauseModeHours:
	default:
		return fmt.Errorf("mode must be %q or %q", NightPauseModeHours, NightPauseModeNever)
	}
	if r.Mode == NightPauseModeHours {
		if _, _, err := parseClockTime(r.From); err != nil {
			return fmt.Errorf("from: %w", err)
		}
		if _, _, err := parseClockTime(r.To); err != nil {
			return fmt.Errorf("to: %w", err)
		}
		if r.From == r.To {
			return fmt.Errorf("The pause must end at another time than it starts")
		}
	}
	if !IsValidTimezone(r.TimeZone) {
		return fmt.Errorf("time_zone: %q is not a known time zone", r.TimeZone)
	}
	return nil
}

// clockTime returns the rule's From and To as hours and minutes.
func (r NightPauseRule) clockTime() (int, int, int, int, error) {
	fromH, fromM, err := parseClockTime(r.From)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	toH, toM, err := parseClockTime(r.To)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return fromH, fromM, toH, toM, nil
}

// NightPauseWindowHolds reports whether now is inside the rule's window [From, To), and
// when that window ends: paused at From exactly, open at To exactly. A From later than its
// To runs over midnight, and the window is computed with time.Date in the rule's zone, so
// a zone with summer time is read right. A rule that cannot be read (times that are not
// times, an unknown zone) holds nothing: an owner's save is validated, and a broken rule
// that got stored anyway must not stop the mail for ever.
func NightPauseWindowHolds(rule NightPauseRule, now time.Time) (bool, time.Time) {
	if rule.Mode != NightPauseModeHours {
		return false, time.Time{}
	}
	fromH, fromM, toH, toM, err := rule.clockTime()
	if err != nil || rule.From == rule.To {
		return false, time.Time{}
	}
	loc, err := time.LoadLocation(rule.TimeZone)
	if err != nil {
		return false, time.Time{}
	}
	local := now.In(loc)
	year, month, day := local.Date()
	from := time.Date(year, month, day, fromH, fromM, 0, 0, loc)
	to := time.Date(year, month, day, toH, toM, 0, 0, loc)
	if from.Before(to) {
		return !local.Before(from) && local.Before(to), to
	}
	// Over midnight: the window is [From, midnight) of today and [midnight, To) of the day
	// the clock is in, so it holds from From until To of the next day.
	if local.Before(to) {
		return true, to
	}
	if !local.Before(from) {
		return true, time.Date(year, month, day+1, toH, toM, 0, 0, loc)
	}
	return false, time.Time{}
}

// NightPauseRow is one level's own setting, a row of night_pauses. No row means the level
// follows the one above. Ref is the campaign's id for a flow or a broadcast, and the
// normalised domain for a sender.
type NightPauseRow struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
	Mode string `json:"mode"`
	// From and To are set for "hours" and NULL for "never".
	From *string `json:"from,omitempty"`
	To   *string `json:"to,omitempty"`
	// UpdatedAt and UpdatedBy say when the row was last written and by whom.
	UpdatedAt time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

// NightPauseKey is the identity of an own setting: the kind and the ref together.
type NightPauseKey struct {
	Kind string
	Ref  string
}

// Key is the row's own key.
func (r NightPauseRow) Key() NightPauseKey {
	return NightPauseKey{Kind: r.Kind, Ref: r.Ref}
}

// rule is the row as a rule, read in the time zone of the workspace's own rule. A row that
// cannot be read as hours holds nothing, the same way a broken workspace rule does.
func (r NightPauseRow) rule(workspaceRule NightPauseRule) NightPauseRule {
	if r.Mode != NightPauseModeHours || r.From == nil || r.To == nil {
		return NightPauseRule{Mode: NightPauseModeNever}
	}
	return NightPauseRule{Mode: NightPauseModeHours, From: *r.From, To: *r.To, TimeZone: workspaceRule.TimeZone}
}

// NightPauseState is the answer to what pause holds a send: the setting in force, which
// level it came from, whether it holds right now, and when it lets go.
type NightPauseState struct {
	Mode string `json:"mode"`
	From string `json:"from"`
	To   string `json:"to"`
	// Source is which level's setting is in force: campaign, sender or workspace.
	Source string `json:"source"`
	// PausedNow says whether the clock is inside the window at the moment the question
	// was asked.
	PausedNow bool `json:"paused_now"`
	// ResumesAt is when the window ends, set only while PausedNow holds.
	ResumesAt *time.Time `json:"resumes_at,omitempty"`
}

// openState is the state of a setting that never holds.
func openNightPauseState(mode, source string) NightPauseState {
	return NightPauseState{Mode: mode, Source: source}
}

// holdsState is the state of a setting asked of the clock.
func nightPauseStateOf(rule NightPauseRule, source string, now time.Time) NightPauseState {
	if rule.Mode != NightPauseModeHours {
		return openNightPauseState(NightPauseModeNever, source)
	}
	holds, resumes := NightPauseWindowHolds(rule, now)
	state := NightPauseState{Mode: NightPauseModeHours, From: rule.From, To: rule.To, Source: source, PausedNow: holds}
	if holds {
		resumesAt := resumes
		state.ResumesAt = &resumesAt
	}
	return state
}

// NightPauseInForce answers what night pause holds a marketing send at now. The most
// specific setting wins: the campaign's own (campaignKind and campaignID, a row of kind
// "automation" or "broadcast"), then the sender domain's (the normalised domain of the From
// address), then the workspace rule. own carries every row of the workspace; a level whose
// key is missing follows the level above. The sender's and the campaign's hours are read in
// the workspace rule's time zone. While all marketing is paused that is the answer for every send,
// with no end.
func NightPauseInForce(now time.Time, workspaceRule NightPauseRule, own map[NightPauseKey]NightPauseRow, campaignKind, campaignID, senderDomain string) NightPauseState {
	if workspaceRule.AllPaused {
		return NightPauseState{Mode: workspaceRule.Mode, From: workspaceRule.From, To: workspaceRule.To, Source: NightPauseSourceAll, PausedNow: true}
	}
	if campaignKind == NightPauseKindAutomation || campaignKind == NightPauseKindBroadcast {
		if row, ok := own[NightPauseKey{Kind: campaignKind, Ref: campaignID}]; ok {
			return nightPauseStateOf(row.rule(workspaceRule), NightPauseSourceCampaign, now)
		}
	}
	if domain := NormalizeSenderDomain(senderDomain); domain != "" {
		if row, ok := own[NightPauseKey{Kind: NightPauseKindSender, Ref: domain}]; ok {
			return nightPauseStateOf(row.rule(workspaceRule), NightPauseSourceSender, now)
		}
	}
	return nightPauseStateOf(workspaceRule, NightPauseSourceWorkspace, now)
}

// NightPauseRowPaused says whether a row's own setting holds at now, read in the workspace
// rule's time zone. It is the worker's ask about one level alone, without the levels above.
func NightPauseRowPaused(row NightPauseRow, workspaceRule NightPauseRule, now time.Time) bool {
	holds, _ := NightPauseWindowHolds(row.rule(workspaceRule), now)
	return holds
}

// NightPauseOpenWindows is how many of the day's 15-minute windows (96 of them, counted
// from midnight of the rule's zone) fall outside the pause: the windows a warming domain
// spreads its day over. "never" leaves all 96 open; 01:00-08:00 leaves 68. Never fewer
// than 1, so a pause that covers the whole day still lets the day's cap trickle out.
func NightPauseOpenWindows(rule NightPauseRule) int {
	if rule.Mode != NightPauseModeHours {
		return SenderWarmupWindowsPerDay
	}
	fromH, fromM, toH, toM, err := rule.clockTime()
	if err != nil || rule.From == rule.To {
		return SenderWarmupWindowsPerDay
	}
	loc, err := time.LoadLocation(rule.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	// Any day does: the count is the same every day of a rule's life. The windows are
	// counted from the zone's midnight.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	from := time.Date(2026, 1, 1, fromH, fromM, 0, 0, loc)
	to := time.Date(2026, 1, 1, toH, toM, 0, 0, loc)
	nextMidnight := time.Date(2026, 1, 2, 0, 0, 0, 0, loc)
	ranges := [][2]time.Time{{from, to}}
	if to.Before(from) {
		// Over midnight: [From, the next midnight) of this day and [midnight, To) of it.
		ranges = [][2]time.Time{{from, nextMidnight}, {base, to}}
	}
	paused := 0
	for i := 0; i < SenderWarmupWindowsPerDay; i++ {
		start := base.Add(time.Duration(i) * SenderWarmupWindow)
		end := start.Add(SenderWarmupWindow)
		for _, window := range ranges {
			if start.Before(window[1]) && end.After(window[0]) {
				paused++
				break
			}
		}
	}
	open := SenderWarmupWindowsPerDay - paused
	if open < 1 {
		open = 1
	}
	return open
}

// NightPauseRowOpenWindows is NightPauseOpenWindows of a sender's own setting when there is
// one, else of the workspace rule: the windows that domain's warm-up spreads its day over.
func NightPauseRowOpenWindows(row *NightPauseRow, workspaceRule NightPauseRule) int {
	if row == nil {
		return NightPauseOpenWindows(workspaceRule)
	}
	return NightPauseOpenWindows(row.rule(workspaceRule))
}

// WarmupWindowLimitIn is how many sends a warming domain may make in one 15-minute window
// when its day is spread over windows open windows: ceil(cap / windows).
func WarmupWindowLimitIn(dailyCap, windows int) int {
	if windows < 1 {
		windows = 1
	}
	return (dailyCap + windows - 1) / windows
}

// NightPauseFetchFilter is the worker's round-level answer to the pause, as the queue's
// fetch needs it: which campaigns and domains are paused by their own rule at the moment of
// the round, which have a rule of their own at all, and whether the workspace's rule holds.
// The SQL leaves the paused rows out of the fetch so they cannot fill the batch and starve
// the rows that may go; a row with no From address is left to the worker's per-row check,
// because the SQL cannot see the domain its sender resolves to.
type NightPauseFetchFilter struct {
	// CampaignsPaused are the campaigns whose own rule holds now.
	CampaignsPaused []CampaignRef
	// CampaignsOwn are the campaigns with a rule of their own, paused or not: the ones
	// the domain's and the workspace's answer must not decide for.
	CampaignsOwn []CampaignRef
	// DomainsPaused are the sender domains whose own rule holds now.
	DomainsPaused []string
	// DomainsOwn are the sender domains with a rule of their own.
	DomainsOwn []string
	// WorkspacePaused says whether the workspace rule holds now.
	WorkspacePaused bool
}

// Empty says whether nothing is paused now, so the fetch need not carry the filter: levels with a
// rule of their own that does not hold leave nothing out.
func (f *NightPauseFetchFilter) Empty() bool {
	return f == nil || (len(f.CampaignsPaused) == 0 && len(f.DomainsPaused) == 0 && !f.WorkspacePaused)
}

// NightPauseRepository reads and writes the night_pauses table of a workspace database.
type NightPauseRepository interface {
	// List answers every row of the workspace's own settings, senders, flows and
	// broadcasts together.
	List(ctx context.Context, workspaceID string) ([]NightPauseRow, error)
	// Upsert writes one level's own setting. mode is "hours" or "never"; follow deletes.
	Upsert(ctx context.Context, workspaceID string, row NightPauseRow) error
	// Delete removes one level's own setting, so the level follows the one above.
	Delete(ctx context.Context, workspaceID, kind, ref string) error
	// UpsertTx is Upsert inside a transaction the caller opened on the workspace database:
	// the write a broadcasts.create or broadcasts.update carries in the same transaction as
	// the broadcast itself.
	UpsertTx(ctx context.Context, tx *sql.Tx, row NightPauseRow) error
	// DeleteTx is Delete inside a transaction the caller opened on the workspace database.
	DeleteTx(ctx context.Context, tx *sql.Tx, kind, ref string) error
}

// SetNightPauseRequest is the body of nightPause.set: one level's own setting. Mode
// "follow" deletes the row; "hours" writes the hours; "never" writes never.
type SetNightPauseRequest struct {
	WorkspaceID string `json:"workspace_id"`
	// Kind is "sender", "automation" or "broadcast".
	Kind string `json:"kind"`
	// ID is the flow's or the broadcast's id, or the sender domain.
	ID   string `json:"id"`
	Mode string `json:"mode"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Validate checks the request's own fields: what the kind and the id mean for the workspace
// is the service's to check.
func (r *SetNightPauseRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	switch r.Kind {
	case NightPauseKindSender, NightPauseKindAutomation, NightPauseKindBroadcast:
	default:
		return fmt.Errorf("kind must be %q, %q or %q", NightPauseKindSender, NightPauseKindAutomation, NightPauseKindBroadcast)
	}
	if r.ID == "" {
		return fmt.Errorf("id is required")
	}
	switch r.Mode {
	case NightPauseModeFollow:
		return nil
	case NightPauseModeNever:
		return nil
	case NightPauseModeHours:
	default:
		return fmt.Errorf("mode must be %q, %q or %q", NightPauseModeFollow, NightPauseModeHours, NightPauseModeNever)
	}
	if _, _, err := parseClockTime(r.From); err != nil {
		return fmt.Errorf("from: %w", err)
	}
	if _, _, err := parseClockTime(r.To); err != nil {
		return fmt.Errorf("to: %w", err)
	}
	if r.From == r.To {
		return fmt.Errorf("The pause must end at another time than it starts")
	}
	return nil
}

// NightPauseSetting is one level's own setting as every answer carries night_pause: the
// mode ("hours" or "never" for a row that exists, "follow" when the level has none and
// follows the level above) and the hours for "hours". It is the whole shape — no kind, no
// ref, no updated_at or updated_by, which are the table row's own words.
type NightPauseSetting struct {
	Mode string `json:"mode"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// Validate holds a setting from a request body to what can be written: "hours" needs two
// times of day that are not the same; "never" and "follow" need nothing else.
func (s NightPauseSetting) Validate() error {
	switch s.Mode {
	case NightPauseModeFollow, NightPauseModeNever:
		return nil
	case NightPauseModeHours:
	default:
		return fmt.Errorf("mode must be %q, %q or %q", NightPauseModeFollow, NightPauseModeHours, NightPauseModeNever)
	}
	if _, _, err := parseClockTime(s.From); err != nil {
		return fmt.Errorf("from: %w", err)
	}
	if _, _, err := parseClockTime(s.To); err != nil {
		return fmt.Errorf("to: %w", err)
	}
	if s.From == s.To {
		return fmt.Errorf("The pause must end at another time than it starts")
	}
	return nil
}

// SettingOf is the setting the row answers as: its mode and hours, for every answer that
// carries night_pause.
func (r NightPauseRow) SettingOf() NightPauseSetting {
	setting := NightPauseSetting{Mode: r.Mode}
	if r.From != nil {
		setting.From = *r.From
	}
	if r.To != nil {
		setting.To = *r.To
	}
	return setting
}

// NightPauseListItem is one level that has a setting of its own and still sends, as
// nightPause.list answers it.
type NightPauseListItem struct {
	// Type is "sender", "automation" or "broadcast".
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// NightPause is the level's own setting.
	NightPause NightPauseSetting `json:"night_pause"`
}

// NightPauseWorkspaceAnswer is the workspace's own rule and what it holds right now.
type NightPauseWorkspaceAnswer struct {
	Rule    NightPauseRule  `json:"rule"`
	InForce NightPauseState `json:"in_force"`
}

// NightPauseListAnswer is the whole of nightPause.list: the workspace rule with its answer,
// and every level with a setting of its own that still sends.
type NightPauseListAnswer struct {
	Workspace NightPauseWorkspaceAnswer `json:"workspace"`
	Items     []NightPauseListItem      `json:"items"`
}

// SetNightPauseAnswer is what nightPause.set answers: the level's own setting as it now
// stands ("follow" when the write removed it) and what is in force for the level now.
type SetNightPauseAnswer struct {
	NightPause NightPauseSetting `json:"night_pause"`
	InForce    NightPauseState   `json:"night_pause_in_force"`
}

// NightPauseService writes and answers the night pause settings of a workspace: one level's
// own setting, and the whole list of them.
type NightPauseService interface {
	// Set writes one level's own setting and answers the setting as it now stands and what
	// is in force for the level now. The permission is the one the level's own write needs:
	// automations write for a flow, broadcasts write for a broadcast, sender domains write
	// for a sender. A flow, a broadcast or a sender domain the workspace has not got is a
	// not-found, not a write.
	Set(ctx context.Context, req SetNightPauseRequest, updatedBy string) (SetNightPauseAnswer, error)
	// List answers the workspace's own rule with what it holds now, and every level with a
	// setting of its own that still sends (a flow not deleted, a broadcast not finished,
	// a sender domain), with its type, id and name.
	List(ctx context.Context, workspaceID string) (NightPauseListAnswer, error)
}
