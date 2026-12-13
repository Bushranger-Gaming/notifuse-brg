package domain

// The setting that moves Microsoft consumer mailboxes from the browser to Microsoft's own mail server
// (microsoft_mail_server): its shape, what a save refuses, what a stored value reads as, the lane every
// address goes to, and what a save that leaves it out keeps. Pure functions: no database.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msBrowserSettings(mail *EmailValidationMicrosoftMailServer) *EmailValidationSettings {
	return &EmailValidationSettings{
		EndpointURL: "https://validator.example.test", Enabled: true, MicrosoftMailServer: mail,
		Groups: map[string]*EmailValidationGroupSettings{EmailValidationGroupMicrosoft: {Method: EmailValidationMethodBrowser}},
	}
}

func TestMailServerSetting_MissingOrEmptyChangesNothing(t *testing.T) {
	for name, mail := range map[string]*EmailValidationMicrosoftMailServer{
		"missing":                               nil,
		"empty":                                 {},
		"only the text and the pace, no switch": {SpecialAnswerText: "belong to multiple regions", ChecksPerMinute: 4},
	} {
		s := msBrowserSettings(mail)
		for _, address := range []string{"a@hotmail.com", "a@outlook.com", "a@live.com", "a@hotmail.com.au", "a@msn.com"} {
			assert.Equal(t, EmailValidationLaneWeb, s.LaneOf(EmailValidationGroupMicrosoft, address), "%s: %s stays by the browser", name, address)
		}
		assert.False(t, s.MailServerInUse(), name)
		assert.Equal(t, []string{EmailValidationLaneWeb}, s.MicrosoftLanes(), name)
	}
}

func TestMailServerSetting_EachDomainFollowsItsOwnSwitch(t *testing.T) {
	hotmailOnly := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	assert.Equal(t, EmailValidationLaneMicrosoftMail, hotmailOnly.LaneOf(EmailValidationGroupMicrosoft, "a@hotmail.com"))
	assert.Equal(t, EmailValidationLaneMicrosoftMail, hotmailOnly.LaneOf(EmailValidationGroupMicrosoft, "A@HOTMAIL.COM"), "case does not matter")
	for _, other := range []string{"a@outlook.com", "a@live.com", "a@msn.com", "a@hotmail.com.au", "a@hotmail.co.uk", "a@outlook.com.au"} {
		assert.Equal(t, EmailValidationLaneWeb, hotmailOnly.LaneOf(EmailValidationGroupMicrosoft, other), "%s is not hotmail.com", other)
	}
	assert.ElementsMatch(t, []string{EmailValidationLaneMicrosoftMail, EmailValidationLaneWeb}, hotmailOnly.MicrosoftLanes())

	othersOnly := msBrowserSettings(&EmailValidationMicrosoftMailServer{Others: true, SpecialAnswerExists: true})
	assert.Equal(t, EmailValidationLaneWeb, othersOnly.LaneOf(EmailValidationGroupMicrosoft, "a@hotmail.com"))
	for _, other := range []string{"a@outlook.com", "a@live.com", "a@msn.com", "a@hotmail.com.au", "a@outlook.fr"} {
		assert.Equal(t, EmailValidationLaneMicrosoftMail, othersOnly.LaneOf(EmailValidationGroupMicrosoft, other), other)
	}

	both := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true})
	assert.Equal(t, []string{EmailValidationLaneMicrosoftMail}, both.MicrosoftLanes())
	assert.True(t, both.UsesPort25(EmailValidationGroupMicrosoft), "every Microsoft person is asked through the port-25 slot")
	assert.False(t, msBrowserSettings(nil).UsesPort25(EmailValidationGroupMicrosoft), "the browser lane is a slot of its own")

	// Only Microsoft has this choice; the provider group is never decided by the address's domain alone.
	assert.Equal(t, EmailValidationLanePort25, both.LaneOf(EmailValidationGroupGmail, "a@hotmail.com"))
	assert.Equal(t, EmailValidationLanePort25, both.LaneOf(EmailValidationGroupOther, "a@outlook.com"))
}

func TestMailServerSetting_NothingIsAskedEitherWayWhileMicrosoftIsOff(t *testing.T) {
	off := &EmailValidationSettings{EndpointURL: "https://v.test", Enabled: true,
		MicrosoftMailServer: &EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true}}
	assert.Equal(t, EmailValidationMethodOff, off.MethodOf(EmailValidationGroupMicrosoft), "Microsoft ships off")
	assert.False(t, off.MailServerFor("a@hotmail.com"))
	assert.False(t, off.MailServerInUse())
	assert.Equal(t, EmailValidationLanePort25, off.LaneOf(EmailValidationGroupMicrosoft, "a@hotmail.com"), "as today: the rows of an off group are added unchecked")
}

func TestMailServerSetting_OthersWithoutTheSpecialAnswerReadsAsOff(t *testing.T) {
	// A save refuses it (below); a value stored anyway reads as "others" off, never as mail server without
	// a way to read the answer people of those domains get.
	s := msBrowserSettings(&EmailValidationMicrosoftMailServer{Others: true})
	assert.Equal(t, EmailValidationLaneWeb, s.LaneOf(EmailValidationGroupMicrosoft, "a@outlook.com"))
	assert.False(t, s.MailServerInUse())
}

func TestMailServerSetting_ASaveRefusesWhatIsOutOfRangeAndNamesTheField(t *testing.T) {
	check := func(mail *EmailValidationMicrosoftMailServer) error {
		s := msBrowserSettings(mail)
		return s.ValidateForUpdate()
	}
	for _, bad := range []int{-1, 17, 100} {
		err := check(&EmailValidationMicrosoftMailServer{ChecksPerMinute: bad})
		require.Error(t, err, "%d a minute", bad)
		assert.Contains(t, err.Error(), "checks_per_minute")
	}
	for _, good := range []int{0, 1, 2, 3, 4} {
		assert.NoError(t, check(&EmailValidationMicrosoftMailServer{ChecksPerMinute: good}), "%d a minute", good)
	}

	short, long := strings.Repeat("a", 9), strings.Repeat("a", 201)
	for name, text := range map[string]string{"nine characters": short, "201 characters": long} {
		err := check(&EmailValidationMicrosoftMailServer{SpecialAnswerText: text})
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "special_answer_text", name)
	}
	for name, text := range map[string]string{"empty is the default": "", "only spaces is empty": "     ", "ten": strings.Repeat("a", 10), "200": strings.Repeat("a", 200)} {
		assert.NoError(t, check(&EmailValidationMicrosoftMailServer{SpecialAnswerText: text}), name)
	}
	assert.NoError(t, check(&EmailValidationMicrosoftMailServer{SpecialAnswerText: "ünïcode text — ten or more"}), "characters, not bytes")
	assert.Error(t, check(&EmailValidationMicrosoftMailServer{SpecialAnswerText: strings.Repeat("é", 9)}), "nine characters of two bytes each are still nine")

	// The pairing of others and special_answer_exists is judged by the whole Validate (on the
	// values after a save's unnamed fields are kept), not by the raw request's ValidateForUpdate.
	full := func(mail *EmailValidationMicrosoftMailServer) error {
		return msBrowserSettings(mail).Validate("")
	}
	err := full(&EmailValidationMicrosoftMailServer{Others: true})
	require.Error(t, err)
	assert.Equal(t, "Reading Microsoft's special answer has to be on for this", err.Error())
	assert.NoError(t, full(&EmailValidationMicrosoftMailServer{Others: true, SpecialAnswerExists: true}))
	assert.NoError(t, full(&EmailValidationMicrosoftMailServer{Hotmail: true}), "hotmail needs no special answer")
}

func TestMailServerSetting_AnOutOfRangeValueThatIsStoredReadsAsTheDefaultNeverAsNoLimit(t *testing.T) {
	for _, stored := range []int{0, -1, -50, 17, 60, 1000} {
		m := &EmailValidationMicrosoftMailServer{ChecksPerMinute: stored}
		assert.Equal(t, 2, m.ChecksPerMinuteOf(), "%d reads as the default", stored)
		assert.Equal(t, 2, msBrowserSettings(m).MailPaceOf())
	}
	for pace := 1; pace <= 4; pace++ {
		assert.Equal(t, pace, (&EmailValidationMicrosoftMailServer{ChecksPerMinute: pace}).ChecksPerMinuteOf())
	}
	var none *EmailValidationMicrosoftMailServer
	assert.Equal(t, 2, none.ChecksPerMinuteOf())
	assert.Equal(t, 2, (*EmailValidationSettings)(nil).MailPaceOf())

	assert.Equal(t, "belong to multiple regions", (&EmailValidationMicrosoftMailServer{}).SpecialAnswerTextOf())
	assert.Equal(t, "belong to multiple regions", (&EmailValidationMicrosoftMailServer{SpecialAnswerText: "short"}).SpecialAnswerTextOf(), "stored too short")
	assert.Equal(t, "belong to multiple regions", (&EmailValidationMicrosoftMailServer{SpecialAnswerText: strings.Repeat("x", 201)}).SpecialAnswerTextOf(), "stored too long")
	assert.Equal(t, "a text of my own", (&EmailValidationMicrosoftMailServer{SpecialAnswerText: "  a text of my own "}).SpecialAnswerTextOf())
	assert.Equal(t, "belong to multiple regions", (*EmailValidationSettings)(nil).SpecialAnswerText())
}

// The pace the mail-server way really runs at is its own checks_per_minute never above the port-25 slot's
// mail_lane_per_minute, whose starts it shares: the smaller of the two.
func TestMailServerSetting_TheWayNeverGoesFasterThanTheSlotItShares(t *testing.T) {
	assert.Equal(t, 2, msBrowserSettings(nil).MailSlotPaceOf(), "2 asked, the slot's 4 allowed")
	assert.Equal(t, 4, msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: 4}).MailSlotPaceOf())
	lane1 := msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: 4})
	lane1.MailLanePerMinute = 1
	assert.Equal(t, 1, lane1.MailSlotPaceOf())
	lane2 := msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: 2})
	lane2.MailLanePerMinute = 2
	assert.Equal(t, 2, lane2.MailSlotPaceOf())
	stored := msBrowserSettings(&EmailValidationMicrosoftMailServer{ChecksPerMinute: 1})
	stored.MailLanePerMinute = 17 // out of range, stored anyway: reads as 4, so the way's own 1 decides
	assert.Equal(t, 1, stored.MailSlotPaceOf())
	assert.Equal(t, 2, (*EmailValidationSettings)(nil).MailSlotPaceOf())
}

func TestMailServerSetting_TheJSONShapeIsTheOneTheConsoleIsBuiltOn(t *testing.T) {
	raw := `{"hotmail":true,"others":true,"special_answer_exists":true,"special_answer_text":"belong to multiple regions","checks_per_minute":3}`
	var got EmailValidationMicrosoftMailServer
	require.NoError(t, json.Unmarshal([]byte(raw), &got))
	got.fromJSON = mailServerJSONPresence{} // the shape only: the presence notes are not part of it
	assert.Equal(t, EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true, SpecialAnswerText: "belong to multiple regions", ChecksPerMinute: 3}, got)

	out, err := json.Marshal(EmailValidationSettings{EndpointURL: "https://v.test", MicrosoftMailServer: &got})
	require.NoError(t, err)
	var back map[string]any
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, map[string]any{"hotmail": true, "others": true, "special_answer_exists": true, "special_answer_text": "belong to multiple regions", "checks_per_minute": float64(3)},
		back["microsoft_mail_server"])

	out, err = json.Marshal(EmailValidationSettings{EndpointURL: "https://v.test"})
	require.NoError(t, err)
	assert.NotContains(t, string(out), "microsoft_mail_server", "left out, as before")
}

func TestMailServerSetting_ASaveThatLeavesTheObjectOutKeepsTheStoredOne(t *testing.T) {
	stored := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true, SpecialAnswerText: "a text of my own", ChecksPerMinute: 3})
	save := msBrowserSettings(nil)
	save.KeepUnnamedFrom(stored)
	require.NotNil(t, save.MicrosoftMailServer)
	assert.Equal(t, *stored.MicrosoftMailServer, *save.MicrosoftMailServer)
	assert.NotSame(t, stored.MicrosoftMailServer, save.MicrosoftMailServer, "a copy, not the stored object")
	assert.NoError(t, save.ValidateForUpdate())

	// A value a struct built in Go names is what is stored, "off" included: it names everything (a JSON
	// empty object leaves the switches out and keeps the stored ones; see the switch tests). The pace it
	// leaves out is the stored one, like every other number (checks_per_minute no longer falls back to 2
	// when the object is named without it).
	named := msBrowserSettings(&EmailValidationMicrosoftMailServer{})
	named.KeepUnnamedFrom(stored)
	assert.Equal(t, EmailValidationMicrosoftMailServer{ChecksPerMinute: 3}, *named.MicrosoftMailServer)

	// A value stored out of range does not make a save that does not name it fail: it is kept as it reads.
	bad := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, ChecksPerMinute: 99, SpecialAnswerText: "x"})
	save = msBrowserSettings(nil)
	save.KeepUnnamedFrom(bad)
	assert.NoError(t, save.ValidateForUpdate())
	assert.Equal(t, 2, save.MicrosoftMailServer.ChecksPerMinute)
	assert.Equal(t, EmailValidationDefaultSpecialAnswerText, save.MicrosoftMailServer.SpecialAnswerText, "a stored text that is too short reads as the default")
	assert.False(t, save.MicrosoftMailServer.Others, "others without the special answer reads as off")
	assert.True(t, save.MicrosoftMailServer.Hotmail)

	// Nothing stored, nothing named: still nothing.
	none := msBrowserSettings(nil)
	none.KeepUnnamedFrom(msBrowserSettings(nil))
	assert.Nil(t, none.MicrosoftMailServer)
}

func TestMailServerSetting_TheSwitchOffAndOnIsStampedByTheServer(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	off := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	on := func() *EmailValidationSettings {
		return msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true})
	}

	// off to on stamps the save's time; what the request carried is ignored.
	save := on()
	lie := t0.AddDate(0, 0, -30)
	save.MicrosoftMailServer.SpecialAnswerOnSince = &lie
	save.NoteSpecialAnswerSwitch(off, t0)
	require.NotNil(t, save.SpecialAnswerOnSince())
	assert.True(t, save.SpecialAnswerOnSince().Equal(t0))

	// on to on keeps the stored stamp, whatever the request says.
	again := on()
	again.MicrosoftMailServer.SpecialAnswerOnSince = &t1
	again.NoteSpecialAnswerSwitch(save, t1)
	assert.True(t, again.SpecialAnswerOnSince().Equal(t0))

	// on to off has none, and off to on again is a new stamp.
	offAgain := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	offAgain.NoteSpecialAnswerSwitch(again, t1)
	assert.Nil(t, offAgain.SpecialAnswerOnSince())
	onAgain := on()
	onAgain.NoteSpecialAnswerSwitch(offAgain, t1.Add(time.Hour))
	assert.True(t, onAgain.SpecialAnswerOnSince().Equal(t1.Add(time.Hour)))

	// A new integration that has the switch on: stamped; no settings at all: nothing to do.
	fresh := on()
	fresh.NoteSpecialAnswerSwitch(nil, t0)
	assert.True(t, fresh.SpecialAnswerOnSince().Equal(t0))
	msBrowserSettings(nil).NoteSpecialAnswerSwitch(nil, t0)
	(*EmailValidationSettings)(nil).NoteSpecialAnswerSwitch(nil, t0)
}

func TestMailServerSetting_ADistrustOlderThanTheSwitchIsOver(t *testing.T) {
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	distrusted := EmailValidationMailControl{State: EmailValidationControlDistrusted, Since: &t0}
	settings := msBrowserSettings(&EmailValidationMicrosoftMailServer{Others: true, SpecialAnswerExists: true})
	assert.True(t, distrusted.Distrusted(settings), "never switched since")
	later := t0.Add(time.Minute)
	settings.MicrosoftMailServer.SpecialAnswerOnSince = &later
	assert.False(t, distrusted.Distrusted(settings), "switched off and on after the distrust")
	earlier := t0.Add(-time.Minute)
	settings.MicrosoftMailServer.SpecialAnswerOnSince = &earlier
	assert.True(t, distrusted.Distrusted(settings), "switched on before the distrust: still distrusted")
	assert.False(t, EmailValidationMailControl{State: EmailValidationControlGood, Since: &t0}.Distrusted(settings))
	// A state stored under the name of the removed "safe" distrust reads as not good: neither distrusted nor fresh.
	stored := EmailValidationMailControl{State: "distrusted_safe", Since: &t0, At: &t0}
	one := 1
	stored.ChecksSince = &one
	assert.False(t, stored.Distrusted(settings))
	assert.False(t, stored.Fresh(settings, t0))
	assert.Equal(t, 3, EmailValidationHotmailAcceptedInARow, "three made-up addresses at hotmail.com in a row that were taken stop the lane")

	n := 49
	asked := t0
	fresh := EmailValidationMailControl{State: EmailValidationControlGood, ChecksSince: &n, At: &asked}
	assert.True(t, fresh.Fresh(nil, t0))
	assert.True(t, fresh.Fresh(nil, t0.Add(EmailValidationMailControlMaxAge-time.Minute)))
	assert.False(t, fresh.Fresh(nil, t0.Add(EmailValidationMailControlMaxAge)), "after 12 hours it is asked again, whatever the number of checks")
	assert.False(t, fresh.Fresh(nil, t0.Add(13*time.Hour)))
	n = 50
	assert.False(t, fresh.Fresh(nil, t0), "after 50 checks it is asked again")
	assert.False(t, EmailValidationMailControl{State: EmailValidationControlGood, At: &asked}.Fresh(nil, t0), "a rest, a pause or a restart by hand made it stale")
	assert.False(t, EmailValidationMailControl{State: EmailValidationControlDistrusted, ChecksSince: &n, At: &asked}.Fresh(nil, t0))
	n = 3
	assert.False(t, EmailValidationMailControl{State: EmailValidationControlGood, ChecksSince: &n}.Fresh(nil, t0), "a control with no time is not fresh")
}
