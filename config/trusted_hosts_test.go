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
		".example.com", "go.example.com.", "bad_host.example.com", "m\u00fcnchen.de", "has space.example.com",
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
		raw := "ok.example.com,https://go.example.com,1.2.3.4,bad_host.example.com,a..b,-x.example.com,go.example.com:8443,m\u00fcnchen.de,fine.example.org"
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

// Look-alike characters that Unicode lower-casing folds onto ASCII letters, or that merely look like
// them. A browser resolves each of these as its own punycode name, so none may ever match the
// allow-listed ASCII host. Written as escapes so the source says exactly which character it is.
var lookAlikeHosts = map[string]string{
	"dotted capital I (U+0130), lower-cases to i":              "go.kangapok\u0130es2.com",
	"Kelvin sign (U+212A), lower-cases to k":                   "go.\u212aangapokies2.com",
	"Cyrillic a (U+0430)":                                      "go.k\u0430ngapokies2.com",
	"Cyrillic o (U+043E)":                                      "go.kangap\u043ekies2.com",
	"Cyrillic es in the TLD (U+0441)":                          "go.kangapokies2.\u0441om",
	"fullwidth g (U+FF47)":                                     "\uff47o.kangapokies2.com",
	"fullwidth capital G (U+FF27), lower-cases to fullwidth g": "\uff27o.kangapokies2.com",
	"dotless i (U+0131)":                                       "go.kangapok\u0131es2.com",
	"no-break space around the name (U+00A0)":                  "\u00a0go.kangapokies2.com",
	"ideographic full stop (U+3002) as a dot":                  "go\u3002kangapokies2.com",
}

func TestNormalizeHostIsASCIIOnly(t *testing.T) {
	t.Run("a look-alike is refused outright, never folded onto the ASCII host", func(t *testing.T) {
		for name, host := range lookAlikeHosts {
			assert.Equal(t, "", NormalizeHost(host), name)
		}
	})

	t.Run("ASCII capitals still lower-case, and ASCII white space still trims", func(t *testing.T) {
		assert.Equal(t, "go.kangapokies2.com", NormalizeHost("\t GO.KANGAPOKIES2.COM.\r\n"))
	})

	t.Run("an internationalised name is compared in its punycode form, as written", func(t *testing.T) {
		assert.Equal(t, "go.xn--kangapokies2-u4g.com", NormalizeHost("Go.XN--kangapokies2-u4g.com"))
		assert.True(t, IsExactHostname(NormalizeHost("go.xn--kangapokies2-u4g.com")))
		assert.NotEqual(t, NormalizeHost("go.kangapokies2.com"), NormalizeHost("go.xn--kangapokies2-u4g.com"))
	})
}

func TestIsExactHostnameRefusesEveryIPv4Notation(t *testing.T) {
	// Each of these is the loopback or a private address to a browser, which reads a final numeric
	// label as an IPv4 host; net.ParseIP knows none of them except the first.
	ipv4 := []string{
		"127.0.0.1", "127.1", "2130706433", "0x7f000001", "0177.0.0.1", "0x7f.1",
		"0x7f.0x0.0x0.0x1", "0X7F.1", "01.02.03.04", "10.1", "192.168.257", "1.2.3.4.5", "0x", "a.0x7f", "go.example.0x1f", "go.example.123",
	}
	for _, h := range ipv4 {
		assert.False(t, IsExactHostname(NormalizeHost(h)), "%q is an IPv4 host to a browser", h)
	}

	t.Run("a name whose last label is not a number stays a hostname", func(t *testing.T) {
		for _, h := range []string{"127.example.com", "0x7f.example.com", "1.2.3.4.example.com", "go.example.1com", "go.example.0xg", "go.example.x1"} {
			assert.True(t, IsExactHostname(NormalizeHost(h)), "%q", h)
		}
	})
}

func TestParseCustomEndpointTrustedHostsRefusesLookAlikesAndIPv4(t *testing.T) {
	t.Run("a look-alike entry is refused by position", func(t *testing.T) {
		for name, host := range lookAlikeHosts {
			hosts, ignored := ParseCustomEndpointTrustedHosts("go.example.com," + host)
			assert.Equal(t, []string{"go.example.com"}, hosts, name)
			assert.Equal(t, []int{2}, ignored, name)
		}
	})

	t.Run("every IPv4 notation is refused by position", func(t *testing.T) {
		hosts, ignored := ParseCustomEndpointTrustedHosts("127.1,2130706433,0x7f000001,0177.0.0.1,0x7f.1,127.0.0.1,go.example.com")
		assert.Equal(t, []string{"go.example.com"}, hosts)
		assert.Equal(t, []int{1, 2, 3, 4, 5, 6}, ignored)
	})

	t.Run("loaded from the environment", func(t *testing.T) {
		t.Setenv("SECRET_KEY", "test-secret-key-long-enough-to-sign")
		t.Setenv("DB_PASSWORD", "testpass")
		t.Setenv("CUSTOM_ENDPOINT_TRUSTED_HOSTS", "go.kangapokies2.com,go.kangapok\u0130es2.com,0x7f000001")

		cfg, err := LoadWithOptions(LoadOptions{})
		require.NoError(t, err)

		assert.Equal(t, []string{"go.kangapokies2.com"}, cfg.CustomEndpointTrustedHosts)
		assert.Equal(t, []int{2, 3}, cfg.CustomEndpointTrustedHostsIgnored)
	})
}
