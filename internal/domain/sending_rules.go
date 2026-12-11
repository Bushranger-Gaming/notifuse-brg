package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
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
	}
}

// Clone returns a copy that shares nothing with the original.
func (r SendingRules) Clone() SendingRules {
	r.DefaultIntegrationThrottle.Throttle = cloneThrottle(r.DefaultIntegrationThrottle.Throttle)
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
