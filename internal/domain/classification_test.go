package domain

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeTags(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil stays empty", nil, []string{}},
		{"trims and lowercases", []string{"  Promo "}, []string{"promo"}},
		{"drops empties", []string{"", "   ", "promo"}, []string{"promo"}},
		{"drops duplicates after normalising", []string{"Promo", "promo", " PROMO "}, []string{"promo"}},
		{"keeps order of first appearance", []string{"b", "a", "B", "C"}, []string{"b", "a", "c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, NormalizeTags(tt.in))
		})
	}
}

func TestNormalizeAutomationTagsDelegates(t *testing.T) {
	// The automation name is the one the automations code has always called; it
	// must answer exactly what the shared helper answers.
	assert.Equal(t, NormalizeTags([]string{"A", "a"}), NormalizeAutomationTags([]string{"A", "a"}))
}

func TestValidateClassification(t *testing.T) {
	t.Run("normalises before checking", func(t *testing.T) {
		category, tags, err := ValidateClassification("  Promo ", []string{" Q4 "})
		assert.NoError(t, err)
		assert.Equal(t, "Promo", category)
		assert.Equal(t, []string{"q4"}, tags)
	})

	t.Run("refuses the reserved sentinel whatever the case", func(t *testing.T) {
		for _, category := range []string{NoCategory, "__NONE__", " __none__ "} {
			_, _, err := ValidateClassification(category, nil)
			assert.Error(t, err, "category %q must be refused", category)
			assert.Contains(t, err.Error(), "reserved value")
		}
	})

	t.Run("bounds the category length in characters", func(t *testing.T) {
		_, _, err := ValidateClassification(strings.Repeat("é", MaxCategoryLength+1), nil)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot exceed 64 characters")
	})

	t.Run("bounds the tag count on the normalised form", func(t *testing.T) {
		tooMany := make([]string, MaxTags+1)
		for i := range tooMany {
			tooMany[i] = string(rune('a'+i%26)) + string(rune('0'+i/26))
		}
		_, _, err := ValidateClassification("", tooMany)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot exceed 20 entries")
	})

	t.Run("bounds each tag length in characters", func(t *testing.T) {
		_, _, err := ValidateClassification("", []string{strings.Repeat("é", MaxTagLength+1)})
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot exceed 32 characters")
	})
}
