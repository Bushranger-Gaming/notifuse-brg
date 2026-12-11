package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsoleSettings_Validate(t *testing.T) {
	tests := []struct {
		name    string
		console *ConsoleSettings
		wantErr string
	}{
		{name: "nil is the default", console: nil},
		{name: "zero value is the default", console: &ConsoleSettings{}},
		{name: "sections without a help link", console: &ConsoleSettings{ShowBlog: true, ShowWebAnalytics: true, ShowSMTPBridge: true}},
		{name: "https help link", console: &ConsoleSettings{HelpURL: "https://wiki.example.com/spaces/CRM/pages/1/Help"}},
		{name: "http help link", console: &ConsoleSettings{HelpURL: "http://wiki.internal.example/help"}},
		{name: "scheme is not case sensitive", console: &ConsoleSettings{HelpURL: "HTTPS://wiki.example.com/help"}},
		{name: "a script scheme is refused", console: &ConsoleSettings{HelpURL: "javascript:alert(1)"}, wantErr: "help URL must be an http or https address"},
		{name: "a bare word is refused", console: &ConsoleSettings{HelpURL: "wiki"}, wantErr: "help URL must be an http or https address"},
		{name: "a relative path is refused", console: &ConsoleSettings{HelpURL: "/help"}, wantErr: "help URL must be an http or https address"},
		{name: "a link without a host is refused", console: &ConsoleSettings{HelpURL: "https://"}, wantErr: "help URL must be an http or https address"},
		{name: "a link that does not parse is refused", console: &ConsoleSettings{HelpURL: "https://exa mple.com/%zz"}, wantErr: "invalid help URL"},
		{name: "too long is refused", console: &ConsoleSettings{HelpURL: "https://example.com/" + strings.Repeat("a", ConsoleHelpURLMaxLength)}, wantErr: "help URL must be at most"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.console.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestWorkspaceSettings_ValidateRefusesABadConsoleHelpURL(t *testing.T) {
	settings := WorkspaceSettings{
		Timezone:        "UTC",
		DefaultLanguage: "en",
		Languages:       []string{"en"},
		Console:         &ConsoleSettings{HelpURL: "ftp://example.com/help"},
	}
	err := settings.Validate("")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid console settings")

	settings.Console = &ConsoleSettings{HelpURL: "https://example.com/help"}
	require.NoError(t, settings.Validate(""))
}

// The default has to be hidden: a workspace saved before the block existed, and one that saved
// the all-false block, must read the same, and the sections must be off in both.
func TestConsoleSettings_JSON(t *testing.T) {
	t.Run("a workspace that never saved it carries no key", func(t *testing.T) {
		out, err := json.Marshal(WorkspaceSettings{Timezone: "UTC"})
		require.NoError(t, err)
		assert.NotContains(t, string(out), `"console"`)
	})

	t.Run("a saved block keeps every flag on the wire, false included", func(t *testing.T) {
		out, err := json.Marshal(ConsoleSettings{ShowBlog: true})
		require.NoError(t, err)
		assert.JSONEq(t, `{"show_blog":true,"show_web_analytics":false,"show_smtp_bridge":false}`, string(out))
	})

	t.Run("the help link is left out while empty", func(t *testing.T) {
		out, err := json.Marshal(ConsoleSettings{HelpURL: "https://example.com/help"})
		require.NoError(t, err)
		assert.Contains(t, string(out), `"help_url":"https://example.com/help"`)
	})
}

// workspaces.update must not drop the block when an older client resends settings without it.
func TestUpdateWorkspaceRequest_PreserveOmittedConsole(t *testing.T) {
	stored := WorkspaceSettings{Console: &ConsoleSettings{ShowBlog: true, HelpURL: "https://example.com/help"}}
	decode := func(t *testing.T, body string) WorkspaceSettings {
		t.Helper()
		var req UpdateWorkspaceRequest
		require.NoError(t, json.Unmarshal([]byte(body), &req))
		return req.Settings
	}

	t.Run("left out: the stored block comes back", func(t *testing.T) {
		got := decode(t, `{"id":"ws1","name":"N","settings":{"timezone":"UTC","default_language":"en","languages":["en"]}}`)
		got.PreserveOmitted(stored)
		require.NotNil(t, got.Console)
		assert.Equal(t, *stored.Console, *got.Console)
	})

	t.Run("sent: the sent block wins, even when every section is switched off", func(t *testing.T) {
		got := decode(t, `{"id":"ws1","name":"N","settings":{"timezone":"UTC","default_language":"en","languages":["en"],
			"console":{"show_blog":false,"show_web_analytics":true,"show_smtp_bridge":false}}}`)
		got.PreserveOmitted(stored)
		require.NotNil(t, got.Console)
		assert.False(t, got.Console.ShowBlog)
		assert.True(t, got.Console.ShowWebAnalytics)
		assert.Empty(t, got.Console.HelpURL, "a block that does not carry the link clears it")
	})

	t.Run("null: back to the defaults", func(t *testing.T) {
		got := decode(t, `{"id":"ws1","name":"N","settings":{"timezone":"UTC","default_language":"en","languages":["en"],"console":null}}`)
		got.PreserveOmitted(stored)
		assert.Nil(t, got.Console)
	})
}
