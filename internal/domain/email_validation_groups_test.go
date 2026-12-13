package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The group of an address: by its domain name first, then by the MX hosts of any other name -
// the patterns are Build B's (brg-crm scripts/server/crm_smtp_probe.py:89-96) with the 12 Dec
// additions (a consumer Microsoft name under *.mx.microsoft; apple is Build B's icloud group).
func TestEmailValidationGroupOf(t *testing.T) {
	cases := []struct {
		name    string
		email   string
		mxHosts []string
		group   string
	}{
		{"gmail by name", "a@gmail.com", nil, EmailValidationGroupGmail},
		{"googlemail is gmail", "a@googlemail.com", nil, EmailValidationGroupGmail},
		{"icloud by name", "a@icloud.com", nil, EmailValidationGroupApple},
		{"me.com is apple", "a@me.com", nil, EmailValidationGroupApple},
		{"hotmail by name", "a@hotmail.com", nil, EmailValidationGroupMicrosoft},
		{"outlook.co.uk by name", "a@outlook.co.uk", nil, EmailValidationGroupMicrosoft},
		{"a name that merely starts like hotmail is not", "a@hotmail.example.com", nil, EmailValidationGroupOther},
		{"yahoo by name", "a@yahoo.com", nil, EmailValidationGroupYahoo},
		{"aol by name", "a@aol.com", nil, EmailValidationGroupYahoo},
		{"btinternet is yahoo by MX", "a@btinternet.com", []string{"mta5.am0.yahoodns.net"}, EmailValidationGroupYahoo},
		{"sky.com is yahoo by MX", "a@sky.com", []string{"mx.sky.com", "mta6.am0.yahoodns.net"}, EmailValidationGroupYahoo},
		{"a consumer domain on Outlook's consumer MX", "a@consumer.example", []string{"mail.consumer.example", "olc.protection.outlook.com"}, EmailValidationGroupMicrosoft},
		{"a company domain on Microsoft 365 is everyone else", "a@company.example", []string{"company.example.mail.protection.outlook.com"}, EmailValidationGroupOther},
		{"a consumer Microsoft name on *.mx.microsoft", "a@windowslive.example", []string{"windowslive-example.mail.protection.mx.microsoft"}, EmailValidationGroupMicrosoft},
		{"a company domain on *.mx.microsoft is everyone else", "a@company.example", []string{"company-example.mail.protection.mx.microsoft"}, EmailValidationGroupOther},
		{"a whole-label match, not a suffix trick", "a@evil.example", []string{"yahoodns.net.evil.example"}, EmailValidationGroupOther},
		{"no MX answer: the name decides, else everyone else", "a@something.example", nil, EmailValidationGroupOther},
		{"no address at all", "", nil, EmailValidationGroupOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.group, EmailValidationGroupOf(tc.email, tc.mxHosts))
		})
	}
}

func TestEmailValidationGroupSettings_Defaults(t *testing.T) {
	s := &EmailValidationSettings{}
	assert.Equal(t, EmailValidationMethodSMTP, s.MethodOf(EmailValidationGroupGmail))
	assert.Equal(t, EmailValidationMethodSMTP, s.MethodOf(EmailValidationGroupApple))
	assert.Equal(t, EmailValidationMethodSMTP, s.MethodOf(EmailValidationGroupOther))
	assert.Equal(t, EmailValidationMethodOff, s.MethodOf(EmailValidationGroupMicrosoft), "the browser method exists but ships off")
	assert.Equal(t, EmailValidationMethodOff, s.MethodOf(EmailValidationGroupYahoo), "Yahoo stays off")

	assert.Equal(t, 2, s.GroupPaceOf(EmailValidationGroupGmail), "two a minute per provider")
	assert.Equal(t, 2, s.GroupPaceOf(EmailValidationGroupOther))
	assert.Equal(t, 0, s.GroupPaceOf(EmailValidationGroupYahoo))

	assert.True(t, s.SafeProvesMailboxOf(EmailValidationGroupGmail))
	assert.True(t, s.SafeProvesMailboxOf(EmailValidationGroupApple))
	assert.True(t, s.SafeProvesMailboxOf(EmailValidationGroupMicrosoft))
	assert.False(t, s.SafeProvesMailboxOf(EmailValidationGroupYahoo))
	assert.False(t, s.SafeProvesMailboxOf(EmailValidationGroupOther))

	assert.Equal(t, EmailValidationUnknownRejectAfterRetry, s.UnknownPolicyOf(EmailValidationGroupGmail))
	assert.Equal(t, EmailValidationUnknownNotChecked, s.UnknownPolicyOf(EmailValidationGroupMicrosoft))
	assert.Equal(t, EmailValidationUnknownNotChecked, s.UnknownPolicyOf(EmailValidationGroupYahoo))

	assert.Equal(t, EmailValidationLanePort25, s.LaneOf(EmailValidationGroupGmail, "a@gmail.com"))
	assert.Equal(t, EmailValidationLanePort25, s.LaneOf(EmailValidationGroupMicrosoft, "a@hotmail.com"), "off means no lane question at all")
	assert.Equal(t, EmailValidationTestAddress, s.ControlAddressOf())
}

func TestEmailValidationGroupSettings_Stored(t *testing.T) {
	no := false
	s := &EmailValidationSettings{Groups: map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {Method: EmailValidationMethodBrowser, PacePerMinute: 3},
		EmailValidationGroupOther:     {Method: EmailValidationMethodSMTP, SafeProvesMailbox: &no, UnknownPolicy: EmailValidationUnknownNotChecked, PacePerMinute: 7},
		EmailValidationGroupYahoo:     {Method: EmailValidationMethodSMTP},
	}}
	assert.Equal(t, EmailValidationMethodBrowser, s.MethodOf(EmailValidationGroupMicrosoft))
	assert.Equal(t, EmailValidationLaneWeb, s.LaneOf(EmailValidationGroupMicrosoft, "a@hotmail.com"), "the browser check runs in the web lane")
	assert.Equal(t, 3, s.GroupPaceOf(EmailValidationGroupMicrosoft))
	assert.False(t, s.SafeProvesMailboxOf(EmailValidationGroupOther))
	assert.Equal(t, EmailValidationUnknownNotChecked, s.UnknownPolicyOf(EmailValidationGroupOther))
	assert.Equal(t, 7, s.GroupPaceOf(EmailValidationGroupOther))
	// A group that is always smtp ignores a stored off/browser method.
	assert.Equal(t, EmailValidationMethodSMTP, s.MethodOf(EmailValidationGroupGmail))

	// An unknown value is ignored, the default holds.
	weird := &EmailValidationSettings{Groups: map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {Method: "headless", UnknownPolicy: "hold"},
	}}
	assert.Equal(t, EmailValidationMethodOff, weird.MethodOf(EmailValidationGroupMicrosoft))
	assert.Equal(t, EmailValidationUnknownNotChecked, weird.UnknownPolicyOf(EmailValidationGroupMicrosoft))
}

func TestEmailValidationGroupSettings_Validation(t *testing.T) {
	good := func() *EmailValidationSettings {
		return &EmailValidationSettings{EndpointURL: "https://v.example.test", Enabled: true}
	}
	assert.NoError(t, good().Validate("k"))
	browser := true
	withGroups := func(groups map[string]*EmailValidationGroupSettings) *EmailValidationSettings {
		s := good()
		s.Groups = groups
		return s
	}
	assert.NoError(t, withGroups(map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {Method: EmailValidationMethodBrowser},
	}).Validate("k"))
	assert.Error(t, withGroups(map[string]*EmailValidationGroupSettings{
		"gmail": {Method: EmailValidationMethodOff},
	}).Validate("k"), "gmail is always smtp")
	assert.Error(t, withGroups(map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {Method: "headless"},
	}).Validate("k"))
	assert.Error(t, withGroups(map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {UnknownPolicy: "hold"},
	}).Validate("k"))
	assert.Error(t, withGroups(map[string]*EmailValidationGroupSettings{
		EmailValidationGroupMicrosoft: {PacePerMinute: -1},
	}).Validate("k"))
	_ = browser
}

// Yahoo ships off with a pace of 0. Switched on without a pace of its own it runs at the default: a
// pace of 0 with a method on would leave its addresses waiting for ever. Only Microsoft can be
// switched on at all now: Yahoo cannot be checked, for good (a stored smtp or browser of v55 reads
// as off everywhere).
func TestEmailValidationGroupSettings_AGroupSwitchedOnAlwaysHasAPace(t *testing.T) {
	for _, method := range []string{EmailValidationMethodSMTP, EmailValidationMethodBrowser} {
		s := &EmailValidationSettings{Groups: map[string]*EmailValidationGroupSettings{EmailValidationGroupMicrosoft: {Method: method}}}
		assert.Equal(t, EmailValidationDefaultGroupPacePerMinute, s.GroupPaceOf(EmailValidationGroupMicrosoft), "microsoft by %s", method)
	}
	off := &EmailValidationSettings{Groups: map[string]*EmailValidationGroupSettings{EmailValidationGroupYahoo: {Method: EmailValidationMethodOff}}}
	assert.Equal(t, 0, off.GroupPaceOf(EmailValidationGroupYahoo))
	// A method smtp or browser stored for Yahoo by v55 reads as off: its pace is 0 too.
	for _, method := range []string{EmailValidationMethodSMTP, EmailValidationMethodBrowser} {
		s := &EmailValidationSettings{Groups: map[string]*EmailValidationGroupSettings{EmailValidationGroupYahoo: {Method: method, PacePerMinute: 9}}}
		assert.Equal(t, EmailValidationMethodOff, s.MethodOf(EmailValidationGroupYahoo), "yahoo stored %s", method)
		assert.Equal(t, 0, s.GroupPaceOf(EmailValidationGroupYahoo), "yahoo stored %s", method)
		assert.Equal(t, EmailValidationLanePort25, s.LaneOf(EmailValidationGroupYahoo, "a@yahoo.com"), "yahoo stored %s", method)
	}
}

// A group may be asked less than once a minute: seconds_between_checks then decides its pace.
func TestEmailValidationGroupSettings_SecondsBetweenChecks(t *testing.T) {
	seconds := func(n int) *int { return &n }
	settings := func(n *int) *EmailValidationSettings {
		return &EmailValidationSettings{EndpointURL: "https://checker.test", Groups: map[string]*EmailValidationGroupSettings{
			EmailValidationGroupMicrosoft: {Method: EmailValidationMethodBrowser, PacePerMinute: 4, SecondsBetweenChecks: n}}}
	}
	s := settings(seconds(180))
	assert.Equal(t, 1, s.GroupPaceOf(EmailValidationGroupMicrosoft), "one check")
	assert.Equal(t, 3*time.Minute, s.GroupWindowOf(EmailValidationGroupMicrosoft), "in three minutes; the 4 a minute are ignored")
	assert.Equal(t, time.Minute, s.GroupWindowOf(EmailValidationGroupGmail))
	assert.Equal(t, 3*time.Minute, s.GroupWindows()[EmailValidationGroupMicrosoft])

	for _, none := range []*int{nil, seconds(0)} {
		s = settings(none)
		assert.Equal(t, 4, s.GroupPaceOf(EmailValidationGroupMicrosoft), "old settings keep their meaning")
		assert.Equal(t, time.Minute, s.GroupWindowOf(EmailValidationGroupMicrosoft))
	}
	off := settings(seconds(180))
	off.Groups[EmailValidationGroupMicrosoft].Method = EmailValidationMethodOff
	off.Groups[EmailValidationGroupYahoo] = &EmailValidationGroupSettings{SecondsBetweenChecks: seconds(180)}
	assert.Equal(t, 0, off.GroupPaceOf(EmailValidationGroupYahoo), "a slow pace does not switch a group on")

	for n, ok := range map[int]bool{0: true, 59: false, 60: true, 180: true, 3600: true, 3601: false, -1: false} {
		err := settings(seconds(n)).ValidateForUpdate()
		if ok {
			assert.NoError(t, err, "%d", n)
		} else {
			assert.ErrorContains(t, err, "must be between 60 and 3600", "%d", n)
		}
	}
}
