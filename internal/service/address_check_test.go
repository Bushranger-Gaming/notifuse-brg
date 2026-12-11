package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingChecker keeps what the service hands to the rules.
type recordingChecker struct {
	emails []string
	known  addresscheck.Known
}

func (c *recordingChecker) CheckBatch(_ context.Context, emails []string, known addresscheck.Known) []addresscheck.Result {
	c.emails = emails
	c.known = known
	results := make([]addresscheck.Result, len(emails))
	for i, email := range emails {
		results[i] = addresscheck.Result{Email: email, Status: addresscheck.StatusRisky}
	}
	return results
}

func newAddressCheckService(t *testing.T) (*AddressCheckService, *recordingChecker, *mocks.MockEmailSuppressionRepository, *mocks.MockContactRepository) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	suppressions := mocks.NewMockEmailSuppressionRepository(ctrl)
	contacts := mocks.NewMockContactRepository(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	checker := &recordingChecker{}
	return NewAddressCheckService(checker, suppressions, contacts, logger), checker, suppressions, contacts
}

func TestAddressCheckService_HandsTheWorkspacesFactsToTheRules(t *testing.T) {
	service, checker, suppressions, contacts := newAddressCheckService(t)
	ctx := context.Background()

	suppressions.EXPECT().GetMany(ctx, "ws1", []string{"gone@example.com", "new@example.com", "known@example.com"}).
		Return(map[string]string{"gone@example.com": "bounced"}, nil)
	contacts.EXPECT().DeliveredEmails(ctx, "ws1", []string{"gone@example.com", "new@example.com", "known@example.com"}).
		Return(map[string]bool{"known@example.com": true}, nil)

	results, err := service.CheckEmails(ctx, "ws1", []string{"Gone@Example.com", "new@example.com", "", "KNOWN@example.com", "new@example.com"})

	require.NoError(t, err)
	assert.Len(t, results, 5, "one result per input, in order, whatever was looked up")
	assert.Equal(t, map[string]string{"gone@example.com": "bounced"}, checker.known.Suppressed)
	assert.Equal(t, map[string]bool{"known@example.com": true}, checker.known.Delivered)
}

func TestAddressCheckService_ReadsInBatchesOfAThousand(t *testing.T) {
	service, _, suppressions, contacts := newAddressCheckService(t)
	ctx := context.Background()

	emails := make([]string, 0, 2500)
	for i := 0; i < 2500; i++ {
		emails = append(emails, fmt.Sprintf("p%d@example.com", i))
	}
	var sizes []int
	suppressions.EXPECT().GetMany(ctx, "ws1", gomock.Any()).Times(3).
		DoAndReturn(func(_ context.Context, _ string, chunk []string) (map[string]string, error) {
			sizes = append(sizes, len(chunk))
			return nil, nil
		})
	contacts.EXPECT().DeliveredEmails(ctx, "ws1", gomock.Any()).Times(3).Return(nil, nil)

	_, err := service.CheckEmails(ctx, "ws1", emails)

	require.NoError(t, err)
	assert.Equal(t, []int{1000, 1000, 500}, sizes)
}

func TestAddressCheckService_AFailedReadIsAnErrorNotAPass(t *testing.T) {
	ctx := context.Background()

	t.Run("suppressions", func(t *testing.T) {
		service, _, suppressions, _ := newAddressCheckService(t)
		suppressions.EXPECT().GetMany(ctx, "ws1", gomock.Any()).Return(nil, errors.New("reset"))

		results, err := service.CheckEmails(ctx, "ws1", []string{"a@example.com"})

		require.Error(t, err)
		assert.Nil(t, results)
		assert.Contains(t, err.Error(), "failed to read email suppressions")
	})

	t.Run("delivery history", func(t *testing.T) {
		service, _, suppressions, contacts := newAddressCheckService(t)
		suppressions.EXPECT().GetMany(ctx, "ws1", gomock.Any()).Return(nil, nil)
		contacts.EXPECT().DeliveredEmails(ctx, "ws1", gomock.Any()).Return(nil, errors.New("reset"))

		results, err := service.CheckEmails(ctx, "ws1", []string{"a@example.com"})

		require.Error(t, err)
		assert.Nil(t, results)
		assert.Contains(t, err.Error(), "failed to read delivery history")
	})
}

func TestAddressCheckService_NothingToLookUpReadsNothing(t *testing.T) {
	service, _, _, _ := newAddressCheckService(t)

	results, err := service.CheckEmails(context.Background(), "ws1", []string{"", "  "})

	require.NoError(t, err)
	assert.Len(t, results, 2)
}
