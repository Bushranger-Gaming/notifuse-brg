package domain

import (
	"bytes"
	"encoding/json"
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
	// EmailValidationDefaultPacePerMinute is the pace one checker server was sized for: at most four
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
	// EmailValidationChecksPerMinutePerChecker is what one checker server holds in a minute; its own gate enforces it.
	EmailValidationChecksPerMinutePerChecker = 4
	// EmailValidationPort25LanePerMinute is the number of port-25 checks a minute that all of them share
	// (everything except Microsoft's browser checks), whatever the groups' own paces, where nothing else is set: the default,
	// what one checker server holds.
	EmailValidationPort25LanePerMinute = EmailValidationChecksPerMinutePerChecker
	// The port-25 slot's starts a minute are a setting (mail_lane_per_minute): 4 for each checker server, so 4 times the number of
	// servers behind the checker's address, up to EmailValidationMaxMailLanePerMinute. A save that sends 0, or leaves it out, keeps the
	// stored number, and it is the default, 4, where none is stored.
	EmailValidationDefaultMailLanePerMinute = EmailValidationPort25LanePerMinute
	EmailValidationMinMailLanePerMinute     = 1
	EmailValidationMaxMailLanePerMinute     = 16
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
	// uses the port-25 lane's slot (mail_lane_per_minute, one at a time), with a pace of its own under the pace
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
	// Enabled switches the probe on. Off, verified uploads wait and nothing is inserted. A save
	// that leaves it out (or sends null) keeps the stored switch on an update; on a create, or
	// where nothing is stored, left out is off. False sent is a value and switches it off.
	Enabled bool `json:"enabled"`
	// PacePerMinute is the older pace of the whole box: it means nothing any more. Every start is limited by
	// the groups' own paces and by MailLanePerMinute, which also sizes the day (DailyCapacity, 1,440 minutes
	// of it). This one is still loaded, validated and saved exactly as it always was; no form shows it.
	PacePerMinute int `json:"pace_per_minute"`
	// MailLanePerMinute is how many checks may start in a minute on the port-25 slot, every provider and the control
	// inbox together: 1 to 16 (4 for each checker server). A save that sends 0, or leaves it out, keeps the stored number, and it is 4 where none is stored
	// (EmailValidationDefaultMailLanePerMinute). Never more than 16. A value stored out of range reads as 4, never as no limit (MailLanePerMinuteOf).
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

	// The checker servers (see email_validation_servers.go). The first server (id 1) is the fields above (endpoint_url, access_client_id and its
	// secret, probe_ip, mail_lane_per_minute) plus its name and its own switch here; the others are in OtherServers. A save sends Servers (entry
	// by entry) and RemoveServers, and the API answers Servers with ALL entries; neither is ever stored.
	// ServerName is the first server's name, ServerOff its own switch (stored as off, so that a missing value is on).
	ServerName string `json:"server_name,omitempty"`
	ServerOff  bool   `json:"server_off,omitempty"`
	// OtherServers are the servers with an id above 1, as stored.
	OtherServers []EmailValidationServer `json:"other_servers,omitempty"`
	// LastServerID is the highest id ever given, so that an id is never used again for another server.
	LastServerID  int                     `json:"last_server_id,omitempty"`
	Servers       []EmailValidationServer `json:"servers,omitempty"`
	RemoveServers []int                   `json:"remove_servers,omitempty"`

	// boundServer is the server a copy made by ForServer belongs to; 0 is the first.
	boundServer int

	// fromJSON notes what the JSON that built the settings named, so a save can tell "left out"
	// from false (a Go bool cannot). UnmarshalJSON alone writes it and no marshal reads it.
	fromJSON settingsJSONPresence
}

// keyNamed says the JSON named the key with a value other than null: null counts as left out,
// exactly as a missing key does (a serializer writing out an empty optional must not read as a
// choice of false).
func keyNamed(keys map[string]json.RawMessage, key string) bool {
	raw, present := keys[key]
	return present && !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// settingsJSONPresence is which of the switch-like keys the JSON that built the settings named.
// A struct built in Go keeps the zero value, which says every field was named: what a Go caller
// sets stands as set (Enabled: false means false), and only a JSON decode can leave a field out.
type settingsJSONPresence struct {
	decoded bool
	enabled bool
	// dailyCap says the JSON named daily_cap with a value other than null: a save that leaves it out keeps the stored cap (0 is a real cap, "none",
	// so only the key tells a cap that was sent from one that was not), as the switches do it.
	dailyCap bool
	// probeIP says the JSON named probe_ip with a value other than null, "" included: an empty one named is not the same as one left out.
	probeIP bool
	// endpointURL says the JSON named endpoint_url with a value other than null, "" included. An update that leaves it out (or sends null) is not about
	// the first server's address: that, its access id, its secret and its probe_ip stay as stored whatever else it names (an empty one named is still
	// refused, as is a create without one).
	endpointURL bool
}

// DailyCapSpecified reports whether the JSON that built the settings named daily_cap with a value other than null (a struct built in Go names it).
func (s *EmailValidationSettings) DailyCapSpecified() bool {
	return s == nil || !s.fromJSON.keepsDailyCap()
}

// keepsDailyCap says the JSON left daily_cap out (or sent null): a save keeps the stored cap. A struct built in Go names everything.
func (p settingsJSONPresence) keepsDailyCap() bool { return p.decoded && !p.dailyCap }

// keepsEnabled says the JSON left "enabled" out (or sent null): a save keeps the stored switch.
func (p settingsJSONPresence) keepsEnabled() bool { return p.decoded && !p.enabled }

// EnabledSpecified reports whether the JSON that built the settings named "enabled" with a value
// other than null; false means a save keeps the stored switch. A struct built in Go reports
// true: it names everything.
func (s *EmailValidationSettings) EnabledSpecified() bool {
	return s == nil || !s.fromJSON.keepsEnabled()
}

// UnmarshalJSON decodes the settings and notes whether the body named "enabled": a save that
// leaves it out keeps the stored switch (see KeepUnnamedFrom), as a create or a settings block
// that is not there at all does not.
func (s *EmailValidationSettings) UnmarshalJSON(data []byte) error {
	type plain EmailValidationSettings // sheds this method, so the decode does not recurse
	in := plain(*s)
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*s = EmailValidationSettings(in)
	s.fromJSON = settingsJSONPresence{decoded: true, enabled: keyNamed(keys, "enabled"), dailyCap: keyNamed(keys, "daily_cap"), probeIP: keyNamed(keys, "probe_ip"), endpointURL: keyNamed(keys, "endpoint_url")}
	return nil
}

// The bounds and defaults of the mail-server way for Microsoft (setting microsoft_mail_server).
const (
	// EmailValidationDefaultSpecialAnswerText is the words that make an answer Microsoft's special one.
	EmailValidationDefaultSpecialAnswerText = "belong to multiple regions"
	// EmailValidationSpecialAnswerTextMin and Max bound a text that is set (in characters).
	EmailValidationSpecialAnswerTextMin = 10
	EmailValidationSpecialAnswerTextMax = 200
	// The mail-server way is asked 1 to 16 times a minute, 2 by default; it shares the port-25 slot, so it never runs above
	// mail_lane_per_minute (MailSlotPaceOf).
	EmailValidationDefaultMailChecksPerMinute = 2
	EmailValidationMinMailChecksPerMinute     = 1
	EmailValidationMaxMailChecksPerMinute     = 16
	// The numbers of the mail-server lane's rests and checks (13 Dec 2026, "all these things configurable"); each has
	// today's value as its default, which is what a missing, zero or stored-anyway out-of-range value reads as.
	// first_rest_hours: the first rest of a stopped lane, doubling up to longest_rest_hours.
	EmailValidationDefaultMailFirstRestHours = EmailValidationLaneRestHours
	EmailValidationMinMailFirstRestHours     = 1
	EmailValidationMaxMailFirstRestHours     = 48
	// longest_rest_hours: the longest rest, from first_rest_hours to a week.
	EmailValidationDefaultMailLongestRestHours = EmailValidationLaneRestHoursMax
	EmailValidationMaxMailLongestRestHours     = 168
	// second_try_hours: how long a person whose first check got no answer waits for the second.
	EmailValidationDefaultMailSecondTryHours = int(EmailValidationLaneRetryWait / time.Hour)
	EmailValidationMinMailSecondTryHours     = 1
	EmailValidationMaxMailSecondTryHours     = 48
	// ask_again_hours: how long after a confirmed first refusal a person is asked once more. Never below 12: 12 hours is our own guess of how
	// long Microsoft refuses a sender (nobody has measured it), and a second question asked sooner could fall inside the same spell of refusals
	// as the first, so that one spell would confirm both and reject a real person. A number stored below 12 (the least used to be 1) reads as 12.
	EmailValidationDefaultMailAskAgainHours = int(EmailValidationMailAskAgainAfter / time.Hour)
	EmailValidationMinMailAskAgainHours     = 12
	EmailValidationMaxMailAskAgainHours     = 48
	// refusals_in_a_row: this many "invalid" answers in a row without a good answer between them rest the lane; the
	// proof by a mailbox that passed before comes one before.
	EmailValidationDefaultMailRefusalsInARow = EmailValidationMailInvalidInARow
	EmailValidationMinMailRefusalsInARow     = 3
	EmailValidationMaxMailRefusalsInARow     = 20
	// control_every: a good made-up control is asked again after this many checks of the lane.
	EmailValidationDefaultMailControlEvery = EmailValidationMailControlEvery
	EmailValidationMinMailControlEvery     = 10
	EmailValidationMaxMailControlEvery     = 200
	// unconfirmed: what becomes of a person the mail server refused twice while nothing confirmed that it still
	// answers us honestly.
	EmailValidationUnconfirmedLeaveOut     = "leave_out"
	EmailValidationUnconfirmedAddUnchecked = "add_unchecked"
	// EmailValidationHotmailDomain is the one domain of group A of the mail-server way.
	EmailValidationHotmailDomain = "hotmail.com"
	// EmailValidationHotmailMadeUpDomain is where the made-up control of the "safe" answers of the three domains that Reacher
	// does not test for a catch-all (see EmailValidationHotmailControlDomain) asks its made-up address.
	EmailValidationHotmailMadeUpDomain = EmailValidationHotmailDomain
	// EmailValidationOthersNeedSpecialMessage is what a save is refused with when "others" is on and
	// reading Microsoft's special answer is not.
	EmailValidationOthersNeedSpecialMessage = "Reading Microsoft's special answer has to be on for this"
)

// EmailValidationMicrosoftMailServer is the setting that moves Microsoft consumer mailboxes from the
// browser to Microsoft's own mail server (13 Dec 2026). Both ways are off by default; with both off
// nothing changes. The shape is the one the console is built against.
type EmailValidationMicrosoftMailServer struct {
	// Hotmail: hotmail.com is asked by its mail server. A save that leaves it out (or sends null)
	// keeps the stored switch; false switches it off.
	Hotmail bool `json:"hotmail"`
	// Others: every other Microsoft consumer domain too (outlook.com, live, msn, the country versions,
	// hotmail.com.au included). It makes no sense without SpecialAnswerExists: Microsoft's mail server
	// answers a real person at those domains with its special answer. A save that leaves it out (or
	// sends null) keeps the stored switch; false switches it off.
	Others bool `json:"others"`
	// SpecialAnswerExists: the special answer means the mailbox exists. A save that leaves it out
	// (or sends null) keeps the stored switch; false switches it off.
	SpecialAnswerExists bool `json:"special_answer_exists"`
	// SpecialAnswerText is the words that make an answer the special one. A save that leaves it out
	// (or sends null) keeps the stored text; "" is the standard text.
	SpecialAnswerText string `json:"special_answer_text"`
	// ChecksPerMinute is the pace of the mail-server way, 1 to 16. A save that sends 0, or leaves it out, keeps the stored number, and it is 2 where none is stored.
	ChecksPerMinute int `json:"checks_per_minute"`
	// FirstRestHours is the first rest of the lane after a stop, 1 to 48; a save that sends 0, or leaves it out, keeps the stored number, and it is 12
	// where none is stored. The rests double from it up to LongestRestHours. The browser lane keeps its own (12, 24, 48).
	FirstRestHours int `json:"first_rest_hours,omitempty"`
	// LongestRestHours is the longest rest, FirstRestHours to 168; a save that sends 0, or leaves it out, keeps the stored number, and it is 48 where none is stored.
	LongestRestHours int `json:"longest_rest_hours,omitempty"`
	// SecondTryHours is how long a person whose first check got no answer waits for the second, 1 to 48; a save that sends 0, or
	// leaves it out, keeps the stored number, and it is 12 where none is stored.
	SecondTryHours int `json:"second_try_hours,omitempty"`
	// AskAgainHours is how long after a confirmed first refusal of Microsoft's mail server a person is asked once more
	// (the second check nobody is rejected without), 12 to 48: 12 hours is our own guess of how long Microsoft refuses a sender, and a shorter
	// wait could fit both questions inside one spell of refusals. A save that sends 0, or leaves it out, keeps the stored number, and it is
	// 12 where none is stored; a number stored below 12 reads as 12. A change acts on the next confirmation:
	// the people who wait already keep their time.
	AskAgainHours int `json:"ask_again_hours,omitempty"`
	// RefusalsInARow is how many "invalid" answers in a row, without a good answer between them, count for nobody and
	// rest the lane, 3 to 20; a save that sends 0, or leaves it out, keeps the stored number, and it is 6 where none is stored. The mailbox that passed before is asked one before.
	RefusalsInARow int `json:"refusals_in_a_row,omitempty"`
	// ControlEvery is how many checks of the lane a good made-up control stays fresh for, 10 to 200; a save that sends 0, or leaves it out, keeps the stored number, and it is 50 where none is stored.
	ControlEvery int `json:"control_every,omitempty"`
	// Unconfirmed is what becomes of a person whom Microsoft's mail server refused twice while nothing confirmed that it
	// still answers us honestly: "leave_out" (the default, also when missing or stored as anything else: rejected as
	// in_doubt) or "add_unchecked" (added without a check, as any other person added unchecked). A person who gets no
	// answer at all is not touched by it: the group's unknown policy decides.
	Unconfirmed string `json:"unconfirmed,omitempty"`
	// SpecialAnswerOnSince is when special_answer_exists was last switched from off to on. The SERVER owns
	// it (a save sets it; what a request carries is ignored): a distrust of the special answer older
	// than this is over (an owner switched the setting off and on again).
	SpecialAnswerOnSince *time.Time `json:"special_answer_on_since,omitempty"`

	// fromJSON notes what the JSON that built the object named, so a save can tell "left out" from
	// false (a Go bool cannot). UnmarshalJSON alone writes it and no marshal reads it.
	fromJSON mailServerJSONPresence
}

// mailServerJSONPresence is which of the switch-like keys the JSON that built the object named.
// A struct built in Go keeps the zero value, which says every field was named: what a Go caller
// sets stands as set (Hotmail: false means false), and only a JSON decode can leave a field out.
type mailServerJSONPresence struct {
	decoded             bool
	hotmail             bool
	others              bool
	specialAnswerExists bool
	specialAnswerText   bool
}

// keepsHotmail (and its kind) says the JSON left the field out (or sent null): a save keeps the
// stored value.
func (p mailServerJSONPresence) keepsHotmail() bool { return p.decoded && !p.hotmail }

func (p mailServerJSONPresence) keepsOthers() bool { return p.decoded && !p.others }

func (p mailServerJSONPresence) keepsSpecialAnswerExists() bool {
	return p.decoded && !p.specialAnswerExists
}

func (p mailServerJSONPresence) keepsSpecialAnswerText() bool {
	return p.decoded && !p.specialAnswerText
}

// HotmailSpecified (and its kind) reports whether the JSON that built the object named the field
// with a value other than null; false means a save keeps the stored value. A struct built in Go
// reports true: it names everything.
func (m *EmailValidationMicrosoftMailServer) HotmailSpecified() bool {
	return m == nil || !m.fromJSON.keepsHotmail()
}

func (m *EmailValidationMicrosoftMailServer) OthersSpecified() bool {
	return m == nil || !m.fromJSON.keepsOthers()
}

func (m *EmailValidationMicrosoftMailServer) SpecialAnswerExistsSpecified() bool {
	return m == nil || !m.fromJSON.keepsSpecialAnswerExists()
}

func (m *EmailValidationMicrosoftMailServer) SpecialAnswerTextSpecified() bool {
	return m == nil || !m.fromJSON.keepsSpecialAnswerText()
}

// UnmarshalJSON decodes the object and notes which of the switches and the text the body named:
// a save that leaves one out keeps the stored value (see KeepUnnamedFrom).
func (m *EmailValidationMicrosoftMailServer) UnmarshalJSON(data []byte) error {
	type plain EmailValidationMicrosoftMailServer // sheds this method, so the decode does not recurse
	in := plain(*m)
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*m = EmailValidationMicrosoftMailServer(in)
	m.fromJSON = mailServerJSONPresence{
		decoded:             true,
		hotmail:             keyNamed(keys, "hotmail"),
		others:              keyNamed(keys, "others"),
		specialAnswerExists: keyNamed(keys, "special_answer_exists"),
		specialAnswerText:   keyNamed(keys, "special_answer_text"),
	}
	return nil
}

// ChecksPerMinuteOf is the pace in force: 1 to 16 as set, else 2. A value out of range that is stored
// anyway reads as the default, never as "no limit".
func (m *EmailValidationMicrosoftMailServer) ChecksPerMinuteOf() int {
	if m == nil || m.ChecksPerMinute < EmailValidationMinMailChecksPerMinute || m.ChecksPerMinute > EmailValidationMaxMailChecksPerMinute {
		return EmailValidationDefaultMailChecksPerMinute
	}
	return m.ChecksPerMinute
}

// FirstRestHoursOf is the first rest in force: 1 to 48 as set, else 12. A value out of range that is stored anyway
// reads as the default.
func (m *EmailValidationMicrosoftMailServer) FirstRestHoursOf() int {
	if m == nil || m.FirstRestHours < EmailValidationMinMailFirstRestHours || m.FirstRestHours > EmailValidationMaxMailFirstRestHours {
		return EmailValidationDefaultMailFirstRestHours
	}
	return m.FirstRestHours
}

// LongestRestHoursOf is the longest rest in force: FirstRestHours (in force) to 168 as set, else 48. One below the
// first rest that is stored anyway reads as the default too, which is never below any first rest.
func (m *EmailValidationMicrosoftMailServer) LongestRestHoursOf() int {
	if m == nil || m.LongestRestHours < m.FirstRestHoursOf() || m.LongestRestHours > EmailValidationMaxMailLongestRestHours {
		return EmailValidationDefaultMailLongestRestHours
	}
	return m.LongestRestHours
}

// SecondTryHoursOf is the wait before a second check in force: 1 to 48 as set, else 12.
func (m *EmailValidationMicrosoftMailServer) SecondTryHoursOf() int {
	if m == nil || m.SecondTryHours < EmailValidationMinMailSecondTryHours || m.SecondTryHours > EmailValidationMaxMailSecondTryHours {
		return EmailValidationDefaultMailSecondTryHours
	}
	return m.SecondTryHours
}

// AskAgainHoursOf is the wait before a person refused once is asked again, in force: 12 to 48 as set, else 12. A value out
// of range that is stored anyway (one below 12, which a save could name until then) reads as the default, 12.
func (m *EmailValidationMicrosoftMailServer) AskAgainHoursOf() int {
	if m == nil || m.AskAgainHours < EmailValidationMinMailAskAgainHours || m.AskAgainHours > EmailValidationMaxMailAskAgainHours {
		return EmailValidationDefaultMailAskAgainHours
	}
	return m.AskAgainHours
}

// RefusalsInARowOf is how many refusals in a row rest the lane, in force: 3 to 20 as set, else 6.
func (m *EmailValidationMicrosoftMailServer) RefusalsInARowOf() int {
	if m == nil || m.RefusalsInARow < EmailValidationMinMailRefusalsInARow || m.RefusalsInARow > EmailValidationMaxMailRefusalsInARow {
		return EmailValidationDefaultMailRefusalsInARow
	}
	return m.RefusalsInARow
}

// ControlEveryOf is how many checks a good control stays fresh for, in force: 10 to 200 as set, else 50.
func (m *EmailValidationMicrosoftMailServer) ControlEveryOf() int {
	if m == nil || m.ControlEvery < EmailValidationMinMailControlEvery || m.ControlEvery > EmailValidationMaxMailControlEvery {
		return EmailValidationDefaultMailControlEvery
	}
	return m.ControlEvery
}

// UnconfirmedOf is what becomes of the unconfirmed in force: add_unchecked as set, anything else leave_out.
func (m *EmailValidationMicrosoftMailServer) UnconfirmedOf() string {
	if m != nil && m.Unconfirmed == EmailValidationUnconfirmedAddUnchecked {
		return EmailValidationUnconfirmedAddUnchecked
	}
	return EmailValidationUnconfirmedLeaveOut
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
		return fmt.Errorf("microsoft_mail_server.checks_per_minute must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailChecksPerMinute, EmailValidationMaxMailChecksPerMinute, EmailValidationDefaultMailChecksPerMinute)
	}
	if m.FirstRestHours != 0 && (m.FirstRestHours < EmailValidationMinMailFirstRestHours || m.FirstRestHours > EmailValidationMaxMailFirstRestHours) {
		return fmt.Errorf("microsoft_mail_server.first_rest_hours must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailFirstRestHours, EmailValidationMaxMailFirstRestHours, EmailValidationDefaultMailFirstRestHours)
	}
	if m.LongestRestHours != 0 && (m.LongestRestHours < m.FirstRestHoursOf() || m.LongestRestHours > EmailValidationMaxMailLongestRestHours) {
		return fmt.Errorf("microsoft_mail_server.longest_rest_hours must be between first_rest_hours (%d) and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			m.FirstRestHoursOf(), EmailValidationMaxMailLongestRestHours, EmailValidationDefaultMailLongestRestHours)
	}
	if m.SecondTryHours != 0 && (m.SecondTryHours < EmailValidationMinMailSecondTryHours || m.SecondTryHours > EmailValidationMaxMailSecondTryHours) {
		return fmt.Errorf("microsoft_mail_server.second_try_hours must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailSecondTryHours, EmailValidationMaxMailSecondTryHours, EmailValidationDefaultMailSecondTryHours)
	}
	if m.AskAgainHours != 0 && (m.AskAgainHours < EmailValidationMinMailAskAgainHours || m.AskAgainHours > EmailValidationMaxMailAskAgainHours) {
		return fmt.Errorf("microsoft_mail_server.ask_again_hours must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailAskAgainHours, EmailValidationMaxMailAskAgainHours, EmailValidationDefaultMailAskAgainHours)
	}
	if m.RefusalsInARow != 0 && (m.RefusalsInARow < EmailValidationMinMailRefusalsInARow || m.RefusalsInARow > EmailValidationMaxMailRefusalsInARow) {
		return fmt.Errorf("microsoft_mail_server.refusals_in_a_row must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailRefusalsInARow, EmailValidationMaxMailRefusalsInARow, EmailValidationDefaultMailRefusalsInARow)
	}
	if m.ControlEvery != 0 && (m.ControlEvery < EmailValidationMinMailControlEvery || m.ControlEvery > EmailValidationMaxMailControlEvery) {
		return fmt.Errorf("microsoft_mail_server.control_every must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailControlEvery, EmailValidationMaxMailControlEvery, EmailValidationDefaultMailControlEvery)
	}
	switch m.Unconfirmed {
	case "", EmailValidationUnconfirmedLeaveOut, EmailValidationUnconfirmedAddUnchecked:
	default:
		return fmt.Errorf("microsoft_mail_server.unconfirmed must be %s or %s",
			EmailValidationUnconfirmedLeaveOut, EmailValidationUnconfirmedAddUnchecked)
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
	return nil
}

// validatePairing refuses "others" without the reading of the special answer. It is judged on
// the values AFTER the fields a save does not name are kept (KeepUnnamedFrom): a save that names
// others while the stored special_answer_exists is on, and one that names special_answer_exists
// false while others is stored on, are both refused here — but only once the settings are whole,
// which is why ValidateForUpdate, the raw request's check, does not run it.
func (m *EmailValidationMicrosoftMailServer) validatePairing() error {
	if m != nil && m.Others && !m.SpecialAnswerExists {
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

// MailLanePerMinuteOf is how many checks may start in a minute on the port-25 slot, in force: 1 to 16 as set, else 4.
// A value out of range that is stored anyway (a hand-edited row) reads as 4, never as "no limit".
func (s *EmailValidationSettings) MailLanePerMinuteOf() int {
	if s == nil || s.MailLanePerMinute < EmailValidationMinMailLanePerMinute || s.MailLanePerMinute > EmailValidationMaxMailLanePerMinute {
		return EmailValidationDefaultMailLanePerMinute
	}
	return s.MailLanePerMinute
}

// MailRestsOf are the rests of the mail-server lane in force (first, longest, second try).
func (s *EmailValidationSettings) MailRestsOf() EmailValidationLaneRests {
	var m *EmailValidationMicrosoftMailServer
	if s != nil {
		m = s.MicrosoftMailServer
	}
	return EmailValidationLaneRests{FirstHours: m.FirstRestHoursOf(), LongestHours: m.LongestRestHoursOf(), SecondTryHours: m.SecondTryHoursOf()}
}

// MailRefusalsInARowOf is how many refusals in a row rest the mail-server lane, in force.
func (s *EmailValidationSettings) MailRefusalsInARowOf() int {
	if s == nil {
		return EmailValidationDefaultMailRefusalsInARow
	}
	return s.MicrosoftMailServer.RefusalsInARowOf()
}

// MailControlEveryOf is how many checks of the mail-server lane a good control stays fresh for, in force.
func (s *EmailValidationSettings) MailControlEveryOf() int {
	if s == nil {
		return EmailValidationDefaultMailControlEvery
	}
	return s.MicrosoftMailServer.ControlEveryOf()
}

// MailAskAgainAfter is how long after a confirmed first refusal a person is asked once more, in force (ask_again_hours).
func (s *EmailValidationSettings) MailAskAgainAfter() time.Duration {
	if s == nil {
		return EmailValidationMailAskAgainAfter
	}
	return time.Duration(s.MicrosoftMailServer.AskAgainHoursOf()) * time.Hour
}

// MailUnconfirmedOf is what becomes of a person the mail server refused twice while nothing confirmed that it still
// answers us honestly, in force: leave_out or add_unchecked.
func (s *EmailValidationSettings) MailUnconfirmedOf() string {
	if s == nil {
		return EmailValidationUnconfirmedLeaveOut
	}
	return s.MicrosoftMailServer.UnconfirmedOf()
}

// MailPaceOf is the pace of the mail-server way in force (checks a minute).
func (s *EmailValidationSettings) MailPaceOf() int {
	if s == nil {
		return EmailValidationDefaultMailChecksPerMinute
	}
	return s.MicrosoftMailServer.ChecksPerMinuteOf()
}

// MailSlotPaceOf is the pace the mail-server way really runs at, in force: its own checks_per_minute,
// never above the port-25 slot's mail_lane_per_minute whose starts it shares. The smaller of the two
// is what the end of its way is counted at and the pace_per_minute the estimate says for it.
func (s *EmailValidationSettings) MailSlotPaceOf() int {
	pace := s.MailPaceOf()
	if lane := s.MailLanePerMinuteOf(); lane < pace {
		return lane
	}
	return pace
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
// inbox, the pace, the wait before the retry, the two options of the rules, the on/off switch and
// the mail-server way's switches and text. A screen or a script that knows only some of the settings
// must not reset the others by saving: Microsoft would fall back to "off" and its people would be
// added as not checked without anybody having chosen that. A value the save names, a default
// included, is what is saved. Of mail_lane_per_minute and the mail-server way's numbers (checks_per_minute too, when the save
// names the object) only exactly 0 (or missing) means "left out"; every other value, a stored one a save carries over
// included, goes on to the validation as sent, so one out of range refuses the save naming the
// field. A number only STORED out of range (a row edited by hand) that the save does not name is carried over
// as it reads, 0, its default: it must not make the save of something else fail. The switches (the
// on/off switch, hotmail, others, special_answer_exists) and the special answer's text are told
// apart the same way only when the save came out of a JSON body, which notes what it named: left
// out (null is the same) keeps the stored value, and false or "" sent is a value that is saved as
// sent. A struct built in Go names everything, so a Go caller's Enabled: false or Hotmail: false
// stands as set. The endpoint and the daily cap are the caller's own: 0 is a real daily cap (none).
func (s *EmailValidationSettings) KeepUnnamedFrom(stored *EmailValidationSettings) {
	if s == nil || stored == nil {
		return
	}
	if s.fromJSON.keepsEnabled() {
		s.Enabled = stored.Enabled
	}
	if s.fromJSON.keepsDailyCap() {
		// Left out keeps the stored cap, 0 sent is "none" (a create, which has nothing stored, never gets here: left out is none).
		s.DailyCap = stored.DailyCap
	}
	if s.PacePerMinute == 0 {
		s.PacePerMinute = stored.PacePerMinute
	}
	if s.MailLanePerMinute == 0 {
		// The stored number as it reads: one out of range (a hand-edited row) is 0, the default, and does not make
		// the save of something else fail. Only a number the save itself sends is validated as sent.
		s.MailLanePerMinute = numberAsItReads(stored.MailLanePerMinute, EmailValidationMinMailLanePerMinute, EmailValidationMaxMailLanePerMinute)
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
		// Nothing is named, so everything is kept as it reads: a number stored out of range (a hand-edited row) is 0, its
		// default, and a save of something else does not fail on it. The pace, the text and the switches read as they read.
		kept := stored.MicrosoftMailServer.numbersAsTheyRead()
		kept.ChecksPerMinute = kept.ChecksPerMinuteOf()
		if kept.Unconfirmed != EmailValidationUnconfirmedAddUnchecked {
			kept.Unconfirmed = ""
		}
		if kept.SpecialAnswerText != "" {
			kept.SpecialAnswerText = kept.SpecialAnswerTextOf()
		}
		kept.Others = kept.Others && kept.SpecialAnswerExists
		s.MicrosoftMailServer = &kept
	} else if s.MicrosoftMailServer != nil && stored.MicrosoftMailServer != nil {
		// A save that names the object but not the numbers added later (a console that predates them) keeps the stored
		// ones, as the pace and the limits above are kept: zero here is "not named", and a number that is set, a default
		// included, is what is saved as sent (out of range, -1 for one, it is refused naming the field). A stored number out
		// of range that the save does not name is carried as it reads, 0, its default, and does not refuse the save; a stored
		// longest rest below the first rest this save names does (the save has to name them both), as it always did.
		kept := stored.MicrosoftMailServer.numbersAsTheyRead()
		if kept.Unconfirmed != EmailValidationUnconfirmedAddUnchecked {
			kept.Unconfirmed = ""
		}
		// The switches and the text read as they read, as the numbers do: a stored "others" without the special
		// answer (a row edited by hand) reads as off, and a stored text out of range reads as the default.
		kept.Others = kept.Others && kept.SpecialAnswerExists
		if kept.SpecialAnswerText != "" {
			kept.SpecialAnswerText = kept.SpecialAnswerTextOf()
		}
		now := s.MicrosoftMailServer
		if now.ChecksPerMinute == 0 {
			now.ChecksPerMinute = kept.ChecksPerMinute
		}
		if now.FirstRestHours == 0 {
			now.FirstRestHours = kept.FirstRestHours
		}
		if now.LongestRestHours == 0 {
			now.LongestRestHours = kept.LongestRestHours
		}
		if now.SecondTryHours == 0 {
			now.SecondTryHours = kept.SecondTryHours
		}
		if now.AskAgainHours == 0 {
			now.AskAgainHours = kept.AskAgainHours
		}
		if now.RefusalsInARow == 0 {
			now.RefusalsInARow = kept.RefusalsInARow
		}
		if now.ControlEvery == 0 {
			now.ControlEvery = kept.ControlEvery
		}
		if now.Unconfirmed == "" {
			now.Unconfirmed = kept.Unconfirmed
		}
		// A JSON body that names the object but leaves a switch or the text out keeps the stored one,
		// as it keeps the numbers; false and "" sent are values that are saved as sent. A struct built
		// in Go names everything, so its values stand as set.
		if now.fromJSON.keepsHotmail() {
			now.Hotmail = kept.Hotmail
		}
		if now.fromJSON.keepsOthers() {
			now.Others = kept.Others
		}
		if now.fromJSON.keepsSpecialAnswerExists() {
			now.SpecialAnswerExists = kept.SpecialAnswerExists
		}
		if now.fromJSON.keepsSpecialAnswerText() {
			now.SpecialAnswerText = kept.SpecialAnswerText
		}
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

// numberAsItReads is a stored number as a save that does not name it carries it over: as it is when it is in range,
// else 0, which is its default (the same as it reads).
func numberAsItReads(n, min, max int) int {
	if n < min || n > max {
		return 0
	}
	return n
}

// numbersAsTheyRead is a copy of the setting whose numbers are as they read: one stored out of range (a hand-edited
// row) is 0, its default, so a save that does not name it does not fail on it. The longest rest is judged against the
// first rest it is stored with, as it reads.
func (m *EmailValidationMicrosoftMailServer) numbersAsTheyRead() EmailValidationMicrosoftMailServer {
	kept := *m
	kept.ChecksPerMinute = numberAsItReads(m.ChecksPerMinute, EmailValidationMinMailChecksPerMinute, EmailValidationMaxMailChecksPerMinute)
	kept.FirstRestHours = numberAsItReads(m.FirstRestHours, EmailValidationMinMailFirstRestHours, EmailValidationMaxMailFirstRestHours)
	kept.LongestRestHours = numberAsItReads(m.LongestRestHours, m.FirstRestHoursOf(), EmailValidationMaxMailLongestRestHours)
	kept.SecondTryHours = numberAsItReads(m.SecondTryHours, EmailValidationMinMailSecondTryHours, EmailValidationMaxMailSecondTryHours)
	kept.AskAgainHours = numberAsItReads(m.AskAgainHours, EmailValidationMinMailAskAgainHours, EmailValidationMaxMailAskAgainHours)
	kept.RefusalsInARow = numberAsItReads(m.RefusalsInARow, EmailValidationMinMailRefusalsInARow, EmailValidationMaxMailRefusalsInARow)
	kept.ControlEvery = numberAsItReads(m.ControlEvery, EmailValidationMinMailControlEvery, EmailValidationMaxMailControlEvery)
	return kept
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
// no setting yet; the rests that follow a stop are (first_rest_hours, longest_rest_hours, second_try_hours).
func (s *EmailValidationSettings) MailStopLimits() EmailValidationLaneLimits {
	return EmailValidationLaneLimits{A: EmailValidationDefaultWebStopMax, B: EmailValidationDefaultWebStopOutlookMax, Rests: s.MailRestsOf()}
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

// DailyCapacity is how many probes a day the mail lane allows (MailLanePerMinuteOf, 1,440 minutes
// of it): the most the dashboard can show as the day's capacity. With a daily cap below it, the cap
// is the capacity.
func (s *EmailValidationSettings) DailyCapacity() int {
	capacity := s.MailLanePerMinuteOf() * 24 * 60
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
	if err := s.EncryptAccessClientSecret(passphrase); err != nil {
		return err
	}
	return s.encryptServerSecrets(passphrase)
}

// DecryptSecretKeys decrypts every secret (the integration compatibility wrapper).
func (s *EmailValidationSettings) DecryptSecretKeys(passphrase string) error {
	if err := s.DecryptAccessClientSecret(passphrase); err != nil {
		return err
	}
	return s.decryptServerSecrets(passphrase)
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
func (s *EmailValidationSettings) validateShape() error { return s.validateShapeOf(false) }

// validateShapeOf is validateShape; forUpdate says the settings are an update request's, before the stored ones are put back: an update whose JSON
// does not name endpoint_url (left out, or null) is not about the first server's address, and MergeServers keeps the stored one (B11). An address sent
// as "" is named and refused here, as is a create without one.
func (s *EmailValidationSettings) validateShapeOf(forUpdate bool) error {
	if s.Provider != "" && s.Provider != EmailValidationProviderReacher {
		return fmt.Errorf("unsupported email validation provider: %s", s.Provider)
	}
	// A save that names servers may leave the first server's address out (the entry names it, or it stays as stored): the merged settings
	// are judged whole afterwards (ValidateMerged).
	leftOut := forUpdate && s.fromJSON.decoded && !s.fromJSON.endpointURL
	if strings.TrimSpace(s.EndpointURL) != "" || !(s.namesServers() || leftOut) {
		if err := ValidateEmailValidationEndpoint(s.EndpointURL); err != nil {
			return err
		}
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
		return fmt.Errorf("mail_lane_per_minute must be between %d and %d; 0 or missing keeps the stored number, and is %d where none is stored",
			EmailValidationMinMailLanePerMinute, EmailValidationMaxMailLanePerMinute, EmailValidationDefaultMailLanePerMinute)
	}
	// With more than one server every server's number is its own and at most 4 (judged on the merged list: a save that adds the second server
	// leaves server 1's number as stored unless it names one).
	if err := s.validateNumbersPerServer(); err != nil {
		return err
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
	if err := s.validateRequestedServers(); err != nil {
		return err
	}
	if len(s.OtherServers) > 0 || s.ServerOff {
		if err := s.validateServerList(); err != nil {
			return err
		}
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
// Neither is the pairing of others and special_answer_exists: that one is judged on the values
// after the fields the body does not name are kept (see validatePairing), by ValidateMerged and
// by the Validate the service runs on the merged settings.
func (s *EmailValidationSettings) ValidateForUpdate() error {
	return s.validateShapeOf(true)
}

// ValidateMerged judges the settings as a whole once the fields a save does not name have been
// kept: their shape and the pairing of others and special_answer_exists, without the passphrase.
// The secret's own pairing and its encryption stay with Validate, which the service runs once
// the stored secret is back in place; a refusal here is the person's to fix, so it reaches them
// as a 400 with its sentence, and nothing is written.
func (s *EmailValidationSettings) ValidateMerged() error {
	if err := s.validateShape(); err != nil {
		return err
	}
	return s.MicrosoftMailServer.validatePairing()
}

// Validate checks the settings and encrypts the secret, as every integration's Validate does.
func (s *EmailValidationSettings) Validate(passphrase string) error {
	if err := s.validateWhole(); err != nil {
		return err
	}
	if s.AccessClientSecret != "" {
		if err := s.EncryptAccessClientSecret(passphrase); err != nil {
			return err
		}
	}
	return s.encryptServerSecrets(passphrase)
}

// validateWhole is everything Validate judges before it encrypts: the shape, the pairing of the Microsoft mail server, and the pairing of every access id
// and secret (the first server's, then the others').
func (s *EmailValidationSettings) validateWhole() error {
	if err := s.validateShape(); err != nil {
		return err
	}
	if err := s.MicrosoftMailServer.validatePairing(); err != nil {
		return err
	}
	hasSecret := s.AccessClientSecret != "" || s.EncryptedAccessClientSecret != ""
	if s.AccessClientID != "" && !hasSecret {
		return fmt.Errorf("access client secret is required with an access client id")
	}
	if s.AccessClientID == "" && hasSecret {
		return fmt.Errorf("access client id is required with an access client secret")
	}
	return s.validateServerSecretPairs()
}

// EmailValidationHotmailControlDomain says whether a "safe" of the address is believed only while the made-up control at
// hotmail.com is good and fresh. Reacher asks a random address itself and says "risky, catch-all" when the server takes it,
// but its rules skip that for hotmail.com, hotmail.fr and hotmail.nl (core/src/rules.json, SkipCatchAll): when Microsoft
// accepts everything for a while every dead mailbox there comes back "safe" and nobody notices.
func EmailValidationHotmailControlDomain(email string) bool {
	switch emailDomainOf(email) {
	case "hotmail.com", "hotmail.fr", "hotmail.nl":
		return true
	}
	return false
}
