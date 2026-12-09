package domain

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// TemplateWarningAllListsCredentialLink is the code of the warning a marketing template gets when
// it uses a variable whose link holds the contact's email HMAC.
const TemplateWarningAllListsCredentialLink = "all_lists_credential_link"

// AllListsCredentialVariables are the template variables whose links carry the contact's email
// HMAC (BuildTemplateData): the credential that opens the contact's whole preferences page and
// lets its holder unsubscribe every list. unsubscribe_url and the List-Unsubscribe header carry
// the list-scoped token (ut) instead, which reaches the one list the email was sent for. An
// email that uses any of these puts the all-lists credential back in the recipient's hands (and
// in their mail provider's and every forwarding hop's), so a marketing template that does is
// warned about when it is saved. The console keeps its own copy of this list
// (console/src/components/templates/allListsCredential.ts).
var AllListsCredentialVariables = []string{
	"confirm_subscription_url",
	"notification_center_url",
	"tracking_optout_url",
	"tracking_preferences_url",
}

// TemplateWarning is something worth a second look about a template that does not stop it being
// saved. Warnings are computed from the saved content and returned with the saved template; they
// are not stored.
type TemplateWarning struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	Variables []string `json:"variables,omitempty"`
}

var allListsCredentialPattern = func() *regexp.Regexp {
	names := strings.Join(AllListsCredentialVariables, "|")
	// A variable counts where Liquid reads it: inside {{ ... }} or {% ... %}
	return regexp.MustCompile(`\{\{[^}]*\b(` + names + `)\b[^}]*\}\}|\{%[^%]*\b(` + names + `)\b[^%]*%\}`)
}()

// Warnings lists what is worth a second look in the template without being an error. A marketing
// or blog template (the categories whose emails carry list unsubscribe links) that uses one of
// AllListsCredentialVariables gets one warning naming them. Other categories are not warned: the
// double opt-in email of an opt_in template needs confirm_subscription_url, and a transactional
// email has no list to unsubscribe from.
func (t *Template) Warnings() []TemplateWarning {
	if t == nil {
		return nil
	}
	switch TemplateCategory(t.Category) {
	case TemplateCategoryMarketing, TemplateCategoryBlog:
	default:
		return nil
	}

	found := map[string]bool{}
	scan := func(email *EmailTemplate) {
		if email == nil {
			return
		}
		parts := []string{email.Subject}
		if email.SubjectPreview != nil {
			parts = append(parts, *email.SubjectPreview)
		}
		if email.MjmlSource != nil {
			parts = append(parts, *email.MjmlSource)
		}
		if email.Text != nil {
			parts = append(parts, *email.Text)
		}
		// The visual tree holds the content of its blocks and the attributes of their links
		if tree, err := json.Marshal(email.VisualEditorTree); err == nil {
			parts = append(parts, string(tree))
		}
		for _, part := range parts {
			for _, match := range allListsCredentialPattern.FindAllStringSubmatch(part, -1) {
				for _, name := range match[1:] {
					if name != "" {
						found[name] = true
					}
				}
			}
		}
	}
	scan(t.Email)
	for _, translation := range t.Translations {
		scan(translation.Email)
	}
	if len(found) == 0 {
		return nil
	}

	variables := make([]string, 0, len(found))
	for name := range found {
		variables = append(variables, name)
	}
	sort.Strings(variables)
	return []TemplateWarning{{
		Code: TemplateWarningAllListsCredentialLink,
		Message: "This template uses " + strings.Join(variables, ", ") + ". Those links carry the contact's email HMAC, " +
			"the credential that opens their whole preferences page and unsubscribes every list. " +
			"Use unsubscribe_url for the unsubscribe link: it only reaches the list the email was sent for.",
		Variables: variables,
	}}
}
