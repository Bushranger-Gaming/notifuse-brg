package schema

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEmailQueueSenderDomainColumn(t *testing.T) {
	assert.Contains(t, EmailQueueSenderDomainColumn, "GENERATED ALWAYS AS", "generated, so no writer can set it by hand")
	assert.Contains(t, EmailQueueSenderDomainColumn, "STORED", "stored, so the fetch reads the row instead of computing it")
	assert.Contains(t, EmailQueueSenderDomainColumn, "payload->>'from_address'", "the payload is the one thing it is generated from")
}
