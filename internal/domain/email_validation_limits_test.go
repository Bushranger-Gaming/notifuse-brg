package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 50 people a day is what one control vouches for: it holds for 50 checks of the lane, and with every sixth mailbox dead that is about 8 bounces.
func TestEmailValidationAcceptsAllPerDay_IsWhatOneControlVouchesFor(t *testing.T) {
	assert.Equal(t, 50, EmailValidationAcceptsAllPerDay)
	assert.Equal(t, EmailValidationMailControlEvery, EmailValidationAcceptsAllPerDay)
	assert.LessOrEqual(t, EmailValidationAcceptsAllPerDay/6, 8)
	assert.Equal(t, 30*24*time.Hour, EmailValidationMailProofRefusedFor)
}

func TestEmailValidationGate_AcceptsAllPassedOnlyCountsItsOwnDay(t *testing.T) {
	g := EmailValidationGate{AcceptsAllDay: "2026-12-12", AcceptsAllPassed: 37}
	assert.Equal(t, 37, g.AcceptsAllPassedOn("2026-12-12"))
	assert.Zero(t, g.AcceptsAllPassedOn("2026-12-13"), "a new day starts from none")
	assert.Zero(t, EmailValidationGate{}.AcceptsAllPassedOn("2026-12-12"))
}

func TestEmailValidationHotmailTextUnconfirmedWith_SaysHowManyWerePassedToday(t *testing.T) {
	text := EmailValidationHotmailTextUnconfirmedWith(12)
	assert.True(t, strings.HasPrefix(text, EmailValidationHotmailTextUnconfirmed))
	assert.Contains(t, text, "12 of the 50 people a day")
	assert.Contains(t, EmailValidationHotmailTextUnconfirmedWith(0), "0 of the 50 people a day")
}

func TestEmailValidationReasonTextMSInvalidOnce_SaysItIsAskedOnceMore(t *testing.T) {
	assert.Equal(t, "Microsoft said this mailbox doesn't exist; it is asked once more before anybody is left out", EmailValidationReasonTextMSInvalidOnce)
}
