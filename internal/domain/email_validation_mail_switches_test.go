package domain

// The switches a JSON save may leave out (microsoft_mail_server's hotmail, others and
// special_answer_exists, its special_answer_text, and the settings' own enabled): left out (or
// null) keeps the stored value, false and "" are values that are saved as sent, and a struct
// built in Go names everything. Pure functions: no database.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decodeSettings reads a settings block the way a request's body does.
func decodeSettings(t *testing.T, body string) *EmailValidationSettings {
	t.Helper()
	var s EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(body), &s))
	return &s
}

// decodeMail reads the mail-server object the way a request's body does.
func decodeMail(t *testing.T, object string) *EmailValidationMicrosoftMailServer {
	t.Helper()
	var m EmailValidationMicrosoftMailServer
	require.NoError(t, json.Unmarshal([]byte(object), &m))
	return &m
}

// One switch at a time: left out and null keep what is stored, whatever it is; false and true
// are values and are saved as sent; with nothing stored, left out is false, as it always was.
func TestMailSwitches_LeftOutKeepsTheStoredSwitchAndFalseIsAValue(t *testing.T) {
	read := map[string]func(*EmailValidationMicrosoftMailServer) bool{
		"hotmail":               func(m *EmailValidationMicrosoftMailServer) bool { return m.Hotmail },
		"others":                func(m *EmailValidationMicrosoftMailServer) bool { return m.Others },
		"special_answer_exists": func(m *EmailValidationMicrosoftMailServer) bool { return m.SpecialAnswerExists },
	}
	for field := range read {
		// "others" stored on needs the special answer stored on with it, or the stored row is not one
		// a save could have made.
		storedOn := &EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true}
		storedOff := &EmailValidationMicrosoftMailServer{}
		for _, c := range []struct {
			name   string
			object string
			stored *EmailValidationMicrosoftMailServer
			want   bool
		}{
			{"left out, stored on", `{}`, storedOn, true},
			{"left out, stored off", `{}`, storedOff, false},
			{"null, stored on", `{"` + field + `":null}`, storedOn, true},
			{"null, stored off", `{"` + field + `":null}`, storedOff, false},
			{"false, stored on", `{"` + field + `":false}`, storedOn, false},
			{"false, stored off", `{"` + field + `":false}`, storedOff, false},
			{"true, stored on", `{"` + field + `":true}`, storedOn, true},
			{"true, stored off", `{"` + field + `":true}`, storedOff, true},
			{"left out, nothing stored", `{}`, nil, false},
		} {
			save := msBrowserSettings(decodeMail(t, c.object))
			save.KeepUnnamedFrom(msBrowserSettings(c.stored))
			require.NotNil(t, save.MicrosoftMailServer, "%s: %s", field, c.name)
			assert.Equal(t, c.want, read[field](save.MicrosoftMailServer), "%s: %s", field, c.name)
		}
	}
	// The accessor the handler tests look through: false only for a body that left the field out.
	assert.False(t, decodeMail(t, `{}`).HotmailSpecified(), "left out")
	assert.False(t, decodeMail(t, `{"hotmail":null}`).HotmailSpecified(), "null is left out")
	assert.True(t, decodeMail(t, `{"hotmail":false}`).HotmailSpecified(), "false is named")
	assert.True(t, decodeMail(t, `{"hotmail":true}`).HotmailSpecified(), "true is named")
	assert.True(t, (&EmailValidationMicrosoftMailServer{}).HotmailSpecified(), "a struct built in Go names everything")
	assert.True(t, (*EmailValidationMicrosoftMailServer)(nil).HotmailSpecified())
}

// The words of the special answer: left out and null keep the stored text, "" is the standard
// text, and a text sent is the text stored.
func TestMailSwitches_TheTextLeftOutKeepsTheStoredWords(t *testing.T) {
	stored := &EmailValidationMicrosoftMailServer{Hotmail: true, SpecialAnswerExists: true, SpecialAnswerText: "a text of my own"}
	for _, c := range []struct {
		name   string
		object string
		want   string
	}{
		{"left out", `{}`, "a text of my own"},
		{"null", `{"special_answer_text":null}`, "a text of my own"},
		{"empty is the standard text", `{"special_answer_text":""}`, ""},
		{"a text of its own", `{"special_answer_text":"other words of my own"}`, "other words of my own"},
	} {
		save := msBrowserSettings(decodeMail(t, c.object))
		save.KeepUnnamedFrom(msBrowserSettings(stored))
		require.NotNil(t, save.MicrosoftMailServer, c.name)
		assert.Equal(t, c.want, save.MicrosoftMailServer.SpecialAnswerText, c.name)
	}
	// With nothing stored, left out is the empty text, as it always was.
	save := msBrowserSettings(decodeMail(t, `{}`))
	save.KeepUnnamedFrom(msBrowserSettings(nil))
	assert.Equal(t, "", save.MicrosoftMailServer.SpecialAnswerText)

	assert.False(t, decodeMail(t, `{}`).SpecialAnswerTextSpecified(), "left out")
	assert.False(t, decodeMail(t, `{"special_answer_text":null}`).SpecialAnswerTextSpecified(), "null is left out")
	assert.True(t, decodeMail(t, `{"special_answer_text":""}`).SpecialAnswerTextSpecified(), "empty is named")
}

// The settings' own on/off switch: left out (or null) keeps the stored one on an update; with
// nothing stored it is off, as it always was, and on a create no keeping runs at all.
func TestSettingsSwitch_EnabledLeftOutKeepsTheStoredOneOnAnUpdate(t *testing.T) {
	storedOn := &EmailValidationSettings{EndpointURL: "https://v.test", Enabled: true}
	storedOff := &EmailValidationSettings{EndpointURL: "https://v.test"}
	for _, c := range []struct {
		name   string
		body   string
		stored *EmailValidationSettings
		want   bool
	}{
		{"left out, stored on", `{"endpoint_url":"https://v.test"}`, storedOn, true},
		{"left out, stored off", `{"endpoint_url":"https://v.test"}`, storedOff, false},
		{"null, stored on", `{"endpoint_url":"https://v.test","enabled":null}`, storedOn, true},
		{"null, stored off", `{"endpoint_url":"https://v.test","enabled":null}`, storedOff, false},
		{"false, stored on", `{"endpoint_url":"https://v.test","enabled":false}`, storedOn, false},
		{"true, stored off", `{"endpoint_url":"https://v.test","enabled":true}`, storedOff, true},
		{"left out, nothing stored", `{"endpoint_url":"https://v.test"}`, nil, false},
	} {
		save := decodeSettings(t, c.body)
		save.KeepUnnamedFrom(c.stored)
		assert.Equal(t, c.want, save.Enabled, c.name)
	}

	assert.False(t, decodeSettings(t, `{}`).EnabledSpecified(), "left out")
	assert.False(t, decodeSettings(t, `{"enabled":null}`).EnabledSpecified(), "null is left out")
	assert.True(t, decodeSettings(t, `{"enabled":false}`).EnabledSpecified(), "false is named")
	assert.True(t, (&EmailValidationSettings{}).EnabledSpecified(), "a struct built in Go names everything")
}

// A struct built in Go has named everything, whatever its fields say: a caller that switches
// hotmail or the probe off on purpose is not turned around by a stored value.
func TestMailSwitches_AStructBuiltInGoNamesEverything(t *testing.T) {
	stored := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true, SpecialAnswerText: "a text of my own"})
	save := msBrowserSettings(&EmailValidationMicrosoftMailServer{})
	save.KeepUnnamedFrom(stored)
	assert.False(t, save.MicrosoftMailServer.Hotmail, "Hotmail: false means false")
	assert.False(t, save.MicrosoftMailServer.Others)
	assert.False(t, save.MicrosoftMailServer.SpecialAnswerExists)
	assert.Equal(t, "", save.MicrosoftMailServer.SpecialAnswerText)
	assert.NoError(t, save.ValidateForUpdate())

	enabled := &EmailValidationSettings{EndpointURL: "https://v.test", Enabled: false}
	enabled.KeepUnnamedFrom(&EmailValidationSettings{EndpointURL: "https://v.test", Enabled: true})
	assert.False(t, enabled.Enabled, "Enabled: false means false")
}

// The pairing of others and special_answer_exists is judged on the values after the keeping: a
// save that names either one while the other is stored (and left out) meets the stored one, and
// the whole Validate refuses the impossible pair with the sentence there is. The raw request's
// own check (ValidateForUpdate, which the handler runs before any keeping) does not judge it,
// or a save that names others while the stored special answer is on would be refused for nothing.
func TestMailSwitches_OthersIsJudgedOnTheValuesAfterTheKeeping(t *testing.T) {
	both := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true})

	// A save that sends only special_answer_exists false, others stored on: refused.
	save := msBrowserSettings(decodeMail(t, `{"special_answer_exists":false}`))
	save.KeepUnnamedFrom(both)
	require.NoError(t, save.ValidateForUpdate(), "the raw request names nothing impossible")
	err := save.Validate("")
	require.Error(t, err, "after the keeping others is on and the special answer is not")
	assert.Equal(t, EmailValidationOthersNeedSpecialMessage, err.Error())

	// A save that names others while the special answer is stored on (and left out): good.
	save = msBrowserSettings(decodeMail(t, `{"others":true}`))
	save.KeepUnnamedFrom(both)
	require.NoError(t, save.ValidateForUpdate())
	assert.NoError(t, save.Validate(""))

	// A save that names others with nothing stored to read the special answer from: refused.
	save = msBrowserSettings(decodeMail(t, `{"others":true}`))
	save.KeepUnnamedFrom(msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true}))
	require.NoError(t, save.ValidateForUpdate())
	err = save.Validate("")
	require.Error(t, err)
	assert.Equal(t, EmailValidationOthersNeedSpecialMessage, err.Error())
}

// ValidateMerged is the whole judgement of the settings a save has already merged with what is
// stored, without the passphrase: the pairing ValidateForUpdate leaves to the keeping, never the
// secret, which the stored one is only put back into afterwards.
func TestMailSwitches_ValidateMergedJudgesThePairingAndNotTheSecret(t *testing.T) {
	both := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, Others: true, SpecialAnswerExists: true})

	// A save that sends only special_answer_exists false, others stored on: refused with the sentence.
	save := msBrowserSettings(decodeMail(t, `{"special_answer_exists":false}`))
	save.KeepUnnamedFrom(both)
	require.NoError(t, save.ValidateForUpdate(), "the raw request names nothing impossible")
	err := save.ValidateMerged()
	require.Error(t, err, "after the keeping others is on and the special answer is not")
	assert.Equal(t, EmailValidationOthersNeedSpecialMessage, err.Error())

	// The secret is not judged: an access client id with a blank secret waits for the stored one.
	withID := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	withID.AccessClientID = "abc.access"
	assert.NoError(t, withID.ValidateMerged())

	// A rest the keeping has made longer than the longest is refused naming the field.
	save = msBrowserSettings(decodeMail(t, `{"first_rest_hours":36}`))
	save.KeepUnnamedFrom(msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, FirstRestHours: 12, LongestRestHours: 24}))
	err = save.ValidateMerged()
	require.Error(t, err, "the longest rest is stored as 24 and the save names 36 for the first")
	assert.Contains(t, err.Error(), "microsoft_mail_server.longest_rest_hours")
}

// A stored row read and written again loses nothing and gains nothing: the presence notes the
// decode keeps are never written, and no switch or text is turned into its default or back.
func TestMailSwitches_AStoredRowReadAndWrittenAgainLosesNothingAndGainsNothing(t *testing.T) {
	raw := `{"provider":"reacher","endpoint_url":"https://v.test","enabled":true,"pace_per_minute":3,"daily_cap":100,` +
		`"unknown_retry_minutes":60,"typo_suggestions":false,"disposable_check":true,"probe_ip":"203.0.113.7",` +
		`"control_address":"qa@example.test","web_stop_max":7,"web_stop_outlook_max":20,` +
		`"groups":{"microsoft":{"method":"browser","pace_per_minute":3,"unknown_policy":"not_checked"}},` +
		`"microsoft_mail_server":{"hotmail":true,"others":true,"special_answer_exists":true,` +
		`"special_answer_text":"a text of my own","checks_per_minute":3,"first_rest_hours":2,"longest_rest_hours":6,` +
		`"second_try_hours":3,"ask_again_hours":24,"refusals_in_a_row":4,"control_every":10,"unconfirmed":"add_unchecked"}}`
	var stored EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(raw), &stored))
	out, err := json.Marshal(stored)
	require.NoError(t, err)
	var before, after map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &before))
	require.NoError(t, json.Unmarshal(out, &after))
	for key, want := range before {
		assert.Equal(t, want, after[key], "%s survives a read and a write", key)
	}
	for key := range after {
		assert.Contains(t, before, key, "%s was not there before", key)
	}

	// And the written row reads and writes back as itself, switches included.
	var again EmailValidationSettings
	require.NoError(t, json.Unmarshal(out, &again))
	onceMore, err := json.Marshal(again)
	require.NoError(t, err)
	assert.JSONEq(t, string(out), string(onceMore))
	assert.True(t, again.Enabled)
	assert.True(t, again.MicrosoftMailServer.Hotmail)
	assert.Equal(t, "a text of my own", again.MicrosoftMailServer.SpecialAnswerText)
}

// The words about leaving a switch out say what holds, in the openapi (yaml and json, each
// field's own description) and the console's types: none says only what false does.
func TestMailSwitches_TheWordsAboutLeavingOneOutSayWhatHolds(t *testing.T) {
	for _, file := range []string{"../../openapi.json", "../../openapi/paths/email-validation.yaml", "../../console/src/services/api/workspace.ts"} {
		raw, err := os.ReadFile(file)
		require.NoError(t, err, file)
		text := string(raw)
		assert.Contains(t, text, "keeps the stored switch; `false` switches it off", file)
		assert.Contains(t, text, "keeps the stored text; empty is the standard text", file)
		assert.Contains(t, text, "the stored switch on an update", file)
	}
	for _, file := range []string{"../../openapi.json", "../../openapi/paths/email-validation.yaml"} {
		raw, err := os.ReadFile(file)
		require.NoError(t, err, file)
		assert.Contains(t, string(raw), "`null` counts as left out", file)
	}

	// openapi.json says it of each field itself, not only somewhere in the file.
	raw, err := os.ReadFile("../../openapi.json")
	require.NoError(t, err)
	var doc struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	type schemaOf struct {
		Description string              `json:"description"`
		Properties  map[string]schemaOf `json:"properties"`
	}
	var settings struct {
		Properties map[string]schemaOf `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(doc.Components.Schemas["EmailValidationSettings"], &settings), "openapi.json has no EmailValidationSettings")
	for _, field := range []string{"hotmail", "others", "special_answer_exists", "special_answer_text"} {
		schema, named := settings.Properties["microsoft_mail_server"].Properties[field]
		require.True(t, named, "openapi.json has no %s", field)
		assert.Contains(t, schema.Description, "A save that leaves it out, or sends `null`, keeps the stored",
			"openapi.json: the description of %s says what leaving it out does", field)
	}
	assert.Contains(t, settings.Properties["enabled"].Description, "keeps the stored switch on an update",
		"openapi.json: the description of enabled says what leaving it out does")
	assert.False(t, strings.Contains(settings.Properties["microsoft_mail_server"].Properties["hotmail"].Description, "0 or missing"),
		"none of the switches is a number")
}
