package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEmailValidationNextRestHours(t *testing.T) {
	for _, c := range []struct {
		name               string
		last, checks, want int
	}{
		{"the first stop", 0, 6, 12},
		{"the first stop after a start by hand, however soon", 0, 1, 12},
		{"again before 30 checks were made", 12, 6, 24},
		{"again at the 30th check: 29 were fine", 12, 30, 24},
		{"again after 30 checks without a stop", 12, 31, 12},
		{"the third time", 24, 10, 48},
		{"never more than 48", 48, 10, 48},
		{"after the longest rest too, 30 checks bring back the first", 48, 31, 12},
	} {
		assert.Equal(t, c.want, EmailValidationNextRestHours(c.last, c.checks), c.name)
	}
}
