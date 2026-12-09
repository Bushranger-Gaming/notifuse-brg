package domain

import (
	"testing"

	"github.com/Notifuse/notifuse/pkg/notifuse_mjml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// treeWithText is a visual tree holding one mj-text block with this content.
func treeWithText(content string) notifuse_mjml.EmailBlock {
	root := notifuse_mjml.NewBaseBlock("root", notifuse_mjml.MJMLComponentMjml)
	text := notifuse_mjml.NewBaseBlock("text-1", notifuse_mjml.MJMLComponentMjText)
	text.Content = &content
	root.Children = []notifuse_mjml.EmailBlock{&notifuse_mjml.MJMLBlock{BaseBlock: text}}
	return &notifuse_mjml.MJMLBlock{BaseBlock: root}
}

func marketingTemplate(content string) *Template {
	return &Template{
		ID:       "tpl",
		Category: string(TemplateCategoryMarketing),
		Channel:  ChannelEmail,
		Email:    &EmailTemplate{Subject: "Hello", VisualEditorTree: treeWithText(content)},
	}
}

// A marketing template that links to one of the pages whose URL carries the email HMAC is warned,
// naming the variables. The one-list unsubscribe link is not what is warned about.
func TestTemplate_Warnings_AllListsCredentialLinks(t *testing.T) {
	for _, variable := range AllListsCredentialVariables {
		t.Run(variable, func(t *testing.T) {
			warnings := marketingTemplate(`<a href="{{ ` + variable + ` }}">Unsubscribe</a>`).Warnings()

			require.Len(t, warnings, 1)
			assert.Equal(t, TemplateWarningAllListsCredentialLink, warnings[0].Code)
			assert.Equal(t, []string{variable}, warnings[0].Variables)
			assert.Contains(t, warnings[0].Message, variable)
			assert.Contains(t, warnings[0].Message, "unsubscribe_url")
		})
	}

	t.Run("the list's own unsubscribe link, the one-click URL and a list's confirm-free body are fine", func(t *testing.T) {
		assert.Empty(t, marketingTemplate(`<a href="{{ unsubscribe_url }}">Unsubscribe</a> {{ oneclick_unsubscribe_url }} {{ contact.first_name }}`).Warnings())
	})

	t.Run("every variable used is named once, in a stable order", func(t *testing.T) {
		warnings := marketingTemplate(`{{notification_center_url}} {{ tracking_optout_url | append: "x" }} {% assign u = confirm_subscription_url %} {{ notification_center_url }}`).Warnings()

		require.Len(t, warnings, 1)
		assert.Equal(t, []string{"confirm_subscription_url", "notification_center_url", "tracking_optout_url"}, warnings[0].Variables)
	})

	t.Run("a mention outside Liquid is not a use", func(t *testing.T) {
		assert.Empty(t, marketingTemplate(`Our docs call it notification_center_url, but not here.`).Warnings())
	})

	t.Run("a variable that only starts with the same letters is not one", func(t *testing.T) {
		assert.Empty(t, marketingTemplate(`{{ notification_center_url_custom }} {{ my_confirm_subscription_url }}`).Warnings())
	})
}

func TestTemplate_Warnings_WhereTheLinkIs(t *testing.T) {
	link := `<a href="{{ notification_center_url }}">x</a>`

	t.Run("the subject, the preview text and the MJML source of code mode", func(t *testing.T) {
		subject := marketingTemplate("plain")
		subject.Email.Subject = "Manage {{ tracking_preferences_url }}"
		assert.Len(t, subject.Warnings(), 1)

		preview := marketingTemplate("plain")
		text := "{{ notification_center_url }}"
		preview.Email.SubjectPreview = &text
		assert.Len(t, preview.Warnings(), 1)

		code := marketingTemplate("plain")
		source := "<mjml><mj-body><mj-text>" + link + "</mj-text></mj-body></mjml>"
		code.Email.MjmlSource = &source
		code.Email.EditorMode = EditorModeCode
		assert.Len(t, code.Warnings(), 1)
	})

	t.Run("a translation of the template", func(t *testing.T) {
		tpl := marketingTemplate("plain")
		tpl.Translations = map[string]TemplateTranslation{
			"fr": {Email: &EmailTemplate{Subject: "Bonjour", VisualEditorTree: treeWithText(link)}},
		}

		warnings := tpl.Warnings()

		require.Len(t, warnings, 1)
		assert.Equal(t, []string{"notification_center_url"}, warnings[0].Variables)
	})
}

// Only the categories whose emails carry a list's unsubscribe link are warned: the double opt-in
// email needs confirm_subscription_url, and a transactional email has no list.
func TestTemplate_Warnings_Categories(t *testing.T) {
	for category, warned := range map[TemplateCategory]bool{
		TemplateCategoryMarketing:     true,
		TemplateCategoryBlog:          true,
		TemplateCategoryOptIn:         false,
		TemplateCategoryTransactional: false,
		TemplateCategoryWelcome:       false,
		TemplateCategoryUnsubscribe:   false,
		TemplateCategoryOther:         false,
	} {
		t.Run(string(category), func(t *testing.T) {
			tpl := marketingTemplate(`{{ confirm_subscription_url }}`)
			tpl.Category = string(category)

			assert.Equal(t, warned, len(tpl.Warnings()) == 1)
		})
	}

	assert.Nil(t, (*Template)(nil).Warnings())
	assert.Empty(t, (&Template{Category: string(TemplateCategoryMarketing)}).Warnings(), "a template with no email content")
}

// A template is rendered from one form of its content: its MJML source in code mode, its visual
// tree otherwise. The form it is not in stays stored, and what is left in it is never sent, so it
// is not warned about: the editor reads the form it is in, and the server has to agree, or
// switching a template to code mode clears the banner while every save still returns the warning.
func TestTemplate_Warnings_OnlyTheContentThatIsSent(t *testing.T) {
	link := `<a href="{{ notification_center_url }}">x</a>`
	clean := "<mjml><mj-body><mj-text>{{ unsubscribe_url }}</mj-text></mj-body></mjml>"

	t.Run("code mode: a link left in the stale visual tree is not sent", func(t *testing.T) {
		tpl := marketingTemplate(link)
		tpl.Email.EditorMode = EditorModeCode
		tpl.Email.MjmlSource = &clean

		assert.Empty(t, tpl.Warnings())
	})

	t.Run("visual mode: a link left in the stale MJML source is not sent", func(t *testing.T) {
		tpl := marketingTemplate("plain")
		tpl.Email.EditorMode = EditorModeVisual
		tpl.Email.MjmlSource = ptrString("<mjml><mj-body><mj-text>" + link + "</mj-text></mj-body></mjml>")

		assert.Empty(t, tpl.Warnings())
	})

	t.Run("a template with no mode is a visual one", func(t *testing.T) {
		tpl := marketingTemplate(link)
		tpl.Email.MjmlSource = &clean

		assert.Len(t, tpl.Warnings(), 1)
	})
}

// A Liquid tag can read several variables; each is named, not only the first.
func TestTemplate_Warnings_EveryVariableOfATag(t *testing.T) {
	warnings := marketingTemplate(`{% if notification_center_url or tracking_optout_url %}x{% endif %} {{ confirm_subscription_url | append: tracking_preferences_url }}`).Warnings()

	require.Len(t, warnings, 1)
	assert.Equal(t, []string{"confirm_subscription_url", "notification_center_url", "tracking_optout_url", "tracking_preferences_url"}, warnings[0].Variables)
}
