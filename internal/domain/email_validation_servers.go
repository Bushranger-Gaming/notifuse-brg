package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/pkg/crypto"
)

// The email checker asks through a LIST of checker servers, of any length (the owner, 13 Dec 2026: "lets make sure that the changes we
// need to make ensure we can add more validators in the future"). Nothing here, in the database or in the worker knows how many there are.
// Adding one is the owner's save of the settings and nothing else; taking one out gives its people back.
//
// One type for the outside, one place for the rules: every server, the first one included, is an EmailValidationServer, and every rule
// (validation, secrets, a changed address, ForServer) is written once, for an entry.
//
// What is stored: the first server (id 1) stays in the fields the settings always had (endpoint_url, access_client_id and its secret,
// probe_ip, mail_lane_per_minute), because the version before reads those on the way back; its name and its own switch are stored beside
// them (server_name, server_off: missing is on). The others are in the stored list other_servers. What the API answers is `servers`, which
// holds ALL entries; Redact makes it (and empties other_servers, so no token of any entry but what server 1 carries today leaves the process).
// What a save sends is `servers` too, entry by entry (see MergeServers), and remove_servers.

const (
	// EmailValidationFirstServerID is the server there always was; its fields are the settings' own.
	EmailValidationFirstServerID = 1
	// EmailValidationMaxServerChecksPerMinute is the most any server may be asked a minute once the list has more than one server: what one
	// checker server holds, 4, however high the limit of ONE server (EmailValidationMaxMailLanePerMinute, 16: a router with two checkers may
	// stand behind server 1's address) goes. A constant of its own, so that a change of that limit never changes this one unnoticed.
	EmailValidationMaxServerChecksPerMinute = EmailValidationChecksPerMinutePerChecker
	// EmailValidationFirstServerProbeIPMessage is what a save that sends an empty probe_ip for server 1 is refused with while the list has more than
	// one server: each server's block-list look needs its own address, and the one that is stored is not given up in silence.
	EmailValidationFirstServerProbeIPMessage = "server 1: the probe IP can not be emptied while there is more than one server"
	// EmailValidationPerServerLimitMessage is what a save that would leave the list with more than one server and one of them above that is
	// refused with: whoever adds the second server lowers server 1's number in the same save.
	EmailValidationPerServerLimitMessage = "With more than one server each may do at most 4 checks a minute"
	// EmailValidationAtLeastOneServerMessage is what a save that would switch off or take out the last server on is refused with.
	EmailValidationAtLeastOneServerMessage = "At least one server must stay on. To stop all checks, switch Enabled off instead."
	// EmailValidationFirstServerStaysMessage is what a save that removes server 1 is refused with.
	EmailValidationFirstServerStaysMessage = "Server 1 can be switched off and given another address, but it cannot be removed: the version before needs it"
	// EmailValidationServerNameMax bounds a server's name (in characters).
	EmailValidationServerNameMax = 80
)

// R14 (the owner, 14 Dec 2026): a checker whose port 25 stalls rests and is tried again by itself. The same meaning as the router in front of the
// checkers (brg-crm email-validator/router/router.py), so that the two never disagree. A stall is a port-25 check of the server (people, controls
// and proofs, every provider together, not the browser lane) that took more than EmailValidationStallAfter or got no answer at all; a 429 of its
// gate and a server that can not be reached (no connection, 502, 503, 504, 530, 403) are no stalls, they have their own wait of 60 seconds.
const (
	// EmailValidationStallAfter is how long a port-25 check may take before it is a stall.
	EmailValidationStallAfter = 12 * time.Second
	// EmailValidationStallsToRest is how many stalls within EmailValidationStallWithin, not necessarily in a row, make the server rest.
	EmailValidationStallsToRest = 2
	// EmailValidationStallWithin is the time the stalls must be within.
	EmailValidationStallWithin = 10 * time.Minute
	// EmailValidationStallRest is how long a server rests, and the wait between its tries that were not good.
	EmailValidationStallRest = 5 * time.Minute
	// EmailValidationRestBadTriesLogged is the number of bad tries in a row after which one line is logged, once.
	EmailValidationRestBadTriesLogged = 3
	// The ends of the one question after a rest (RestTried).
	EmailValidationRestAnswerGood    = "good"
	EmailValidationRestAnswerNotSafe = "not_safe"
	EmailValidationRestAnswerNone    = "none"
)

const (
	// EmailValidationStrandedAfter is how long a server's address may be on the block list, or it may have only failures, before the people who
	// wait on an answer of it are given back to a server that can ask (R10).
	EmailValidationStrandedAfter = time.Hour
	// The words the status says why a server can not ask for these two reasons.
	EmailValidationStrandedListedWhy  = "its address has been on the block list for more than an hour"
	EmailValidationStrandedFailingWhy = "only failures for over an hour"
)

// StrandedWhy says, in words, why a server counts as one that can not ask (R10), "" when it is not: its address has been on the block list for
// more than an hour, or it has had only failures for more than an hour. THE ONE place that rule is written: the worker, the status, the waiting
// reasons of a job and the rule of a start by hand all read it, so they can not disagree. Both are read from the moment the state BEGAN
// (IPListedAt: the first look that found the address listed; FailingSince: the first failure after the last success), never from the moment
// of the latest look or failure, which a pass every few seconds keeps seconds old.
func (f EmailValidationServerFact) StrandedWhy(now time.Time) string {
	// R14: a server whose port 25 stalls rests, and stays one that can not ask until the try after the rest is good.
	if f.RestingUntil != nil {
		if now.Before(*f.RestingUntil) {
			return "port 25 stalls: rests until " + f.RestingUntil.UTC().Format("15:04 UTC")
		}
		return "port 25 stalls: asked once more before it goes on"
	}
	if f.IPListedAt != nil && now.Sub(*f.IPListedAt) > EmailValidationStrandedAfter {
		return EmailValidationStrandedListedWhy
	}
	// A success at or after the first failure ended the failing (the row clears the moment with it; this reads the two moments too, so a
	// success that was written without clearing it still ends it).
	failing := f.FailingSince != nil && (f.LastSuccessAt == nil || f.LastSuccessAt.Before(*f.FailingSince))
	if failing && now.Sub(*f.FailingSince) > EmailValidationStrandedAfter {
		return EmailValidationStrandedFailingWhy
	}
	return ""
}

// EmailValidationOwedHold is how long a person whose timeout is owed a proof by one server is left to that server, so that two servers can not
// take the person by turns for ever (each leaving the control inbox owed): after it any server takes the person, and a server that is gone strands
// nobody for longer.
const EmailValidationOwedHold = 10 * time.Minute

// EmailValidationServer is one checker server. The same type is what the API answers, what a save names and what is stored for every
// server but the first (whose fields live in the settings).
type EmailValidationServer struct {
	// ID is a whole number from 1 (the first server), without an upper bound. The application gives it to a new entry: one more than the highest
	// ever used, so an id is never used again for another server. A new entry in a save leaves it out.
	ID   int    `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
	// EndpointURL, AccessClientID: where this server is and the Cloudflare Access token's id.
	EndpointURL    string `json:"endpoint_url,omitempty"`
	AccessClientID string `json:"access_client_id,omitempty"`
	// AccessClientSecret is never stored and never answered: a save sends it, Validate encrypts it.
	AccessClientSecret string `json:"access_client_secret,omitempty"`
	// EncryptedAccessClientSecret is stored, and never answered (the API answers none for any entry; what server 1 carries at the top of the
	// settings is today's).
	EncryptedAccessClientSecret string `json:"encrypted_access_client_secret,omitempty"`
	// ProbeIP is this server's IPv4 address, asked about on the block lists. Required for every server but the first (whose empty value is the
	// address the fork was set up with).
	ProbeIP string `json:"probe_ip,omitempty"`
	// Enabled is this server's own switch; missing (nil) is on, in a store and in a save that names nobody's switch.
	Enabled *bool `json:"enabled,omitempty"`
	// ChecksPerMinute is 1 to 4. Missing: a new entry takes the first server's number; a save that leaves it out keeps the stored one.
	ChecksPerMinute int `json:"checks_per_minute,omitempty"`

	// decoded and named say which keys the JSON that built the entry named (a save: a field left out keeps its stored value).
	decoded bool
	named   map[string]bool
}

// UnmarshalJSON decodes the entry and notes which keys it named.
func (e *EmailValidationServer) UnmarshalJSON(data []byte) error {
	type plain EmailValidationServer
	in := plain(*e)
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		return err
	}
	*e = EmailValidationServer(in)
	e.decoded = true
	e.named = map[string]bool{}
	for key, raw := range keys {
		e.named[key] = !bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
	}
	return nil
}

// names says whether the save named the field. An entry decoded from JSON names the keys it carried (null is left out); one built in Go
// names every field that is not the zero value.
func (e EmailValidationServer) names(key string) bool {
	if e.decoded {
		return e.named[key]
	}
	switch key {
	case "name":
		return e.Name != ""
	case "endpoint_url":
		return e.EndpointURL != ""
	case "access_client_id":
		return e.AccessClientID != ""
	case "access_client_secret":
		return e.AccessClientSecret != ""
	case "probe_ip":
		return e.ProbeIP != ""
	case "enabled":
		return e.Enabled != nil
	case "checks_per_minute":
		return e.ChecksPerMinute != 0
	}
	return false
}

// On says whether the entry's own switch is on (missing is on).
func (e EmailValidationServer) On() bool { return e.Enabled == nil || *e.Enabled }

// Label is how a log line names the server: its id and its name, never an address or a token.
func (e EmailValidationServer) Label() string {
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Sprintf("server %d", e.ID)
	}
	return fmt.Sprintf("server %d (%s)", e.ID, strings.TrimSpace(e.Name))
}

func boolRef(v bool) *bool { return &v }

// emailValidationHostKey is what two addresses must differ in to be two servers: the host and the port, in lower case, the scheme's default port
// made explicit.
func emailValidationHostKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return strings.ToLower(u.Hostname()) + ":" + port
}

// EmailValidationSameServerAddress says two addresses are the address of one server, as the list counts it (two servers may not have the same host):
// the same host and port, the scheme and the host in lower case, the scheme's default port the same as none, whatever the path or its trailing slash.
// An address that is no address is nobody's.
func EmailValidationSameServerAddress(a, b string) bool {
	keyA := emailValidationHostKey(a)
	return keyA != "" && keyA == emailValidationHostKey(b)
}

// validate judges one entry as it is (a stored one, or a merged one): the rules for an entry, written once. first says it is the first server,
// whose probe IP may be empty and whose number is the settings' own (judged there).
func (e *EmailValidationServer) validate(first bool) error {
	label := fmt.Sprintf("server %d", e.ID)
	if e.ID < 1 {
		return fmt.Errorf("a server's id must be a whole number from 1")
	}
	if err := ValidateEmailValidationEndpoint(e.EndpointURL); err != nil {
		return fmt.Errorf("%s: %w", label, err)
	}
	e.EndpointURL = strings.TrimRight(strings.TrimSpace(e.EndpointURL), "/")
	e.AccessClientID = strings.TrimSpace(e.AccessClientID)
	e.Name = strings.TrimSpace(e.Name)
	if len([]rune(e.Name)) > EmailValidationServerNameMax {
		return fmt.Errorf("%s: the name may be at most %d characters", label, EmailValidationServerNameMax)
	}
	e.ProbeIP = strings.TrimSpace(e.ProbeIP)
	if e.ProbeIP == "" && !first {
		return fmt.Errorf("%s: the probe IP is required", label)
	}
	if e.ProbeIP != "" && net.ParseIP(e.ProbeIP).To4() == nil {
		return fmt.Errorf("%s: probe IP must be an IPv4 address", label)
	}
	if !first && e.ChecksPerMinute != 0 && (e.ChecksPerMinute < EmailValidationMinMailLanePerMinute || e.ChecksPerMinute > EmailValidationMaxServerChecksPerMinute) {
		return fmt.Errorf("%s: checks_per_minute must be between %d and %d", label, EmailValidationMinMailLanePerMinute, EmailValidationMaxServerChecksPerMinute)
	}
	return nil
}

// firstServer is the entry of the first server, made of the settings' own fields.
func (s *EmailValidationSettings) firstServer() EmailValidationServer {
	return EmailValidationServer{
		ID: EmailValidationFirstServerID, Name: s.ServerName, EndpointURL: s.EndpointURL, AccessClientID: s.AccessClientID,
		AccessClientSecret: s.AccessClientSecret, EncryptedAccessClientSecret: s.EncryptedAccessClientSecret, ProbeIP: s.ProbeIP,
		Enabled: boolRef(!s.ServerOff), ChecksPerMinute: s.MailLanePerMinuteOf(),
	}
}

// setFirstServer writes an entry of the first server into the settings' own fields.
func (s *EmailValidationSettings) setFirstServer(e EmailValidationServer) {
	s.ServerName, s.ServerOff = e.Name, !e.On()
	s.EndpointURL, s.AccessClientID, s.AccessClientSecret, s.EncryptedAccessClientSecret = e.EndpointURL, e.AccessClientID, e.AccessClientSecret, e.EncryptedAccessClientSecret
	s.ProbeIP, s.MailLanePerMinute = e.ProbeIP, e.ChecksPerMinute
}

// AllServers answers every server, the first one included, as entries of one type. The secrets are what the settings hold (Redact blanks them
// before anything leaves the process). A stored entry that names no number reads as the first server's.
func (s *EmailValidationSettings) AllServers() []EmailValidationServer {
	if s == nil {
		return nil
	}
	out := []EmailValidationServer{s.firstServer()}
	for _, e := range s.OtherServers {
		if e.ChecksPerMinute < EmailValidationMinMailLanePerMinute || e.ChecksPerMinute > EmailValidationMaxServerChecksPerMinute {
			e.ChecksPerMinute = s.MailLanePerMinuteOf()
		}
		e.Enabled = boolRef(e.On())
		e.decoded, e.named = false, nil
		out = append(out, e)
	}
	return out
}

// ServerEntry is the entry of the server with this id.
func (s *EmailValidationSettings) ServerEntry(id int) (EmailValidationServer, bool) {
	for _, e := range s.AllServers() {
		if e.ID == id {
			return e, true
		}
	}
	return EmailValidationServer{}, false
}

// ServerIDs are the ids of every server in the settings, the first first.
func (s *EmailValidationSettings) ServerIDs() []int {
	var ids []int
	for _, e := range s.AllServers() {
		ids = append(ids, e.ID)
	}
	return ids
}

// ServerCount is how many servers the settings name.
func (s *EmailValidationSettings) ServerCount() int { return len(s.AllServers()) }

// ServerOn says the server is in the settings and its own switch is on (the validator's own switch, Enabled, is the whole validator's).
func (s *EmailValidationSettings) ServerOn(id int) bool {
	e, ok := s.ServerEntry(id)
	return ok && e.On() && strings.TrimSpace(e.EndpointURL) != ""
}

// ServerLabel names a server in a log line: its id and its name when more than one server is configured, "" with one.
func (s *EmailValidationSettings) ServerLabel(id int) string {
	if s == nil || s.ServerCount() < 2 {
		return ""
	}
	if e, ok := s.ServerEntry(id); ok {
		return e.Label()
	}
	return fmt.Sprintf("server %d", id)
}

// ServerID is the server a copy made by ForServer belongs to (the first for settings that are not a copy).
func (s *EmailValidationSettings) ServerID() int {
	if s == nil || s.boundServer < 1 {
		return EmailValidationFirstServerID
	}
	return s.boundServer
}

// ForServer is a copy of the settings whose endpoint, access id and secret, probe IP and mail_lane_per_minute are those of server id; everything
// else is shared. It is nil when the settings hold no such server. For the first server it is the settings themselves, copied.
func (s *EmailValidationSettings) ForServer(id int) *EmailValidationSettings {
	if s == nil {
		return nil
	}
	e, ok := s.ServerEntry(id)
	if !ok {
		return nil
	}
	c := *s
	c.boundServer = id
	if id != EmailValidationFirstServerID {
		c.setFirstServer(e)
		c.ServerOff = !e.On()
	}
	return &c
}

// highestServerID is the highest id ever used in the settings.
func (s *EmailValidationSettings) highestServerID() int {
	highest := max(s.LastServerID, EmailValidationFirstServerID)
	for _, e := range s.OtherServers {
		highest = max(highest, e.ID)
	}
	return highest
}

// namesServers says a save names servers: entries or removals.
func (s *EmailValidationSettings) namesServers() bool {
	return len(s.Servers) > 0 || len(s.RemoveServers) > 0
}

// MergeServers is the rule of a save over the list, for every entry alike. It runs before KeepUnnamedFrom, on the settings a save sent, with the
// stored ones (nil on a create) and the highest id the state table ever held (so an id is never used again, even for a server that left no mark
// in the settings). It changes nothing it is not told to:
//
//   - `servers` left out or null changes nothing: the stored list stays, and so do the first server's name and switch. A form that was open for
//     long puts nothing back.
//   - an entry with an id changes that server: a field it leaves out keeps its stored value (the secret included). The first server's entry
//     changes the fields of today; if the save names both the entry and today's field and they disagree, it is refused.
//   - an entry without an id is added, with the next id; a number it leaves out is the first server's. An address already in the list is refused.
//   - a server the save does not name stays as it is. Taking one out is explicit, remove_servers; an id that is not in the list is refused, and
//     so is the first server.
//   - at least one server stays on.
//
// The secrets of the entries are kept by KeepAccessSecretsFrom, after the shape is judged.
func (s *EmailValidationSettings) MergeServers(stored *EmailValidationSettings, highestStateID int) error {
	if s == nil {
		return nil
	}
	// An update has stored settings, a create has none. An update whose JSON does not name endpoint_url (left out, or null) is not about the first
	// server's address: it keeps it, with its access id, its secret and its probe_ip, as stored, whatever else it names (a form of one provider's
	// pace, the daily cap...). An endpoint_url sent as "" is named, and stays refused.
	notAboutFirstServer := stored != nil && s.fromJSON.decoded && !s.fromJSON.endpointURL
	if stored == nil {
		stored = &EmailValidationSettings{}
	}
	requested, removals := s.Servers, s.RemoveServers
	s.Servers, s.RemoveServers = nil, nil

	// The first server.
	var first *EmailValidationServer
	for i := range requested {
		if requested[i].ID == EmailValidationFirstServerID {
			if first != nil {
				return fmt.Errorf("server 1 is named twice")
			}
			first = &requested[i]
		}
	}
	s.ServerName, s.ServerOff = stored.ServerName, stored.ServerOff
	// An empty probe_ip sent for server 1 (named, with nothing in it): while the list has one server it reads as today, "keeps the stored one"; with
	// more than one it is refused in words below, never ignored without a word.
	emptiedProbeIP := (first != nil && first.names("probe_ip") && strings.TrimSpace(first.ProbeIP) == "") ||
		(s.fromJSON.decoded && s.fromJSON.probeIP && strings.TrimSpace(s.ProbeIP) == "")
	if first != nil {
		if err := s.foldFirstServer(*first, stored); err != nil {
			return err
		}
	} else if len(requested) > 0 || len(removals) > 0 || notAboutFirstServer {
		// A save that names servers but not the first one (only another entry, or only remove_servers) says nothing about server 1: its address and
		// token id stay as stored, and so do its secret (KeepAccessSecretsFrom) and every other field of today (KeepUnnamedFrom), without the save
		// having to send them. It is the entry that names nothing.
		if err := s.foldFirstServer(EmailValidationServer{ID: EmailValidationFirstServerID}, stored); err != nil {
			return err
		}
	}

	// The others: the stored list, changed entry by entry.
	merged := slices.Clone(stored.OtherServers)
	for i := range merged {
		// What the settings held in memory is not a new secret, and the stored secret comes back by KeepAccessSecretsFrom, which is where the
		// rule of a changed address is: as for the first server, whose fields a save names anew.
		merged[i].AccessClientSecret, merged[i].EncryptedAccessClientSecret = "", ""
		merged[i].decoded, merged[i].named = false, nil
	}
	index := func(id int) int {
		for i := range merged {
			if merged[i].ID == id {
				return i
			}
		}
		return -1
	}
	seen := map[int]bool{}
	var added []EmailValidationServer
	for _, e := range requested {
		switch {
		case e.ID == EmailValidationFirstServerID:
		case e.ID < 0:
			return fmt.Errorf("a server's id must be a whole number from 1")
		case e.ID == 0:
			added = append(added, e)
		default:
			if seen[e.ID] {
				return fmt.Errorf("server %d is named twice", e.ID)
			}
			seen[e.ID] = true
			at := index(e.ID)
			if at < 0 {
				return fmt.Errorf("there is no server %d", e.ID)
			}
			kept := merged[at]
			if e.names("name") {
				kept.Name = e.Name
			}
			if e.names("endpoint_url") {
				kept.EndpointURL = e.EndpointURL
			}
			if e.names("access_client_id") {
				kept.AccessClientID = e.AccessClientID
			}
			kept.AccessClientSecret = e.AccessClientSecret
			if e.names("probe_ip") {
				kept.ProbeIP = e.ProbeIP
			}
			if e.names("enabled") {
				kept.Enabled = e.Enabled
			}
			if e.names("checks_per_minute") {
				kept.ChecksPerMinute = e.ChecksPerMinute
			}
			merged[at] = kept
		}
	}
	for _, id := range removals {
		switch {
		case id == EmailValidationFirstServerID:
			return fmt.Errorf("%s", EmailValidationFirstServerStaysMessage)
		case index(id) < 0:
			return fmt.Errorf("there is no server %d to remove", id)
		}
		merged = slices.Delete(merged, index(id), index(id)+1)
	}
	if emptiedProbeIP && strings.TrimSpace(s.ProbeIP) == "" && len(merged)+len(added) > 0 {
		return fmt.Errorf("%s", EmailValidationFirstServerProbeIPMessage)
	}
	next := max(stored.highestServerID(), highestStateID)
	s.LastServerID = next
	for _, e := range added {
		next++
		e.ID = next
		if e.ChecksPerMinute == 0 {
			// The first server's number, as the save leaves it (a number the save does not name is the stored one, KeepUnnamedFrom), and never
			// above what a server may do once there are two: the list is judged whole after it (validateNumbersPerServer), and that is where a
			// first server above 4 is told to come down.
			e.ChecksPerMinute = min(s.firstChecksPerMinute(stored), EmailValidationMaxServerChecksPerMinute)
		}
		e.decoded, e.named = false, nil
		merged = append(merged, e)
		s.LastServerID = next
	}
	s.OtherServers = merged
	return s.validateServerList()
}

// firstChecksPerMinute is the first server's number as this save leaves it.
func (s *EmailValidationSettings) firstChecksPerMinute(stored *EmailValidationSettings) int {
	if s.MailLanePerMinute != 0 {
		return numberAsItReads(s.MailLanePerMinute, EmailValidationMinMailLanePerMinute, EmailValidationMaxMailLanePerMinute)
	}
	return stored.MailLanePerMinuteOf()
}

// foldFirstServer applies the entry that names the first server to the settings' own fields. A field the entry names and today's field names
// too must agree. A field the entry leaves out is today's field, as today's save reads it: and if today's field is blank too, the stored one
// stays (an entry says what it changes, nothing else).
func (s *EmailValidationSettings) foldFirstServer(e EmailValidationServer, stored *EmailValidationSettings) error {
	disagree := func(field string) error {
		return fmt.Errorf("the save names %s for server 1 twice, in servers and in the fields of the settings, and they differ", field)
	}
	if e.names("endpoint_url") && strings.TrimSpace(e.EndpointURL) != "" {
		if top := strings.TrimSpace(s.EndpointURL); top != "" && strings.TrimRight(top, "/") != strings.TrimRight(strings.TrimSpace(e.EndpointURL), "/") {
			return disagree("endpoint_url")
		}
		s.EndpointURL = e.EndpointURL
	} else if strings.TrimSpace(s.EndpointURL) == "" {
		s.EndpointURL = stored.EndpointURL
	}
	if e.names("access_client_id") {
		if s.AccessClientID != "" && strings.TrimSpace(s.AccessClientID) != strings.TrimSpace(e.AccessClientID) {
			return disagree("access_client_id")
		}
		s.AccessClientID = e.AccessClientID
	} else if s.AccessClientID == "" {
		s.AccessClientID = stored.AccessClientID
	}
	if e.names("access_client_secret") && e.AccessClientSecret != "" {
		if s.AccessClientSecret != "" && s.AccessClientSecret != e.AccessClientSecret {
			return disagree("access_client_secret")
		}
		s.AccessClientSecret = e.AccessClientSecret
	}
	if e.names("probe_ip") && strings.TrimSpace(e.ProbeIP) != "" {
		if s.ProbeIP != "" && strings.TrimSpace(s.ProbeIP) != strings.TrimSpace(e.ProbeIP) {
			return disagree("probe_ip")
		}
		s.ProbeIP = e.ProbeIP
	}
	if e.names("checks_per_minute") && e.ChecksPerMinute != 0 {
		if s.MailLanePerMinute != 0 && s.MailLanePerMinute != e.ChecksPerMinute {
			return disagree("checks_per_minute")
		}
		s.MailLanePerMinute = e.ChecksPerMinute
	}
	if e.names("name") {
		s.ServerName = e.Name
	}
	if e.names("enabled") && e.Enabled != nil {
		s.ServerOff = !*e.Enabled
	}
	return nil
}

// EmailValidationSentEncryptedSecretMessage is what a save that sends an encrypted_access_client_secret other than the stored one is refused with.
const EmailValidationSentEncryptedSecretMessage = "encrypted_access_client_secret is the server's own and can not be sent: send access_client_secret to change a secret"

// TakeSentEncryptedSecrets is the rule of a save that sends `encrypted_access_client_secret` (B5), for any server, server 1 too, in its fields and in
// its entry of `servers`: the encrypted secret is never stored from outside. When it is exactly the stored one it counts as left out (a client that was
// answered it and sends it back), so the rule of the changed address applies to it as to a secret that was left out; any other value is refused in words.
// stored is nil on a create, where every value is another (the stored list of a create is nobody's but the server's, and the entries of it a direct caller of
// the service sends are refused with the rest). It runs before MergeServers, on what the save sent.
func (s *EmailValidationSettings) TakeSentEncryptedSecrets(stored *EmailValidationSettings) error {
	if s == nil {
		return nil
	}
	if stored == nil {
		for _, e := range s.OtherServers {
			if e.EncryptedAccessClientSecret != "" {
				return fmt.Errorf("%s", EmailValidationSentEncryptedSecretMessage)
			}
		}
	}
	same := func(id int, sent string) bool {
		if stored == nil || id < 1 {
			return false
		}
		old, ok := stored.ServerEntry(id)
		return ok && old.EncryptedAccessClientSecret != "" && old.EncryptedAccessClientSecret == sent
	}
	if s.EncryptedAccessClientSecret != "" {
		if !same(EmailValidationFirstServerID, s.EncryptedAccessClientSecret) {
			return fmt.Errorf("%s", EmailValidationSentEncryptedSecretMessage)
		}
		s.EncryptedAccessClientSecret = ""
	}
	for i := range s.Servers {
		e := &s.Servers[i]
		if e.EncryptedAccessClientSecret == "" {
			continue
		}
		if !same(e.ID, e.EncryptedAccessClientSecret) {
			return fmt.Errorf("%s", EmailValidationSentEncryptedSecretMessage)
		}
		e.EncryptedAccessClientSecret = ""
	}
	return nil
}

// PrepareCreate is the ONE order of a create, used by the request's Validate (on a copy of the request, nothing of it changes) and by the service
// (on the settings it stores):
//
//	(i)   every encrypted secret the caller sent is refused (top level, every entry of servers, every entry of other_servers), before anything is encrypted;
//	(ii)  the entry that names server 1 is folded into the settings' own fields and the other entries are added (MergeServers): two different plain secrets
//	      for server 1, one at the top and one in its entry, are seen as the caller sent them, and refused;
//	(iii) the pairing of every access id and secret is judged on the folded result, so server 1's fields may be split between the top and its entry;
//	(iv)  the plain secrets are encrypted ONCE, afterwards, by Validate (the service's addIntegration): after this nothing in the settings is encrypted that
//	      the caller sent.
//
// highestStateID is the highest id the state table ever held for the integration's servers (G6); the request's Validate has no table and passes 0, as
// the ids the new servers get are of no use to a judgement of the request.
func (s *EmailValidationSettings) PrepareCreate(highestStateID int) error {
	if s == nil {
		return nil
	}
	if err := s.TakeSentEncryptedSecrets(nil); err != nil {
		return err
	}
	if err := s.validateRequestedServers(); err != nil {
		return err
	}
	if s.namesServers() {
		if err := s.MergeServers(nil, highestStateID); err != nil {
			return err
		}
	}
	return s.validateWhole()
}

// validateNumbersPerServer is the rule of the numbers a minute (round 3, point 4). With ONE server in the list every number means what it
// meant before the list: server 1's may be 1 to 16 (a router with two checkers may stand behind its address), and nothing changes by the
// release. With MORE THAN ONE every number is per server (a server's own checks_per_minute, a provider's pace, the Microsoft mail server's
// checks a minute), because what is safe is a matter of one address: no server's checks_per_minute may be above 4 then, server 1's included. A
// save that would leave such a list is refused, and so whoever adds the second server lowers server 1's 8 in the same save.
func (s *EmailValidationSettings) validateNumbersPerServer() error {
	if s.ServerCount() < 2 {
		return nil
	}
	if s.MailLanePerMinuteOf() > EmailValidationMaxServerChecksPerMinute {
		return fmt.Errorf("%s", EmailValidationPerServerLimitMessage)
	}
	for _, e := range s.OtherServers {
		if e.ChecksPerMinute > EmailValidationMaxServerChecksPerMinute {
			return fmt.Errorf("%s", EmailValidationPerServerLimitMessage)
		}
	}
	return nil
}

// validateServerList judges the stored list as a whole: every entry by the rules for an entry, no id twice, no address twice (the first
// server's included), and at least one server on.
func (s *EmailValidationSettings) validateServerList() error {
	ids := map[int]bool{EmailValidationFirstServerID: true}
	hosts := map[string]int{}
	if key := emailValidationHostKey(s.EndpointURL); key != "" {
		hosts[key] = EmailValidationFirstServerID
	}
	anyOn := !s.ServerOff
	for i := range s.OtherServers {
		e := &s.OtherServers[i]
		if e.ID <= EmailValidationFirstServerID {
			return fmt.Errorf("a server in the list has no id of its own")
		}
		if ids[e.ID] {
			return fmt.Errorf("server %d is in the list twice", e.ID)
		}
		ids[e.ID] = true
		if err := e.validate(false); err != nil {
			return err
		}
		if other, dup := hosts[emailValidationHostKey(e.EndpointURL)]; dup {
			return fmt.Errorf("server %d has the address of server %d: two servers may not have the same host", e.ID, other)
		}
		hosts[emailValidationHostKey(e.EndpointURL)] = e.ID
		if e.On() {
			anyOn = true
		}
	}
	if !anyOn {
		return fmt.Errorf("%s", EmailValidationAtLeastOneServerMessage)
	}
	return nil
}

// validateRequestedServers is the loose look at the entries of a save (their completeness is judged after they are merged): the shape of what
// they name.
func (s *EmailValidationSettings) validateRequestedServers() error {
	seen := map[int]bool{}
	for _, e := range s.Servers {
		if e.ID < 0 {
			return fmt.Errorf("a server's id must be a whole number from 1")
		}
		if e.ID > 0 {
			if seen[e.ID] {
				return fmt.Errorf("server %d is named twice", e.ID)
			}
			seen[e.ID] = true
		}
		if e.names("endpoint_url") && strings.TrimSpace(e.EndpointURL) != "" {
			if err := ValidateEmailValidationEndpoint(e.EndpointURL); err != nil {
				return fmt.Errorf("server %d: %w", e.ID, err)
			}
		}
		if e.names("probe_ip") && strings.TrimSpace(e.ProbeIP) != "" && net.ParseIP(strings.TrimSpace(e.ProbeIP)).To4() == nil {
			return fmt.Errorf("server %d: probe IP must be an IPv4 address", e.ID)
		}
		// Server 1's number is the settings' own (1 to 16 with one server, as before the list); the others' is 1 to 4 whatever else the save says.
		// What the list holds once it is merged is judged whole afterwards (validateNumbersPerServer): a server 1 above 4 with more than one server
		// is refused there, whether the save sends it in `servers` or in the field of today, and whatever else the save names.
		limit := EmailValidationMaxServerChecksPerMinute
		if e.ID == EmailValidationFirstServerID {
			limit = EmailValidationMaxMailLanePerMinute
		}
		if e.ChecksPerMinute != 0 && (e.ChecksPerMinute < EmailValidationMinMailLanePerMinute || e.ChecksPerMinute > limit) {
			return fmt.Errorf("server %d: checks_per_minute must be between %d and %d", e.ID, EmailValidationMinMailLanePerMinute, limit)
		}
	}
	for _, id := range s.RemoveServers {
		if id < 1 {
			return fmt.Errorf("a server's id must be a whole number from 1")
		}
	}
	return nil
}

// ServerSecretRequiredError is what a save is refused with when an entry's address changed and it has an access id but no secret in the same save.
func ServerSecretRequiredError() error { return fmt.Errorf("%s", EmailValidationSecretRequiredMessage) }

// KeepAccessSecretsFrom is the rule of the secret, written once for an entry and applied to every entry: a save that leaves the secret blank
// while it names an access id keeps the stored secret, but only while the address is the stored one (another scheme, host or port needs the secret
// in the same save, with the words used today); clearing the access id moves the server off Cloudflare Access, and the old secret goes with it. A
// token is never sent to another address, and never to another server. The first server's entry is the settings' own fields.
func (s *EmailValidationSettings) KeepAccessSecretsFrom(stored *EmailValidationSettings) error {
	if s == nil || stored == nil {
		return nil
	}
	for _, e := range s.AllServers() {
		old, ok := stored.ServerEntry(e.ID)
		if !ok {
			continue // a new entry: the pairing of its id and its secret is Validate's
		}
		keep := ""
		if e.AccessClientSecret == "" && e.EncryptedAccessClientSecret == "" && strings.TrimSpace(e.AccessClientID) != "" {
			if old.EncryptedAccessClientSecret != "" && EmailValidationEndpointChanged(old.EndpointURL, e.EndpointURL) {
				return ServerSecretRequiredError()
			}
			keep = old.EncryptedAccessClientSecret
		}
		if keep == "" {
			continue
		}
		if e.ID == EmailValidationFirstServerID {
			s.EncryptedAccessClientSecret = keep
			continue
		}
		for i := range s.OtherServers {
			if s.OtherServers[i].ID == e.ID {
				s.OtherServers[i].EncryptedAccessClientSecret = keep
			}
		}
	}
	return nil
}

// decryptServerSecrets, encryptServerSecrets and the pairing check cover every entry but the first (whose fields are the settings' own).
func (s *EmailValidationSettings) decryptServerSecrets(passphrase string) error {
	for i := range s.OtherServers {
		e := &s.OtherServers[i]
		if e.EncryptedAccessClientSecret == "" {
			continue
		}
		secret, err := crypto.DecryptFromHexString(e.EncryptedAccessClientSecret, passphrase)
		if err != nil {
			return fmt.Errorf("failed to decrypt the email validation access client secret of server %d: %w", e.ID, err)
		}
		e.AccessClientSecret = secret
	}
	return nil
}

func (s *EmailValidationSettings) encryptServerSecrets(passphrase string) error {
	for i := range s.OtherServers {
		e := &s.OtherServers[i]
		if e.AccessClientSecret == "" {
			continue
		}
		encrypted, err := crypto.EncryptString(e.AccessClientSecret, passphrase)
		if err != nil {
			return fmt.Errorf("failed to encrypt the email validation access client secret of server %d: %w", e.ID, err)
		}
		e.EncryptedAccessClientSecret, e.AccessClientSecret = encrypted, ""
	}
	return nil
}

// ValidateServerSecrets judges the pairing of the access id and the secret of every server of the list but the first (whose pairing is Validate's).
func (s *EmailValidationSettings) ValidateServerSecrets() error { return s.validateServerSecretPairs() }

func (s *EmailValidationSettings) validateServerSecretPairs() error {
	for _, e := range s.OtherServers {
		hasSecret := e.AccessClientSecret != "" || e.EncryptedAccessClientSecret != ""
		if e.AccessClientID != "" && !hasSecret {
			return fmt.Errorf("server %d: access client secret is required with an access client id", e.ID)
		}
		if e.AccessClientID == "" && hasSecret {
			return fmt.Errorf("server %d: access client id is required with an access client secret", e.ID)
		}
	}
	return nil
}

// RedactServers is what the API answers about the servers: `servers` holds ALL entries, none of them with a secret (plain or encrypted: what
// server 1 carries today stays where it is, at the top), and the stored list is empty. A hint of each secret that is set (its last characters, as
// for every credential) is returned for the credential hints.
func (s *EmailValidationSettings) RedactServers() map[string]string {
	hints := map[string]string{}
	if len(s.OtherServers) == 0 && len(s.Servers) > 0 {
		s.IgnoreStoredShape()
		return hints // already answered: the list is made once
	}
	for _, e := range s.AllServers() {
		if e.ID != EmailValidationFirstServerID && e.AccessClientSecret != "" {
			hints[fmt.Sprintf("email_validation.servers.%d.access_client_secret", e.ID)] = e.AccessClientSecret
		}
	}
	all := s.AllServers()
	for i := range all {
		all[i].AccessClientSecret, all[i].EncryptedAccessClientSecret = "", ""
	}
	s.Servers, s.RemoveServers = all, nil
	s.IgnoreStoredShape()
	return hints
}

// IgnoreStoredShape drops the four keys the settings are STORED with and no client ever sees or sends: other_servers, last_server_id, server_name and
// server_off. What the API answers is `servers` (every entry, no secret), and what a save sends is `servers` and `remove_servers`; the stored list is
// the server's to keep, so a save that sends these keys is ignored in them, and the list and its secrets can not be replaced that way. The API's
// answer never carries them.
func (s *EmailValidationSettings) IgnoreStoredShape() {
	if s == nil {
		return
	}
	s.OtherServers, s.LastServerID, s.ServerName, s.ServerOff = nil, 0, "", false
}

// NamesServers says a save names servers (entries or removals).
func (s *EmailValidationSettings) NamesServers() bool { return s != nil && s.namesServers() }

// EmailValidationSettingsAddServers says the save adds a server (an entry without an id): only then is the state table asked for the highest id.
func EmailValidationSettingsAddServers(s *EmailValidationSettings) bool {
	if s == nil {
		return false
	}
	for _, e := range s.Servers {
		if e.ID == 0 {
			return true
		}
	}
	return false
}

// EmailValidationStaleAddressText is what the last error of a row says when the answer of a check that was asked at the old address of its server was not
// counted (B2, F8).
const EmailValidationStaleAddressText = "the checker server's address changed while this check was asked: its answer counts for nothing, the person is asked again"

// EmailValidationEndpointKey is the address a server is asked through, as far as it makes it another sender: scheme, host and port, in lower case (a
// difference in the path alone is the same server, as EmailValidationEndpointChanged reads it). "" for an address that can not be read.
func EmailValidationEndpointKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}
