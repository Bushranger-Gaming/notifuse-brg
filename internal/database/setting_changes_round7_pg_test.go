package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
)

// The closing reading of the record (docs/setting-changes.md): the holds of a sender domain, the personal values, the refusal that tells the server
// how to count it, the broadcast rule and the floor of the retention.

// P1. A hold is a stop from active and from another hold, and a release is none. A hold that a listing makes carries the verdict it comes with.
func TestSettingChanges_AHoldFromAnotherHoldIsAStopAndAReleaseIsNone(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	row := func(state, reason string) string {
		return `{"domain":"a.example.test","daily_cap":480,"state":"` + state + `","state_reason":` + jsonText(reason) + `,"state_by":"x","warmup_hold":false}`
	}
	for _, c := range []struct {
		name     string
		old, new string
		stops    bool
	}{
		{"active to a person's hold", row("active", ""), row("held_manual", "a person held it"), true},
		{"active to a gate's hold", row("active", ""), row("held_gate", "the gate"), true},
		{"active to a listing's hold", row("active", ""), row("held_blocklist", "listed"), true},
		{"a gate's hold made a person's", row("held_gate", "the gate"), row("held_manual", "a person took it"), true},
		{"a listing's hold made a person's", row("held_blocklist", "listed"), row("held_manual", "a person took it"), true},
		{"a person's hold made a gate's", row("held_manual", "a person held it"), row("held_gate", "the gate"), true},
		{"a gate's hold made a listing's", row("held_gate", "the gate"), row("held_blocklist", "listed"), true},
		{"a gate's hold released", row("held_gate", "the gate"), row("active", "released"), false},
		{"a person's hold released", row("held_manual", "a person held it"), row("active", "released"), false},
		{"a listing's hold released", row("held_blocklist", "listed"), row("active", "released"), false},
		{"a hold that is the same hold, with a new reason", row("held_manual", "one"), row("held_manual", "two"), false},
		{"a hold with another thing changed", row("held_gate", "the gate"), strings.Replace(row("held_manual", "a person took it"), `"daily_cap":480`, `"daily_cap":900`, 1), false},
	} {
		assert.Equal(t, c.stops, onlyStops(t, db, "sender_domains", c.old, c.new), c.name)
	}
}

func TestSettingChanges_AHoldThatAListingMakesCarriesTheVerdict(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	row := func(state, status, since, checked, vendor string) string {
		return `{"domain":"a.example.test","daily_cap":480,"state":"` + state + `","state_reason":null,"state_by":"","blocklist_status":` + jsonText(status) +
			`,"blocklist_since":` + jsonText(since) + `,"blocklist_checked_at":` + jsonText(checked) + `,"vendor_info":` + vendor + `}`
	}
	clean := row("active", "", "", "", `null`)
	listed := row("held_blocklist", "listed", "2026-12-14T00:00:00Z", "2026-12-14T00:00:01Z", `{"vendor":"x","lists":["one"]}`)
	assert.True(t, onlyStops(t, db, "sender_domains", clean, listed), "a hold and the verdict that comes with it")
	assert.True(t, onlyStops(t, db, "sender_domains", row("held_gate", "", "", "", `null`), listed), "from a gate's hold, with the verdict")

	// the verdict goes with a listing's hold and with no other
	assert.False(t, onlyStops(t, db, "sender_domains", clean, strings.Replace(listed, `"held_blocklist"`, `"held_manual"`, 1)), "a person's hold with a verdict written beside it")
	// and nothing else goes with it
	assert.False(t, onlyStops(t, db, "sender_domains", clean, strings.Replace(listed, `"daily_cap":480`, `"daily_cap":900`, 1)), "a listing's hold and a raise")
	assert.False(t, onlyStops(t, db, "sender_domains", row("held_blocklist", "listed", "2026-12-14T00:00:00Z", "2026-12-14T00:00:01Z", `{"vendor":"x"}`),
		row("active", "", "", "", `null`)), "a delisting releases the hold: no stop")
}

func jsonText(value string) string {
	if value == "" {
		return "null"
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// P1. A domain with no row yet is made by an insert before the hold, the growth hold or the lowering of its limit that the request is for. With
// the record broken, that insert goes through when it is the row the product makes for a domain it sees first or differs from it by stops only.
func TestSettingChanges_ADomainWithNoRowYetIsMadeAndStoppedUnderABrokenRecord(t *testing.T) {
	db := settingChangeWorkspaceDB(t)
	for _, who := range stopWhos {
		for _, c := range []struct {
			name   string
			insert string
			made   bool
		}{
			{"the seed row", `INSERT INTO sender_domains (domain, daily_cap, updated_at, updated_by) VALUES ('a.example.test', 480, now(), 'someone')`, true},
			{"a row that is held", `INSERT INTO sender_domains (domain, daily_cap, state, state_reason, state_by) VALUES ('a.example.test', 480, 'held_manual', 'a person held it', 'someone')`, true},
			{"a row with the growth hold", `INSERT INTO sender_domains (domain, daily_cap, warmup_hold) VALUES ('a.example.test', 480, true)`, true},
			{"a row with a lowered limit", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 300)`, true},
			{"a row with a limit of nothing", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 0)`, true},
			{"a row held and lowered", `INSERT INTO sender_domains (domain, daily_cap, state) VALUES ('a.example.test', 100, 'held_gate')`, true},
			{"a row with a raised limit", `INSERT INTO sender_domains (domain, daily_cap) VALUES ('a.example.test', 900)`, false},
			{"a row with the warm-up on", `INSERT INTO sender_domains (domain, daily_cap, warmup_enabled) VALUES ('a.example.test', 480, true)`, false},
			{"a held row with a raised limit", `INSERT INTO sender_domains (domain, daily_cap, state) VALUES ('a.example.test', 900, 'held_manual')`, false},
			{"a held row with another setting changed", `INSERT INTO sender_domains (domain, daily_cap, state, bounce_stop_threshold_pct) VALUES ('a.example.test', 480, 'held_manual', 9)`, false},
		} {
			assert.Equal(t, c.made, goesThrough(t, db, who, c.insert), "%s, by %s", c.name, who.name)
			mustExec(t, db, `DELETE FROM sender_domains`)
		}
	}

	// the table is not touched by what is not a sender domain's insert: a flow or a broadcast made while the record is broken is refused
	system := settingChangeSystemDB(t)
	assert.False(t, goesThrough(t, system, stopWho{"a person", "user"}, `INSERT INTO workspaces (id, name, settings, integrations, created_at, updated_at) VALUES ('wsB', 'B', '{}', '[]', now(), now())`),
		"a workspace made while the record is broken")
}