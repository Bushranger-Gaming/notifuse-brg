package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"
)

// SendingRules is the one place a workspace's owners tune how the platform sends mail and
// how the people around it watch that mail: the colours of the Deliverability page, the
// bounce and sign-up alerts, the rule that parks a contact after repeated soft bounces, the
// automatic slowdown of a provider that refuses mail, and what a new email integration
// starts with.
//
// It lives in the workspace settings JSON under "sending_rules". A workspace that never saved
// it has no key at all and runs on DefaultSendingRules; a stored document that lacks a field
// (written before the field existed) takes that field's default, because every decode of
// this type starts from the defaults and lays what is in the document over them.
type SendingRules struct {
	// DeliverabilityThresholds colour the rates of the Deliverability page.
	DeliverabilityThresholds DeliverabilityThresholds `json:"deliverability_thresholds"`
	// BounceAlert is the daily alert on the share of the day's emails that bounced.
	BounceAlert BounceAlertRule `json:"bounce_alert"`
	// SoftBounceRule takes a contact out of the audience after repeated soft bounces.
	SoftBounceRule SoftBounceRule `json:"soft_bounce_rule"`
	// SignupAlert is the alert on a sign-up that arrives with a problem.
	SignupAlert SignupAlertRule `json:"signup_alert"`
	// AutoSlowdown slows a destination group down when its servers start refusing mail.
	AutoSlowdown AutoSlowdownRule `json:"auto_slowdown"`
	// DefaultIntegrationThrottle is what a new email integration starts with, and what
	// "apply to all email integrations" writes to the existing ones.
	DefaultIntegrationThrottle DefaultIntegrationThrottle `json:"default_integration_throttle"`
	// SendingDayResetUTC is the moment the sending day turns, as "HH:MM" in UTC — never
	// the workspace's time zone. The 5% stop, the bounce count behind it, the warm-up
	// day, its judgement and its history all run from one reset to the next; the daily
	// cap itself stays the sliding 24 hours it always was.
	SendingDayResetUTC string `json:"sending_day_reset_utc"`
	// BounceStopScope is where the 5% stop applies, a choice per workspace: "all" (the
	// default) every sender domain of the workspace that is not set to false, also one without
	// a record; "listed" only the sender domains whose own bounce_stop_enabled is true.
	BounceStopScope string `json:"bounce_stop_scope"`
	// BounceStopSkipPlatforms are the mail platforms whose mail the 5% stop leaves out: a
	// message sent through an integration whose platform is one of these words is neither the
	// stop's sends nor its bounces. Empty by default: the stop covers every sender (Adrian,
	// 12 Dec 2026, Postal included), and what decides is whether an integration reports results
	// at all. The warm-up's judgement, the half-used rule and the daily caps count all mail
	// whatever this says.
	BounceStopSkipPlatforms []string `json:"bounce_stop_skip_platforms"`
	// SendingDayResetChange is the server's own record of a change of the reset still
	// settling: what the reset was before, and the moment the new one begins (the next
	// reset of the old one). Whatever a client sends here is replaced on save.
	SendingDayResetChange *SendingDayResetChange `json:"sending_day_reset_change,omitempty"`
	// CancelOnRelease cancels the queued emails of the contacts its checks block, inside
	// the transaction of every release of held mail, before any of the held mail goes.
	CancelOnRelease CancelOnReleaseRule `json:"cancel_on_release"`
	// NightPause is the pause that holds the workspace's marketing mail at night: the
	// mode ("hours" or "never"), the hours and the time zone they are read in. A sender
	// domain, a flow or a broadcast can carry a setting of its own that wins over it
	// (night_pauses); this rule is the level every one of them falls back to.
	NightPause NightPauseRule `json:"night_pause"`
	// MarketingPause is the switch that holds all marketing of the workspace; nil when nobody ever used
	// it. The server's own record: whatever a save of the rules carries here is replaced by what is stored.
	MarketingPause *MarketingPause `json:"marketing_pause,omitempty"`
	// UncheckedShareSkipCategories are the flow categories whose emails never count in a sender
	// domain's share of first emails to people without a good mailbox check (IsUncheckedFirst):
	// names compared trimmed and without capitals, like the night pause's Welcome rule. The
	// default is ["Welcome"]; an empty list is allowed and stays empty. A flow's category is read
	// when its email is queued.
	UncheckedShareSkipCategories []string `json:"unchecked_share_skip_categories"`
	// DecisionShadow switches the comparison of the send decision (docs/send-decision-shadow.md): "off" (the
	// default) asks and writes nothing, "on" makes the worker compare, beside its sending, what DecideSend says with
	// what it does and count the differences. It changes no email. A round reads it, so it counts from the next one.
	DecisionShadow string `json:"decision_shadow"`

	// omittedKeys are the rules an update's body did not name (UpdateSendingRulesRequest), so the
	// save can keep the stored ones. Nil for rules assembled in Go: they are applied whole.
	omittedKeys map[string]struct{}
}

// PreserveOmitted restores, from the rules in force, every rule the update's body did not name. The
// console's page knows only some of them: without this a save of one number put the others back to
// their defaults. To go back to a default, send the default.
func (r *SendingRules) PreserveOmitted(stored SendingRules) {
	if len(r.omittedKeys) == 0 {
		return
	}
	kept := stored.Clone()
	to, from := reflect.ValueOf(r).Elem(), reflect.ValueOf(kept)
	for i := 0; i < to.NumField(); i++ {
		if _, omitted := r.omittedKeys[sendingRuleKey(to.Type().Field(i))]; omitted {
			to.Field(i).Set(from.Field(i))
		}
	}
	r.omittedKeys = nil
}

// sendingRuleKey is a rule's name in the JSON document, "" for a field that is not in it.
func sendingRuleKey(field reflect.StructField) string {
	key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	return key
}

// CancelOnReleaseRule is what a release of held mail cancels first: a player who
// self-excluded, or whose account was disabled, after their email was queued would
// otherwise be mailed the moment the hold comes off, because the flow's filter only ran
// when the email was queued and the per-send check is gone (#50). Each release — a held
// domain released to active, a cap raised from 0 — cancels the queue rows its two checks
// block, once, before it lets anything go. The checks are read case-insensitively on the
// contact's current custom fields, and a field that is empty or unset matches no block. The default is the CRM's own two flags,
// custom_string_3 (self-excluded) and custom_string_5 (disabled), blocking on "true".
type CancelOnReleaseRule struct {
	// Checks holds exactly two checks, in the order the release's answer names them: the
	// first is the self-exclusion the answer counts under cancelled_self_excluded, the
	// second the disabled account it counts under cancelled_disabled. The rule cannot be
	// emptied out: an empty or one-check rule is refused, so a workspace that never saved
	// its rules runs on the default and a document that tried to switch the cancelling off
	// by leaving it empty does not validate.
	Checks []CancelOnReleaseCheck `json:"rules,omitempty"`
}

// DefaultCancelOnReleaseRule is the two checks a workspace runs on until its owners change
// them: the CRM's self-exclusion and disabled-account flags, blocking on "true" (in any
// case). A fresh value on every call.
func DefaultCancelOnReleaseRule() CancelOnReleaseRule {
	return CancelOnReleaseRule{Checks: []CancelOnReleaseCheck{
		{Field: "custom_string_3", BlockIfEquals: []string{"true"}},
		{Field: "custom_string_5", BlockIfEquals: []string{"true"}},
	}}
}

// Clone returns a copy that shares nothing with the original.
func (r CancelOnReleaseRule) Clone() CancelOnReleaseRule {
	cloned := CancelOnReleaseRule{Checks: cloneCancelChecks(r.Checks)}
	if cloned.Checks == nil {
		cloned.Checks = DefaultCancelOnReleaseRule().Checks
	}
	return cloned
}

// UnmarshalJSON decodes a document over the defaults the way SendingRules does, with one
// difference the slice of checks needs: a rules array in the document replaces the default
// one whole. Decoded element by element, a check that named only its field would keep the
// default check's values — a document swapping the self-exclusion field would silently keep
// blocking on "true" under whatever field it named — so the defaults are dropped before the
// document's checks are read, and every check stands on what it says. A check the document
// half-names is then one validation refuses, not one that blocks the wrong contacts.
func (r *CancelOnReleaseRule) UnmarshalJSON(data []byte) error {
	type wire CancelOnReleaseRule // sheds this method, so the decode does not recurse
	var probe struct {
		Rules json.RawMessage `json:"rules"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	decoded := wire(DefaultCancelOnReleaseRule())
	if len(probe.Rules) > 0 {
		decoded.Checks = nil
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = CancelOnReleaseRule(decoded)
	return nil
}

// CancelOnReleaseCheck is one custom field of the contact and the values of it that block:
// BlockIfEquals compares case-insensitively, and a field that is unset matches nothing.
type CancelOnReleaseCheck struct {
	Field         string   `json:"field"`
	BlockIfEquals []string `json:"block_if_equals,omitempty"`
}

// cloneCancelChecks copies the checks and their values; nil stays nil.
func cloneCancelChecks(checks []CancelOnReleaseCheck) []CancelOnReleaseCheck {
	if checks == nil {
		return nil
	}
	cloned := make([]CancelOnReleaseCheck, len(checks))
	for i, check := range checks {
		cloned[i] = CancelOnReleaseCheck{Field: check.Field, BlockIfEquals: append([]string(nil), check.BlockIfEquals...)}
	}
	return cloned
}

// DeliverabilityThresholds are the rates, in percent of the emails sent, at which the
// Deliverability page turns a day's complaint rate and hard bounce rate amber and red.
type DeliverabilityThresholds struct {
	ComplaintAmberPct  float64 `json:"complaint_amber_pct"`
	ComplaintRedPct    float64 `json:"complaint_red_pct"`
	HardBounceAmberPct float64 `json:"hard_bounce_amber_pct"`
	HardBounceRedPct   float64 `json:"hard_bounce_red_pct"`
}

// BounceAlertRule alerts when the bounce rate of a day reaches RatePct, once at least
// MinSent emails were sent that day, so that a handful of sends cannot trip it.
type BounceAlertRule struct {
	Enabled bool    `json:"enabled"`
	RatePct float64 `json:"rate_pct"`
	MinSent int     `json:"min_sent"`
}

// SoftBounceRule treats a contact as bounced after Count soft bounces within the last
// WindowDays days.
type SoftBounceRule struct {
	Enabled    bool `json:"enabled"`
	Count      int  `json:"count"`
	WindowDays int  `json:"window_days"`
}

// SignupAlertRule switches the sign-up alert on or off.
type SignupAlertRule struct {
	Enabled bool `json:"enabled"`
}

// AutoSlowdownRule slows a destination group of an email integration down when the share of
// the group's sends of the last 15 minutes that were refused with a 421 or another
// rate-limit soft bounce reaches Trigger421Pct. The slowdown lasts DurationMinutes and lowers
// the group's limit to Factor of what it is, through the integration slowdown API.
type AutoSlowdownRule struct {
	Enabled         bool    `json:"enabled"`
	Trigger421Pct   float64 `json:"trigger_421_pct"`
	Factor          float64 `json:"factor"`
	DurationMinutes int     `json:"duration_minutes"`
}

// DefaultIntegrationThrottle is the pace a new email integration starts with: the rate limit
// per minute and the throttle block, in the same shape an email integration stores them.
type DefaultIntegrationThrottle struct {
	RateLimitPerMinute int              `json:"rate_limit_per_minute"`
	Throttle           ThrottleSettings `json:"throttle"`
}

// Bounds of the numbers a rule takes. They keep a typo (a rate of 300 instead of 3) from
// being saved as a rule nothing could ever trigger, and the ones that become a slowdown stay
// within what the slowdown API accepts.
const (
	SendingRulesMaxPct             = 100.0
	SendingRulesMaxMinSent         = 10_000_000
	SendingRulesMaxSoftBounceCount = 100
	SendingRulesMaxWindowDays      = 365
	SendingRulesMaxSlowdownMinutes = int(DestinationSlowdownMaxAhead / time.Minute)
)

// The two values of the sending rule decision_shadow.
const (
	DecisionShadowOff = "off"
	DecisionShadowOn  = "on"
)

// DecisionShadowOn says whether the comparison of the send decision is switched on.
func (r SendingRules) DecisionShadowOn() bool { return r.DecisionShadow == DecisionShadowOn }

// ErrSendingRulesNotReadBack says a save of the sending rules was written, and that the two switches with a route of their own (the pause of all
// marketing and the comparison of the send decision) could not be read back after it, so the answer cannot say what is stored of them: the rules ARE saved,
// and the caller reads them (workspaces.getSendingRules) to see the switches. The service answers the saved rules beside this error, with the two switches
// left empty, and the handler answers 200 with read_back false and no value for either.
type ErrSendingRulesNotReadBack struct {
	Err error
}

func (e *ErrSendingRulesNotReadBack) Error() string {
	return "the sending rules were saved, but the stored switches could not be read back: " + e.Err.Error()
}

func (e *ErrSendingRulesNotReadBack) Unwrap() error { return e.Err }

// DefaultSendingRules returns the rules a workspace runs on until its owners change them. A
// fresh value on every call: the group limits are a map, and nobody may share one.
func DefaultSendingRules() SendingRules {
	return SendingRules{
		DeliverabilityThresholds: DeliverabilityThresholds{
			ComplaintAmberPct:  0.1,
			ComplaintRedPct:    0.3,
			HardBounceAmberPct: 2,
			HardBounceRedPct:   5,
		},
		BounceAlert:    BounceAlertRule{Enabled: true, RatePct: 3, MinSent: 200},
		SoftBounceRule: SoftBounceRule{Enabled: true, Count: DefaultSoftBounceThreshold, WindowDays: 30},
		SignupAlert:    SignupAlertRule{Enabled: true},
		AutoSlowdown: AutoSlowdownRule{
			Enabled:         true,
			Trigger421Pct:   3,
			Factor:          0.25,
			DurationMinutes: 60,
		},
		DefaultIntegrationThrottle: DefaultIntegrationThrottle{
			RateLimitPerMinute: 6,
			Throttle: ThrottleSettings{
				Enabled:        true,
				PerDestination: true,
				MaxPerWindow:   50,
				WindowSeconds:  300,
				SpreadRandomly: true,
				GroupLimits: map[DestinationGroup]int{
					DestinationGroupGmail:     15,
					DestinationGroupMicrosoft: 20,
					DestinationGroupYahoo:     10,
					DestinationGroupApple:     20,
					DestinationGroupOther:     50,
				},
			},
		},
		SendingDayResetUTC: SendingDayResetDefaultUTC,
		BounceStopScope:    BounceStopScopeAll,
		NightPause:         DefaultNightPauseRule(),
		// Never nil: the API answers a list.
		BounceStopSkipPlatforms: []string{},
		CancelOnRelease:         DefaultCancelOnReleaseRule(),
		// The welcome flow is the one people just asked for: it is not held back by the share.
		UncheckedShareSkipCategories: []string{"Welcome"},
		// Ops switches the comparison on by the lead's word, after the release.
		DecisionShadow: DecisionShadowOff,
	}
}

// Clone returns a copy that shares nothing with the original.
func (r SendingRules) Clone() SendingRules {
	r.DefaultIntegrationThrottle.Throttle = cloneThrottle(r.DefaultIntegrationThrottle.Throttle)
	if r.SendingDayResetChange != nil {
		change := *r.SendingDayResetChange
		r.SendingDayResetChange = &change
	}
	if r.MarketingPause != nil {
		pause := *r.MarketingPause
		r.MarketingPause = &pause
	}
	r.BounceStopSkipPlatforms = append([]string{}, r.BounceStopSkipPlatforms...)
	// Never nil, so that an empty list is answered as a list and stays empty.
	r.UncheckedShareSkipCategories = append([]string{}, r.UncheckedShareSkipCategories...)
	r.omittedKeys = nil
	r.CancelOnRelease = r.CancelOnRelease.Clone()
	return r
}

func cloneThrottle(t ThrottleSettings) ThrottleSettings {
	if t.GroupLimits != nil {
		limits := make(map[DestinationGroup]int, len(t.GroupLimits))
		for group, limit := range t.GroupLimits {
			limits[group] = limit
		}
		t.GroupLimits = limits
	}
	return t
}

// UnmarshalJSON decodes a document over the defaults, so a field the document does not name
// is the default of that field and not a zero that Validate would refuse.
func (r *SendingRules) UnmarshalJSON(data []byte) error {
	type wire SendingRules // sheds this method, so the decode does not recurse
	decoded := wire(DefaultSendingRules())
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = SendingRules(decoded)
	return nil
}

// UnmarshalJSON decodes a default throttle over the defaults the way SendingRules does, with
// one difference: a group_limits object in the document replaces the default one whole. The
// groups are a set of limits that belong together, and merging a partial one into the
// defaults would hand a group a limit nobody wrote.
func (d *DefaultIntegrationThrottle) UnmarshalJSON(data []byte) error {
	type wire DefaultIntegrationThrottle
	var probe struct {
		Throttle map[string]json.RawMessage `json:"throttle"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return err
	}
	decoded := wire(*d)
	if _, named := probe.Throttle["group_limits"]; named {
		decoded.Throttle.GroupLimits = nil
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*d = DefaultIntegrationThrottle(decoded)
	return nil
}

// MarshalJSON always writes throttle.group_limits, an empty object when no group has a limit of
// its own. ThrottleSettings drops the key when the map is empty, which is right for an
// integration, where no key reads as "every group takes max_per_window". Here it would be wrong:
// a stored document that lacks the key reads as "the default limits", because every decode of
// the rules starts from the defaults, so an owner who cleared the limits would get the defaults'
// five back the next time the rules were read.
func (d DefaultIntegrationThrottle) MarshalJSON() ([]byte, error) {
	encoded, err := json.Marshal(d.Throttle)
	if err != nil {
		return nil, err
	}
	var throttle map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &throttle); err != nil {
		return nil, err
	}
	limits := d.Throttle.GroupLimits
	if limits == nil {
		limits = map[DestinationGroup]int{}
	}
	if throttle["group_limits"], err = json.Marshal(limits); err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		RateLimitPerMinute int                        `json:"rate_limit_per_minute"`
		Throttle           map[string]json.RawMessage `json:"throttle"`
	}{d.RateLimitPerMinute, throttle})
}

// Validate checks every rule and names the first number that cannot work, as
// "section: field must ...". The numbers are checked whether or not the rule is switched on:
// a rule that is kept has to be one that can be switched on.
func (r *SendingRules) Validate() error {
	if err := r.DeliverabilityThresholds.validate(); err != nil {
		return fmt.Errorf("deliverability_thresholds: %w", err)
	}
	if err := r.BounceAlert.validate(); err != nil {
		return fmt.Errorf("bounce_alert: %w", err)
	}
	if err := r.SoftBounceRule.validate(); err != nil {
		return fmt.Errorf("soft_bounce_rule: %w", err)
	}
	if err := r.AutoSlowdown.validate(); err != nil {
		return fmt.Errorf("auto_slowdown: %w", err)
	}
	if err := r.DefaultIntegrationThrottle.validate(); err != nil {
		return fmt.Errorf("default_integration_throttle: %w", err)
	}
	if err := r.CancelOnRelease.validate(); err != nil {
		return fmt.Errorf("cancel_on_release: %w", err)
	}
	if _, err := ParseSendingDayResetUTC(r.SendingDayResetUTC); err != nil {
		return fmt.Errorf("sending_day_reset_utc: %w", err)
	}
	if r.BounceStopScope != BounceStopScopeListed && r.BounceStopScope != BounceStopScopeAll {
		return fmt.Errorf("bounce_stop_scope must be %q or %q", BounceStopScopeListed, BounceStopScopeAll)
	}
	if err := r.NightPause.Validate(); err != nil {
		return fmt.Errorf("night_pause: %w", err)
	}
	for i, category := range r.UncheckedShareSkipCategories {
		if strings.TrimSpace(category) == "" {
			return fmt.Errorf("unchecked_share_skip_categories: entry %d is empty", i)
		}
		if len([]rune(strings.TrimSpace(category))) > MaxCategoryLength {
			return fmt.Errorf("unchecked_share_skip_categories: entry %d is longer than %d characters", i, MaxCategoryLength)
		}
	}
	if r.DecisionShadow != DecisionShadowOff && r.DecisionShadow != DecisionShadowOn {
		return fmt.Errorf("decision_shadow must be %q or %q", DecisionShadowOff, DecisionShadowOn)
	}
	seen := make(map[string]bool, len(r.BounceStopSkipPlatforms))
	for _, platform := range r.BounceStopSkipPlatforms {
		if !slices.Contains(BounceStopSkippablePlatforms, platform) {
			return fmt.Errorf("bounce_stop_skip_platforms: the 5%% stop can't leave out %q (it can leave out: %s)",
				platform, strings.Join(BounceStopSkippablePlatforms, ", "))
		}
		if seen[platform] {
			return fmt.Errorf("bounce_stop_skip_platforms: %q is named twice", platform)
		}
		seen[platform] = true
	}
	return nil
}

// The two scopes of the 5% stop (the sending rule bounce_stop_scope).
const (
	// BounceStopScopeListed stops only the sender domains whose own bounce_stop_enabled is true.
	BounceStopScopeListed = "listed"
	// BounceStopScopeAll stops every sender domain of the workspace, also one without a record
	// and one whose bounce_stop_enabled is null, but never one set to false. It is the default.
	BounceStopScopeAll = "all"
)

// StopsAllDomains reports whether the 5% stop applies to every sender domain of the workspace.
func (r SendingRules) StopsAllDomains() bool {
	return r.BounceStopScope == BounceStopScopeAll
}

// SkipsPlatform reports whether the 5% stop leaves out the mail of this platform.
func (r SendingRules) SkipsPlatform(platform string) bool {
	for _, skipped := range r.BounceStopSkipPlatforms {
		if platform == skipped {
			return true
		}
	}
	return false
}

// SkippedIntegrations are the email integrations whose mail the 5% stop leaves out under these
// rules: every one whose platform is one of BounceStopSkipPlatforms. An integration that names no
// platform is never one of them.
func (r SendingRules) SkippedIntegrations(workspace *Workspace) map[string]bool {
	skipped := map[string]bool{}
	for _, integration := range workspace.GetIntegrationsByType(IntegrationTypeEmail) {
		if platform := integration.EmailProvider.Platform; platform != nil && r.SkipsPlatform(*platform) {
			skipped[integration.ID] = true
		}
	}
	return skipped
}

// BounceStopApplies reports whether the 5% stop applies to a sender domain under these rules
// (SenderDomain.BounceStopAppliesUnder): a domain whose own bounce_stop_enabled is true, and one
// whose is null (or that has no record: nil) when the scope is "all"; never one set to false.
func (r SendingRules) BounceStopApplies(record *SenderDomain) bool {
	return record.BounceStopAppliesUnder(r.StopsAllDomains())
}

// validate holds the rule to its two checks: the cancelling has no off switch, so a rule that
// is empty, half-written or checks one field twice is refused whenever the rules are saved.
func (r CancelOnReleaseRule) validate() error {
	if len(r.Checks) != 2 {
		return fmt.Errorf("exactly two rules are required: the self-exclusion check first, the disabled-account check second")
	}
	if r.Checks[0].Field == r.Checks[1].Field {
		return fmt.Errorf("rules[1].field: %q is checked twice", r.Checks[1].Field)
	}
	for i, check := range r.Checks {
		if !IsCustomFieldColumn(check.Field) {
			return fmt.Errorf("rules[%d].field: %q is not a custom field of the contact model", i, check.Field)
		}
		if len(check.BlockIfEquals) == 0 {
			return fmt.Errorf("rules[%d]: block_if_equals is required", i)
		}
		for j, value := range check.BlockIfEquals {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("rules[%d]: a value that is only whitespace matches nothing; entry %d", i, j)
			}
		}
	}
	return nil
}

func (t DeliverabilityThresholds) validate() error {
	if err := validateAmberRed("complaint_amber_pct", t.ComplaintAmberPct, "complaint_red_pct", t.ComplaintRedPct); err != nil {
		return err
	}
	return validateAmberRed("hard_bounce_amber_pct", t.HardBounceAmberPct, "hard_bounce_red_pct", t.HardBounceRedPct)
}

// validateAmberRed holds a pair of thresholds to 0 < amber < red <= 100.
func validateAmberRed(amberName string, amber float64, redName string, red float64) error {
	if !validPct(amber) || amber <= 0 {
		return fmt.Errorf("%s must be greater than 0", amberName)
	}
	if !validPct(red) || red <= amber {
		return fmt.Errorf("%s must be greater than %s", redName, amberName)
	}
	if red > SendingRulesMaxPct {
		return fmt.Errorf("%s must be at most %g", redName, SendingRulesMaxPct)
	}
	return nil
}

func validPct(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func (a BounceAlertRule) validate() error {
	if err := validatePct("rate_pct", a.RatePct); err != nil {
		return err
	}
	return validateWholeNumber("min_sent", a.MinSent, 1, SendingRulesMaxMinSent)
}

func (s SoftBounceRule) validate() error {
	if err := validateWholeNumber("count", s.Count, 1, SendingRulesMaxSoftBounceCount); err != nil {
		return err
	}
	return validateWholeNumber("window_days", s.WindowDays, 1, SendingRulesMaxWindowDays)
}

func (a AutoSlowdownRule) validate() error {
	if err := validatePct("trigger_421_pct", a.Trigger421Pct); err != nil {
		return err
	}
	if !validPct(a.Factor) || a.Factor < DestinationSlowdownMinFactor || a.Factor > DestinationSlowdownMaxFactor {
		return fmt.Errorf("factor must be between %g and %g", DestinationSlowdownMinFactor, DestinationSlowdownMaxFactor)
	}
	return validateWholeNumber("duration_minutes", a.DurationMinutes, 1, SendingRulesMaxSlowdownMinutes)
}

func (d DefaultIntegrationThrottle) validate() error {
	if d.RateLimitPerMinute < 1 {
		return fmt.Errorf("rate_limit_per_minute must be at least 1")
	}
	// The numbers of the block are checked whether or not the throttle is on, and whether or not it
	// is per destination, like every other rule here: ThrottleSettings.Validate leaves a disabled
	// block alone, but these are copied into integrations and the console switches the throttle on
	// over what is saved, so a number that is kept has to be one that works. Checked as if enabled.
	enabled := d.Throttle
	enabled.Enabled = true
	return enabled.Validate()
}

// validatePct holds a rate to 0 < value <= 100.
func validatePct(name string, value float64) error {
	if !validPct(value) || value <= 0 || value > SendingRulesMaxPct {
		return fmt.Errorf("%s must be greater than 0 and at most %g", name, SendingRulesMaxPct)
	}
	return nil
}

func validateWholeNumber(name string, value, min, max int) error {
	if value < min || value > max {
		return fmt.Errorf("%s must be a whole number between %d and %d", name, min, max)
	}
	return nil
}

// EffectiveSendingRules is the rules the workspace runs on: what its owners saved, or the
// defaults when they never did. The result is a copy. While all marketing is paused the night
// pause rule says so (AllPaused), so everybody who asks NightPauseInForce gets that answer.
func (ws *WorkspaceSettings) EffectiveSendingRules() SendingRules {
	if ws == nil || ws.SendingRules == nil {
		return DefaultSendingRules()
	}
	rules := ws.SendingRules.Clone()
	rules.NightPause.AllPaused = rules.MarketingPaused()
	return rules
}

// MarketingPaused says whether all marketing of the workspace is paused.
func (r SendingRules) MarketingPaused() bool {
	return r.MarketingPause != nil && r.MarketingPause.On
}

// InheritSendingDefaults gives a new email integration the pace the owners set, when its
// request names no pace at all: no rate limit (zero) and no throttle block. A request that names
// either one keeps what it named and nothing is filled in around it. An API client that has
// always sent a rate limit and no throttle block means "no throttle", and keeps getting it.
// An integration with no provider kind is not configured and is left alone.
func (e *EmailProvider) InheritSendingDefaults(defaults DefaultIntegrationThrottle) {
	if e.Kind == "" || e.RateLimitPerMinute != 0 || e.Throttle != nil {
		return
	}
	throttle := defaults.NewThrottle()
	e.RateLimitPerMinute = defaults.RateLimitPerMinute
	e.Throttle = &throttle
}

// NewThrottle is a throttle block of the default pace that shares nothing with the defaults.
func (d DefaultIntegrationThrottle) NewThrottle() ThrottleSettings {
	return cloneThrottle(d.Throttle)
}

// Matches reports whether an email integration already has the default pace: the rate limit
// and the throttle block. An absent block does not, since it reads as off.
func (d DefaultIntegrationThrottle) Matches(rateLimitPerMinute int, throttle *ThrottleSettings) bool {
	return rateLimitPerMinute == d.RateLimitPerMinute && sameThrottle(throttle, d.Throttle)
}

// IntegrationPace is the part of an email integration the default throttle writes.
type IntegrationPace struct {
	RateLimitPerMinute int               `json:"rate_limit_per_minute"`
	Throttle           *ThrottleSettings `json:"throttle,omitempty"`
}

// IntegrationPaceChange is one integration whose pace the default throttle changed.
type IntegrationPaceChange struct {
	IntegrationID string
	Name          string
	Before        IntegrationPace
	After         IntegrationPace
}

// sameThrottle reports whether a stored throttle block is the one of the defaults. An absent
// block is not: it reads as off, and the defaults say something.
func sameThrottle(stored *ThrottleSettings, defaults ThrottleSettings) bool {
	if stored == nil {
		return false
	}
	return reflect.DeepEqual(normalizedThrottle(*stored), normalizedThrottle(defaults))
}

// normalizedThrottle makes an empty group limit map and an absent one the same value, since
// both are stored as no key at all.
func normalizedThrottle(t ThrottleSettings) ThrottleSettings {
	if len(t.GroupLimits) == 0 {
		t.GroupLimits = nil
	}
	return t
}

// UpdateSendingRulesRequest is the body of workspaces.updateSendingRules. A rule the document names
// replaces the saved one whole (a field it lacks takes that field's default); a rule it leaves out stays
// as it is saved.
type UpdateSendingRulesRequest struct {
	WorkspaceID  string        `json:"workspace_id"`
	SendingRules *SendingRules `json:"sending_rules"`
}

// UnmarshalJSON decodes the request and records which rules the body left out, on the decoded rules:
// they are all the service is given. A rule that is named and null counts as named.
func (r *UpdateSendingRulesRequest) UnmarshalJSON(data []byte) error {
	type wire UpdateSendingRulesRequest // sheds this method, so the decode does not recurse
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = UpdateSendingRulesRequest(decoded)
	if r.SendingRules == nil {
		return nil
	}
	var body struct {
		SendingRules map[string]json.RawMessage `json:"sending_rules"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return err
	}
	// The decoder matches a key in any case, so what counts as named does too.
	sent := make(map[string]bool, len(body.SendingRules))
	for key := range body.SendingRules {
		sent[strings.ToLower(key)] = true
	}
	rules := reflect.TypeOf(SendingRules{})
	for i := 0; i < rules.NumField(); i++ {
		key := sendingRuleKey(rules.Field(i))
		if key == "" || sent[key] {
			continue
		}
		if r.SendingRules.omittedKeys == nil {
			r.SendingRules.omittedKeys = map[string]struct{}{}
		}
		r.SendingRules.omittedKeys[key] = struct{}{}
	}
	return nil
}

// Validate checks the request and the rules in it.
func (r *UpdateSendingRulesRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.SendingRules == nil {
		return fmt.Errorf("sending_rules is required")
	}
	return r.SendingRules.Validate()
}

// ApplyDefaultThrottleRequest is the body of workspaces.applyDefaultThrottle.
type ApplyDefaultThrottleRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

// Validate checks the request.
func (r *ApplyDefaultThrottleRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	return nil
}

// ApplyDefaultThrottleResult says what applying the default throttle did.
type ApplyDefaultThrottleResult struct {
	// EmailIntegrations is how many configured email integrations the workspace has.
	EmailIntegrations int `json:"email_integrations"`
	// Updated is how many of them changed: the others already had the default pace.
	Updated int `json:"updated"`
	// IntegrationIDs are the integrations that changed.
	IntegrationIDs []string `json:"integration_ids"`
	// Changes says how each of them changed, for the audit record. It is not part of the answer.
	Changes []IntegrationPaceChange `json:"-"`
}
