package domain_test

import (
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
)

// The record of changes keeps a secret out of a row by the name of its field (docs/setting-changes.md), in the database, where no Go list is
// known. This test is what keeps the rule and the code together: it walks every struct of the workspace's settings and of every integration and
// provider, and requires that each field the code encrypts at a save, and the plain field it is the encrypted copy of, is caught by the rule.
// A provider added tomorrow with a secret the rule would miss fails here, and the message says what to do: add the name to
// schema.SettingChangeSecretNames and write the function again in a migration.

var settingChangeSecretRule = regexp.MustCompile("(?i)(" + schema.SettingChangeSecretNames + ")")

type secretField struct {
	path      string
	encrypted string
	plain     string
}

// secretFields walks t as EncryptedFieldPaths does, and names for each field the code encrypts the JSON name of the encrypted copy and of the
// plain field beside it, when there is one.
func secretFields(t reflect.Type, path []string, visiting map[reflect.Type]bool) []secretField {
	switch t.Kind() {
	case reflect.Pointer:
		return secretFields(t.Elem(), path, visiting)
	case reflect.Slice, reflect.Array:
		return secretFields(t.Elem(), append(append([]string{}, path...), "[]"), visiting)
	case reflect.Struct:
	default:
		return nil
	}
	if visiting[t] {
		return nil
	}
	visiting[t] = true
	defer delete(visiting, t)

	jsonName := func(f reflect.StructField) string {
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name == "" {
			name = f.Name
		}
		return name
	}
	var found []secretField
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() || strings.Split(field.Tag.Get("json"), ",")[0] == "-" {
			continue
		}
		if field.Anonymous && strings.Split(field.Tag.Get("json"), ",")[0] == "" {
			found = append(found, secretFields(field.Type, path, visiting)...)
			continue
		}
		here := append(append([]string{}, path...), jsonName(field))
		if strings.HasPrefix(field.Name, "Encrypted") && field.Type.Kind() == reflect.String {
			secret := secretField{path: strings.Join(here, "."), encrypted: jsonName(field)}
			if twin, ok := t.FieldByName(strings.TrimPrefix(field.Name, "Encrypted")); ok {
				secret.plain = jsonName(twin)
			}
			found = append(found, secret)
			continue
		}
		found = append(found, secretFields(field.Type, here, visiting)...)
	}
	return found
}

// addTheName is what a failure of the test asks for. The rule is written into the database's function by the migration that makes it, and
// nothing writes it again at a start: a name added to the list reaches a database that is already at the version only through a migration.
const addTheName = "add the name to SettingChangeSecretNames in internal/database/schema/setting_changes.go, and write the function setting_changes_hidden_key again in a migration (a new major version)"

func TestSettingChange_EveryEncryptedFieldIsCaughtByTheNameRule(t *testing.T) {
	var found []secretField
	found = append(found, secretFields(reflect.TypeOf(domain.WorkspaceSettings{}), nil, map[reflect.Type]bool{})...)
	found = append(found, secretFields(reflect.TypeOf(domain.Integrations{}), nil, map[reflect.Type]bool{})...)
	require.NotEmpty(t, found, "the walk finds the credentials of the providers")

	for _, secret := range found {
		assert.Regexp(t, settingChangeSecretRule, secret.encrypted, "%s: the encrypted copy is not caught by the rule: "+addTheName, secret.path)
		if secret.plain == "-" {
			continue // the plain field is never written to the database
		}
		if secret.plain == "" {
			t.Errorf("%s has no plain field beside it: the walk cannot tell what it is the copy of", secret.path)
			continue
		}
		assert.Regexp(t, settingChangeSecretRule, secret.plain, "%s: the plain field %q is not caught by the rule: "+addTheName, secret.path, secret.plain)
	}

	// The walk looks at as much as the one place that lists the encrypted fields of the workspace does.
	settingsPaths, integrationPaths := domain.EncryptedFieldPaths()
	want := append(append([]string{}, settingsPaths...), integrationPaths...)
	var got []string
	for _, secret := range found {
		got = append(got, secret.path)
	}
	sort.Strings(want)
	sort.Strings(got)
	assert.Equal(t, want, got)
}
