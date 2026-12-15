package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openAPIDescription walks a key path of the bundle and answers the description there.
func openAPIDescription(t *testing.T, spec map[string]interface{}, path ...string) string {
	t.Helper()
	node := interface{}(spec)
	for _, key := range path {
		m, ok := node.(map[string]interface{})
		require.True(t, ok, "openapi.json has %v", path)
		node, ok = m[key]
		require.True(t, ok, "openapi.json has %v (missing %s)", path, key)
	}
	text, ok := node.(map[string]interface{})["description"].(string)
	require.True(t, ok, "%v has a description", path)
	return text
}

// Round 3, point 4: every number a minute is said to be per checker server in openapi, and the status says it is the sum.
func TestOpenAPIEmailValidationNumbersAMinuteArePerCheckerServer(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	schemas := []string{"components", "schemas"}
	status := []string{"paths", "/api/emailValidation.status", "get", "responses", "200", "content", "application/json", "schema", "properties"}
	for name, path := range map[string][]string{
		"the first server's number":            append(append([]string{}, schemas...), "EmailValidationSettings", "properties", "mail_lane_per_minute"),
		"a server's number in the settings":    append(append([]string{}, schemas...), "EmailValidationSettings", "properties", "servers", "items", "properties", "checks_per_minute"),
		"the Microsoft mail server's checks":   append(append([]string{}, schemas...), "EmailValidationSettings", "properties", "microsoft_mail_server", "properties", "checks_per_minute"),
		"a provider's pace":                    append(append([]string{}, schemas...), "EmailValidationGroupSettings", "properties", "pace_per_minute"),
		"a server's number in the status":      append(append([]string{}, status...), "servers", "items", "properties", "checks_per_minute"),
		"the pace of a Microsoft way in a job": append(append([]string{}, schemas...), "EmailValidationJob", "properties", "eta", "properties", "microsoft_lanes", "additionalProperties", "properties", "pace_per_minute"),
	} {
		assert.Contains(t, openAPIDescription(t, spec, path...), "PER CHECKER SERVER", name)
	}
	pace := openAPIDescription(t, spec, append(append([]string{}, status...), "pace_per_minute")...)
	assert.Contains(t, pace, "SUM over the servers that are on", "the status says its number is the sum")
	assert.Contains(t, pace, "PER CHECKER SERVER")

	// What a save is refused with is said where the number is set, in the words the server uses.
	lane := openAPIDescription(t, spec, append(append([]string{}, schemas...), "EmailValidationSettings", "properties", "mail_lane_per_minute")...)
	assert.Contains(t, lane, EmailValidationPerServerLimitMessage)
	assert.Contains(t, lane, "1 to 16", "one server alone keeps what it meant before the list")
}

// The published shape has one name for each schema, the one of the trunk: no alias of an older run of the bundler is left, and every reference
// resolves.
func TestOpenAPIEmailValidationHasNoStaleAliasesAndEveryReferenceResolves(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	schemas := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})
	for _, alias := range []string{"Settings", "Job", "GroupSettings", "LaneStop", "LaneWindow", "SpecialAnswer", "HotmailAnswer", "Brakes", "Row", "StageResult", "JobAction"} {
		assert.NotContains(t, schemas, alias, "%s is an alias the trunk does not have", alias)
	}
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	text := string(raw)
	const prefix = `"#/components/schemas/`
	for rest := text; ; {
		at := strings.Index(rest, prefix)
		if at < 0 {
			break
		}
		rest = rest[at+len(prefix):]
		name := rest[:strings.Index(rest, `"`)]
		assert.Contains(t, schemas, name, "a reference to %s resolves", name)
	}
}

// Round 3, point 5: the request of Test connection has `new_server`, and says what it does not do.
func TestOpenAPIEmailValidationTestConnectionDocumentsNewServer(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	post := spec["paths"].(map[string]interface{})["/api/emailValidation.testConnection"].(map[string]interface{})["post"].(map[string]interface{})
	schema := post["requestBody"].(map[string]interface{})["content"].(map[string]interface{})["application/json"].(map[string]interface{})["schema"].(map[string]interface{})
	field, ok := schema["properties"].(map[string]interface{})["new_server"].(map[string]interface{})
	require.True(t, ok, "the request has new_server")
	assert.Equal(t, "boolean", field["type"])
	assert.Contains(t, field["description"], "never sends a stored token")
	assert.Contains(t, field["description"], "records nothing on any server's row")
	assert.Contains(t, post["description"], "NOT SAVED YET")
}

// Round 3, point 10: the settings of openapi say nothing about the stored shape of the server list: the API never answers other_servers,
// last_server_id, server_name or server_off, and a save that sends them is ignored in them.
func TestOpenAPIEmailValidationSettingsHaveNoStoredShapeKeys(t *testing.T) {
	spec := loadOpenAPIBundle(t)
	settings := spec["components"].(map[string]interface{})["schemas"].(map[string]interface{})["EmailValidationSettings"].(map[string]interface{})
	properties := settings["properties"].(map[string]interface{})
	for _, key := range []string{"server_name", "server_off", "other_servers", "last_server_id"} {
		assert.NotContains(t, properties, key, "%s is not a field of the API", key)
	}
	for _, key := range []string{"servers", "remove_servers"} {
		assert.Contains(t, properties, key)
	}
	assert.Contains(t, settings["description"], "ignored in them")
}
