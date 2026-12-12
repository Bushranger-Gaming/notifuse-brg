package domain

import "strings"

// What protects a person from our mail is set by the casino: self-excluded, account disabled,
// marketing allowed. An import a person makes may fill such a field or make it stricter, never
// looser (Adrian's side, 12 Dec 2026): a file with "Self-excluded: false" would otherwise make a
// self-excluded player mailable again, and the sync, which writes only what changed, would not put
// it back. The sync itself writes with its API key and sets these fields both ways.

// MarketingAllowedField is the custom field that says whether the casino may send marketing, and
// "false" its strict word. The two fields of the cancel_on_release rule are the others.
const MarketingAllowedField = "custom_string_4"

// ProtectedContactField is one protecting custom field and the words of it that protect.
type ProtectedContactField struct {
	Field string
	// Strict are the strict words as they are stored. Spellings is every way to write one of
	// them that a file may hold, lower-cased ("true" is also "1" and "yes").
	Strict    []string
	Spellings []string
}

// ContactProtection is every protecting field of a workspace.
type ContactProtection []ProtectedContactField

// The ways a file writes the two words of a yes/no field.
var (
	yesSpellings = []string{"true", "1", "yes", "y", "on", "t"}
	noSpellings  = []string{"false", "0", "no", "n", "off", "f"}
)

// ContactProtection is the fields that protect a person in this workspace: the ones its
// cancel_on_release rule names (the self-exclusion and the disabled account, with their words), and
// marketing allowed, unless the rule uses that field itself.
func (r SendingRules) ContactProtection() ContactProtection {
	checks := r.CancelOnRelease.Clone().Checks
	protection := make(ContactProtection, 0, len(checks)+1)
	marketing := true
	for _, check := range checks {
		if !IsCustomFieldColumn(check.Field) {
			continue
		}
		marketing = marketing && check.Field != MarketingAllowedField
		protection = append(protection, protectedField(check.Field, check.BlockIfEquals))
	}
	if marketing {
		protection = append(protection, protectedField(MarketingAllowedField, []string{"false"}))
	}
	return protection
}

func protectedField(field string, strict []string) ProtectedContactField {
	one := ProtectedContactField{Field: field, Strict: strict}
	for _, word := range strict {
		word = protectionWord(word)
		switch {
		case containsWord(yesSpellings, word):
			one.Spellings = append(one.Spellings, yesSpellings...)
		case containsWord(noSpellings, word):
			one.Spellings = append(one.Spellings, noSpellings...)
		default:
			one.Spellings = append(one.Spellings, word)
		}
	}
	return one
}

func protectionWord(value string) string { return strings.ToLower(strings.TrimSpace(value)) }

func containsWord(words []string, word string) bool {
	for _, one := range words {
		if one == word {
			return true
		}
	}
	return false
}

// IsStrict reports whether the value is one of the field's protecting words, however spelled.
func (f ProtectedContactField) IsStrict(value string) bool {
	return containsWord(f.Spellings, protectionWord(value))
}

// slot is the contact's text field of this name; nil for a field that is not a text.
func (f ProtectedContactField) slot(contact *Contact) **NullableString {
	for i, slot := range contact.CustomStringSlots() {
		if CustomFieldColumnNames()[i] == f.Field {
			return slot
		}
	}
	return nil
}

// Value is what the contact holds in the field ("" for nothing).
func (f ProtectedContactField) Value(contact *Contact) string {
	slot := f.slot(contact)
	if slot == nil || *slot == nil || (*slot).IsNull {
		return ""
	}
	return (*slot).String
}

// Settle writes the protecting fields of an import's row the one way the flows and the rules read
// them: "TRUE", " true ", "1" and "yes" become "true" where "true" or "false" is the field's word,
// and a blank is no value at all.
func (p ContactProtection) Settle(contact *Contact) {
	for _, field := range p {
		slot := field.slot(contact)
		if slot == nil || *slot == nil || (*slot).IsNull {
			continue
		}
		word := protectionWord((*slot).String)
		switch {
		case word == "":
			*slot = nil
		case field.yesNo() && containsWord(yesSpellings, word):
			*slot = &NullableString{String: "true"}
		case field.yesNo() && containsWord(noSpellings, word):
			*slot = &NullableString{String: "false"}
		case field.IsStrict(word):
			for _, strict := range field.Strict {
				if protectionWord(strict) == word {
					*slot = &NullableString{String: strict}
					break
				}
			}
		}
	}
}

func (f ProtectedContactField) yesNo() bool {
	for _, strict := range f.Strict {
		if word := protectionWord(strict); word == "true" || word == "false" {
			return true
		}
	}
	return false
}

// KeepStrict carries the strict values of one row of a file over to another row of the same person:
// when a file holds somebody twice, the strict row wins, whichever comes last.
func (p ContactProtection) KeepStrict(from, to *Contact) {
	for _, field := range p {
		if value := field.Value(from); field.IsStrict(value) && !field.IsStrict(field.Value(to)) {
			if slot := field.slot(to); slot != nil {
				*slot = &NullableString{String: value}
			}
		}
	}
}

// StrictValues is the protecting fields of the contact that hold a strict word, by field name.
func (p ContactProtection) StrictValues(contact *Contact) map[string]string {
	strict := map[string]string{}
	for _, field := range p {
		if value := field.Value(contact); field.IsStrict(value) {
			strict[field.Field] = value
		}
	}
	return strict
}
