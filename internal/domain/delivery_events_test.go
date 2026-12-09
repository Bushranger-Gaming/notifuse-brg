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
