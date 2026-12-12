package addresscheck

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsMailProvider(t *testing.T) {
	for _, domain := range []string{
		"gmail.com", "googlemail.com", "outlook.com", "outlook.com.au", "hotmail.com", "hotmail.com.au",
		"live.com", "live.com.au", "msn.com", "yahoo.com", "yahoo.com.au", "yahoo.co.uk", "ymail.com",
		"rocketmail.com", "aol.com", "icloud.com", "me.com", "mac.com",
		"bigpond.com", "bigpond.net.au", "optusnet.com.au", "tpg.com.au", "iinet.net.au",
		"internode.on.net", "westnet.com.au", "dodo.com.au", "ozemail.com.au",
		" Gmail.COM ",
	} {
		assert.True(t, IsMailProvider(domain), domain)
	}
	for _, domain := range []string{
		"", "example.org", "kangapokies1.com", "kangapokies2.com", "brgdesk.com",
		"mail.gmail.com", "gmail.com.example.org", "notgmail.example",
	} {
		assert.False(t, IsMailProvider(domain), domain)
	}
}
