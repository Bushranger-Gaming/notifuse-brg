package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 3, C11, through the real UpdateIntegration with the body of a request.

// C11: the limit of 4 with more than one server is judged on the MERGED list, whatever the save names; with one server in the list, server 1's entry
// may be 1 to 16 as before the list.
func TestServers_TheLimitOfFourIsJudgedOnTheMergedListWhateverTheSaveNames(t *testing.T) {
	head := `{"endpoint_url":"https://one.test","access_client_id":"id.one",`
	got, err := saveBody(t, oneServerAt(t, 4), head+`"servers":[{"id":1,"checks_per_minute":8}]}`, 0)
	require.NoError(t, err, "one server: server 1's entry may be 8, as server 1's field was")
	assert.Equal(t, 8, got.MailLanePerMinute)
	for name, body := range map[string]string{
		"server 1's entry": head + `"servers":[{"id":1,"checks_per_minute":16}]}`,
		"today's field":    head + `"mail_lane_per_minute":16}`,
		"entry of 1 alone": `{"servers":[{"id":1,"checks_per_minute":16}]}`,
	} {
		_, err := saveBody(t, storedServers(t), body, 0)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), domain.EmailValidationPerServerLimitMessage, name+": the list has two servers: 16 for server 1 is refused whatever else the save names")
	}
	_, err = saveBody(t, storedServers(t), `{"servers":[{"id":2,"checks_per_minute":16}]}`, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "between 1 and 4", "another server's number above 4 is refused in words too")
}
