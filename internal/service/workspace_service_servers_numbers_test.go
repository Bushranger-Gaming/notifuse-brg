package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 3, point 4: the numbers a minute. With ONE server in the list every number means what it means in 62.3 (server 1's may be 1 to 16); with
// MORE THAN ONE every number is per checker server and no server's checks_per_minute may be above 4, so whoever adds the second server lowers
// server 1's 8 in the same save. Through the real UpdateIntegration with the body of a request.

func oneServerAt(t *testing.T, perMinute int) *domain.EmailValidationSettings {
	t.Helper()
	return &domain.EmailValidationSettings{
		EndpointURL: "https://one.test", AccessClientID: "id.one", EncryptedAccessClientSecret: encryptedFor(t, "token-one"), Enabled: true,
		ProbeIP: "203.0.113.1", MailLanePerMinute: perMinute,
	}
}

const addServerTwo = `{"name":"Two","endpoint_url":"https://two.test","access_client_id":"id.two","access_client_secret":"token-two","probe_ip":"203.0.113.2"}`

func TestServers_NumbersAMinute_OneServerMeansWhatItMeantIn62_3(t *testing.T) {
	for _, n := range []int{1, 4, 8, 16} {
		got, err := saveBody(t, oneServerAt(t, n), `{"endpoint_url":"https://one.test","access_client_id":"id.one","daily_cap":500}`, 0)
		require.NoError(t, err, "%d a minute", n)
		assert.Equal(t, n, got.MailLanePerMinute, "the save of something else keeps server 1's %d", n)
		assert.Equal(t, 1, got.ServerCount())
	}
	got, err := saveBody(t, oneServerAt(t, 4), `{"endpoint_url":"https://one.test","access_client_id":"id.one","mail_lane_per_minute":12}`, 0)
	require.NoError(t, err)
	assert.Equal(t, 12, got.MailLanePerMinute, "one server may be raised to 16, as in 62.3")
	_, err = saveBody(t, oneServerAt(t, 4), `{"endpoint_url":"https://one.test","access_client_id":"id.one","mail_lane_per_minute":17}`, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "between 1 and 16")
}

func TestServers_NumbersAMinute_TheSecondServerComesWithServerOneAtFourOrLess(t *testing.T) {
	head := `{"endpoint_url":"https://one.test","access_client_id":"id.one",`
	// Stored 8: adding a server is refused, and says what to do.
	got, err := saveBody(t, oneServerAt(t, 8), head+`"servers":[`+addServerTwo+`]}`, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), domain.EmailValidationPerServerLimitMessage)
	assert.Equal(t, "With more than one server each may do at most 4 checks a minute", domain.EmailValidationPerServerLimitMessage)
	assert.Nil(t, got, "nothing was saved")
	// The same with server 1 at 4: saved, and the new entry takes server 1's number.
	got, err = saveBody(t, oneServerAt(t, 4), head+`"servers":[`+addServerTwo+`]}`, 1)
	require.NoError(t, err)
	require.Equal(t, 2, got.ServerCount())
	assert.Equal(t, 4, got.MailLanePerMinute)
	assert.Equal(t, 4, serverOf(t, got, 2).ChecksPerMinute)
	// Stored 8, the same save lowers server 1's number: at the top, or in its entry.
	got, err = saveBody(t, oneServerAt(t, 8), head+`"mail_lane_per_minute":4,"servers":[`+addServerTwo+`]}`, 1)
	require.NoError(t, err)
	assert.Equal(t, 4, got.MailLanePerMinute)
	assert.Equal(t, 2, got.ServerCount())
	got, err = saveBody(t, oneServerAt(t, 8), head+`"servers":[{"id":1,"checks_per_minute":3},`+addServerTwo+`]}`, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, got.MailLanePerMinute)
	assert.Equal(t, 3, serverOf(t, got, 2).ChecksPerMinute, "a new entry takes the number of server 1 as the save leaves it")
	// A new entry that names a number above 4 is refused too.
	_, err = saveBody(t, oneServerAt(t, 4), head+`"servers":[{"name":"Two","endpoint_url":"https://two.test","probe_ip":"203.0.113.2","checks_per_minute":5}]}`, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "between 1 and 4")
	// Server 1 at 16 with a list of one stays what it was until a second server comes.
	_, err = saveBody(t, oneServerAt(t, 16), head+`"servers":[`+addServerTwo+`]}`, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), domain.EmailValidationPerServerLimitMessage)
}

func TestServers_NumbersAMinute_ServerOneCanNotBeRaisedWhileThereAreTwo(t *testing.T) {
	head := `{"endpoint_url":"https://one.test","access_client_id":"id.one",`
	for name, body := range map[string]string{
		"server 1's number at the top": head + `"mail_lane_per_minute":8}`,
		"server 1's entry":             head + `"servers":[{"id":1,"checks_per_minute":16}]}`,
	} {
		_, err := saveBody(t, storedServers(t), body, 0)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), domain.EmailValidationPerServerLimitMessage, name)
	}
	_, err := saveBody(t, storedServers(t), head+`"servers":[{"id":3,"checks_per_minute":5}]}`, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "between 1 and 4")
	// Taking the others out leaves one server, and its number may go up to 16 again.
	got, err := saveBody(t, storedServers(t), head+`"mail_lane_per_minute":8,"remove_servers":[2,3]}`, 0)
	require.NoError(t, err)
	assert.Equal(t, 1, got.ServerCount())
	assert.Equal(t, 8, got.MailLanePerMinute)
	// A save of something else with two servers at 4 and under goes through.
	_, err = saveBody(t, storedServers(t), head+`"daily_cap":100}`, 0)
	require.NoError(t, err)
}

// The constant is its own: 4, whatever the limit of one server is (62.3 made that 16).
func TestServers_NumbersAMinute_ThePerServerMaximumIsItsOwnConstant(t *testing.T) {
	assert.Equal(t, 4, domain.EmailValidationMaxServerChecksPerMinute)
	assert.Equal(t, 16, domain.EmailValidationMaxMailLanePerMinute, "one server may still be 1 to 16")
	assert.Equal(t, 4, domain.EmailValidationChecksPerMinutePerChecker)
}
