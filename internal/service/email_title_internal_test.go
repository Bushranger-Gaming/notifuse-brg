package service

import (
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEmailTitle: the mj-title readers may see is the subject, never the operator's internal
// template name; Liquid is dropped (the head is not rendered), and the name is only a fallback.
func TestEmailTitle(t *testing.T) {
	cases := []struct {
		name, subject, want string
	}{
		{"Kanga P01 $50 welcome (combined card)", "G'day, here's $50 on us", "G'day, here's $50 on us"},
		{"Internal", "{{ contact.first_name }}, your $50 is waiting", "your $50 is waiting"},
		{"Internal", "Hi {{ contact.first_name }} , welcome !", "Hi, welcome !"},
		{"Internal", "Hi {{ contact.first_name }}!", "Hi!"},
		{"Internal", "Hi {{\n contact.first_name }}!", "Hi!"},                                   // a tag broken across lines
		{"Internal", "Welcome{% comment %} internal campaign label{% endcomment %}", "Welcome"}, // a comment's body never shows
		{"Interne", "Prêt ?", "Prêt ?"},                                                         // a plain subject keeps its own spacing
		{"Internal", "Spins & more <today>", "Spins & more <today>"},                            // raw here; escaping is the stamp's job
		{"Fallback Name", "", "Fallback Name"},
		{"Fallback Name", "{{ contact.first_name }}", "Fallback Name"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, emailTitle(&domain.EmailTemplate{Subject: c.subject}, c.name), c.subject)
	}
	assert.Equal(t, "Only Name", emailTitle(nil, "Only Name"))
}

// TestEmailTitle_StampedSourceCompiles: a code-mode template whose subject holds &, < and > gets
// that subject as its mj-title AND still compiles. A named &lt; would be pre-decoded by the MJML
// parser into a raw bracket and fail the compile.
func TestEmailTitle_StampedSourceCompiles(t *testing.T) {
	src := `<mjml><mj-head><mj-title>Internal Name</mj-title><mj-preview>p</mj-preview></mj-head>` +
		`<mj-body><mj-section><mj-column><mj-text>Body</mj-text></mj-column></mj-section></mj-body></mjml>`
	tpl := &domain.Template{
		Name:  "Internal Name",
		Email: &domain.EmailTemplate{EditorMode: domain.EditorModeCode, Subject: "Spins & more <today>", MjmlSource: &src},
	}
	(&TemplateService{}).updateEmailMetadataBlocks(tpl)
	stamped := *tpl.Email.MjmlSource
	assert.Contains(t, stamped, "<mj-title>Spins &amp; more &#60;today&#62;</mj-title>")
	assert.NotContains(t, stamped, "Internal Name")

	resp, err := notifuse_mjml.CompileTemplate(notifuse_mjml.CompileTemplateRequest{MjmlSource: &stamped, Channel: "email"})
	require.NoError(t, err)
	require.True(t, resp.Success, "stamped MJML must compile: %+v", resp.Error)
	require.NotNil(t, resp.HTML)
	assert.True(t, strings.Contains(*resp.HTML, "Spins &amp; more") || strings.Contains(*resp.HTML, "Spins & more"), "the title reaches the HTML")
}
