package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Round 10, B: two addresses are the address of one server when the host and the port are the same, the way the list counts it.
func TestEmailValidationSameServerAddress(t *testing.T) {
	for name, c := range map[string]struct {
		a, b string
		same bool
	}{
		"the same":                              {"https://one.test", "https://one.test", true},
		"a trailing slash":                      {"https://one.test", "https://one.test/", true},
		"the scheme and the host in upper case": {"https://one.test", "HTTPS://ONE.Test", true},
		"the default port of https":             {"https://one.test", "https://one.test:443", true},
		"the default port of http":              {"http://one.test", "http://one.test:80/", true},
		"white space around it":                 {"https://one.test", "  https://one.test/ ", true},
		"a path is no other server":             {"https://one.test", "https://one.test/check", true},
		"another port":                          {"https://one.test", "https://one.test:8443", false},
		"the port of the other scheme":          {"https://one.test", "https://one.test:80", false},
		"another host":                          {"https://one.test", "https://two.test", false},
		"a subdomain":                           {"https://one.test", "https://a.one.test", false},
		"an address that is no address (typed)": {"https://one.test", "not an address", false},
		"an address that is no address (saved)": {"", "https://one.test", false},
		"two addresses that are no addresses":   {"", "", false},
		"no host":                               {"https://", "https://", false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.same, EmailValidationSameServerAddress(c.a, c.b))
			assert.Equal(t, c.same, EmailValidationSameServerAddress(c.b, c.a), "and the other way round")
		})
	}
}

// The error code of the refused test is documented where the others are.
func TestOpenAPIEmailValidationTestConnectionDocumentsTheSavedServerCode(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	post := spec["paths"].(map[string]interface{})["/api/emailValidation.testConnection"].(map[string]interface{})["post"].(map[string]interface{})
	ok := post["responses"].(map[string]interface{})["200"].(map[string]interface{})
	schema := ok["content"].(map[string]interface{})["application/json"].(map[string]interface{})["schema"].(map[string]interface{})
	code, found := schema["properties"].(map[string]interface{})["error_code"].(map[string]interface{})
	require.True(t, found, "the answer has error_code")
	assert.Contains(t, code["enum"], EmailValidationErrorServerSaved)
}
