package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A save that names microsoft_mail_server but leaves checks_per_minute out keeps the stored number, as it keeps the other numbers; a save that
// names one, a default included, is what is saved.
func TestMailServerSetting_AUnnamedPaceIsKeptLikeTheOtherNumbers(t *testing.T) {
	t.Parallel()
	stored := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 4})

	save := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	save.KeepUnnamedFrom(stored)
	require.NotNil(t, save.MicrosoftMailServer)
	assert.Equal(t, 4, save.MicrosoftMailServer.ChecksPerMinute, "left out: the stored one")
	assert.NoError(t, save.ValidateForUpdate())

	named := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 3})
	named.KeepUnnamedFrom(stored)
	assert.Equal(t, 3, named.MicrosoftMailServer.ChecksPerMinute, "named: as saved")

	def := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: EmailValidationDefaultMailChecksPerMinute})
	def.KeepUnnamedFrom(stored)
	assert.Equal(t, EmailValidationDefaultMailChecksPerMinute, def.MicrosoftMailServer.ChecksPerMinute, "a default that is named is what is saved")

	// A number stored out of range reads as its default and does not fail the save that does not name it.
	bad := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true, ChecksPerMinute: 99})
	other := msBrowserSettings(&EmailValidationMicrosoftMailServer{Hotmail: true})
	other.KeepUnnamedFrom(bad)
	assert.Equal(t, 0, other.MicrosoftMailServer.ChecksPerMinute, "as it reads: 0, its default")
	assert.Equal(t, EmailValidationDefaultMailChecksPerMinute, other.MicrosoftMailServer.ChecksPerMinuteOf())
	assert.NoError(t, other.ValidateForUpdate())
}
