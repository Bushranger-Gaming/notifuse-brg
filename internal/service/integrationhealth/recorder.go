// Package integrationhealth keeps, in memory, what the sends of each email integration did
// lately, for workspaces.integrationHealth: when the provider last accepted an email, how many
// it refused in the last hour, and the last refusal. Nothing here is stored: a restart empties
// it, which the route says (its "since") rather than hides.
package integrationhealth

import (
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/internal/domain"
)

const (
	// windowMinutes is how far back errors_last_hour counts.
	windowMinutes = 60
	// maxKeys bounds the memory: one state per workspace and integration that ever reported,
	// each a fixed 60 buckets. Integrations are few, so the bound is a guard, not a limit
	// anyone meets; one past it is not recorded.
	maxKeys = 10000
	// rawErrorLimit bounds what the address mask reads, so a provider that answers with a
	// page of HTML costs no more than a short answer. It is far above the 200 kept.
	rawErrorLimit = 2000
)

type key struct {
	workspaceID   string
	integrationID string
}

type bucket struct {
	minute int64 // minutes since the epoch this bucket counts; 0 for never used
	count  int
}

// state is everything kept of one integration of one workspace.
type state struct {
	// reached: something reached the provider since the server started. Until then the
	// refusal count is "not known", not 0.
	reached     bool
	lastSentAt  time.Time
	lastErrorAt time.Time
	lastError   string
	lastClass   string
	// errors counts the refusals that say something of the provider, recipientErrors the bad
	// addresses (class recipient), which say something of the list.
	errors          counter
	recipientErrors counter
}

// counter counts events per minute over the last windowMinutes.
type counter [windowMinutes]bucket

func (c *counter) add(minute int64) {
	b := &c[minute%windowMinutes]
	if b.minute != minute {
		*b = bucket{minute: minute}
	}
	b.count++
}

// lastHour is the count of the windowMinutes up to nowMinute.
func (c *counter) lastHour(nowMinute int64) int {
	n := 0
	for _, b := range c {
		if b.minute != 0 && b.minute > nowMinute-windowMinutes && b.minute <= nowMinute {
			n += b.count
		}
	}
	return n
}

// Recorder is the in-memory record. It is safe for concurrent use; a call is a lock, a map
// lookup and an increment, and a refusal also reads and masks its text before taking the lock.
type Recorder struct {
	mu      sync.Mutex
	now     func() time.Time
	started time.Time
	states  map[key]*state
}

var (
	_ domain.IntegrationHealthRecorder = (*Recorder)(nil)
	_ domain.IntegrationHealthReader   = (*Recorder)(nil)
)

// New starts a recorder; its start is the "since" of the route.
func New() *Recorder {
	return NewWithClock(time.Now)
}

// NewWithClock is New with the clock the tests move.
func NewWithClock(now func() time.Time) *Recorder {
	return &Recorder{now: now, started: now().UTC(), states: make(map[key]*state)}
}

// Started is when the recorder began counting.
func (r *Recorder) Started() time.Time { return r.started }

// stateFor returns the state of a key, creating it unless the bound is reached. Called with
// the lock held.
func (r *Recorder) stateFor(workspaceID, integrationID string) *state {
	k := key{workspaceID, integrationID}
	s := r.states[k]
	if s == nil {
		if len(r.states) >= maxKeys {
			return nil
		}
		s = &state{}
		r.states[k] = s
	}
	return s
}

// RecordAccepted notes that the provider accepted an email. A nil recorder records nothing, so
// a worker built without one needs no check.
func (r *Recorder) RecordAccepted(workspaceID, integrationID string) {
	if r == nil || integrationID == "" {
		return
	}
	now := r.now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.stateFor(workspaceID, integrationID); s != nil {
		s.reached = true
		s.lastSentAt = now
	}
}

// RecordPaced notes that the provider answered a queued email with "too fast". The queue slows
// down and sends it later by itself, so nobody has to act: it only proves the provider was reached.
func (r *Recorder) RecordPaced(workspaceID, integrationID string) {
	if r == nil || integrationID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.stateFor(workspaceID, integrationID); s != nil {
		s.reached = true
	}
}

// RecordRefused notes that the provider refused an email: the class pkg/emailerror gave the
// error, and its text, which is kept cut to 200 characters with every email address masked. A
// refusal of class recipient is counted apart and never becomes the last error: a few bad
// addresses in a list do not make the provider look broken, nor hide that it is.
func (r *Recorder) RecordRefused(workspaceID, integrationID, class string, cause error) {
	if r == nil || integrationID == "" {
		return
	}
	text := ""
	if cause != nil {
		text = Sanitize(cause.Error())
	}
	switch class {
	case domain.IntegrationErrorClassRecipient, domain.IntegrationErrorClassProvider, domain.IntegrationErrorClassUnknown:
	default:
		class = domain.IntegrationErrorClassUnknown
	}

	now := r.now().UTC()
	minute := now.Unix() / 60
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.stateFor(workspaceID, integrationID)
	if s == nil {
		return
	}
	s.reached = true
	if class == domain.IntegrationErrorClassRecipient {
		s.recipientErrors.add(minute)
		return
	}
	s.lastErrorAt = now
	s.lastError = text
	s.lastClass = class
	s.errors.add(minute)
}

// Health answers the integrations asked for: a key for each, all nulls for one that has
// nothing, and the queue's Waiting left 0 for the caller to fill.
func (r *Recorder) Health(workspaceID string, integrationIDs []string) map[string]domain.IntegrationHealth {
	out := make(map[string]domain.IntegrationHealth, len(integrationIDs))
	if r == nil {
		for _, id := range integrationIDs {
			out[id] = domain.IntegrationHealth{}
		}
		return out
	}
	nowMinute := r.now().UTC().Unix() / 60

	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range integrationIDs {
		s := r.states[key{workspaceID, id}]
		if s == nil {
			out[id] = domain.IntegrationHealth{}
			continue
		}
		var h domain.IntegrationHealth
		if !s.lastSentAt.IsZero() {
			at := s.lastSentAt.Truncate(time.Second)
			h.LastSentAt = &at
		}
		if s.reached {
			errors, recipients := s.errors.lastHour(nowMinute), s.recipientErrors.lastHour(nowMinute)
			h.ErrorsLastHour, h.RecipientErrorsLastHour = &errors, &recipients
		}
		if !s.lastErrorAt.IsZero() {
			at, text, class := s.lastErrorAt.Truncate(time.Second), s.lastError, s.lastClass
			h.LastErrorAt, h.LastError, h.LastErrorClass = &at, &text, &class
		}
		out[id] = h
	}
	return out
}

// addressPattern finds an email address in free text: a local part, an at sign (or the
// forms a provider's JSON or URL carries it in) and a dotted domain. Quotes, brackets,
// commas and the like end it, so "to":"a@b.test" and <a@b.test> are found whole.
var addressPattern = regexp.MustCompile(`(?i)[\p{L}\p{N}._%+\-!#$&*=?^{|}~']+(?:@|＠|%(?:25)*40|&#0*64;|&#x0*40;|&commat;|\\u0040)[\p{L}\p{N}\-]+(?:\.[\p{L}\p{N}\-]+)*`)

// Sanitize is what the route may say of a provider's error: every email address replaced by
// "[address]", then cut to 200 characters (never in the middle of a character).
func Sanitize(text string) string {
	if len(text) > rawErrorLimit {
		text = text[:rawErrorLimit]
	}
	text = strings.ToValidUTF8(text, "")
	text = addressPattern.ReplaceAllString(text, domain.IntegrationHealthAddressMask)
	if utf8.RuneCountInString(text) > domain.MaxIntegrationHealthErrorLength {
		text = string([]rune(text)[:domain.MaxIntegrationHealthErrorLength])
	}
	return text
}
