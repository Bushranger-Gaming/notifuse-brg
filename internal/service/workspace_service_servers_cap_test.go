package service

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 3, C10, through the real UpdateIntegration with the body of a request.

// C10: the daily cap left out of a save keeps the stored one (null is left out), 0 sent is "none", a number sent is the number; on a create left out is none.
func TestServers_TheDailyCapLeftOutOfASaveKeepsTheStoredOne(t *testing.T) {
	head := `"endpoint_url":"https://one.test","access_client_id":"id.one"`
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"left out":        {`{` + head + `}`, 900},
		"null":            {`{` + head + `,"daily_cap":null}`, 900},
		"0 sent is none":  {`{` + head + `,"daily_cap":0}`, 0},
		"a number sent":   {`{` + head + `,"daily_cap":250}`, 250},
		"servers, no cap": {`{"servers":[{"id":2,"name":"Two, renamed"}]}`, 900},
	} {
		got, err := saveBody(t, storedServers(t), c.body, 0)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, got.DailyCap, name)
	}
	// A create has nothing stored: left out is none.
	var created domain.EmailValidationSettings
	require.NoError(t, json.Unmarshal([]byte(`{"endpoint_url":"https://one.test"}`), &created))
	assert.Zero(t, created.DailyCap)
	assert.True(t, created.DailyCapSpecified() == false, "the key was not named")
}
