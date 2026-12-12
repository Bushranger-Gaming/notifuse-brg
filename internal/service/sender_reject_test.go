package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSenderDomainOf(t *testing.T) {
	assert.Equal(t, "mail.sender.example", senderDomainOf("promo@mail.sender.example"))
	assert.Equal(t, "example.com", senderDomainOf("Sender@Example.COM"))
	assert.Empty(t, senderDomainOf("no-at-sign"))
	assert.Empty(t, senderDomainOf("trailing@"))
}

func TestEmailNodeIDForMessage(t *testing.T) {
	context := map[string]interface{}{
		"trigger": map[string]interface{}{"node_type": "trigger"},
		"email1":  map[string]interface{}{"node_type": "email", "message_id": "ws1_m1", "queued": true},
		"delay1":  map[string]interface{}{"node_type": "delay", "delay_from": "sent_at"},
		"email2":  map[string]interface{}{"node_type": "email", "message_id": "ws1_m2", "queued": true},
	}
	assert.Equal(t, "email1", emailNodeIDForMessage(context, "ws1_m1"))
	assert.Equal(t, "email2", emailNodeIDForMessage(context, "ws1_m2"))
	assert.Empty(t, emailNodeIDForMessage(context, "ws1_gone"), "no step names it")
	assert.Empty(t, emailNodeIDForMessage(context, ""), "no step names the empty id")
}

func TestEmailStepAlreadyRetriedForSenderReject(t *testing.T) {
	assert.True(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{
		"email1": map[string]interface{}{"node_type": "email", "message_id": "ws1_m2", "sender_reject_retry": true},
	}, "email1"))
	assert.False(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{
		"email1": map[string]interface{}{"node_type": "email", "message_id": "ws1_m1"},
	}, "email1"))
	assert.False(t, emailStepAlreadyRetriedForSenderReject(map[string]interface{}{}, "email1"))
}
