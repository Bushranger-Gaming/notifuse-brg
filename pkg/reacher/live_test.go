//go:build live

package reacher

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLive_RealProbe is the live check of the real validator endpoint, run by hand when the
// endpoint is up. It asks the probe about exactly two addresses, at most two probe calls (plus
// the free reachability call):
//
//   - the QA inbox emilyypondd@gmail.com, which must come back safe;
//   - a made-up gmail address nobody-qa-<random>@gmail.com, which must come back invalid.
//
// The endpoint and the Cloudflare Access service token are read from the environment at run time
// and never logged: nothing is printed but the verdicts and the sub-reasons.
//
//	EV_LIVE_ENDPOINT=https://validator-api.brgdesk.com \
//	EV_LIVE_CLIENT_ID=... EV_LIVE_CLIENT_SECRET=... \
//	go test -tags live ./pkg/reacher -run TestLive_RealProbe -v -count=1
func TestLive_RealProbe(t *testing.T) {
	endpoint := os.Getenv("EV_LIVE_ENDPOINT")
	if endpoint == "" {
		t.Skip("EV_LIVE_ENDPOINT is not set: the live check runs against the real validator only when told to")
	}
	client := &Client{BaseURL: endpoint, AccessClientID: os.Getenv("EV_LIVE_CLIENT_ID"), AccessClientSecret: os.Getenv("EV_LIVE_CLIENT_SECRET")}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	version, err := client.Ping(ctx)
	require.NoError(t, err, "the reachability call through the Access token")
	t.Logf("reachable: Reacher %s", version)

	known, err := client.Check(ctx, "emilyypondd@gmail.com", reacher.SMTPMethods())
	require.NoError(t, err)
	t.Logf("QA inbox: %s (sub-reasons: %v, SMTP attempted: %v)", known.Outcome, known.SubReasons, known.SMTPAttempted)
	assert.Equal(t, OutcomeSafe, known.Outcome)

	// The two live calls are a gap apart, as the pipeline would space them.
	time.Sleep(15 * time.Second)
	random := make([]byte, 6)
	_, err = rand.Read(random)
	require.NoError(t, err)
	made, err := client.Check(ctx, "nobody-qa-"+hex.EncodeToString(random)+"@gmail.com", reacher.SMTPMethods())
	require.NoError(t, err)
	t.Logf("made-up gmail address: %s (sub-reasons: %v, SMTP attempted: %v)", made.Outcome, made.SubReasons, made.SMTPAttempted)
	assert.Equal(t, OutcomeInvalid, made.Outcome)
}
