package database

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The scoped reading of the fourth round (docs/setting-changes.md): the end of a slowdown is read as Go reads it, the rules of a workspace that
// never saved any are compared last, and the two text rules that were still too wide or too narrow.

// G1. PostgreSQL reads hour 24 as the next midnight and a second 60 as the next minute, and Go refuses both, so a workspace row that held one
// would not load at all: the end of a slowdown has the ranges Go has.
func TestSettingChanges_ASlowdownEndGoRefusesIsRefusedAndTheWholeRowLoads(t *testing.T) {
	system := settingChangeSystemDB(t)
	tomorrow := time.Now().UTC().Add(36 * time.Hour).Format("2006-01-02")
	hour24 := tomorrow + "T24:00:00Z"
	second60 := tomorrow + "T23:59:60Z"

	// the premise: Go refuses these, PostgreSQL does not
	for _, until := range []string{hour24, second60} {
		_, err := time.Parse(time.RFC3339, until)
		require.Error(t, err, "Go refuses %s", until)
		var at time.Time
		require.NoError(t, system.QueryRow(`SELECT $1::timestamptz`, until).Scan(&at), "PostgreSQL reads %s", until)
	}

	set := func(until string) string {
		return `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[{"group":"gmail","factor":0.5,"until":"` + until + `","reason":"x"}]') WHERE id = 'wsA'`
	}
	load := func() (*domain.Workspace, error) {
		return domain.ScanWorkspace(system.QueryRow(`SELECT id, name, settings, integrations, created_at, updated_at FROM workspaces WHERE id = 'wsA'`))
	}
	for _, who := range stopWhos {
		workspaceWith(t, system, `{}`, `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":60}}]`)
		assert.False(t, goesThrough(t, system, who, set(hour24)), "hour 24, by %s", who.name)
		assert.False(t, goesThrough(t, system, who, set(second60)), "second 60, by %s", who.name)
		loaded, err := load()
		require.NoError(t, err, "the whole row still loads, by %s", who.name)
		assert.Empty(t, loaded.Integrations[0].EmailProvider.DestinationSlowdowns, "nothing was written, by %s", who.name)

		// what goes through loads back as the same time, in each form of an end that Go reads
		normal := time.Now().UTC().Add(5 * time.Hour).Truncate(time.Second)
		withOffset := normal.In(time.FixedZone("x", 3600)).Format(time.RFC3339)
		for name, until := range map[string]string{
			"in zulu":          normal.Format(time.RFC3339),
			"with an offset":   withOffset,
			"with a fraction":  normal.Format("2006-01-02T15:04:05.123456789Z07:00"),
			"the last minute":  normal.Format("2006-01-02T15:04:") + "59Z",
			"an end at 23:59":  normal.Add(24*time.Hour).Format("2006-01-02") + "T23:59:59Z",
			"an end at 00:00":  normal.Add(24*time.Hour).Format("2006-01-02") + "T00:00:00Z",
			"an end at 12:30Z": normal.Add(24*time.Hour).Format("2006-01-02") + "T12:30:00Z",
		} {
			require.True(t, goesThrough(t, system, who, set(until)), "%s, by %s", name, who.name)
			loaded, err := load()
			require.NoError(t, err, "the whole row loads after %s, by %s", name, who.name)
			require.Len(t, loaded.Integrations, 1)
			require.Len(t, loaded.Integrations[0].EmailProvider.DestinationSlowdowns, 1, "%s, by %s", name, who.name)
			want, err := time.Parse(time.RFC3339, until)
			require.NoError(t, err)
			assert.True(t, loaded.Integrations[0].EmailProvider.DestinationSlowdowns[0].Until.Equal(want), "Go reads the end back unchanged, %s, by %s", name, who.name)
			mustExec(t, system, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,destination_slowdowns}', '[]') WHERE id = 'wsA'`)
		}
		mustExec(t, system, `DELETE FROM workspaces`)
	}
}

// G2. The rules a workspace never saved are compared last: a pause plus another stop gives the same answer whether the old rules were missing,
// null or empty, and that answer is "goes through", because both parts are stops. A pause plus a change that is no stop is refused in each form,
// and rules that were missing and became empty with no pause are a change of their own, not a stop.
func TestSettingChanges_APausePlusARateCutIsOneAnswerWhateverTheOldRulesWere(t *testing.T) {
	system := settingChangeSystemDB(t)
	pause := `{"marketing_pause":{"on":true,"since":"2026-12-14T00:00:00Z","by":"someone","by_name":"Some One","reason":"too many bounces"}}`
	integrations := `[{"id":"a","type":"email","name":"A","email_provider":{"rate_limit_per_minute":100}}]`
	cut := `integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '30')`
	pauseOn := `settings = jsonb_set(settings, '{sending_rules}', '` + pause + `')`
	forms := map[string]string{"missing": `{}`, "null": `{"sending_rules":null}`, "empty": `{"sending_rules":{}}`}

	for _, who := range stopWhos {
		for form, settings := range forms {
			workspaceWith(t, system, settings, integrations)
			assert.True(t, goesThrough(t, system, who, `UPDATE workspaces SET `+pauseOn+`, `+cut+` WHERE id = 'wsA'`), "a pause and a rate cut, rules %s, by %s", form, who.name)
			mustExec(t, system, `DELETE FROM workspaces`)

			workspaceWith(t, system, settings, integrations)
			assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET `+pauseOn+`, `+cut+`, name = 'Beta' WHERE id = 'wsA'`), "a pause, a rate cut and a new name, rules %s, by %s", form, who.name)
			assert.False(t, goesThrough(t, system, who, `UPDATE workspaces SET `+pauseOn+`, integrations = jsonb_set(integrations, '{0,email_provider,rate_limit_per_minute}', '300') WHERE id = 'wsA'`), "a pause and a rate raise, rules %s, by %s", form, who.name)
			mustExec(t, system, `DELETE FROM workspaces`)
		}
	}

	// the same on the function, with the three forms side by side
	db := settingChangeWorkspaceDB(t)
	oldIntegrations := `[{"id":"a","email_provider":{"rate_limit_per_minute":100}}]`
	newIntegrations := `[{"id":"a","email_provider":{"rate_limit_per_minute":30}}]`
	for form, rules := range map[string]string{"missing": ``, "null": `"sending_rules":null,`, "empty": `"sending_rules":{},`} {
		old := `{"settings":{` + rules + `"timezone":"UTC"},"integrations":` + oldIntegrations + `}`
		paused := `{"settings":{"sending_rules":` + pause + `,"timezone":"UTC"},"integrations":` + newIntegrations + `}`
		assert.True(t, onlyStops(t, db, "workspaces", old, paused), "a pause and a rate cut, rules %s", form)
		pausedAlone := `{"settings":{"sending_rules":` + pause + `,"timezone":"UTC"},"integrations":` + oldIntegrations + `}`
		assert.True(t, onlyStops(t, db, "workspaces", old, pausedAlone), "a pause alone, rules %s", form)
		// no pause: the rules written as empty where there were none are a change, and so a rate cut with them is not a stop
		emptied := `{"settings":{"sending_rules":{},"timezone":"UTC"},"integrations":` + newIntegrations + `}`
		if form == "empty" {
			assert.True(t, onlyStops(t, db, "workspaces", old, emptied), "a rate cut alone, rules empty both sides")
		} else {
			assert.False(t, onlyStops(t, db, "workspaces", old, emptied), "a rate cut with rules written as empty, rules %s", form)
		}
	}
}

// G3. The sender exception keeps a value only when it is exactly one address: a path, a query or a fragment after it makes it a changed value.
func TestSettingChanges_ASendersAddressWithAnythingAfterItIsNotKept(t *testing.T) {
	system := settingChangeSystemDB(t)
	workspaceWith(t, system, `{}`, `[{"id":"news","type":"email","name":"News","email_provider":{"senders":[{"id":"s1","email":"one@example.test","reply_to":"a@example.test"}]}}]`)
	for value, kept := range map[string]bool{
		"user@example.test":                true,
		"first.last+tag@mail.example.test": true,
		"user@example.test/path":           false,
		"user@example.test/":               false,
		"user@example.test/path?t=1":       false,
		"user@example.test?t=1":            false,
		"user@example.test#part":           false,
		"user/part@example.test":           false,
		"user@example.test:25":             false,
	} {
		last := settingChangeLastID(t, system)
		asChangeUser(t, system, func(tx *sql.Tx) {
			mustExec(t, tx, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,senders,0,email}', to_jsonb($1::text)) WHERE id = 'wsA'`, value)
		})
		rows := settingChangeRows(t, system, `id > $1`, last)
		require.Len(t, rows, 1, value)
		entry := mustJSON(t, rows[0].Changes["integrations[news].email_provider.senders[s1].email"])
		if kept {
			assert.JSONEq(t, `{"old":"one@example.test","new":"`+value+`"}`, entry, value)
		} else {
			assert.JSONEq(t, `{"changed":true}`, entry, value)
			assert.NotContains(t, mustJSON(t, rows[0].Changes), "user", value)
		}
		mustExec(t, system, `UPDATE workspaces SET integrations = jsonb_set(integrations, '{0,email_provider,senders,0,email}', '"one@example.test"')`)
	}
}

// G3. A link with no scheme is cut after any character that is not part of a word, not only at the start or after a space.
func TestSettingChanges_ALinkWithNoSchemeIsCutAfterAnyNonWordCharacter(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	clean := func(text string) string {
		var out string
		require.NoError(t, db.QueryRow(`SELECT setting_changes_clean_text($1)`, text).Scan(&out))
		return out
	}
	for text, want := range map[string]string{
		`url=//evil.example.test/x?t=SECRET`:       `url=[link]`,
		`next=//evil.example.test/x&a=1 then`:      `next=[link] then`,
		`href='//evil.example.test/x' ok`:          `href='[link] ok`,
		`say "//evil.example.test/x" ok`:           `say "[link] ok`,
		`a,//evil.example.test/x`:                  `a,[link]`,
		`a;//evil.example.test/x`:                  `a;[link]`,
		`a|//evil.example.test/x`:                  `a|[link]`,
		`see //evil.example.test/x now`:            `see [link] now`,
		`//evil.example.test/x`:                    `[link]`,
		`plain words and a/b and 12//34 and x//y`:  `plain words and a/b and 12//34 and x//y`,
		`https://ok.example.test/p?t=SECRET`:       `https://ok.example.test`,
		`go=https://ok.example.test/p and url=//x`: `go=https://ok.example.test and url=[link]`,
	} {
		assert.Equal(t, want, clean(text), text)
	}
}

// G3. An address with a quoted local part is replaced whole, a quote that is escaped inside the local part included.
func TestSettingChanges_AQuotedLocalPartWithEscapedQuotesIsReplacedWhole(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	clean := func(text string) string {
		var out string
		require.NoError(t, db.QueryRow(`SELECT setting_changes_clean_text($1)`, text).Scan(&out))
		return out
	}
	for text, want := range map[string]string{
		`by "a\"b"@example.test, thanks`:          `by [address], thanks`,
		`by "secret\"name"@example.test`:          `by [address]`,
		`by "two\"quotes\"here"@example.test, ok`: `by [address], ok`,
		`by "ends with a slash\\"@example.test`:   `by [address]`,
		`by "john doe"@example.test, thanks`:      `by [address], thanks`,
		`a quoted "word" and no address`:          `a quoted "word" and no address`,
	} {
		out := clean(text)
		assert.Equal(t, want, out, text)
		assert.NotContains(t, out, "secret", text)
	}
}

// H1. An address with a quoted local part is replaced before any link is cut: what is between its quotes can look like a link, and cutting that
// first left a piece of the address behind.
func TestSettingChanges_AQuotedAddressWhoseQuotesHoldALinkIsReplacedWhole(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	clean := func(text string) string {
		var out string
		require.NoError(t, db.QueryRow(`SELECT setting_changes_clean_text($1)`, text).Scan(&out))
		return out
	}
	for text, want := range map[string]string{
		`"private=//host/path"@example.test`:                   `[address]`,
		`by "a=//h/p?t=SECRET"@example.test, ok`:               `by [address], ok`,
		`"http://x.test/p?t=SECRET"@example.test`:              `[address]`,
		`"a b"@example.test and https://ok.example.test/p?t=1`: `[address] and https://ok.example.test`,
		`see //evil.example.test/x and "q"@example.test`:       `see [link] and [address]`,
	} {
		out := clean(text)
		assert.Equal(t, want, out, text)
		assert.NotContains(t, out, "private=", text)
	}
}
