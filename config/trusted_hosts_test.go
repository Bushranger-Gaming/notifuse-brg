package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"go.kangapokies2.com":     "go.kangapokies2.com",
		"  GO.KangaPokies2.COM  ": "go.kangapokies2.com",
		"go.kangapokies2.com.":    "go.kangapokies2.com",
		"Go.Example.Com.":         "go.example.com",
		"":                        "",
		".":                       "",
	}
	for in, want := range cases {
		assert.Equal(t, want, NormalizeHost(in), "input %q", in)
	}
	// One trailing dot is stripped, not every dot: a doubled dot stays visible so the hostname
	// check refuses it.
	assert.Equal(t, "go.example.com.", NormalizeHost("go.example.com.."))
}

func TestIsExactHostname(t *testing.T) {
	valid := []string{
		"go.kangapokies2.com", "a.b", "localhost", "xn--mnchen-3ya.de", "a-b.example.com",
		"1abc.example.com", "x.example.com",
	}
	for _, h := range valid {
		assert.True(t, IsExactHostname(h), "%q is a hostname", h)
	}

	invalid := []string{
		"", "*.kangapokies2.com", "go.*.com", "foo*.example.com", "*",
		"https://go.kangapokies2.com", "go.kangapokies2.com:8443", "go.kangapokies2.com/path",
		"1.2.3.4", "::1", "[::1]", "-a.example.com", "a-.example.com", "a..example.com",
		".example.com", "go.example.com.", "bad_host.example.com", "münchen.de", "has space.example.com",
	}
	for _, h := range invalid {
		assert.False(t, IsExactHostname(h), "%q is not an exact hostname", h)
	}

	long := ""
	for len(long) < 64 {
		long += "a"
	}
	assert.False(t, IsExactHostname(long+".example.com"), "a label over 63 characters")
	assert.True(t, IsExactHostname(long[:63]+".example.com"), "a label of 63 characters")
}

func TestParseCustomEndpointTrustedHosts(t *testing.T) {
	t.Run("unset and empty trust nothing and report nothing", func(t *testing.T) {
		for _, raw := range []string{"", "   ", ",", " , ,, "} {
			hosts, ignored := ParseCustomEndpointTrustedHosts(raw)
			assert.Empty(t, hosts, "raw %q", raw)
			assert.Empty(t, ignored, "raw %q", raw)
		}
	})

	t.Run("one host", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("go.kangapokies2.com")
		assert.Equal(t, []string{"go.kangapokies2.com"}, hosts)
		assert.Empty(t, ignored)
	})

	t.Run("entries are trimmed, lower-cased and lose a trailing dot", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("  GO.KangaPokies2.com. , Track.Example.ORG ,other.example.net.")
		assert.Equal(t, []string{"go.kangapokies2.com", "track.example.org", "other.example.net"}, hosts)
		assert.Empty(t, ignored)
	})

	t.Run("a repeated host is kept once", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("go.example.com,GO.example.com.,go.example.com")
		assert.Equal(t, []string{"go.example.com"}, hosts)
		assert.Empty(t, ignored)
	})

	t.Run("a wildcard is refused and reported by its position", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("*.kangapokies2.com")
		assert.Empty(t, hosts)
		assert.Equal(t, []int{1}, ignored)

		hosts, ignored = ParseCustomEndpointTrustedHosts("go.example.com, *.example.com ,track.example.org")
		assert.Equal(t, []string{"go.example.com", "track.example.org"}, hosts, "the exact entries around it still apply")
		assert.Equal(t, []int{2}, ignored)
	})

	t.Run("an entry that is not a hostname is refused, whatever it looks like", func(t *testing.T) {
		raw := "ok.example.com,https://go.example.com,1.2.3.4,bad_host.example.com,a..b,-x.example.com,go.example.com:8443,münchen.de,fine.example.org"
		hosts, ignored := ParseCustomEndpointTrustedHosts(raw)
		assert.Equal(t, []string{"ok.example.com", "fine.example.org"}, hosts)
		assert.Equal(t, []int{2, 3, 4, 5, 6, 7, 8}, ignored)
	})

	t.Run("an empty entry is skipped but still counts as a position", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("a.example.com,,*.example.com,")
		assert.Equal(t, []string{"a.example.com"}, hosts)
		assert.Equal(t, []int{3}, ignored, "position is the entry's place in the list as written")
	})
}

// CUSTOM_ENDPOINT_TRUSTED_HOSTS reaches the Config through the same loader as every other setting.
func TestCustomEndpointTrustedHostsConfig(t *testing.T) {
	setRequired := func(t *testing.T) {
		t.Helper()
		t.Setenv("SECRET_KEY", "test-secret-key-long-enough-to-sign")
		t.Setenv("DB_PASSWORD", "testpass")
		t.Setenv("CUSTOM_ENDPOINT_TRUSTED_HOSTS", "")
	}

	t.Run("unset trusts nothing", func(t *testing.T) {
		setRequired(t)

		cfg, err := LoadWithOptions(LoadOptions{})
		require.NoError(t, err)

		assert.Empty(t, cfg.CustomEndpointTrustedHosts)
		assert.Empty(t, cfg.CustomEndpointTrustedHostsIgnored)
	})

	t.Run("the operator's list is read and normalised", func(t *testing.T) {
		setRequired(t)
		t.Setenv("CUSTOM_ENDPOINT_TRUSTED_HOSTS", " Go.KangaPokies2.com. ")

		cfg, err := LoadWithOptions(LoadOptions{})
		require.NoError(t, err)

		assert.Equal(t, []string{"go.kangapokies2.com"}, cfg.CustomEndpointTrustedHosts)
		assert.Empty(t, cfg.CustomEndpointTrustedHostsIgnored)
	})

	t.Run("a wildcard entry is left out and its position kept for the startup log", func(t *testing.T) {
		setRequired(t)
		t.Setenv("CUSTOM_ENDPOINT_TRUSTED_HOSTS", "go.kangapokies2.com,*.kangapokies2.com")

		cfg, err := LoadWithOptions(LoadOptions{})
		require.NoError(t, err)

		assert.Equal(t, []string{"go.kangapokies2.com"}, cfg.CustomEndpointTrustedHosts)
		assert.Equal(t, []int{2}, cfg.CustomEndpointTrustedHostsIgnored)
	})

	t.Run("a hand-built config trusts nothing", func(t *testing.T) {
		assert.Empty(t, (&Config{}).CustomEndpointTrustedHosts)
	})
}
