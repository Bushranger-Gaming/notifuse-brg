package service

import (
	"context"
	"errors"
	"testing"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// The page's "about so many a day" counts the hours the domain's own night pause leaves open: its
// own setting first, the workspace's when it has none or the settings cannot be read.
func TestSenderDomainServiceListPaceCountsTheOpenHours(t *testing.T) {
	never := []domain.NightPauseRow{{Kind: domain.NightPauseKindSender, Ref: "mail.example.com", Mode: domain.NightPauseModeNever}}
	from, to := "22:00", "10:00"
	half := []domain.NightPauseRow{{Kind: domain.NightPauseKindSender, Ref: "mail.example.com", Mode: domain.NightPauseModeHours, From: &from, To: &to}}
	for _, c := range []struct {
		what string
		rows []domain.NightPauseRow
		err  error
		want string
	}{
		{"follows the workspace, 01:00 to 08:00", nil, nil, "About 1,020 a day"},
		{"never pauses", never, nil, "About 1,440 a day"},
		{"its own twelve hours over midnight", half, nil, "About 720 a day"},
		{"the settings cannot be read", nil, errors.New("down"), "About 1,020 a day"},
	} {
		f := newSenderDomainFixture(t)
		f.workspace = senderDomainWorkspace()
		f.workspace.Integrations[0].EmailProvider.RateLimitPerMinute = 1
		record := warmingRecordOfDay("mail.example.com", 15)
		f.records = map[string]*domain.SenderDomain{record.Domain: record}
		night := mocks.NewMockNightPauseRepository(gomock.NewController(t))
		night.EXPECT().List(gomock.Any(), gomock.Any()).Return(c.rows, c.err)
		f.service.SetNightPauseRepo(night)
		f.authenticate(context.Background(), member("owner"), domain.UserTypeUser)
		f.holdWorkspace()
		f.holdRecords()

		views, err := f.service.List(context.Background(), senderDomainWorkspaceID)

		require.NoError(t, err, c.what)
		view := viewOf(views, "mail.example.com")
		assert.Equal(t, domain.SenderLimitProvider, view.BindingLimit, c.what)
		assert.Contains(t, view.BindingLimitText, c.want, c.what)
	}
}
