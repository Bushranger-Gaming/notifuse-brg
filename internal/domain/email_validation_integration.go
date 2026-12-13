package domain

import (
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/pkg/crypto"
)

// Email validation (Reacher) integration. One per workspace: the mailbox probe the verified
// (cold) uploads, the "check a list" page and the Email validation dashboard all read. Nothing
// about the probe is hard-coded or read from the environment: the endpoint, the Cloudflare
// Access service token, the pace and the daily cap are all here.

// Defaults of the settings a request may leave at zero.
const (
	// EmailValidationDefaultPacePerMinute is the pace the probe box was sized for: at most four
	// probes a minute, one at a time.
	EmailValidationDefaultPacePerMinute = 4
	// EmailValidationMaxPacePerMinute bounds what an owner can ask of one probe box.
	EmailValidationMaxPacePerMinute = 60
	// EmailValidationDefaultUnknownRetryMinutes is how long an address the probe could not
	// judge waits before its one retry.
	EmailValidationDefaultUnknownRetryMinutes = 30
	// EmailValidationMaxUnknownRetryMinutes bounds the wait at a day.
	EmailValidationMaxUnknownRetryMinutes = 24 * 60
	// EmailValidationMaxDailyCap bounds the daily cap at a number no probe box reaches.
	EmailValidationMaxDailyCap = 1000000
	// EmailValidationProviderReacher names the only probe the integration speaks to.
	EmailValidationProviderReacher = "reacher"
	// EmailValidationTestAddress is the one address Test connection checks: the QA inbox of the
	// operator, a real mailbox, so a working endpoint answers safe.
	EmailValidationTestAddress = "emilyypondd@gmail.com"
	// EmailValidationDefaultGroupPacePerMinute is the pace in force for a provider group that
	// names none: two checks a minute per provider (Adrian's pace of 12 Dec).
	EmailValidationDefaultGroupPacePerMinute = 2
	// EmailValidationMaxGroupPacePerMinute bounds a group's pace.
	EmailValidationMaxGroupPacePerMinute = 60
	// EmailValidationPort25LanePerMinute is the technical ceiling every port-25 check shares
	// (everything except Microsoft's browser checks), whatever the groups' own paces.
	EmailValidationPort25LanePerMinute = 4
	// The port-25 slot's starts a minute are a setting (mail_lane_per_minute), never above what the checker box holds:
	// at 6 a minute real checks took 20 to 70 seconds. 0 or missing is the default, which is the ceiling.
	EmailValidationDefaultMailLanePerMinute = EmailValidationPort25LanePerMinute
	EmailValidationMinMailLanePerMinute     = 1
	EmailValidationMaxMailLanePerMinute     = EmailValidationPort25LanePerMinute
	// EmailValidationSecretRequiredMessage is what Save and Test connection answer when the
	// endpoint address changed and the access secret was left blank: the stored token belongs to
	// the stored address and is never sent to a new one.
	EmailValidationSecretRequiredMessage = "The address changed: enter the access secret again"
	// EmailValidationYahooNotCheckableMessage is what a save that names smtp or browser for the
	// yahoo group is refused with: over SMTP Yahoo says "exists" to made-up addresses, so its
	// mailboxes cannot be checked, for good.
	EmailValidationYahooNotCheckableMessage = "Yahoo says yes to made-up addresses, so its mailboxes can't be checked"
)

// The verification method a provider group is asked by (a setting per group; "off" means an
// address of that group is never asked about and its rows are added as not checked).
const (
	EmailValidationMethodOff     = "off"
	EmailValidationMethodSMTP    = "smtp"
	EmailValidationMethodBrowser = "browser"
)

// What an "unknown" of a group the checker CAN judge leads to (a setting per group).
const (
	// EmailValidationUnknownRejectAfterRetry: the one retry, then a reject.
	EmailValidationUnknownRejectAfterRetry = "reject_after_retry"
	// EmailValidationUnknownNotChecked: the one retry, then added as not checked.
	EmailValidationUnknownNotChecked = "not_checked"
)

// What a page the checker does not know leads to (a setting per group): the probe's own headless
// trouble (its browser crashed, or the provider showed it a page it has no rule for) once the
// checker is proven good. Timeouts, no_connect and real unknowns are not touched by it.
const (
	// EmailValidationUnknownPageNoAnswer (the default, also for settings saved before the field
	// existed): the one retry, then the group's unknown policy, as "no answer".
	EmailValidationUnknownPageNoAnswer = "no_answer"
	// EmailValidationUnknownPageNotChecked: the one retry, then the address is added as not
	// checked, whatever the group's unknown policy says.
	EmailValidationUnknownPageNotChecked = "not_checked"
)

// The lanes a probe runs in. Everything over port 25 shares one lane and runs one at a time;
// Microsoft's browser checks have their own lane beside it (request header X-Probe-Lane: web).
const (
	EmailValidationLanePort25 = "port25"
	EmailValidationLaneWeb    = "web"
	// EmailValidationLaneMicrosoftMail is the logical lane of a Microsoft consumer mailbox asked by
	// Microsoft's own mail server (setting microsoft_mail_server). It is not a third physical lane: it
	// uses the port-25 lane's slot (the 4 a minute, one at a time), with a pace of its own under the pace
	// key EmailValidationPaceMicrosoftMail, and its own stop and rests (the mail_* columns of the gate).
	EmailValidationLaneMicrosoftMail = "ms_mail"
	// EmailValidationPaceMicrosoftMail is the key the starts of the mail-server way are kept under in the
	// pace table, apart from the browser's key "microsoft": hotmail.com by mail server and outlook.com by
	// browser run side by side, each at its own speed.
	EmailValidationPaceMicrosoftMail = "microsoft_mail"
	// The two ways a row of the mail-server lane is decided without a check of its own. They are names for
	// ProcessNextProbe and HasProbeWork, never a stored lane (the rows' lane is ms_mail): the row whose "invalid"
	// answer a later good answer confirmed, and the row that waited 24 hours for such a confirmation in vain.
	EmailValidationLaneMailConfirmed = EmailValidationLaneMicrosoftMail + "_confirmed"
	EmailValidationLaneMailReleased  = EmailValidationLaneMicrosoftMail + "_released"
)

// EmailValidationGroupSettings is what the pipeline knows about one provider group. The zero
// value is every default; only microsoft and yahoo ever have a method other than smtp.
type EmailValidationGroupSettings struct {
	// Method is how the group is asked: off, smtp or browser. Only microsoft and yahoo may be
	// off or browser; every other group is always smtp and a stored other value is ignored.
	Method string `json:"method,omitempty"`
	// PacePerMinute is the most checks of this group started in a minute; zero means the default
	// (2), and 0 for yahoo is how the group is switched off entirely... use Method off for that.
	PacePerMinute int `json:"pace_per_minute,omitempty"`
	// SecondsBetweenChecks is the pace of a group that is asked less than once a minute: at least
	// this many seconds between two starts (60 to 3600). When it is set PacePerMinute is ignored;
	// nil (a save that leaves it out keeps the stored one) and 0 mean PacePerMinute decides.
	SecondsBetweenChecks *int `json:"seconds_between_checks,omitempty"`
	// SafeProvesMailbox: whether a "safe" answer proves the mailbox exists. True for gmail, apple
	// and microsoft (Ops' control of 12 Dec: right 12 of 12); false for everyone else, whose
	// servers accept every address and bounce later - a safe answer there is recorded as risky.
	SafeProvesMailbox *bool `json:"safe_proves_mailbox,omitempty"`
	// UnknownPolicy is what a real "unknown" of a group the checker can judge leads to after its
	// one retry: rejected, or added as not checked.
	UnknownPolicy string `json:"unknown_policy,omitempty"`
	// UnknownPagePolicy is what the probe's headless trouble (its browser crashed or met a page it
	// does not know) leads to after its one retry, once the checker is proven good: no_answer (the
	// default) or not_checked. It does not change what the Microsoft lane's stop counts.
	UnknownPagePolicy string `json:"unknown_page_policy,omitempty"`
	// Paused stops the group's checks without deciding its people: they wait (staged, waiting,
	// retry), whatever the group's method says, and unpausing goes on where it stopped - tries,
	// doubts and file order stay. Paused wins over off: with the method off AND paused nobody is
	// added as not checked either. Absent means false; false sent is a value and is kept as sent.
	Paused *bool `json:"paused,omitempty"`
}

// The bounds of SecondsBetweenChecks. The starts of a group are kept for EmailValidationMaxPaceWindow,
// so the longest gap is never forgotten, not over a restart either.
const (
	EmailValidationMinSecondsBetweenChecks = 60
	EmailValidationMaxSecondsBetweenChecks = 3600
	EmailValidationMaxPaceWindow           = EmailValidationMaxSecondsBetweenChecks * time.Second
)

// groupsEditable are the groups whose method is a real choice; every other group is always smtp.
// Yahoo is not among them any more: it can only be off (the default) or paused - over SMTP it says
// "exists" to made-up addresses, so its mailboxes cannot be checked, for good.
var groupsEditable = map[string]bool{
	EmailValidationGroupMicrosoft: true,
}

// groupsSafeProvesDefault: a safe answer proves the mailbox at these providers (Ops' control).
var groupsSafeProvesDefault = map[string]bool{
	EmailValidationGroupGmail:     true,
	EmailValidationGroupApple:     true,
	EmailValidationGroupMicrosoft: true,
}

// EmailValidationSettings configures the email validation integration.
type EmailValidationSettings struct {
	// Provider is "reacher" (the default when empty).
	Provider string `json:"provider,omitempty"`
	// EndpointURL is the probe's base URL, e.g. https://validator-api.brgdesk.com.
	EndpointURL string `json:"endpoint_url"`
	// AccessClientID is the Cloudflare Access service token's id (not a secret).
	AccessClientID string `json:"access_client_id,omitempty"`
	// EncryptedAccessClientSecret is the token's secret, encrypted like every integration secret.
	EncryptedAccessClientSecret string `json:"encrypted_access_client_secret,omitempty"`
	// AccessClientSecret is the decrypted secret. Never stored, and blanked by Redact before
	// any API response.
	AccessClientSecret string `json:"access_client_secret,omitempty"`
	// Enabled switches the probe on. Off, verified uploads wait and nothing is inserted.
	Enabled bool `json:"enabled"`
	// PacePerMinute is the older pace of the whole box: it limits nothing the worker starts (every start is limited by
	// the groups' own paces and by MailLanePerMinute); it only sizes the day's capacity the dashboard shows
	// (DailyCapacity, 1,440 minutes of it). Zero means the default.
	PacePerMinute int `json:"pace_per_minute"`
	// MailLanePerMinute is how many checks may start in a minute on the port-25 slot, every provider and the control
	// inbox together: 1 to 4, missing or 0 is 4 (EmailValidationDefaultMailLanePerMinute). Never more than 4. A value
	// stored out of range reads as 4, never as no limit (MailLanePerMinuteOf).
	MailLanePerMinute int `json:"mail_lane_per_minute,omitempty"`
	// DailyCap is the most probes started in a UTC day; zero means only the pace limits.
	DailyCap int `json:"daily_cap"`
	// UnknownRetryMinutes is the wait before the one retry of an address the probe could not
	// judge. Zero means the default; the least is the default (30).
	UnknownRetryMinutes int `json:"unknown_retry_minutes"`
	// TypoSuggestions switches the domain typo check of the rules stage on; absent means on.
	TypoSuggestions *bool `json:"typo_suggestions,omitempty"`
	// DisposableCheck switches the disposable-domain check of the rules stage on; absent means on.
	DisposableCheck *bool `json:"disposable_check,omitempty"`
	// ProbeIP is the IPv4 address of the probe box, asked about on the block lists. Empty means
	// the dedicated probe box's address the fork was set up with.
	ProbeIP string `json:"probe_ip,omitempty"`
	// ControlAddress is the known-good inbox the probe is trusted by: an "invalid" answer is
	// only acted on when it answered safe recently. Empty means the test address (the QA inbox).
	ControlAddress string `json:"control_address,omitempty"`
	// WebStopMax is the limit of window A of the Microsoft lane's stop: more than this many of the
	// last 30 checks without an answer, across every Microsoft domain EXCEPT outlook.com, stops the
	// lane. Zero means the default (5); 1 to 29.
	WebStopMax int `json:"web_stop_max,omitempty"`
	// WebStopOutlookMax is the limit of window B: more than this many of the last 30 checks of
	// outlook.com (that domain only) without an answer stops the whole lane. Zero means the
	// default (15); 1 to 29.
	WebStopOutlookMax int `json:"web_stop_outlook_max,omitempty"`
	// Groups holds the per-provider-group settings, keyed by group name; a group left out runs
	// with its defaults (see GroupSettings).
	Groups map[string]*EmailValidationGroupSettings `json:"groups,omitempty"`
	// MicrosoftMailServer says which Microsoft consumer domains are asked by Microsoft's mail server
	// instead of the browser. Missing or empty: everything as before (see EmailValidationMicrosoftMailServer).
	MicrosoftMailServer *EmailValidationMicrosoftMailServer `json:"microsoft_mail_server,omitempty"`
}

// The bounds and defaults of the mail-server way for Microsoft (setting microsoft_mail_server).
const (
	// EmailValidationDefaultSpecialAnswerText is the words that make an answer Microsoft's special one.
	EmailValidationDefaultSpecialAnswerText = "belong to multiple regions"
	// EmailValidationSpecialAnswerTextMin and Max bound a text that is set (in characters).
	EmailValidationSpecialAnswerTextMin = 10
	EmailValidationSpecialAnswerTextMax = 200
	// The mail-server way is asked 1 to 4 times a minute, 2 by default (4 is the port-25 lane's own
	// ceiling, which is Hostinger's limit and not a setting).
	EmailValidationDefaultMailChecksPerMinute = 2
	EmailValidationMinMailChecksPerMinute     = 1
	EmailValidationMaxMailChecksPerMinute     = 4
	// EmailValidationHotmailDomain is the one domain of group A of the mail-server way.
	EmailValidationHotmailDomain = "hotmail.com"
	// EmailValidationOthersNeedSpecialMessage is what a save is refused with when "others" is on and
	// reading Microsoft's special answer is not.
	EmailValidationOthersNeedSpecialMessage = "Reading Microsoft's special answer has to be on for this"
)

// EmailValidationMicrosoftMailServer is the setting that moves Microsoft consumer mailboxes from the
// browser to Microsoft's own mail server (13 Dec 2026). Both ways are off by default; with both off
// nothing changes. The shape is the one the console is built against.
type EmailValidationMicrosoftMailServer struct {
	// Hotmail: hotmail.com is asked by its mail server.
	Hotmail bool `json:"hotmail"`
	// Others: every other Microsoft consumer domain too (outlook.com, live, msn, the country versions,
	// hotmail.com.au included). It makes no sense without SpecialAnswerExists: Microsoft's mail server
	// answers a real person at those domains with its special answer.
	Others bool `json:"others"`
	// SpecialAnswerExists: the special answer means the mailbox exists.
	SpecialAnswerExists bool `json:"special_answer_exists"`
	// SpecialAnswerText is the words that make an answer the special one ("" is the default).
	SpecialAnswerText string `json:"special_answer_text"`
	// ChecksPerMinute is the pace of the mail-server way, 1 to 4; 0 or missing is 2.
	ChecksPerMinute int `json:"checks_per_minute"`
	// SpecialAnswerOnSince is when special_answer_exists was last switched from off to on. The SERVER owns
	// it (a save sets it; what a request carries is ignored): a distrust of the special answer older
	// than this is over (an owner switched the setting off and on again).
	SpecialAnswerOnSince *time.Time `json:"special_answer_on_since,omitempty"`
}

// ChecksPerMinuteOf is the pace in force: 1 to 4 as set, else 2. A value out of range that is stored
// anyway reads as the default, never as "no limit".
func (m *EmailValidationMicrosoftMailServer) ChecksPerMinuteOf() int {
	if m == nil || m.ChecksPerMinute < EmailValidationMinMailChecksPerMinute || m.ChecksPerMinute > EmailValidationMaxMailChecksPerMinute {
		return EmailValidationDefaultMailChecksPerMinute
	}
	return m.ChecksPerMinute
}

// SpecialAnswerTextOf is the words in force: the text as set, else the default; a stored text that is
// too short or too long reads as the default.
func (m *EmailValidationMicrosoftMailServer) SpecialAnswerTextOf() string {
	if m == nil {
		return EmailValidationDefaultSpecialAnswerText
	}
	text := strings.TrimSpace(m.SpecialAnswerText)
	if n := len([]rune(text)); n < EmailValidationSpecialAnswerTextMin || n > EmailValidationSpecialAnswerTextMax {
		return EmailValidationDefaultSpecialAnswerText
	}
	return text
}

// validate refuses what a save may not store; the error names the field.
func (m *EmailValidationMicrosoftMailServer) validate() error {
	if m == nil {
		return nil
	}
	if m.ChecksPerMinute != 0 && (m.ChecksPerMinute < EmailValidationMinMailChecksPerMinute || m.ChecksPerMinute > EmailValidationMaxMailChecksPerMinute) {
		return fmt.Errorf("microsoft_mail_server.checks_per_minute must be between %d and %d, or 0 for the default (%d)",
			EmailValidationMinMailChecksPerMinute, EmailValidationMaxMailChecksPerMinute, EmailValidationDefaultMailChecksPerMinute)
	}
	if text := strings.TrimSpace(m.SpecialAnswerText); text != "" {
		if n := len([]rune(text)); n < EmailValidationSpecialAnswerTextMin || n > EmailValidationSpecialAnswerTextMax {
			return fmt.Errorf("microsoft_mail_server.special_answer_text must be between %d and %d characters, or empty for the default",
				EmailValidationSpecialAnswerTextMin, EmailValidationSpecialAnswerTextMax)
		}
		m.SpecialAnswerText = text
	} else {
		m.SpecialAnswerText = ""
	}
	if m.Others && !m.SpecialAnswerExists {
		return fmt.Errorf("%s", EmailValidationOthersNeedSpecialMessage)
	}
	return nil
}

// emailDomainOf is the lower-case domain of an address ("" when it has none).
func emailDomainOf(email string) string {
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(email[at+1:]))
}

// MailServerFor says whether the Microsoft mailbox of this address is asked by Microsoft's mail server:
// hotmail.com when "hotmail" is on, every other domain when "others" is on AND reading the special
// answer is (without it that way makes no sense, so a stored "others" alone reads as off). While
// Microsoft's method is off nobody is asked either way.
func (s *EmailValidationSettings) MailServerFor(email string) bool {
	if s == nil || s.MicrosoftMailServer == nil || s.MethodOf(EmailValidationGroupMicrosoft) == EmailValidationMethodOff {
		return false
	}
	if emailDomainOf(email) == EmailValidationHotmailDomain {
		return s.MicrosoftMailServer.Hotmail
	}
	return s.MicrosoftMailServer.Others && s.MicrosoftMailServer.SpecialAnswerExists
}

// MailServerInUse says whether any Microsoft mailbox is asked by the mail server.
func (s *EmailValidationSettings) MailServerInUse() bool {
	return s.MailServerFor("a@"+EmailValidationHotmailDomain) || s.MailServerFor("a@outlook.com")
}

// MailLanePerMinuteOf is how many checks may start in a minute on the port-25 slot, in force: 1 to 4 as set, else 4.
// A value out of range that is stored anyway (a hand-edited row) reads as 4, never as "no limit".
func (s *EmailValidationSettings) MailLanePerMinuteOf() int {
	if s == nil || s.MailLanePerMinute < EmailValidationMinMailLanePerMinute || s.MailLanePerMinute > EmailValidationMaxMailLanePerMinute {
		return EmailValidationDefaultMailLanePerMinute
	}
	return s.MailLanePerMinute
}

// MailPaceOf is the pace of the mail-server way in force (checks a minute).
func (s *EmailValidationSettings) MailPaceOf() int {
	if s == nil {
		return EmailValidationDefaultMailChecksPerMinute
	}
	return s.MicrosoftMailServer.ChecksPerMinuteOf()
}

// SpecialAnswerOn says whether Microsoft's special answer is read as "exists".
func (s *EmailValidationSettings) SpecialAnswerOn() bool {
	return s != nil && s.MicrosoftMailServer != nil && s.MicrosoftMailServer.SpecialAnswerExists
}

// SpecialAnswerText is the words that make an answer the special one, in force.
func (s *EmailValidationSettings) SpecialAnswerText() string {
	if s == nil {
		return EmailValidationDefaultSpecialAnswerText
	}
	return s.MicrosoftMailServer.SpecialAnswerTextOf()
}

// SpecialAnswerOnSince is when the special answer was last switched on (nil: no switch was saved).
func (s *EmailValidationSettings) SpecialAnswerOnSince() *time.Time {
	if s == nil || s.MicrosoftMailServer == nil {
		return nil
	}
	return s.MicrosoftMailServer.SpecialAnswerOnSince
}

// NoteSpecialAnswerSwitch is what a save does to the setting's server-owned time: a save that turns
// special_answer_exists from off to on stamps now (it clears a distrust older than that), one that
// leaves it on keeps the stored stamp, one that leaves it off has none. What the request carried is
// ignored. stored is the settings as they were before the save (nil: none).
func (s *EmailValidationSettings) NoteSpecialAnswerSwitch(stored *EmailValidationSettings, now time.Time) {
	if s == nil || s.MicrosoftMailServer == nil {
		return
	}
	m := s.MicrosoftMailServer
	if !m.SpecialAnswerExists {
		m.SpecialAnswerOnSince = nil
		return
	}
	if stored != nil && stored.SpecialAnswerOn() {
		m.SpecialAnswerOnSince = stored.SpecialAnswerOnSince()
		return
	}
	at := now.UTC()
	m.SpecialAnswerOnSince = &at
}

// GroupSettings is the settings of one provider group with every default applied. It never
// returns nil, so callers can use it directly.
func (s *EmailValidationSettings) GroupSettings(group string) *EmailValidationGroupSettings {
	out := &EmailValidationGroupSettings{
		Method:        EmailValidationMethodSMTP,
		PacePerMinute: EmailValidationDefaultGroupPacePerMinute,
	}
	safeProves := groupsSafeProvesDefault[group]
	if group == EmailValidationGroupYahoo {
		// Yahoo stays off until it is switched on (the browser method can send a person a reset
		// code, and Adrian has not ruled yet).
		out.Method = EmailValidationMethodOff
		out.PacePerMinute = 0
	}
	if group == EmailValidationGroupMicrosoft {
		// The browser method exists and the control passed on 12 Dec, but the integration ships
		// with it off until it is switched on.
		out.Method = EmailValidationMethodOff
	}
	if group == EmailValidationGroupMicrosoft || group == EmailValidationGroupYahoo {
		out.UnknownPolicy = EmailValidationUnknownNotChecked
	} else {
		out.UnknownPolicy = EmailValidationUnknownRejectAfterRetry
	}
	out.UnknownPagePolicy = EmailValidationUnknownPageNoAnswer
	stored := s.Groups[group]
	out.SafeProvesMailbox = &safeProves
	if stored == nil {
		return out
	}
	// A method smtp or browser stored for Yahoo by v55 is ignored (only microsoft is editable):
	// the group reads as off everywhere, asked by nothing but its own pause.
	if groupsEditable[group] {
		switch stored.Method {
		case EmailValidationMethodOff, EmailValidationMethodSMTP, EmailValidationMethodBrowser:
			out.Method = stored.Method
		}
	}
	if stored.PacePerMinute > 0 && !(group == EmailValidationGroupYahoo && out.Method == EmailValidationMethodOff) {
		// A pace stored for Yahoo by v55, while it read as asked, is not kept: the group is off.
		out.PacePerMinute = stored.PacePerMinute
	}
	out.SecondsBetweenChecks = stored.SecondsBetweenChecks
	if out.Method != EmailValidationMethodOff && out.PacePerMinute <= 0 {
		// Yahoo ships off with a pace of 0: switched on without a pace of its own it runs at the
		// default, or its addresses would wait for ever for a check that is never allowed.
		out.PacePerMinute = EmailValidationDefaultGroupPacePerMinute
	}
	if stored.SafeProvesMailbox != nil {
		safeProves = *stored.SafeProvesMailbox
	}
	switch stored.UnknownPolicy {
	case EmailValidationUnknownRejectAfterRetry, EmailValidationUnknownNotChecked:
		out.UnknownPolicy = stored.UnknownPolicy
	}
	switch stored.UnknownPagePolicy {
	case EmailValidationUnknownPageNoAnswer, EmailValidationUnknownPageNotChecked:
		out.UnknownPagePolicy = stored.UnknownPagePolicy
	}
	out.Paused = stored.Paused
	out.SafeProvesMailbox = &safeProves
	return out
}

// PausedOf reports whether the group's checks are stopped and its people wait. The control inbox
// is asked whatever its provider's pause says (like every other setting of its group).
func (s *EmailValidationSettings) PausedOf(group string) bool {
	if s == nil {
		return false
	}
	stored := s.Groups[group]
	return stored != nil && stored.Paused != nil && *stored.Paused
}

// MethodOf is the method the group is asked by: off, smtp or browser.
func (s *EmailValidationSettings) MethodOf(group string) string {
	if s == nil {
		return EmailValidationMethodOff
	}
	return s.GroupSettings(group).Method
}

// LaneOf is the lane a probe of the address runs in: the mail-server lane for a Microsoft consumer
// mailbox of a domain asked by Microsoft's mail server (setting microsoft_mail_server), the web lane
// for the other Microsoft mailboxes asked by the browser, the shared port-25 lane for everything else.
func (s *EmailValidationSettings) LaneOf(group, email string) string {
	if s == nil || group != EmailValidationGroupMicrosoft {
		return EmailValidationLanePort25
	}
	switch {
	case s.MailServerFor(email):
		return EmailValidationLaneMicrosoftMail
	case s.MethodOf(group) == EmailValidationMethodBrowser:
		return EmailValidationLaneWeb
	}
	return EmailValidationLanePort25
}

// MicrosoftLanes are the lanes the people of the Microsoft group may be in with these settings: one
// for hotmail.com and one for every other domain (the same lane twice is listed once).
func (s *EmailValidationSettings) MicrosoftLanes() []string {
	lanes := []string{s.LaneOf(EmailValidationGroupMicrosoft, "a@"+EmailValidationHotmailDomain)}
	if other := s.LaneOf(EmailValidationGroupMicrosoft, "a@outlook.com"); other != lanes[0] {
		lanes = append(lanes, other)
	}
	return lanes
}

// UsesPort25 says whether the group's people are asked through the port-25 slot: every group but Microsoft
// is, Microsoft's people when any of its lanes is the port-25 lane or the mail-server lane (which shares
// its slot). Only the browser's web lane is a slot of its own.
func (s *EmailValidationSettings) UsesPort25(group string) bool {
	if group != EmailValidationGroupMicrosoft {
		return true
	}
	for _, lane := range s.MicrosoftLanes() {
		if lane != EmailValidationLaneWeb {
			return true
		}
	}
	return false
}

// MicrosoftLanesStopped says whether every lane the Microsoft group's people are in is stopped (one
// that still goes on keeps the group's checks going): then the group's checks stand still.
func (s *EmailValidationSettings) MicrosoftLanesStopped(g EmailValidationGate) bool {
	for _, lane := range s.MicrosoftLanes() {
		stopped := false
		switch lane {
		case EmailValidationLaneWeb:
			stopped = g.WebStopped
		case EmailValidationLaneMicrosoftMail:
			stopped = g.Mail.Stopped
		}
		if !stopped {
			return false
		}
	}
	return true
}

// GroupPaceOf is the group's pace in force: how many checks may start in its window (GroupWindowOf,
// one minute unless the group is asked more slowly than that); 0 means the group is not asked.
func (s *EmailValidationSettings) GroupPaceOf(group string) int {
	if s == nil {
		return 0
	}
	settings := s.GroupSettings(group)
	if settings.PacePerMinute > 0 && settings.slow() {
		return 1
	}
	return settings.PacePerMinute
}

// slow reports whether the group is paced by SecondsBetweenChecks.
func (g *EmailValidationGroupSettings) slow() bool {
	return g.SecondsBetweenChecks != nil && *g.SecondsBetweenChecks > 0
}

// GroupWindowOf is the rolling window the group's pace counts in: a minute, or the group's own
// seconds between two checks.
func (s *EmailValidationSettings) GroupWindowOf(group string) time.Duration {
	if s != nil {
		if settings := s.GroupSettings(group); settings.slow() {
			return time.Duration(*settings.SecondsBetweenChecks) * time.Second
		}
	}
	return time.Minute
}

// EmailValidationPaceControl is the name the starts of our own checks (the control inbox, Test
// connection) are kept under when their provider is asked less than once a minute.
const EmailValidationPaceControl = "control"

// ControlPaceGroup is the group a check of our own inbox is paced and kept under: its provider's, or
// one of its own when that provider is asked less than once a minute. Such a check is not held by the
// slow pace, and it must not use it up either: after it no address of the provider would be asked for
// the whole window.
func (s *EmailValidationSettings) ControlPaceGroup(group string) string {
	if s.GroupWindowOf(group) > time.Minute {
		return EmailValidationPaceControl
	}
	return group
}

// GroupWindows is GroupWindowOf of every provider group.
func (s *EmailValidationSettings) GroupWindows() map[string]time.Duration {
	windows := make(map[string]time.Duration, len(EmailValidationGroupsInOrder))
	for _, group := range EmailValidationGroupsInOrder {
		windows[group] = s.GroupWindowOf(group)
	}
	return windows
}

// SafeProvesMailboxOf reports whether a "safe" answer of the group proves the mailbox.
func (s *EmailValidationSettings) SafeProvesMailboxOf(group string) bool {
	if s == nil {
		return false
	}
	return s.GroupSettings(group).SafeProvesMailbox != nil && *s.GroupSettings(group).SafeProvesMailbox
}

// UnknownPolicyOf is what a real "unknown" of the group leads to after its one retry.
func (s *EmailValidationSettings) UnknownPolicyOf(group string) string {
	if s == nil {
		return EmailValidationUnknownRejectAfterRetry
	}
	return s.GroupSettings(group).UnknownPolicy
}

// UnknownPagePolicyOf is what the probe's headless trouble in the group leads to after its one retry.
func (s *EmailValidationSettings) UnknownPagePolicyOf(group string) string {
	if s == nil {
		return EmailValidationUnknownPageNoAnswer
	}
	return s.GroupSettings(group).UnknownPagePolicy
}

// KeepUnnamedFrom carries over from the stored settings what a save does not name: the settings per
// provider group, field by field, the limits of the Microsoft stop, the probe's IP, the control
// inbox, the pace, the wait before the retry and the two options of the rules. A screen or a script that knows only some of the settings
// must not reset the others by saving: Microsoft would fall back to "off" and its people would be
// added as not checked without anybody having chosen that. A value the save names, a default
// included, is what is saved. The on/off switch, the endpoint and the daily cap are the caller's
// own: 0 is a real daily cap (none).
func (s *EmailValidationSettings) KeepUnnamedFrom(stored *EmailValidationSettings) {
	if s == nil || stored == nil {
		return
	}
	if s.PacePerMinute == 0 {
		s.PacePerMinute = stored.PacePerMinute
	}
	if s.MailLanePerMinute == 0 {
		// As it reads: a stored value out of range is the default and must not make a save that does not name it fail.
		if kept := stored.MailLanePerMinuteOf(); stored.MailLanePerMinute != 0 && kept == stored.MailLanePerMinute {
			s.MailLanePerMinute = kept
		}
	}
	if s.UnknownRetryMinutes == 0 {
		s.UnknownRetryMinutes = stored.UnknownRetryMinutes
	}
	if s.ProbeIP == "" {
		s.ProbeIP = stored.ProbeIP
	}
	if s.ControlAddress == "" {
		s.ControlAddress = stored.ControlAddress
	}
	if s.WebStopMax == 0 {
		s.WebStopMax = stored.WebStopMax
	}
	if s.WebStopOutlookMax == 0 {
		s.WebStopOutlookMax = stored.WebStopOutlookMax
	}
	if s.TypoSuggestions == nil {
		s.TypoSuggestions = stored.TypoSuggestions
	}
	if s.DisposableCheck == nil {
		s.DisposableCheck = stored.DisposableCheck
	}
	if s.MicrosoftMailServer == nil && stored.MicrosoftMailServer != nil {
		// Kept as it reads: a value stored out of range reads as its default, and must not make a save
		// that does not name it fail.
		kept := *stored.MicrosoftMailServer
		kept.ChecksPerMinute = kept.ChecksPerMinuteOf()
		if kept.SpecialAnswerText != "" {
			kept.SpecialAnswerText = kept.SpecialAnswerTextOf()
		}
		kept.Others = kept.Others && kept.SpecialAnswerExists
		s.MicrosoftMailServer = &kept
	}
	for group, old := range stored.Groups {
		if old == nil {
			continue
		}
		if s.Groups == nil {
			s.Groups = map[string]*EmailValidationGroupSettings{}
		}
		now := s.Groups[group]
		if now == nil {
			kept := *old
			s.Groups[group] = &kept
			continue
		}
		if now.Method == "" {
			now.Method = old.Method
		}
		if now.PacePerMinute == 0 {
			now.PacePerMinute = old.PacePerMinute
		}
		if now.SecondsBetweenChecks == nil {
			now.SecondsBetweenChecks = old.SecondsBetweenChecks
		}
		if now.SafeProvesMailbox == nil {
			now.SafeProvesMailbox = old.SafeProvesMailbox
		}
		if now.UnknownPolicy == "" {
			now.UnknownPolicy = old.UnknownPolicy
		}
		if now.UnknownPagePolicy == "" {
			now.UnknownPagePolicy = old.UnknownPagePolicy
		}
		if now.Paused == nil {
			now.Paused = old.Paused
		}
	}
}

// WebStopLimits are the two windows' limits of the Microsoft lane's stop in force.
func (s *EmailValidationSettings) WebStopLimits() EmailValidationLaneLimits {
	limits := EmailValidationLaneLimits{A: EmailValidationDefaultWebStopMax, B: EmailValidationDefaultWebStopOutlookMax}
	if s != nil && s.WebStopMax > 0 {
		limits.A = s.WebStopMax
	}
	if s != nil && s.WebStopOutlookMax > 0 {
		limits.B = s.WebStopOutlookMax
	}
	return limits
}

// SpecialAnswerShaped says whether the error text of a temporary error has the shape of Microsoft's special
// answer: it holds 4.5.3 and the words of the setting, whatever the case. The text alone decides this, not the
// domain, the switch or the control: the words of a refusal inside it do not make it one.
func (s *EmailValidationSettings) SpecialAnswerShaped(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "4.5.3") && strings.Contains(lower, strings.ToLower(s.SpecialAnswerText()))
}

// EmailValidationMailRefusalMarkers are the words in the error text of a temporary error of Microsoft's mail
// server that say the refusal is about US (our address, our server, our speed) and not about the mailbox: a
// 5.7.x code, "blocked", the Outlook codes S3140 and S3150, RP-00x, "rate limit". Lower case; the text is
// compared in lower case.
var EmailValidationMailRefusalMarkers = []string{"5.7.", "blocked", "s3140", "s3150", "rp-00", "rate limit"}

// EmailValidationRefusalMarkerIn is the first of the markers the text holds ("" when none): the text is not about
// a mailbox. The special answer's own words are for the caller to rule out first (SpecialAnswerShaped).
func EmailValidationRefusalMarkerIn(text string) string {
	lower := strings.ToLower(text)
	for _, marker := range EmailValidationMailRefusalMarkers {
		if strings.Contains(lower, marker) {
			return marker
		}
	}
	return ""
}

// EmailValidationMailStopRefused is what the status says when a refusal text stopped the mail-server lane.
const EmailValidationMailStopRefused = "Microsoft's mail server refused our check: it is not about the mailbox"

// MailStopLimits are the limits of the mail-server lane's stop: 5 of the last 30 for every Microsoft domain
// except outlook.com and 15 of the last 30 for outlook.com, as for the browser lane's defaults. They are
// no setting yet (the limits become settings in the second part of this work).
func (s *EmailValidationSettings) MailStopLimits() EmailValidationLaneLimits {
	return EmailValidationLaneLimits{A: EmailValidationDefaultWebStopMax, B: EmailValidationDefaultWebStopOutlookMax}
}

// StopLimitsOf are the limits of the stop of a lane of the Microsoft checks.
func (s *EmailValidationSettings) StopLimitsOf(lane string) EmailValidationLaneLimits {
	if lane == EmailValidationLaneMicrosoftMail {
		return s.MailStopLimits()
	}
	return s.WebStopLimits()
}

// ControlAddressOf is the known-good inbox in force: the setting, else the test address.
func (s *EmailValidationSettings) ControlAddressOf() string {
	if s != nil && strings.TrimSpace(s.ControlAddress) != "" {
		return strings.TrimSpace(s.ControlAddress)
	}
	return EmailValidationTestAddress
}

// ProviderName is the provider, "reacher" when unset.
func (s *EmailValidationSettings) ProviderName() string {
	if s.Provider == "" {
		return EmailValidationProviderReacher
	}
	return s.Provider
}

// EffectivePacePerMinute is the pace in force.
func (s *EmailValidationSettings) EffectivePacePerMinute() int {
	if s.PacePerMinute <= 0 {
		return EmailValidationDefaultPacePerMinute
	}
	return s.PacePerMinute
}

// EffectiveUnknownRetryMinutes is the wait before the retry in force.
func (s *EmailValidationSettings) EffectiveUnknownRetryMinutes() int {
	if s.UnknownRetryMinutes <= 0 {
		return EmailValidationDefaultUnknownRetryMinutes
	}
	return s.UnknownRetryMinutes
}

// TypoSuggestionsOn reports whether the typo check runs (on unless switched off).
func (s *EmailValidationSettings) TypoSuggestionsOn() bool {
	return s.TypoSuggestions == nil || *s.TypoSuggestions
}

// DisposableCheckOn reports whether the disposable check runs (on unless switched off).
func (s *EmailValidationSettings) DisposableCheckOn() bool {
	return s.DisposableCheck == nil || *s.DisposableCheck
}

// DailyCapacity is how many probes a day the pace allows: the most the dashboard can show as the
// day's capacity. With a daily cap below it, the cap is the capacity.
func (s *EmailValidationSettings) DailyCapacity() int {
	capacity := s.EffectivePacePerMinute() * 24 * 60
	if s.DailyCap > 0 && s.DailyCap < capacity {
		return s.DailyCap
	}
	return capacity
}

// Ready reports whether the worker may use the integration: switched on, with an endpoint.
func (s *EmailValidationSettings) Ready() bool {
	return s != nil && s.Enabled && strings.TrimSpace(s.EndpointURL) != ""
}

// DecryptAccessClientSecret decrypts the stored secret into AccessClientSecret.
func (s *EmailValidationSettings) DecryptAccessClientSecret(passphrase string) error {
	if s.EncryptedAccessClientSecret == "" {
		return nil
	}
	secret, err := crypto.DecryptFromHexString(s.EncryptedAccessClientSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to decrypt the email validation access client secret: %w", err)
	}
	s.AccessClientSecret = secret
	return nil
}

// EncryptAccessClientSecret encrypts AccessClientSecret into EncryptedAccessClientSecret and clears
// the plaintext.
func (s *EmailValidationSettings) EncryptAccessClientSecret(passphrase string) error {
	if s.AccessClientSecret == "" {
		return nil
	}
	encrypted, err := crypto.EncryptString(s.AccessClientSecret, passphrase)
	if err != nil {
		return fmt.Errorf("failed to encrypt the email validation access client secret: %w", err)
	}
	s.EncryptedAccessClientSecret = encrypted
	s.AccessClientSecret = ""
	return nil
}

// EncryptSecretKeys encrypts every secret (the integration compatibility wrapper).
func (s *EmailValidationSettings) EncryptSecretKeys(passphrase string) error {
	return s.EncryptAccessClientSecret(passphrase)
}

// DecryptSecretKeys decrypts every secret (the integration compatibility wrapper).
func (s *EmailValidationSettings) DecryptSecretKeys(passphrase string) error {
	return s.DecryptAccessClientSecret(passphrase)
}

// ValidateEmailValidationEndpoint accepts an http(s) URL with a host and nothing else: no credentials in the
// URL (the token has its own fields), no query, no fragment.
func ValidateEmailValidationEndpoint(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("endpoint URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("endpoint URL must be an http or https URL")
	}
	if parsed.User != nil {
		return fmt.Errorf("endpoint URL must not carry credentials: use the access client id and secret")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("endpoint URL must not have a query or a fragment")
	}
	return nil
}

// EmailValidationEndpointChanged reports whether two endpoint URLs differ in their scheme, host
// or port - the part that decides where the access token would be sent. A difference in the path
// alone is not a change: it stays the same server. An empty or unparseable URL never counts as
// changed; validation refuses an unusable endpoint on its own.
func EmailValidationEndpointChanged(oldURL, newURL string) bool {
	oldEndpoint, oldErr := url.Parse(strings.TrimSpace(oldURL))
	newEndpoint, newErr := url.Parse(strings.TrimSpace(newURL))
	if oldErr != nil || newErr != nil || oldEndpoint.Host == "" || newEndpoint.Host == "" {
		return false
	}
	return oldEndpoint.Scheme != newEndpoint.Scheme || oldEndpoint.Host != newEndpoint.Host
}

// validateShape checks everything about the settings that does not depend on the secret.
func (s *EmailValidationSettings) validateShape() error {
	if s.Provider != "" && s.Provider != EmailValidationProviderReacher {
		return fmt.Errorf("unsupported email validation provider: %s", s.Provider)
	}
	if err := ValidateEmailValidationEndpoint(s.EndpointURL); err != nil {
		return err
	}
	s.EndpointURL = strings.TrimRight(strings.TrimSpace(s.EndpointURL), "/")
	s.AccessClientID = strings.TrimSpace(s.AccessClientID)
	s.ProbeIP = strings.TrimSpace(s.ProbeIP)
	if s.ProbeIP != "" && net.ParseIP(s.ProbeIP).To4() == nil {
		return fmt.Errorf("probe IP must be an IPv4 address")
	}

	if s.PacePerMinute < 0 || s.PacePerMinute > EmailValidationMaxPacePerMinute {
		return fmt.Errorf("pace per minute must be between 1 and %d", EmailValidationMaxPacePerMinute)
	}
	if s.MailLanePerMinute != 0 && (s.MailLanePerMinute < EmailValidationMinMailLanePerMinute || s.MailLanePerMinute > EmailValidationMaxMailLanePerMinute) {
		return fmt.Errorf("mail_lane_per_minute must be between %d and %d, or 0 for the default (%d)",
			EmailValidationMinMailLanePerMinute, EmailValidationMaxMailLanePerMinute, EmailValidationDefaultMailLanePerMinute)
	}
	if s.DailyCap < 0 || s.DailyCap > EmailValidationMaxDailyCap {
		return fmt.Errorf("daily cap must be between 0 and %d", EmailValidationMaxDailyCap)
	}
	if s.UnknownRetryMinutes != 0 && (s.UnknownRetryMinutes < EmailValidationDefaultUnknownRetryMinutes || s.UnknownRetryMinutes > EmailValidationMaxUnknownRetryMinutes) {
		return fmt.Errorf("unknown retry delay must be between %d and %d minutes", EmailValidationDefaultUnknownRetryMinutes, EmailValidationMaxUnknownRetryMinutes)
	}
	if s.WebStopMax < 0 || s.WebStopMax > EmailValidationMaxWebStop {
		return fmt.Errorf("web stop max must be between 1 and %d", EmailValidationMaxWebStop)
	}
	if s.WebStopOutlookMax < 0 || s.WebStopOutlookMax > EmailValidationMaxWebStop {
		return fmt.Errorf("web stop outlook max must be between 1 and %d", EmailValidationMaxWebStop)
	}
	if s.ControlAddress != "" && !strings.Contains(s.ControlAddress, "@") {
		return fmt.Errorf("control address must be an email address")
	}
	if err := s.MicrosoftMailServer.validate(); err != nil {
		return err
	}
	for group, stored := range s.Groups {
		if stored == nil {
			return fmt.Errorf("provider group %s has no settings", group)
		}
		known := false
		for _, name := range EmailValidationGroupsInOrder {
			if group == name {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unknown provider group: %s", group)
		}
		switch stored.Method {
		case "", EmailValidationMethodOff, EmailValidationMethodSMTP, EmailValidationMethodBrowser:
		default:
			return fmt.Errorf("the method of provider group %s must be off, smtp or browser", group)
		}
		if group == EmailValidationGroupYahoo && (stored.Method == EmailValidationMethodSMTP || stored.Method == EmailValidationMethodBrowser) {
			// Only off (the default) and paused exist for Yahoo; a stored smtp or browser of v55 is
			// written back as off by the save that keeps it (see KeepUnnamedFrom's caller).
			return fmt.Errorf(EmailValidationYahooNotCheckableMessage)
		}
		if group != EmailValidationGroupYahoo && !groupsEditable[group] &&
			(stored.Method == EmailValidationMethodOff || stored.Method == EmailValidationMethodBrowser) {
			return fmt.Errorf("provider group %s is always asked by smtp", group)
		}
		if stored.PacePerMinute < 0 || stored.PacePerMinute > EmailValidationMaxGroupPacePerMinute {
			return fmt.Errorf("the pace of provider group %s must be between 0 and %d", group, EmailValidationMaxGroupPacePerMinute)
		}
		if seconds := stored.SecondsBetweenChecks; seconds != nil && *seconds != 0 &&
			(*seconds < EmailValidationMinSecondsBetweenChecks || *seconds > EmailValidationMaxSecondsBetweenChecks) {
			return fmt.Errorf("the seconds between two checks of provider group %s must be between %d and %d, or 0 to use its pace per minute",
				group, EmailValidationMinSecondsBetweenChecks, EmailValidationMaxSecondsBetweenChecks)
		}
		switch stored.UnknownPolicy {
		case "", EmailValidationUnknownRejectAfterRetry, EmailValidationUnknownNotChecked:
		default:
			return fmt.Errorf("the unknown policy of provider group %s must be %s or %s", group,
				EmailValidationUnknownRejectAfterRetry, EmailValidationUnknownNotChecked)
		}
		switch stored.UnknownPagePolicy {
		case "", EmailValidationUnknownPageNoAnswer, EmailValidationUnknownPageNotChecked:
		default:
			return fmt.Errorf("the unknown page policy of provider group %s must be %s or %s", group,
				EmailValidationUnknownPageNoAnswer, EmailValidationUnknownPageNotChecked)
		}
	}
	return nil
}

// ValidateForUpdate checks an update request's settings before the stored secret is put back:
// a blank secret there means "keep the stored one", so the id/secret pairing is not judged yet.
func (s *EmailValidationSettings) ValidateForUpdate() error {
	return s.validateShape()
}

// Validate checks the settings and encrypts the secret, as every integration's Validate does.
func (s *EmailValidationSettings) Validate(passphrase string) error {
	if err := s.validateShape(); err != nil {
		return err
	}
	hasSecret := s.AccessClientSecret != "" || s.EncryptedAccessClientSecret != ""
	if s.AccessClientID != "" && !hasSecret {
		return fmt.Errorf("access client secret is required with an access client id")
	}
	if s.AccessClientID == "" && hasSecret {
		return fmt.Errorf("access client id is required with an access client secret")
	}
	if s.AccessClientSecret != "" {
		if err := s.EncryptAccessClientSecret(passphrase); err != nil {
			return err
		}
	}
	return nil
}
