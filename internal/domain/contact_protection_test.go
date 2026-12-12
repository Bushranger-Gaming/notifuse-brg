package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func protecting(selfExcluded, marketing, disabled string) *Contact {
	text := func(v string) *NullableString {
		if v == "" {
			return nil
		}
		return &NullableString{String: v}
	}
	return &Contact{Email: "a@example.com", CustomString3: text(selfExcluded), CustomString4: text(marketing), CustomString5: text(disabled)}
}

func TestContactProtectionFieldsComeFromTheSendingRules(t *testing.T) {
	fields := func(r SendingRules) map[string][]string {
		out := map[string][]string{}
		for _, field := range r.ContactProtection() {
			out[field.Field] = field.Strict
		}
		return out
	}
	assert.Equal(t, map[string][]string{"custom_string_3": {"true"}, "custom_string_5": {"true"}, "custom_string_4": {"false"}}, fields(DefaultSendingRules()))
	assert.Len(t, fields(SendingRules{}), 3, "rules that were never saved protect the same three")

	own := DefaultSendingRules()
	own.CancelOnRelease = CancelOnReleaseRule{Checks: []CancelOnReleaseCheck{
		{Field: "custom_string_7", BlockIfEquals: []string{"excluded", "cooling off"}}, {Field: "custom_string_4", BlockIfEquals: []string{"true"}}}}
	assert.Equal(t, map[string][]string{"custom_string_7": {"excluded", "cooling off"}, "custom_string_4": {"true"}}, fields(own),
		"a workspace that names its own fields is protected on those; one it uses itself keeps its own meaning")
}

func TestContactProtectionSettlesSpellings(t *testing.T) {
	protection := DefaultSendingRules().ContactProtection()
	for _, spelling := range []string{"true", "TRUE", " True ", "1", "yes", "Y"} {
		contact := protecting(spelling, spelling, spelling)
		protection.Settle(contact)
		assert.Equal(t, protecting("true", "true", "true"), contact, "%q", spelling)
	}
	for _, spelling := range []string{"false", "FALSE", " 0", "No", "n"} {
		contact := protecting(spelling, spelling, spelling)
		protection.Settle(contact)
		assert.Equal(t, protecting("false", "false", "false"), contact, "%q", spelling)
	}
	contact := &Contact{CustomString3: &NullableString{String: "  "}, CustomString4: &NullableString{IsNull: true}, CustomString5: &NullableString{String: "maybe"}}
	protection.Settle(contact)
	assert.Nil(t, contact.CustomString3, "a blank is no value")
	assert.Equal(t, "maybe", contact.CustomString5.String, "a word nobody knows is left as it is")

	own := SendingRules{CancelOnRelease: CancelOnReleaseRule{Checks: []CancelOnReleaseCheck{{Field: "custom_string_7", BlockIfEquals: []string{"Excluded"}}, {Field: "custom_string_8", BlockIfEquals: []string{"true"}}}}}
	named := &Contact{CustomString7: &NullableString{String: " EXCLUDED"}}
	own.ContactProtection().Settle(named)
	assert.Equal(t, "Excluded", named.CustomString7.String)
}

func TestContactProtectionKeepsTheStrictRowOfAPerson(t *testing.T) {
	protection := DefaultSendingRules().ContactProtection()
	last := protecting("false", "true", "")
	protection.KeepStrict(protecting("true", "false", "true"), last)
	assert.Equal(t, protecting("true", "false", "true"), last)

	last = protecting("true", "false", "true")
	protection.KeepStrict(protecting("false", "true", "false"), last)
	assert.Equal(t, protecting("true", "false", "true"), last, "a loose row never loosens a later strict one")
	require.Equal(t, map[string]string{"custom_string_3": "true", "custom_string_4": "false", "custom_string_5": "true"}, protection.StrictValues(last))
	assert.Empty(t, protection.StrictValues(protecting("false", "true", "")))

	var none ContactProtection
	last = protecting("false", "", "")
	none.KeepStrict(protecting("true", "", ""), last)
	none.Settle(last)
	assert.Equal(t, protecting("false", "", ""), last, "the sync's own write is not touched")
}
