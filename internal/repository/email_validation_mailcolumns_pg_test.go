package repository

// The mail-server lane of Microsoft keeps its stop in the same one-row table as the browser lane: the stop's columns a
// second time with the prefix mail_. A new database gets them with the schema, and the lane's SQL is the same text with
// the prefix put in, so a column that only one prefix has would be a fault found only at run time.

import (
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailValidationRepo_EveryStopColumnOfTheBrowserLaneHasItsMailTwin(t *testing.T) {
	_, db := newEmailValidationPG(t)
	rows, err := db.Query(`SELECT column_name FROM information_schema.columns WHERE table_name = 'email_validation_state'`)
	require.NoError(t, err)
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		have[name] = true
	}
	require.NoError(t, rows.Err())

	// What the stop is: its state, its rest, its windows, its restart, its second checks, its reason.
	stop := []string{"stopped", "stopped_at", "stopped_silent", "stopped_of", "stopped_window", "a_silent", "a_of", "b_silent", "b_of",
		"restarted_at", "restarted_by", "restart_reason", "since_check_id", "rest_until", "rest_hours", "second_asked", "second_answered", "stop_reason"}
	var missing []string
	for _, column := range stop {
		for _, prefix := range []string{"web_", "mail_"} {
			if !have[prefix+column] {
				missing = append(missing, prefix+column)
			}
		}
	}
	sort.Strings(missing)
	assert.Empty(t, missing, "a stop column that one lane lacks")

	// The made-up control and the invalid answers in a row, in the same table and in the same schema for a new database.
	for _, column := range []string{"mail_control_at", "mail_control_state", "mail_control_since", "mail_control_check_id", "mail_control_wanted", "mail_invalid_streak", "mail_confirm_asked_at",
		"mail_hotmail_control_at", "mail_hotmail_control_state", "mail_hotmail_control_check_id", "mail_hotmail_control_wanted", "mail_hotmail_control_accepted",
		"mail_hotmail_control_rested", "mail_hotmail_control_unreliable_at", "mail_hotmail_control_unreliable_check_id", "mail_control_rested", "mail_control_failed",
		"mail_control_unreliable_at", "mail_control_unreliable_check_id"} {
		assert.True(t, have[column], column)
	}
	// And no table of its own for it.
	var tables int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name LIKE 'email_validation%mail%'`).Scan(&tables))
	assert.Zero(t, tables, "no new table: the columns are in email_validation_state")
	for column := range have {
		if strings.HasPrefix(column, "mail_") {
			assert.NotContains(t, column, "web_", column)
		}
	}
}
