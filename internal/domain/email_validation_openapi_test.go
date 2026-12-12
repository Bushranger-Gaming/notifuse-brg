package domain

import (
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
		{EmailValidationRowWaiting, "", ""},
		{EmailValidationRowRetry, "", ""},
	} {
		answered[EmailValidationOutcomeOf(c.state, c.result, c.reason)] = true
	}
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
