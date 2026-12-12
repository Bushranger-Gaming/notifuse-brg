package domain

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The outcome words of a row (the live feed and the job's rows) are published in openapi: they
// must be the words EmailValidationOutcomeOf answers, no other and none left out. Two people
// have been shown "skipped" by the contract while the server said "already in CRM" and
// "suppressed".
func TestOpenAPIEmailValidationOutcomeWordsMatchWhatIsAnswered(t *testing.T) {
	answered := map[string]bool{}
	for _, c := range []struct{ state, result, reason string }{
		{EmailValidationRowPassed, EmailValidationResultSafe, ""},
		{EmailValidationRowApproved, EmailValidationResultRisky, ""},
		{EmailValidationRowPassed, EmailValidationResultNotChecked, EmailValidationReasonNotChecked},
		{EmailValidationRowRejected, "", EmailValidationReasonInvalid},
		{EmailValidationRowSkipped, "", EmailValidationReasonAlreadyContact},
		{EmailValidationRowSkipped, "", EmailValidationReasonSuppressed},
		{EmailValidationRowCancelled, "", ""},
		// The word of a job of kind check (D22 a), asked below with its kind.
		{EmailValidationRowWaiting, "", ""},
		{EmailValidationRowRetry, "", ""},
	} {
		answered[EmailValidationOutcomeOf(c.state, c.result, c.reason)] = true
	}
	// A check adds nobody: its address of a provider we don't check is "not checked", an upload's
	// stays "added, not checked".
	answered[EmailValidationOutcomeOfKind(EmailValidationJobCheck, EmailValidationRowPassed, EmailValidationResultNotChecked, EmailValidationReasonNotChecked)] = true
	assert.Equal(t, "not checked", EmailValidationOutcomeOfKind(EmailValidationJobCheck, EmailValidationRowPassed, EmailValidationResultNotChecked, EmailValidationReasonNotChecked))
	assert.Equal(t, "added, not checked", EmailValidationOutcomeOfKind(EmailValidationJobUpload, EmailValidationRowPassed, EmailValidationResultNotChecked, EmailValidationReasonNotChecked))
	assert.Equal(t, "passed", EmailValidationOutcomeOfKind(EmailValidationJobCheck, EmailValidationRowPassed, EmailValidationResultSafe, ""))
	require.NotContains(t, answered, "skipped", "the server never answers the row state as the outcome")

	spec := loadOpenAPIBundle(t)
	node := interface{}(spec)
	for _, key := range []string{"components", "schemas", "EmailValidationRow", "properties", "outcome", "enum"} {
		next, ok := node.(map[string]interface{})[key]
		require.True(t, ok, "openapi.json has %s", key)
		node = next
	}
	var published []string
	for _, word := range node.([]interface{}) {
		published = append(published, word.(string))
	}
	var want []string
	for word := range answered {
		want = append(want, word)
	}
	sort.Strings(published)
	sort.Strings(want)
	assert.Equal(t, want, published, "openapi.json's outcome words")

	// The source the bundle is made from says the same.
	source, err := os.ReadFile("../../openapi/paths/email-validation.yaml")
	require.NoError(t, err)
	for _, line := range strings.Split(string(source), "\n") {
		if !strings.Contains(line, "outcome: {type: string, enum:") {
			continue
		}
		start := strings.Index(line, "enum: [") + len("enum: [")
		enum := line[start : start+strings.Index(line[start:], "]")]
		for _, word := range want {
			assert.Contains(t, enum, word, "the yaml's outcome words")
		}
		assert.NotContains(t, enum, "skipped", "the yaml's outcome words")
	}
}

// D22 (c) and (d): openapi says that `inserted` of a check includes its not_checked rows although
// nothing is inserted, and lists `skipped` among the states jobRows takes.
func TestOpenAPIEmailValidationSaysWhatInsertedHoldsAndWhichStatesJobRowsTakes(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	text := string(raw)
	assert.True(t, strings.Contains(text, "In a job of kind check nothing is inserted, yet `inserted` still counts its not_checked rows"), "openapi says what inserted holds for a check")

	paths := spec["paths"].(map[string]interface{})
	rows := paths["/api/emailValidation.jobRows"].(map[string]interface{})["get"].(map[string]interface{})
	var stateDescription string
	for _, p := range rows["parameters"].([]interface{}) {
		param := p.(map[string]interface{})
		if param["name"] == "state" {
			stateDescription, _ = param["description"].(string)
		}
	}
	assert.Contains(t, stateDescription, "skipped")
}
