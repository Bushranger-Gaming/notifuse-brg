package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/addresscheck"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mailResolver answers DNS from a table: the listed domains have a mail server, every other
// name is NXDOMAIN. It is the one injected seam; the rules, the cache and the services above
// it run for real.
type mailResolver map[string]bool

func (r mailResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	if r[name] {
		return []*net.MX{{Host: "mx." + name + ".", Pref: 10}}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (r mailResolver) LookupHost(_ context.Context, host string) ([]string, error) {
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

type addressCheckFixture struct {
	service      *ContactService
	repo         *mocks.MockContactRepository
	suppressions *mocks.MockEmailSuppressionRepository
	lists        *mocks.MockContactListRepository
	auth         *mocks.MockAuthService
	logger       *pkgmocks.MockLogger
	// saved holds the check results the repository was asked to store with the contacts, by address.
	saved map[string]domain.EmailCheckWrite
}

const checkWorkspace = "workspace123"

func newAddressCheckFixture(t *testing.T) *addressCheckFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	service, repo, _, auth, _, _, lists, _, _, _, _, _, logger := createContactServiceWithMocks(ctrl)
	suppressions := mocks.NewMockEmailSuppressionRepository(ctrl)
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()

	checker := addresscheck.New(mailResolver{"example.com": true, "casino.example": true})
	service.SetAddressCheck(NewAddressCheckService(checker, suppressions, repo, logger))

	return &addressCheckFixture{service: service, repo: repo, suppressions: suppressions, lists: lists, auth: auth, logger: logger, saved: map[string]domain.EmailCheckWrite{}}
}

func (f *addressCheckFixture) allowWrites(ctx context.Context) {
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), checkWorkspace).
		// The sync's key: an import by a person also reads the protecting fields, which have their
		// own tests (contact_service_protection_test.go).
		Return(ctx, &domain.User{Type: domain.UserTypeAPIKey}, &domain.UserWorkspace{
			UserID:      "user123",
			WorkspaceID: checkWorkspace,
			Role:        "member",
			Permissions: domain.UserPermissions{
				domain.PermissionResourceContacts: {Read: true, Write: true},
				domain.PermissionResourceLists:    {Read: true, Write: true},
			},
		}, nil).AnyTimes()
}

// knows tells the fixture what the workspace already knows about the addresses of the batch.
func (f *addressCheckFixture) knows(suppressed map[string]string, delivered ...string) {
	f.suppressions.EXPECT().GetMany(gomock.Any(), checkWorkspace, gomock.Any()).Return(suppressed, nil).AnyTimes()
	deliveredSet := map[string]bool{}
	for _, email := range delivered {
		deliveredSet[email] = true
	}
	f.repo.EXPECT().DeliveredEmails(gomock.Any(), checkWorkspace, gomock.Any()).Return(deliveredSet, nil).AnyTimes()
}

// capturesUpserts records the emails the bulk upsert is given and answers each as new. The check
// results come with the contacts (BulkUpsertContactsChecked, one transaction), and are recorded in
// f.saved; a call without them would fail the test, since a checked import never makes one.
func (f *addressCheckFixture) capturesUpserts() *[]string {
	var written []string
	f.repo.EXPECT().BulkUpsertContactsChecked(gomock.Any(), checkWorkspace, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, contacts []*domain.Contact, checks []domain.EmailCheckWrite) ([]domain.BulkUpsertResult, error) {
			results := make([]domain.BulkUpsertResult, 0, len(contacts))
			for _, contact := range contacts {
				written = append(written, contact.Email)
				results = append(results, domain.BulkUpsertResult{Email: contact.Email, IsNew: true})
			}
			for _, check := range checks {
				f.saved[check.Email] = check
			}
			return results, nil
		}).AnyTimes()
	return &written
}

// capturesChecks returns what was stored with the contacts, by address.
func (f *addressCheckFixture) capturesChecks() map[string]domain.EmailCheckWrite {
	return f.saved
}

// upsertsWithCheck stands in for the single checked upsert and records its result in f.saved.
func (f *addressCheckFixture) upsertsWithCheck(isNew bool) {
	f.repo.EXPECT().UpsertContactChecked(gomock.Any(), checkWorkspace, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, _ *domain.Contact, check domain.EmailCheckWrite) (bool, error) {
			f.saved[check.Email] = check
			return isNew, nil
		})
}

func TestContactService_BatchImport_RejectsInvalidAddressesAndImportsTheRest(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(map[string]string{"blocked@example.com": addresscheck.CauseBounced}, "known@example.com")
	written := f.capturesUpserts()
	saved := f.capturesChecks()

	var subscribed []string
	f.lists.EXPECT().BulkAddContactsToLists(gomock.Any(), checkWorkspace, gomock.Any(), []string{"newsletter"}, domain.ContactListStatusActive).
		DoAndReturn(func(_ context.Context, _ string, emails []string, _ []string, _ domain.ContactListStatus) error {
			subscribed = append(subscribed, emails...)
			return nil
		})

	contacts := []*domain.Contact{
		{Email: "known@example.com"},   // row 1: a delivery on record
		{Email: "Sam@Gmial.com"},       // row 2: typo of gmail.com
		{Email: "new@example.com"},     // row 3: nobody knows the mailbox
		{Email: "x@mailinator.com"},    // row 4: disposable
		{Email: "not an address"},      // row 5: syntax (the handler keeps the raw address of such a row)
		{Email: "ghost@dead.example"},  // row 6: the domain does not exist
		{Email: "blocked@example.com"}, // row 7: bounced before
		{Email: "info@example.com"},    // row 8: role address
	}

	response := f.service.BatchImportContacts(ctx, checkWorkspace, contacts, []string{"newsletter"})

	require.Empty(t, response.Error)
	// Only the rows the check lets through are written: known (valid), new and info (risky).
	assert.ElementsMatch(t, []string{"known@example.com", "new@example.com", "info@example.com"}, *written)
	assert.Len(t, response.Operations, 3)

	rejected := map[int]domain.RejectedContact{}
	for _, row := range response.Rejected {
		rejected[row.Row] = row
	}
	require.Len(t, response.Rejected, 5)
	assert.Equal(t, "typo_domain", rejected[2].ReasonCode)
	assert.Equal(t, "sam@gmial.com", rejected[2].Email)
	assert.Equal(t, "sam@gmail.com", rejected[2].Suggestion)
	assert.NotEmpty(t, rejected[2].Reason)
	assert.Equal(t, "disposable", rejected[4].ReasonCode)
	assert.Equal(t, "", rejected[4].Suggestion)
	assert.Equal(t, "syntax", rejected[5].ReasonCode)
	assert.Equal(t, "no_mail_domain", rejected[6].ReasonCode)
	assert.Equal(t, "suppressed_bounced", rejected[7].ReasonCode)

	// What the check decided is stored on the contacts that were written, and only on them.
	require.Len(t, saved, 3)
	assert.Equal(t, "valid", saved["known@example.com"].Status)
	assert.Equal(t, "delivery_history", saved["known@example.com"].Source)
	assert.Equal(t, "", saved["known@example.com"].Reason)
	assert.Equal(t, "risky", saved["new@example.com"].Status)
	assert.Equal(t, "mailbox_unknown", saved["new@example.com"].Reason)
	assert.Equal(t, "import_rules", saved["new@example.com"].Source)
	assert.Equal(t, "role", saved["info@example.com"].Reason)
	assert.False(t, saved["new@example.com"].At.IsZero())

	// Risky and valid rows are subscribed; the rejected ones never reach a list.
	assert.ElementsMatch(t, []string{"known@example.com", "new@example.com", "info@example.com"}, subscribed)
}

func TestContactService_BatchImport_AnImportOfOnlyRejectedRowsAnswersWithEveryRow(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(nil)
	// No BulkUpsertContactsChecked or BulkAddContactsToLists expectation: any call fails.

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{
		{Email: "a@gmial.com"}, {Email: "b@yahooo.com"}, {Email: "c@mailinator.com"},
	}, []string{"newsletter"})

	assert.Empty(t, response.Error, "an import in which every row is rejected is not an error")
	assert.Empty(t, response.Operations)
	require.Len(t, response.Rejected, 3)
	for i, row := range response.Rejected {
		assert.Equal(t, i+1, row.Row)
	}
	assert.Equal(t, "b@yahoo.com", response.Rejected[1].Suggestion)
}

func TestContactService_BatchImport_RejectedIsAlwaysAnArray(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(nil)
	f.capturesUpserts()
	f.capturesChecks()

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{{Email: "ok@example.com"}}, nil)

	require.NotNil(t, response.Rejected, "the answer carries `rejected: []`, not null")
	assert.Empty(t, response.Rejected)
}

func TestContactService_BatchImport_MarkOnlyImportsEverythingAndKeepsInvalidOffLists(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(map[string]string{"blocked@example.com": addresscheck.CauseComplained})
	written := f.capturesUpserts()
	saved := f.capturesChecks()

	var subscribed []string
	f.lists.EXPECT().BulkAddContactsToLists(gomock.Any(), checkWorkspace, gomock.Any(), []string{"marketing"}, domain.ContactListStatusActive).
		DoAndReturn(func(_ context.Context, _ string, emails []string, _ []string, _ domain.ContactListStatus) error {
			subscribed = append(subscribed, emails...)
			return nil
		})

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{
		{Email: "player@example.com"},
		{Email: "slip@gmial.com"},
		{Email: "temp@mailinator.com"},
		{Email: "blocked@example.com"},
		{Email: "ghost@dead.example"},
	}, []string{"marketing"}, domain.EmailCheckMarkOnly)

	require.Empty(t, response.Error)
	assert.Empty(t, response.Rejected, "mark_only never rejects a row it can store")
	assert.ElementsMatch(t,
		[]string{"player@example.com", "slip@gmial.com", "temp@mailinator.com", "blocked@example.com", "ghost@dead.example"},
		*written, "every row is imported")

	// The invalid ones are marked invalid, with their reason ...
	assert.Equal(t, "risky", saved["player@example.com"].Status)
	assert.Equal(t, "invalid", saved["slip@gmial.com"].Status)
	assert.Equal(t, "typo_domain", saved["slip@gmial.com"].Reason)
	assert.Equal(t, "disposable", saved["temp@mailinator.com"].Reason)
	assert.Equal(t, "suppressed_complained", saved["blocked@example.com"].Reason)
	assert.Equal(t, "no_mail_domain", saved["ghost@dead.example"].Reason)
	// ... and never subscribed to a marketing list.
	assert.Equal(t, []string{"player@example.com"}, subscribed)
}

func TestContactService_BatchImport_MarkOnlyCannotStoreASyntaxError(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(nil)
	written := f.capturesUpserts()
	f.capturesChecks()

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{
		{Email: "not an address"}, {Email: "ok@example.com"},
	}, nil, domain.EmailCheckMarkOnly)

	assert.Equal(t, []string{"ok@example.com"}, *written)
	require.Len(t, response.Rejected, 1, "a row that cannot be stored is reported, not dropped")
	assert.Equal(t, 1, response.Rejected[0].Row)
	assert.Equal(t, "syntax", response.Rejected[0].ReasonCode)
}

func TestContactService_BatchImport_ReadsWhatItKnowsOncePerBatch(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)

	var asked [][]string
	f.suppressions.EXPECT().GetMany(gomock.Any(), checkWorkspace, gomock.Any()).Times(1).
		DoAndReturn(func(_ context.Context, _ string, emails []string) (map[string]string, error) {
			asked = append(asked, emails)
			return nil, nil
		})
	f.repo.EXPECT().DeliveredEmails(gomock.Any(), checkWorkspace, gomock.Any()).Times(1).Return(nil, nil)
	f.capturesUpserts()
	f.capturesChecks()

	contacts := make([]*domain.Contact, 0, 300)
	for i := 0; i < 300; i++ {
		contacts = append(contacts, &domain.Contact{Email: "player" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "@Example.com"})
	}
	// The same address twice, in another case: looked up once.
	contacts = append(contacts, &domain.Contact{Email: "PLAYERAA@example.com"})

	response := f.service.BatchImportContacts(ctx, checkWorkspace, contacts, nil)

	require.Empty(t, response.Error)
	require.Len(t, asked, 1)
	assert.Len(t, asked[0], 300, "one lookup per distinct address, lower-cased")
	assert.Equal(t, "playeraa@example.com", asked[0][0])
}

func TestContactService_BatchImport_ALookupThatFailsWritesNothing(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.suppressions.EXPECT().GetMany(gomock.Any(), checkWorkspace, gomock.Any()).Return(nil, errors.New("connection reset"))
	// No BulkUpsertContacts expectation: a batch whose suppressions could not be read is not imported.

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{{Email: "a@example.com"}}, nil)

	assert.Contains(t, response.Error, "failed to check the email addresses")
	assert.Empty(t, response.Operations)
}

// The contacts and their check results are one write. A check result that cannot be stored fails
// the contacts of its chunk with it, so no contact is left stored as "unchecked" when the check
// said invalid (a mark_only import of an invalid address would otherwise be mailed), and the
// failed chunk is subscribed to nothing.
func TestContactService_BatchImport_AFailedCheckSaveFailsTheChunkNotJustTheMarker(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(nil)
	f.repo.EXPECT().BulkUpsertContactsChecked(gomock.Any(), checkWorkspace, gomock.Any(), gomock.Any()).
		Return(nil, errors.New("failed to store email check results: deadlock"))
	// No BulkUpsertContacts (the contacts are never written without their check) and no
	// BulkAddContactsToLists expectation: the failed chunk is not subscribed.

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{
		{Email: "a@example.com"}, {Email: "slip@gmial.com"},
	}, []string{"newsletter"}, domain.EmailCheckMarkOnly)

	require.Len(t, response.Operations, 2)
	for _, operation := range response.Operations {
		assert.Equal(t, domain.UpsertContactOperationError, operation.Action)
		assert.Contains(t, operation.Error, "failed to store email check results")
	}
}

// Each chunk of a large import carries the results of its own contacts and no others.
func TestContactService_BatchImport_EachChunkCarriesItsOwnChecks(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.allowWrites(ctx)
	f.knows(nil)

	var chunks [][]string
	var checkChunks [][]string
	f.repo.EXPECT().BulkUpsertContactsChecked(gomock.Any(), checkWorkspace, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, contacts []*domain.Contact, checks []domain.EmailCheckWrite) ([]domain.BulkUpsertResult, error) {
			var emails, checked []string
			results := make([]domain.BulkUpsertResult, 0, len(contacts))
			for _, contact := range contacts {
				emails = append(emails, contact.Email)
				results = append(results, domain.BulkUpsertResult{Email: contact.Email, IsNew: true})
			}
			for _, check := range checks {
				checked = append(checked, check.Email)
			}
			chunks = append(chunks, emails)
			checkChunks = append(checkChunks, checked)
			return results, nil
		}).Times(2)

	total := domain.BulkImportChunkSize + 20
	contacts := make([]*domain.Contact, 0, total)
	for i := 0; i < total; i++ {
		contacts = append(contacts, &domain.Contact{Email: fmt.Sprintf("player%04d@example.com", i)})
	}

	response := f.service.BatchImportContacts(ctx, checkWorkspace, contacts, nil)

	require.Empty(t, response.Error)
	require.Len(t, chunks, 2)
	assert.Len(t, chunks[0], domain.BulkImportChunkSize)
	assert.Len(t, chunks[1], 20)
	assert.Equal(t, chunks[0], checkChunks[0], "the first chunk's results are the first chunk's contacts")
	assert.Equal(t, chunks[1], checkChunks[1], "the second chunk's results are the second chunk's contacts")
}

func TestContactService_BatchImport_NothingIsReadBeforeTheCallerIsAllowed(t *testing.T) {
	ctx := context.Background()
	f := newAddressCheckFixture(t)
	f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), checkWorkspace).Return(ctx, nil, nil, errors.New("revoked"))
	// No suppression or delivery expectation: an unauthenticated caller cannot probe them.

	response := f.service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{{Email: "a@example.com"}}, nil)

	assert.Contains(t, response.Error, "failed to authenticate user")
}

func TestContactService_UpsertContactChecked(t *testing.T) {
	ctx := context.Background()

	t.Run("a typo domain is rejected with its suggestion and nothing is stored", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		f.knows(nil)
		// No UpsertContact expectation.

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "sam@gmial.com"})

		assert.Equal(t, domain.UpsertContactOperationRejected, result.Action)
		require.Len(t, result.Rejected, 1)
		assert.Equal(t, 1, result.Rejected[0].Row)
		assert.Equal(t, "typo_domain", result.Rejected[0].ReasonCode)
		assert.Equal(t, "sam@gmail.com", result.Rejected[0].Suggestion)
		assert.Empty(t, result.Error)
	})

	// An address that is not an address is answered by the check (reason `syntax`), in either
	// mode, as it is for an import row: it is not a failure of the call, and nothing is stored.
	for _, mode := range []struct {
		name string
		args []domain.EmailCheckMode
	}{{"enforce", nil}, {"mark_only", []domain.EmailCheckMode{domain.EmailCheckMarkOnly}}} {
		t.Run("an address that is not an address is rejected with reason syntax ("+mode.name+")", func(t *testing.T) {
			f := newAddressCheckFixture(t)
			f.allowWrites(ctx)
			f.knows(nil)
			// No UpsertContact or UpsertContactChecked expectation: nothing is stored.

			result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "Not An Address"}, mode.args...)

			assert.Equal(t, domain.UpsertContactOperationRejected, result.Action)
			require.Len(t, result.Rejected, 1)
			assert.Equal(t, 1, result.Rejected[0].Row)
			assert.Equal(t, "syntax", result.Rejected[0].ReasonCode)
			assert.Equal(t, "not an address", result.Rejected[0].Email, "the address as the check saw it, normalised")
		})
	}

	t.Run("the unchecked UpsertContact still refuses a malformed address as a failure", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)

		result := f.service.UpsertContact(ctx, checkWorkspace, &domain.Contact{Email: "not an address"})

		assert.Equal(t, domain.UpsertContactOperationError, result.Action)
		assert.Contains(t, result.Error, "invalid email format")
	})

	t.Run("with no address check wired a malformed address is still a failure", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		f.service.SetAddressCheck(nil)

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "not an address"})

		assert.Equal(t, domain.UpsertContactOperationError, result.Action)
		assert.Contains(t, result.Error, "invalid email format")
	})

	t.Run("a suppressed address is rejected", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		f.knows(map[string]string{"gone@example.com": addresscheck.CauseBounced})

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "gone@example.com"})

		assert.Equal(t, domain.UpsertContactOperationRejected, result.Action)
		assert.Equal(t, "suppressed_bounced", result.Rejected[0].ReasonCode)
	})

	t.Run("a risky address is stored and marked", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		f.knows(nil)
		saved := f.capturesChecks()
		f.upsertsWithCheck(true)
		f.repo.EXPECT().GetContactByEmail(gomock.Any(), checkWorkspace, "info@example.com").Return(&domain.Contact{Email: "info@example.com"}, nil)

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "info@example.com"})

		assert.Equal(t, domain.UpsertContactOperationCreate, result.Action)
		assert.Empty(t, result.Rejected)
		assert.Equal(t, "risky", saved["info@example.com"].Status)
		assert.Equal(t, "role", saved["info@example.com"].Reason)
	})

	t.Run("mark_only stores an invalid address, marked invalid", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		f.knows(nil)
		saved := f.capturesChecks()
		f.upsertsWithCheck(false)
		f.repo.EXPECT().GetContactByEmail(gomock.Any(), checkWorkspace, "sam@gmial.com").Return(&domain.Contact{Email: "sam@gmial.com"}, nil)

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "sam@gmial.com"}, domain.EmailCheckMarkOnly)

		assert.Equal(t, domain.UpsertContactOperationUpdate, result.Action)
		assert.Empty(t, result.Rejected)
		assert.Equal(t, "invalid", saved["sam@gmial.com"].Status)
		assert.Equal(t, "typo_domain", saved["sam@gmial.com"].Reason)
	})

	t.Run("the unchecked UpsertContact the transactional send uses never runs the check", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.allowWrites(ctx)
		// No GetMany, DeliveredEmails or UpsertContactChecked expectation: the check is not consulted,
		// so a password reset to a disposable or typo'd address is never held up by it.
		f.repo.EXPECT().UpsertContact(gomock.Any(), checkWorkspace, gomock.Any()).Return(true, nil)
		f.repo.EXPECT().GetContactByEmail(gomock.Any(), checkWorkspace, "x@mailinator.com").Return(&domain.Contact{Email: "x@mailinator.com"}, nil)

		result := f.service.UpsertContact(ctx, checkWorkspace, &domain.Contact{Email: "x@mailinator.com"})

		assert.Equal(t, domain.UpsertContactOperationCreate, result.Action)
	})

	t.Run("an unauthenticated caller learns nothing about the address", func(t *testing.T) {
		f := newAddressCheckFixture(t)
		f.auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), checkWorkspace).Return(ctx, nil, nil, errors.New("revoked"))

		result := f.service.UpsertContactChecked(ctx, checkWorkspace, &domain.Contact{Email: "sam@gmial.com"})

		assert.Equal(t, domain.UpsertContactOperationError, result.Action, "an unauthenticated caller learns nothing about the address")
	})
}

func TestContactService_WithoutAnAddressCheckTheImportIsAsItWas(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	service, repo, _, auth, _, _, _, _, _, _, _, _, _ := createContactServiceWithMocks(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), checkWorkspace).
		Return(ctx, &domain.User{Type: domain.UserTypeAPIKey}, &domain.UserWorkspace{Permissions: domain.UserPermissions{domain.PermissionResourceContacts: {Write: true}}}, nil)
	repo.EXPECT().BulkUpsertContacts(gomock.Any(), checkWorkspace, gomock.Any()).
		Return([]domain.BulkUpsertResult{{Email: "sam@gmial.com", IsNew: true}}, nil)

	response := service.BatchImportContacts(ctx, checkWorkspace, []*domain.Contact{{Email: "sam@gmial.com"}}, nil)

	assert.Empty(t, response.Rejected)
	assert.Len(t, response.Operations, 1)
}
