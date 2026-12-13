package service

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
)

// The text of a first email we really send (testdata/kanga-cold-d1.mjml), whole, with every tracked address
// written as LINK: it opens with a name and a sentence, never with an address, and reads like a letter.
func TestPlainTextFromHTML_OurColdEmail(t *testing.T) {
	source, err := os.ReadFile("testdata/kanga-cold-d1.mjml")
	require.NoError(t, err)
	mjml := string(source)
	const messageID = "kanga_0e5c7b3e-9a41-4c7e-8d6f-3f0a8c1b2d4e"
	resp, err := notifuse_mjml.CompileTemplate(notifuse_mjml.CompileTemplateRequest{
		WorkspaceID: "ws-1", MessageID: messageID, MjmlSource: &mjml,
		TemplateData: notifuse_mjml.MapOfAny{
			"contact":         map[string]interface{}{"first_name": "Ana"},
			"unsubscribe_url": "https://track.example.com/unsubscribe?t=abc",
		},
		TrackingSettings: notifuse_mjml.TrackingSettings{
			EnableTracking: true, Endpoint: "https://track.example.com", WorkspaceID: "ws-1", MessageID: messageID,
		},
	})
	require.NoError(t, err)
	require.NotNil(t, resp.HTML)

	text := regexp.MustCompile(`https://track\.example\.com/r/\S+`).ReplaceAllString(plainTextFromHTML(*resp.HTML), "LINK")

	want, err := os.ReadFile("testdata/kanga-cold-d1.txt")
	require.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(strings.ReplaceAll(string(want), "\r\n", "\n")), text)
	lines := strings.Split(text, "\n")
	assert.Equal(t, "Kanga Pokies", lines[0], "the letterhead, with no address")
	assert.Equal(t, "NO DEPOSIT BONUS", lines[2], "then what a person reads first")
}
