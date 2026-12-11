package disposable_emails

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestIsDisposableEmail(t *testing.T) {
	tests := []struct {
		domain string
		want   bool
	}{
		// Throwaway mailbox services that are on the list.
		{domain: "mailinator.com", want: true},
		{domain: "guerrillamail.com", want: true},
		{domain: "10minutemail.com", want: true},
		{domain: "yopmail.com", want: true},
		// The mailbox providers of real players, the Australian ones included, are not.
		{domain: "gmail.com", want: false},
		{domain: "outlook.com", want: false},
		{domain: "hotmail.com", want: false},
		{domain: "yahoo.com", want: false},
		{domain: "icloud.com", want: false},
		{domain: "bigpond.com", want: false},
		{domain: "optusnet.com.au", want: false},
		{domain: "live.com.au", want: false},
		{domain: "example.com", want: false},
		{domain: "", want: false},
		// A domain is looked up, not an address: the whole address never matches.
		{domain: "someone@mailinator.com", want: false},
		// Case and a trailing dot do not hide a domain.
		{domain: "MailInator.COM", want: true},
		{domain: "mailinator.com.", want: true},
	}

	for _, test := range tests {
		t.Run(test.domain, func(t *testing.T) {
			assert.Equal(t, test.want, IsDisposableEmail(test.domain))
		})
	}
}

// A listed mailbox provider would reject real players at every import and subscribe form: this
// holds the list the module carries to that rule, so a module bump that lists one fails here.
func TestListHoldsNoMajorMailboxProvider(t *testing.T) {
	for _, provider := range []string{
		"gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "msn.com",
		"yahoo.com", "yahoo.com.au", "icloud.com", "me.com", "aol.com", "proton.me", "protonmail.com",
		"bigpond.com", "bigpond.net.au", "optusnet.com.au", "telstra.com", "live.com.au",
		"hotmail.com.au", "outlook.com.au", "iinet.net.au", "tpg.com.au", "westnet.com.au",
	} {
		assert.False(t, IsDisposableEmail(provider), "%s must not be on the disposable list", provider)
	}
}

type countingTransport struct{ calls atomic.Int64 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, http.ErrHandlerTimeout
}

// The verifier's own list auto-update is a daily download from GitHub: it is never on. A process
// that has asked this package a question has made no HTTP request.
func TestNoNetworkTrafficForTheList(t *testing.T) {
	transport := &countingTransport{}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = previous }()
	http.DefaultClient.Transport = transport
	defer func() { http.DefaultClient.Transport = nil }()

	assert.True(t, IsDisposableEmail("mailinator.com"))
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, int64(0), transport.calls.Load())
}
