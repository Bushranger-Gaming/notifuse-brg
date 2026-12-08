package domain

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Bounds of an item's free-form classification: one optional category, and a
// short list of lowercase tags. Shared by automations (v45), broadcasts, lists,
// templates and transactional notifications (v46); the automation-specific
// names below alias these.
const (
	// MaxCategoryLength bounds category, after trimming.
	MaxCategoryLength = 64
	// MaxTags bounds the tag list, after normalisation (trim, lowercase,
	// empty dropped, duplicates removed).
	MaxTags = 20
	// MaxTagLength bounds each tag, after normalisation.
	MaxTagLength = 32
)

// NoCategory is the filter value that selects items without a category. A
// category is free text, so the sentinel cannot collide with a real one:
// ValidateClassification refuses it as a stored category (case-insensitively,
// after trimming), and the editors offer existing categories rather than free
// typing.
const NoCategory = "__none__"

// NormalizeTags returns the tags in their stored form: trimmed, lowercased,
// empty ones dropped, duplicates removed, order kept. Validation runs against
// this form, so what is checked is what is stored.
func NormalizeTags(tags []string) []string {
	normalized := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		normalized = append(normalized, tag)
	}
	return normalized
}

// ValidateClassification normalises and bounds one category and one tag list,
// storing the normalised forms back on the arguments. It is the single check
// every classified entity's Validate runs, so the stored form is exactly what
// was checked.
func ValidateClassification(category string, tags []string) (string, []string, error) {
	// Category is free text; the stored form is the trimmed one.
	category = strings.TrimSpace(category)
	// The list filter reads the sentinel as "no category at all", so a category
	// stored as that value would be unreachable through the filter. It is refused
	// whatever the case, after trimming — the same comparisons the filter itself
	// accepts.
	if strings.EqualFold(category, NoCategory) {
		return "", nil, fmt.Errorf("category cannot be the reserved value %s", NoCategory)
	}
	if utf8.RuneCountInString(category) > MaxCategoryLength {
		return category, tags, fmt.Errorf("category cannot exceed %d characters", MaxCategoryLength)
	}

	// Tags are stored in their normalised form: trim, lowercase, drop empties,
	// dedupe. The limits are checked on that form, so a list that passes is
	// exactly what is stored.
	tags = NormalizeTags(tags)
	if len(tags) > MaxTags {
		return category, tags, fmt.Errorf("tags cannot exceed %d entries", MaxTags)
	}
	for _, tag := range tags {
		if utf8.RuneCountInString(tag) > MaxTagLength {
			return category, tags, fmt.Errorf("tag %q cannot exceed %d characters", tag, MaxTagLength)
		}
	}
	return category, tags, nil
}
