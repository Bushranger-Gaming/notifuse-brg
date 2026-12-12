package testutil

import (
	"os"
	"strconv"
)

// The test SMTP relay (Mailpit) the integration family sends through, and the HTTP
// API it is read back from. The defaults are the compose file's localhost ports;
// SMTP_TEST_HOST, SMTP_TEST_PORT and MAILPIT_URL point the family at a relay on
// another host — a container this machine reaches by name, say.

// TestSMTPHost is the host of the test SMTP relay.
func TestSMTPHost() string {
	if host := os.Getenv("SMTP_TEST_HOST"); host != "" {
		return host
	}
	return "localhost"
}

// TestSMTPPort is the port of the test SMTP relay.
func TestSMTPPort() int {
	if port := os.Getenv("SMTP_TEST_PORT"); port != "" {
		if n, err := strconv.Atoi(port); err == nil && n > 0 {
			return n
		}
	}
	return 1025
}

// MailpitAPIURL is the base URL of the test relay's HTTP API.
func MailpitAPIURL() string {
	if url := os.Getenv("MAILPIT_URL"); url != "" {
		return url
	}
	return "http://localhost:8025"
}
