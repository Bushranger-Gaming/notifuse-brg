package service

// G5: what is a stall of a server's port 25 is read from the error the checker's client came back with: no answer at all (the call's own deadline, or
// Cloudflare's 524), or an answer that took more than 12 seconds. A checker that could not be reached (no TCP connection, a dial that timed out) is none.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/reacher"
)

type dialTimeout struct{}

func (dialTimeout) Error() string   { return "i/o timeout" }
func (dialTimeout) Timeout() bool   { return true }
func (dialTimeout) Temporary() bool { return true }

func TestStalledCheck_ADialThatTimedOutIsNoStall(t *testing.T) {
	dial := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: dialTimeout{}}
	}}}
	_, err := (&reacher.Client{BaseURL: "http://checker.example.test", HTTP: dial}).Check(context.Background(), "qa@example.test", reacher.SMTPMethods())
	require.Error(t, err)
	assert.False(t, stalledCheck(30*time.Second, err), "no connection to the checker is no stall of its port 25, however long the dial took")

	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(524) }))
	defer cut.Close()
	_, err = (&reacher.Client{BaseURL: cut.URL}).Check(context.Background(), "qa@example.test", reacher.SMTPMethods())
	require.Error(t, err)
	assert.True(t, stalledCheck(time.Second, err), "a check that Cloudflare cut is no answer at all: a stall")
	assert.True(t, stalledCheck(13*time.Second, nil), "an answer after more than 12 seconds is a stall")
	assert.False(t, stalledCheck(12*time.Second, nil))
}
