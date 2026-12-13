package domain

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

//go:generate mockgen -destination mocks/mock_integration_slowdown_service.go -package mocks github.com/Notifuse/notifuse/internal/domain IntegrationSlowdownServiceInterface

// DestinationGroup is the receiving provider a recipient's mailbox belongs to. Email
// integrations throttle each group on its own, since Gmail refuses mail at a pace
// Outlook still accepts.
type DestinationGroup string

const (
	DestinationGroupGmail     DestinationGroup = "gmail"
	DestinationGroupMicrosoft DestinationGroup = "microsoft"
	DestinationGroupYahoo     DestinationGroup = "yahoo"
	DestinationGroupApple     DestinationGroup = "apple"
	DestinationGroupOther     DestinationGroup = "other"
)

// DestinationGroups is every group, in the order they are listed to a client.
var DestinationGroups = []DestinationGroup{
	DestinationGroupGmail,
	DestinationGroupMicrosoft,
	DestinationGroupYahoo,
	DestinationGroupApple,
	DestinationGroupOther,
}

// IsValid reports whether g is one of the five groups.
func (g DestinationGroup) IsValid() bool {
	for _, known := range DestinationGroups {
		if g == known {
			return true
		}
	}
	return false
}

// destinationRule lists the mail domains of one group: exact names, and brands that
// exist under many country domains (hotmail.com, hotmail.co.uk, hotmail.com.au).
type destinationRule struct {
	group  DestinationGroup
	exact  []string
	brands []string
}

// destinationRules is the single source of the grouping. The matching patterns are built
// from it, and the queue's SQL filter uses the same patterns, so the worker and the
// database cannot disagree about which group a row belongs to. "other" has no rule: it
// is every domain no rule claims.
var destinationRules = []destinationRule{
	{group: DestinationGroupGmail, exact: []string{"gmail.com", "googlemail.com"}},
	{group: DestinationGroupMicrosoft, exact: []string{"msn.com"}, brands: []string{"outlook", "hotmail", "live"}},
	{group: DestinationGroupYahoo, exact: []string{"ymail.com", "rocketmail.com"}, brands: []string{"yahoo"}},
	{group: DestinationGroupApple, exact: []string{"icloud.com", "me.com", "mac.com"}},
}

// countrySuffix is what follows a brand: one label (hotmail.fr, yahoo.com is "com" too) or
// a second-level suffix and a country code (hotmail.co.uk, live.com.au). A brand under any
// other shape, such as outlook.example.org, is somebody's own domain and stays "other".
const countrySuffix = `([a-z]{2,}|(com|co|net|org)\.[a-z]{2})`

var (
	destinationPatterns   = map[DestinationGroup]string{}
	destinationExpression = map[DestinationGroup]*regexp.Regexp{}
)

func init() {
	for _, rule := range destinationRules {
		var alternatives []string
		for _, name := range rule.exact {
			alternatives = append(alternatives, regexp.QuoteMeta(name))
		}
		if len(rule.brands) > 0 {
			alternatives = append(alternatives, "("+strings.Join(rule.brands, "|")+`)\.`+countrySuffix)
		}
		pattern := "^(" + strings.Join(alternatives, "|") + ")$"
		destinationPatterns[rule.group] = pattern
		destinationExpression[rule.group] = regexp.MustCompile(pattern)
	}
}

// DestinationDomainPattern returns the regular expression a lower-cased mail domain must
// match to belong to the group, in a syntax both Go and PostgreSQL read. It is empty for
// "other", which is the domains matching none of the others.
func DestinationDomainPattern(group DestinationGroup) string {
	return destinationPatterns[group]
}

// DestinationGroupOf maps a recipient's email address to its group. The domain is read
// after the last "@" and compared in lower case, so Gmail.COM is gmail. An address with
// no domain is "other".
func DestinationGroupOf(email string) DestinationGroup {
	email = strings.Trim(email, " ")
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return DestinationGroupOther
	}
	mailDomain := strings.ToLower(email[at+1:])
	for _, rule := range destinationRules {
		if destinationExpression[rule.group].MatchString(mailDomain) {
			return rule.group
		}
	}
	return DestinationGroupOther
}

// Throttle windows an email integration may use, in seconds.
var ThrottleWindowSeconds = []int{60, 300, 900, 3600}

// ShareClass names one class of a sender domain's day: a kind of email the domain's day is
// shared out over, counted once for the domain whichever integration sends it. The
// destination groups are the first classes (a ShareClass of a group is the group's name);
// a later share (first emails to addresses without a good check) adds its own.
type ShareClass string

// ShareClassOf is the class of the destination group: the group's name.
func ShareClassOf(group DestinationGroup) ShareClass {
	return ShareClass(group)
}

// FullClassPair names one (sender domain, class) pair the worker asks about and a fetch
// leaves out when it is full: the domain's share of its day for the class is spent. The
// pair is the unit — never the class of every domain, never the whole domain — because the
// rows of one class at one domain are the ones that cannot go, and the others behind them
// in the queue still can.
type FullClassPair struct {
	Domain string
	Class  ShareClass
}

// ThrottleSettings limits how fast an email integration sends, with two caps: at most
// MaxPerWindow emails in any WindowSeconds across the integration, always, and, when
// PerDestination is on, at most the group's limit in the window on top of it, in addition
// to the integration's rate limit per minute. A message over either cap waits in the queue.
// An integration without the block, or with it disabled, sends as it always did.
type ThrottleSettings struct {
	Enabled bool `json:"enabled"`
	// PerDestination limits each destination group on its own, inside the total of
	// MaxPerWindow; off, that total is the only limit.
	PerDestination bool `json:"per_destination"`
	MaxPerWindow   int  `json:"max_per_window"`
	WindowSeconds  int  `json:"window_seconds"`
	// SpreadRandomly spaces the sends of a window with random jitter instead of sending
	// the window's quota at once.
	SpreadRandomly bool `json:"spread_randomly"`
	// GroupLimits gives a destination group a limit of its own per window, in place of
	// MaxPerWindow, because the receiving providers refuse mail at different paces. A group
	// it does not name takes MaxPerWindow. It is read only when PerDestination is on: with
	// the limit shared by every recipient there is no group to give one to, and the entries
	// are kept, so that switching per destination off and on again loses no number.
	GroupLimits map[DestinationGroup]int `json:"group_limits,omitempty"`
}

// LimitFor is the most emails the group may be sent in a window on its own: its own limit
// when the throttle is per destination and gives it one, and MaxPerWindow otherwise.
// MaxPerWindow stays the cap across every group of the integration in the window, whatever
// this returns. A slowdown of the group lowers this number, not MaxPerWindow.
func (t *ThrottleSettings) LimitFor(group DestinationGroup) int {
	if t.PerDestination {
		if limit, ok := t.GroupLimits[group]; ok {
			return limit
		}
	}
	return t.MaxPerWindow
}

// GroupRatio is the integration's own share for a group: the group's limit over the
// window's total (LimitFor(group) / MaxPerWindow, 2 of 5 is 0.4), which a warming domain's
// sends to the group take when the domain names no share of its own. Only a throttle that
// is enabled, valid and per destination has one, and a ratio of one or more is no share at
// all: both answer false. So does the group with the largest limit (the first of them in
// DestinationGroups when several have it): a share keeps one provider from taking too much,
// and somebody has to fill the room the others leave. With Gmail 5 and Microsoft 2 of 6, a
// queue of nothing but Gmail's people goes out at the sender's full pace, and Microsoft
// never gets more than a third.
func (t *ThrottleSettings) GroupRatio(group DestinationGroup) (float64, bool) {
	if t == nil || !t.Enabled || !t.PerDestination || t.Validate() != nil || group == t.largestGroup() {
		return 0, false
	}
	ratio := float64(t.LimitFor(group)) / float64(t.MaxPerWindow)
	if ratio >= 1 {
		return 0, false
	}
	return ratio, true
}

// largestGroup is the group with the largest limit, the first in DestinationGroups on a tie.
func (t *ThrottleSettings) largestGroup() DestinationGroup {
	largest := DestinationGroups[0]
	for _, group := range DestinationGroups[1:] {
		if t.LimitFor(group) > t.LimitFor(largest) {
			largest = group
		}
	}
	return largest
}

// ShareDayLimit is the day's share of a limit: floor(limit * pct/100), the product rounded
// to nine decimals first so a float just above a whole number (20 * 0.35 =
// 7.000000000000001) does not lose a place. At least 1 unless the share is 0, which is
// nothing at all.
func ShareDayLimit(limit int, pct float64) int {
	if pct <= 0 {
		return 0
	}
	day := int(math.Floor(shareProduct(limit, pct)))
	if day < 1 {
		day = 1
	}
	return day
}

// ShareWindowLimit is the window's share of a limit: ceil(limit * pct/100), rounded the
// same way, so 20 at 35% is 7 and not 8.
func ShareWindowLimit(limit int, pct float64) int {
	if limit <= 0 || pct <= 0 {
		return 0
	}
	return int(math.Ceil(shareProduct(limit, pct)))
}

func shareProduct(limit int, pct float64) float64 {
	return math.Round(float64(limit)*pct/100*1e9) / 1e9
}

// Window is the throttle window as a duration.
func (t *ThrottleSettings) Window() time.Duration {
	return time.Duration(t.WindowSeconds) * time.Second
}

// Validate checks the settings of an enabled throttle. A disabled one is never read, so
// the values it keeps are not checked.
func (t *ThrottleSettings) Validate() error {
	if t == nil || !t.Enabled {
		return nil
	}
	if t.MaxPerWindow < 1 {
		return fmt.Errorf("throttle: max_per_window must be at least 1")
	}
	known := false
	for _, seconds := range ThrottleWindowSeconds {
		if t.WindowSeconds == seconds {
			known = true
			break
		}
	}
	if !known {
		return fmt.Errorf("throttle: window_seconds must be one of %s", joinInts(ThrottleWindowSeconds))
	}
	return t.validateGroupLimits()
}

// validateGroupLimits checks the limits of the groups, whether or not the throttle reads them
// (it is per destination): a number that is kept has to be one that can be switched on. The
// groups are checked in their order, so the same input always gets the same message.
func (t *ThrottleSettings) validateGroupLimits() error {
	named := make(map[DestinationGroup]bool, len(t.GroupLimits))
	for _, group := range DestinationGroups {
		named[group] = true
		if limit, ok := t.GroupLimits[group]; ok && limit < 1 {
			return fmt.Errorf("throttle: group_limits for %s must be at least 1", group)
		}
	}
	unknown := make([]string, 0)
	for group := range t.GroupLimits {
		if !named[group] {
			unknown = append(unknown, string(group))
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("throttle: group_limits names an unknown group %q: use gmail, microsoft, yahoo, apple or other", unknown[0])
	}
	return nil
}

func joinInts(values []int) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprintf("%d", v)
	}
	return strings.Join(parts, ", ")
}

// Bounds of a temporary slowdown.
const (
	DestinationSlowdownMinFactor = 0.05
	DestinationSlowdownMaxFactor = 1.0
	DestinationSlowdownMaxAhead  = 24 * time.Hour
	DestinationSlowdownMaxReason = 200
)

// DestinationSlowdown temporarily lowers the limit of one destination group of an email
// integration to Factor of what it is, until Until. It is written by the slowdown API
// and never through the integration form, and it is not a setting: once Until has
// passed it is ignored, and the next write removes it.
type DestinationSlowdown struct {
	Group  DestinationGroup `json:"group"`
	Factor float64          `json:"factor"`
	Until  time.Time        `json:"until"`
	Reason string           `json:"reason"`
}

// Active reports whether the slowdown is still in force at now.
func (s DestinationSlowdown) Active(now time.Time) bool {
	return s.Until.After(now)
}

// ScaledLimit is limit lowered by the slowdown: ceil(limit * factor), never below 1.
func (s DestinationSlowdown) ScaledLimit(limit int) int {
	// The product is rounded before it is rounded up: 20 * 0.35 is 7.000000000000001 in
	// floating point, and must not cost the group a place.
	product := math.Round(float64(limit)*s.Factor*1e9) / 1e9
	scaled := int(math.Ceil(product))
	if scaled < 1 {
		return 1
	}
	if scaled > limit && limit >= 1 {
		return limit
	}
	return scaled
}

// ActiveDestinationSlowdowns returns the slowdowns in force at now, one per group, in the
// order of DestinationGroups. A group named twice keeps its last entry.
func ActiveDestinationSlowdowns(slowdowns []DestinationSlowdown, now time.Time) []DestinationSlowdown {
	latest := make(map[DestinationGroup]DestinationSlowdown, len(slowdowns))
	for _, slowdown := range slowdowns {
		if slowdown.Active(now) && slowdown.Group.IsValid() {
			latest[slowdown.Group] = slowdown
		}
	}
	active := make([]DestinationSlowdown, 0, len(latest))
	for _, group := range DestinationGroups {
		if slowdown, ok := latest[group]; ok {
			active = append(active, slowdown)
		}
	}
	return active
}

// WithDestinationSlowdown returns the slowdowns after setting one: the ones in force
// without the entry of its group, plus the new one.
func WithDestinationSlowdown(slowdowns []DestinationSlowdown, set DestinationSlowdown, now time.Time) []DestinationSlowdown {
	kept := make([]DestinationSlowdown, 0, len(slowdowns)+1)
	for _, slowdown := range ActiveDestinationSlowdowns(slowdowns, now) {
		if slowdown.Group != set.Group {
			kept = append(kept, slowdown)
		}
	}
	kept = append(kept, set)
	sortDestinationSlowdowns(kept)
	return kept
}

// WithoutDestinationSlowdown returns the slowdowns in force after removing the group's.
func WithoutDestinationSlowdown(slowdowns []DestinationSlowdown, group DestinationGroup, now time.Time) []DestinationSlowdown {
	kept := make([]DestinationSlowdown, 0, len(slowdowns))
	for _, slowdown := range ActiveDestinationSlowdowns(slowdowns, now) {
		if slowdown.Group != group {
			kept = append(kept, slowdown)
		}
	}
	return kept
}

func sortDestinationSlowdowns(slowdowns []DestinationSlowdown) {
	order := make(map[DestinationGroup]int, len(DestinationGroups))
	for i, group := range DestinationGroups {
		order[group] = i
	}
	sort.SliceStable(slowdowns, func(i, j int) bool {
		return order[slowdowns[i].Group] < order[slowdowns[j].Group]
	})
}

// ErrIntegrationNotFound is returned when the workspace has no integration with the ID.
var ErrIntegrationNotFound = errors.New("integration not found")

// ErrNotEmailIntegration is returned when a slowdown is addressed to an integration that
// is not an email provider.
var ErrNotEmailIntegration = errors.New("integration is not an email integration")

// SetDestinationSlowdownRequest slows one destination group of an email integration down
// for a while.
type SetDestinationSlowdownRequest struct {
	WorkspaceID   string           `json:"workspace_id"`
	IntegrationID string           `json:"integration_id"`
	Group         DestinationGroup `json:"group"`
	Factor        float64          `json:"factor"`
	Until         time.Time        `json:"until"`
	Reason        string           `json:"reason"`
}

// Validate checks the request against the clock.
func (r *SetDestinationSlowdownRequest) Validate() error {
	return r.ValidateAt(time.Now())
}

// ValidateAt checks the request as if it were made at now.
func (r *SetDestinationSlowdownRequest) ValidateAt(now time.Time) error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.IntegrationID == "" {
		return fmt.Errorf("integration_id is required")
	}
	if !r.Group.IsValid() {
		return fmt.Errorf("group must be one of %s", joinGroups())
	}
	if math.IsNaN(r.Factor) || r.Factor < DestinationSlowdownMinFactor || r.Factor > DestinationSlowdownMaxFactor {
		return fmt.Errorf("factor must be between %g and %g", DestinationSlowdownMinFactor, DestinationSlowdownMaxFactor)
	}
	if r.Until.IsZero() {
		return fmt.Errorf("until is required")
	}
	if !r.Until.After(now) {
		return fmt.Errorf("until must be in the future")
	}
	if r.Until.After(now.Add(DestinationSlowdownMaxAhead)) {
		return fmt.Errorf("until must be at most 24 hours ahead")
	}
	if utf8.RuneCountInString(r.Reason) > DestinationSlowdownMaxReason {
		return fmt.Errorf("reason must be at most %d characters", DestinationSlowdownMaxReason)
	}
	return nil
}

// Slowdown is the entry the request sets.
func (r *SetDestinationSlowdownRequest) Slowdown() DestinationSlowdown {
	return DestinationSlowdown{Group: r.Group, Factor: r.Factor, Until: r.Until.UTC(), Reason: r.Reason}
}

// ClearDestinationSlowdownRequest ends a slowdown before its time.
type ClearDestinationSlowdownRequest struct {
	WorkspaceID   string           `json:"workspace_id"`
	IntegrationID string           `json:"integration_id"`
	Group         DestinationGroup `json:"group"`
}

// Validate checks the request.
func (r *ClearDestinationSlowdownRequest) Validate() error {
	if r.WorkspaceID == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.IntegrationID == "" {
		return fmt.Errorf("integration_id is required")
	}
	if !r.Group.IsValid() {
		return fmt.Errorf("group must be one of %s", joinGroups())
	}
	return nil
}

func joinGroups() string {
	parts := make([]string, len(DestinationGroups))
	for i, group := range DestinationGroups {
		parts[i] = string(group)
	}
	return strings.Join(parts, ", ")
}

// IntegrationSlowdownServiceInterface is the slowdown API. Both calls answer the
// slowdowns in force afterwards.
type IntegrationSlowdownServiceInterface interface {
	SetDestinationSlowdown(ctx context.Context, req SetDestinationSlowdownRequest) ([]DestinationSlowdown, error)
	ClearDestinationSlowdown(ctx context.Context, req ClearDestinationSlowdownRequest) ([]DestinationSlowdown, error)
}
