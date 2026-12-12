package domain

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodedCursor(raw string) string { return base64.StdEncoding.EncodeToString([]byte(raw)) }

func TestDecodeTimeCursor(t *testing.T) {
	at := time.Date(2026, 12, 11, 23, 9, 43, 123456000, time.UTC)

	got, id, err := DecodeTimeCursor(encodedCursor(at.Format(time.RFC3339Nano) + "~msg-1"))
	require.NoError(t, err)
	assert.True(t, at.Equal(got))
	assert.Equal(t, "msg-1", id)

	_, id, err = DecodeTimeCursor(encodedCursor(at.Format(time.RFC3339Nano) + "~order~42"))
	require.NoError(t, err)
	assert.Equal(t, "order~42", id, "an id with the separator in it still pages")

	for name, cursor := range map[string]string{
		"empty": "", "not base64": "not-base64!", "no separator": encodedCursor("invalid-format"),
		"no id": encodedCursor(at.Format(time.RFC3339Nano) + "~"),
		"no timestamp": encodedCursor("not-a-timestamp~evt-1"), "cut short": encodedCursor(at.Format(time.RFC3339Nano) + "~msg-1")[:9],
	} {
		_, _, err := DecodeTimeCursor(cursor)
		assert.ErrorIs(t, err, ErrInvalidCursor, name)
	}
}

// What was seen live on 11 Dec 2026: a script put next_cursor in the URL as it was. The "+" of the
// base64 became a space, every page after the first failed, and the script asked again for 30 minutes.
func TestDecodeTimeCursor_SentWithoutURLEncoding(t *testing.T) {
	// "~" followed by ">" and "?" gives base64 with a "+" in it.
	raw := ""
	for pad := 0; pad < 3 && !strings.Contains(raw, "+"); pad++ {
		raw = encodedCursor("2026-12-11T23:09:43." + strings.Repeat("1", pad+1) + "Z~>>>>>>")
	}
	require.Contains(t, raw, "+", "the case needs a cursor with a plus")

	query, err := url.ParseQuery("workspace_id=ws&cursor=" + raw)
	require.NoError(t, err)
	require.Contains(t, query.Get("cursor"), " ", "the plus arrived as a space")

	var params MessageListParams
	require.NoError(t, params.FromQuery(query))
	_, id, err := DecodeTimeCursor(params.Cursor)
	require.NoError(t, err)
	assert.Equal(t, ">>>>>>", id)

	var events InboundWebhookEventListParams
	require.NoError(t, events.FromQuery(query))

	query.Set("cursor", "not-base64!")
	assert.ErrorIs(t, params.FromQuery(query), ErrInvalidCursor)
	assert.ErrorIs(t, events.FromQuery(query), ErrInvalidCursor)
}
