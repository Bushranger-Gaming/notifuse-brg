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
	// SendTimeEligibility re-checks the contact's current custom fields at the moment a
	// queued email is sent, and blocks the send when they fail. Off by default.
	SendTimeEligibility SendTimeEligibilityRule `json:"send_time_eligibility"`
	// SendingDayResetUTC is the moment the sending day turns, as "HH:MM" in UTC — never
	// the workspace's time zone. The 5% stop, the bounce count behind it, the warm-up
	// day, its judgement and its history all run from one reset to the next; the daily
	// cap itself stays the sliding 24 hours it always was.
	SendingDayResetUTC string `json:"sending_day_reset_utc"`
	// SendingDayResetChange is the server's own record of a change of the reset still
	// settling: what the reset was before, and the moment the new one begins (the next
	// reset of the old one). Whatever a client sends here is replaced on save.
	SendingDayResetChange *SendingDayResetChange `json:"sending_day_reset_change,omitempty"`
}

// SendTimeEligibilityRule is the send-time half of responsible-gambling eligibility: the
// flags the external sync keeps on each contact (self-excluded, account disabled,
// marketing allowed) are filtered on when mail is queued, but queued mail can wait hours
// behind rate limits, so a player who self-excludes after queueing would still be mailed.
// When this rule set is on, the queue worker reads the contact's current row right before
// the provider send and refuses the email when a check fails — never retried, never
// counted against the provider.
type SendTimeEligibilityRule struct {
	// Enabled switches the whole block on. The default is off: a workspace that never set
	// it keeps the behaviour it always had.
	Enabled bool `json:"enabled"`
	// Sources is which queued mail is checked. Only broadcast and automation mail may be;
	// transactional and notification mail is never held back by marketing eligibility.
	Sources []EmailQueueSourceType `json:"sources,omitempty"`
	// Rules are the checks, in order; the first one that fails names the field in the
	// reason the send is settled with.
	Rules []SendTimeEligibilityCheck `json:"rules,omitempty"`
}

// SendTimeEligibilityCheck is one field and what its current value must or must not be.
// Exactly one of the two predicates is set; the values are compared case-insensitively on
// trimmed strings, and a number, datetime or JSON field compares by its string form as
// Contact.CustomFieldText writes it ("1", "1.5", "1000000", RFC 3339 UTC, compact JSON).
// A field that is unset reads as "", so it never trips a block_if_equals and always fails
// a require_equals — fail closed.
type SendTimeEligibilityCheck struct {
	Field string `json:"field"`
	// BlockIfEquals blocks the send when the field's current value is one of these.
	BlockIfEquals []string `json:"block_if_equals,omitempty"`
	// RequireEquals blocks the send unless the field's current value is one of these.
	RequireEquals []string `json:"require_equals,omitempty"`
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
	}
}

// Clone returns a copy that shares nothing with the original.
func (r SendingRules) Clone() SendingRules {
	r.DefaultIntegrationThrottle.Throttle = cloneThrottle(r.DefaultIntegrationThrottle.Throttle)
	r.SendTimeEligibility.Sources = cloneSendTimeSources(r.SendTimeEligibility.Sources)
	r.SendTimeEligibility.Rules = cloneSendTimeChecks(r.SendTimeEligibility.Rules)
	if r.SendingDayResetChange != nil {
		change := *r.SendingDayResetChange
		r.SendingDayResetChange = &change
	}
	return r
}

func cloneSendTimeSources(sources []EmailQueueSourceType) []EmailQueueSourceType {
	if sources == nil {
		return nil
	}
	return append([]EmailQueueSourceType(nil), sources...)
}

func cloneSendTimeChecks(checks []SendTimeEligibilityCheck) []SendTimeEligibilityCheck {
	if checks == nil {
		return nil
	}
	cloned := make([]SendTimeEligibilityCheck, len(checks))
	for i, check := range checks {
		cloned[i] = check
		cloned[i].BlockIfEquals = append([]string(nil), check.BlockIfEquals...)
		cloned[i].RequireEquals = append([]string(nil), check.RequireEquals...)
	}
	return cloned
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
	if err := r.SendTimeEligibility.validate(); err != nil {
		return fmt.Errorf("send_time_eligibility: %w", err)
	}
	if _, err := ParseSendingDayResetUTC(r.SendingDayResetUTC); err != nil {
		return fmt.Errorf("sending_day_reset_utc: %w", err)
	}
	if r.SendingDayResetChange != nil {
		if _, err := ParseSendingDayResetUTC(r.SendingDayResetChange.PreviousUTC); err != nil {
			return fmt.Errorf("sending_day_reset_change.previous_utc: %w", err)
		}
	}
	return nil
}

// validate checks the block whether or not it is switched on, like every rule here: a rule
// that is kept has to be one that can be switched on.
func (e SendTimeEligibilityRule) validate() error {
	for i, source := range e.Sources {
		// Transactional and notification mail is never held back by marketing eligibility,
		// so a source naming one is refused rather than quietly ignored.
		if source != EmailQueueSourceBroadcast && source != EmailQueueSourceAutomation {
			return fmt.Errorf("sources[%d]: only broadcast and automation mail may be checked, not %q", i, source)
		}
	}
	seen := make(map[string]bool, len(e.Rules))
	for i, check := range e.Rules {
		if !IsCustomFieldColumn(check.Field) {
			return fmt.Errorf("rules[%d].field: %q is not a custom field of the contact model", i, check.Field)
		}
		if seen[check.Field] {
			return fmt.Errorf("rules[%d].field: %q is checked twice; the first check already answers it", i, check.Field)
		}
		seen[check.Field] = true
		blocks, requires := len(check.BlockIfEquals) > 0, len(check.RequireEquals) > 0
		if blocks == requires {
			return fmt.Errorf("rules[%d]: exactly one of block_if_equals and require_equals is required", i)
		}
		values := check.BlockIfEquals
		if requires {
			values = check.RequireEquals
		}
		for j, value := range values {
			if strings.TrimSpace(value) == "" {
				return fmt.Errorf("rules[%d]: a value that is only whitespace matches nothing; entry %d", i, j)
			}
		}
	}
	if e.Enabled {
		if len(e.Rules) == 0 {
			return fmt.Errorf("at least one rule is required while the block is enabled")
		}
		if len(e.Sources) == 0 {
			return fmt.Errorf("at least one source is required while the block is enabled")
		}
	}
	return nil
}

// AppliesTo reports whether this rule set is on and names source as mail it checks. Mail
// of a source that is not named is sent as it always was.
func (e SendTimeEligibilityRule) AppliesTo(source EmailQueueSourceType) bool {
	if !e.Enabled {
		return false
	}
	return slices.Contains(e.Sources, source)
}

// BlockedField returns the field of the first check the contact's current values fail, and
// whether one did. An empty rule set, or one that does not apply to source, blocks nothing.
func (e SendTimeEligibilityRule) BlockedField(source EmailQueueSourceType, contact *Contact) (string, bool) {
	if !e.AppliesTo(source) || contact == nil {
		return "", false
	}
	for _, check := range e.Rules {
		actual := contact.CustomFieldText(check.Field)
		if len(check.BlockIfEquals) > 0 {
			if sendTimeValueListed(actual, check.BlockIfEquals) {
				return check.Field, true
			}
		} else if !sendTimeValueListed(actual, check.RequireEquals) {
			return check.Field, true
		}
	}
	return "", false
}

// sendTimeValueListed compares the contact's current value with the rule's values,
// case-insensitively and on trimmed strings: "TRUE", " true " and "true" are one value.
func sendTimeValueListed(actual string, listed []string) bool {
	for _, value := range listed {
		if strings.EqualFold(strings.TrimSpace(actual), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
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
// defaults when they never did. The result is a copy.
func (ws *WorkspaceSettings) EffectiveSendingRules() SendingRules {
	if ws == nil || ws.SendingRules == nil {
		return DefaultSendingRules()
	}
	return ws.SendingRules.Clone()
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

// UpdateSendingRulesRequest is the body of workspaces.updateSendingRules. The document
// replaces the saved one whole; a field it leaves out takes its default.
type UpdateSendingRulesRequest struct {
	WorkspaceID  string        `json:"workspace_id"`
	SendingRules *SendingRules `json:"sending_rules"`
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
