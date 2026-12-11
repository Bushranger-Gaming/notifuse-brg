package addresscheck

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fake resolver cannot show how Go's own resolver words a null MX or an NXDOMAIN, so this
// asks the real one. example.com publishes a null MX (RFC 7505: "0 ."), and the reserved .invalid
// top-level domain is guaranteed NXDOMAIN (RFC 6761). Where the machine has no resolver that
// answers, there is nothing to prove and the test is skipped, never failed.
func TestSystemResolver_NullMXAndNXDOMAIN(t *testing.T) {
	probe, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := net.DefaultResolver.LookupMX(probe, "address-check-probe.invalid")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Skipf("this machine has no resolver that answers NXDOMAIN (%v)", err)
	}

	checker := New(nil)
	ctx := context.Background()

	got := checker.Check(ctx, "someone@address-check-probe.invalid", Known{})
	if got.ReasonCode == ReasonDNSUnavailable {
		t.Skip("the resolver stopped answering between the probe and the check")
	}
	assert.Equal(t, StatusInvalid, got.Status)
	assert.Equal(t, ReasonNoMailDomain, got.ReasonCode, "a name that does not exist cannot receive mail")

	// Needs the public internet, not just a resolver: skip the null MX half when example.com does not answer.
	if _, err := net.DefaultResolver.LookupMX(probe, "example.com"); err != nil {
		t.Skipf("example.com does not resolve here (%v)", err)
	}
	got = checker.Check(ctx, "someone@example.com", Known{})
	if got.ReasonCode == ReasonDNSUnavailable {
		t.Skip("the resolver stopped answering between the probe and the check")
	}
	require.Equal(t, StatusInvalid, got.Status, "example.com publishes a null MX: %+v", got)
	assert.Equal(t, ReasonNoMailDomain, got.ReasonCode)
}
