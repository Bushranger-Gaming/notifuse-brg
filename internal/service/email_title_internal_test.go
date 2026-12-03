package service

import (
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
)

// TestEmailTitle: the mj-title readers may see is the subject, never the operator's internal
// template name; Liquid is dropped (the head is not rendered), and the name is only a fallback.
func TestEmailTitle(t *testing.T) {
	cases := []struct {
		name, subject, want string
	}{
		{"Kanga P01 $50 welcome (combined card)", "G'day, here's $50 on us", "G'day, here's $50 on us"},
		{"Internal", "{{ contact.first_name }}, your $50 is waiting", "your $50 is waiting"},
		{"Internal", "Hi {{ contact.first_name }} , welcome !", "Hi, welcome!"},
		{"Fallback Name", "", "Fallback Name"},
		{"Fallback Name", "{{ contact.first_name }}", "Fallback Name"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, emailTitle(&domain.EmailTemplate{Subject: c.subject}, c.name), c.subject)
	}
	assert.Equal(t, "Only Name", emailTitle(nil, "Only Name"))
}
