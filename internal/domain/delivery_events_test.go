package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func validDeliveryEvent() DeliveryEventIngest {
	return DeliveryEventIngest{
		ContactEmail:    "player@example.com",
		EventTime:       time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
		Type:            DeliveryEventBounceHard,
		Provider:        "unione",
		ProviderEventID: "evt-1",
	}
}

func TestDeliveryEventIngest_InvalidReason(t *testing.T) {
	t.Run("a complete event is valid", func(t *testing.T) {
		e := validDeliveryEvent()
		assert.Equal(t, "", e.InvalidReason())
	})

	t.Run("a malformed sent_from invalidates an event that has no message_id", func(t *testing.T) {
		// Without a message id the sender is what picks the message, so one that
		// is not an address cannot be matched on.
		e := validDeliveryEvent()
		e.SentFrom = "not-an-address"
		assert.Equal(t, "invalid sent_from", e.InvalidReason())
	})

	t.Run("a malformed sent_from does not invalidate an event that names its message", func(t *testing.T) {
		// The message id matches exactly and the sender is never read on that
		// path, so a bad one must not cost the event its bounce.
		e := validDeliveryEvent()
		e.MessageID = "msg-1"
		e.SentFrom = "not-an-address"
		assert.Equal(t, "", e.InvalidReason())
	})

	t.Run("a well-formed sent_from is valid either way", func(t *testing.T) {
		e := validDeliveryEvent()
		e.SentFrom = "news@example.com"
		assert.Equal(t, "", e.InvalidReason())
		e.MessageID = "msg-1"
		assert.Equal(t, "", e.InvalidReason())
	})

	t.Run("a NUL byte in an identifier invalidates the event", func(t *testing.T) {
		// PostgreSQL stores a NUL in neither text nor jsonb, so an identifier
		// carrying one would fail every retry of its batch.
		withMessageID := validDeliveryEvent()
		withMessageID.MessageID = "msg\x001"
		assert.Equal(t, "message_id contains a NUL byte", withMessageID.InvalidReason())

		withProviderEventID := validDeliveryEvent()
		withProviderEventID.ProviderEventID = "evt\x001"
		assert.Equal(t, "provider_event_id contains a NUL byte", withProviderEventID.InvalidReason())
	})
}

func TestDeliveryEventIngest_WithoutUnusableSentFrom(t *testing.T) {
	t.Run("drops a sender that is not an address", func(t *testing.T) {
		e := validDeliveryEvent()
		e.MessageID = "msg-1"
		e.SentFrom = "not\x00an-address"
		got := e.WithoutUnusableSentFrom()
		assert.Equal(t, "", got.SentFrom)
		assert.Equal(t, "msg-1", got.MessageID)
	})

	t.Run("keeps a sender that is an address", func(t *testing.T) {
		e := validDeliveryEvent()
		e.SentFrom = "news@example.com"
		assert.Equal(t, "news@example.com", e.WithoutUnusableSentFrom().SentFrom)
	})
}

func TestIsThrottlingDeferral(t *testing.T) {
	// The reasons are the ones providers actually send: Gmail's own texts for its
	// 421 rate deferrals, UniOne's throttling status, SES's throttling wording,
	// and beside them the soft bounces that stay soft bounces — everything about
	// the recipient's mailbox.
	cases := []struct {
		name   string
		reason string
		want   bool
	}{
		{"empty", "", false},
		{"gmail 421 unusual rate", "421 4.7.0 [203.0.113.9] Our system has detected an unusual rate of unsolicited mail originating from your IP address. To protect our users, please try again later", true},
		{"gmail 421 try again later alone", "421-4.7.0 Try again later closing connection.", true},
		{"gmail 450 recipient receiving too fast", "450 4.2.1 The user you are trying to contact is receiving mail at a rate that prevents additional messages from being delivered", true},
		{"relay throttling status", "throttling", true},
		{"throttled", "Throttled: try again later", true},
		{"ses maximum sending rate", "454 Throttling failure: Maximum sending rate exceeded", true},
		{"postfix too much mail", "421 4.7.0 too much mail from 203.0.113.9", true},
		{"greylisted try again later", "450 4.7.1 Greylisted, please try again later in 300 seconds", true},
		{"mailbox full stays a soft bounce", "452 4.2.2 mailbox full, try again later", false},
		{"mailbox not found", "550 5.1.1 mailbox not found", false},
		{"plain temporary without the words", "smtp; 421 temporary", false},
		{"out of office autoreply text", "recipient is on vacation", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsThrottlingDeferral(tc.reason))
		})
	}
}
