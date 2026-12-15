package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Round 3, C12, through the real UpdateIntegration with the body of a request.

// C12: an empty probe_ip sent for server 1 (named, with nothing in it) is refused in words while the list has more than one server; with one it reads
// as today, "keeps the stored one". Never ignored without a word.
func TestServers_AnEmptyProbeIPSentForServerOne(t *testing.T) {
	head := `{"endpoint_url":"https://one.test","access_client_id":"id.one",`
	for name, body := range map[string]string{
		"in servers":   `{"servers":[{"id":1,"probe_ip":""}]}`,
		"at the top":   head + `"probe_ip":""}`,
		"both":         head + `"probe_ip":"","servers":[{"id":1,"probe_ip":""}]}`,
		"and a rename": `{"servers":[{"id":1,"name":"First","probe_ip":""}]}`,
	} {
		_, err := saveBody(t, storedServers(t), body, 0)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), domain.EmailValidationFirstServerProbeIPMessage, name)
	}
	// Adding the second server in the same save does not get round it.
	_, err := saveBody(t, oneServerAt(t, 4), head+`"probe_ip":"","servers":[`+addServerTwo+`]}`, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), domain.EmailValidationFirstServerProbeIPMessage)
	// Left out (or null) changes nothing, with two servers as with one.
	got, err := saveBody(t, storedServers(t), head+`"probe_ip":null,"daily_cap":900}`, 0)
	require.NoError(t, err)
	assert.Equal(t, "203.0.113.1", got.ProbeIP)
	got, err = saveBody(t, storedServers(t), `{"servers":[{"id":1,"name":"First"}]}`, 0)
	require.NoError(t, err)
	assert.Equal(t, "203.0.113.1", got.ProbeIP)
	// One server: as today, the stored one is kept.
	for name, body := range map[string]string{
		"at the top": head + `"probe_ip":""}`,
		"in servers": `{"servers":[{"id":1,"probe_ip":""}]}`,
	} {
		got, err := saveBody(t, oneServerAt(t, 4), body, 0)
		require.NoError(t, err, name)
		assert.Equal(t, "203.0.113.1", got.ProbeIP, name+": reads as keeps the stored one")
	}
}
