package domain

import (
	"fmt"
	"net/url"
	"strings"
)

// ConsoleHelpURLMaxLength bounds the help link a workspace can set.
const ConsoleHelpURLMaxLength = 2048

// ConsoleSettings is what the admin console shows for one workspace. Nothing here changes what
// the server does: the sections it hides stay in the code and their endpoints keep answering, so
// a section is switched on again by saving the flag and nothing else.
//
// The zero value is the default: every optional section hidden and no help link. A workspace that
// never saved the block carries nil, which reads the same way.
type ConsoleSettings struct {
	// ShowBlog shows Blog in the Content group of the sidebar and in the Settings menu.
	ShowBlog bool `json:"show_blog"`
	// ShowWebAnalytics shows the Web Analytics group of the sidebar and its Settings entry.
	ShowWebAnalytics bool `json:"show_web_analytics"`
	// ShowSMTPBridge shows SMTP Bridge in the Settings menu.
	ShowSMTPBridge bool `json:"show_smtp_bridge"`
	// HelpURL is where the console's Help menu sends people: the operator's own runbook or support
	// page. Empty hides the Help menu, because the console has no help of its own to offer and
	// must never send a question, or the details in it, to the vendor's public tracker.
	HelpURL string `json:"help_url,omitempty"`
}

// Validate checks the help link: an absolute http(s) URL with a host, or empty.
func (c *ConsoleSettings) Validate() error {
	if c == nil || c.HelpURL == "" {
		return nil
	}
	if len(c.HelpURL) > ConsoleHelpURLMaxLength {
		return fmt.Errorf("help URL must be at most %d characters", ConsoleHelpURLMaxLength)
	}
	parsed, err := url.Parse(c.HelpURL)
	if err != nil {
		return fmt.Errorf("invalid help URL: %s", c.HelpURL)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("help URL must be an http or https address: %s", c.HelpURL)
	}
	return nil
}
