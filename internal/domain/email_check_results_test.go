package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetEmailChecksRequest_Validate(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	request := func(checks ...EmailCheckResult) *SetEmailChecksRequest {
		return &SetEmailChecksRequest{WorkspaceID: "ws1", Checks: checks}
	}

	t.Run("results become writes of the mailbox check, the address lower-cased", func(t *testing.T) {
		workspace, writes, err := request(
			EmailCheckResult{Email: " Ava@Example.com ", Status: "valid", CheckedAt: at},
			EmailCheckResult{Email: "b@example.com", Status: "invalid", Reason: "full_mailbox", CheckedAt: at},
			EmailCheckResult{Email: "c@example.com", Status: "unchecked", Reason: "no_answer", CheckedAt: at},
		).Validate(now)
		require.NoError(t, err)
		assert.Equal(t, "ws1", workspace)
		assert.Equal(t, []EmailCheckWrite{
			{Email: "ava@example.com", Status: "valid", Source: "smtp_probe", At: at},
			{Email: "b@example.com", Status: "invalid", Reason: "full_mailbox", Source: "smtp_probe", At: at},
			{Email: "c@example.com", Status: "unchecked", Reason: "no_answer", Source: "smtp_probe", At: at},
		}, writes)
	})

	t.Run("an address named twice keeps its newest result", func(t *testing.T) {
		newer := EmailCheckResult{Email: "a@example.com", Status: "valid", CheckedAt: at}
		older := EmailCheckResult{Email: "A@example.com", Status: "risky", Reason: "accepts_all", CheckedAt: at.Add(-time.Hour)}
		for _, checks := range [][]EmailCheckResult{{newer, older}, {older, newer}} {
			_, writes, err := request(checks...).Validate(now)
			require.NoError(t, err)
			require.Len(t, writes, 1)
			assert.Equal(t, "valid", writes[0].Status)
		}
	})

	good := EmailCheckResult{Email: "a@example.com", Status: "valid", CheckedAt: at}
	with := func(change func(*EmailCheckResult)) *SetEmailChecksRequest {
		bad := EmailCheckResult{Email: "secret@example.com", Status: "invalid", Reason: "mailbox_missing", CheckedAt: at}
		change(&bad)
		return request(good, bad)
	}
	for name, req := range map[string]*SetEmailChecksRequest{
		"no workspace":            {Checks: []EmailCheckResult{good}},
		"no checks":               {WorkspaceID: "ws1"},
		"too many checks":         request(make([]EmailCheckResult, MaxEmailChecks+1)...),
		"no address":              with(func(c *EmailCheckResult) { c.Email = "secret" }),
		"an unknown status":       with(func(c *EmailCheckResult) { c.Status = "fine" }),
		"no reason":               with(func(c *EmailCheckResult) { c.Reason = "" }),
		"a sentence for a reason": with(func(c *EmailCheckResult) { c.Reason = "secret@example.com does not exist" }),
		"a reason too long":       with(func(c *EmailCheckResult) { c.Reason = strings.Repeat("x", 65) }),
		"a valid one with one":    with(func(c *EmailCheckResult) { c.Status = "valid" }),
		"no date":                 with(func(c *EmailCheckResult) { c.CheckedAt = time.Time{} }),
		"a date in the future":    with(func(c *EmailCheckResult) { c.CheckedAt = now.Add(time.Hour) }),
	} {
		t.Run("refuses "+name, func(t *testing.T) {
			_, writes, err := req.Validate(now)
			require.Error(t, err)
			assert.Nil(t, writes)
			assert.NotContains(t, err.Error(), "secret", "an error is logged and names no address")
		})
	}

	t.Run("a clock a little ahead is taken", func(t *testing.T) {
		_, _, err := request(EmailCheckResult{Email: "a@example.com", Status: "valid", CheckedAt: now.Add(time.Minute)}).Validate(now)
		require.NoError(t, err)
	})
}
