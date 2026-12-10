package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestContactListSuppress pins the guards of POST /api/contactLists.suppress, the
// endpoint automated suppressors (provider hard bounces, complaints, and an
// unsubscribe that cannot be tied to one list) use instead of
// contactLists.updateStatus. The old read-then-write pattern applied a bounce to a row
// whose player had unsubscribed in between — and a later re-enable then restored active,
// mailing an opted-out player — and it revived soft-deleted memberships, because
// updateStatus writes deleted_at = NULL unconditionally.
//
// Run it against Postgres and Mailpit with:
//
//	go test -tags integration,licdev ./tests/integration/ -run TestContactListSuppress -count=1
//
// (all 8 subtests green on Postgres 17 on 10 Dec 2026).
func TestContactListSuppress(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspace.ID, "owner"))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspace.ID)

	workspaceDB, err := factory.GetWorkspaceDB(workspace.ID)
	require.NoError(t, err)

	listA, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)
	listB, err := factory.CreateList(workspace.ID)
	require.NoError(t, err)

	// member registers a fresh address on both lists with the given status and returns
	// the address, so each subtest works on rows only it made.
	member := func(t *testing.T, status domain.ContactListStatus) string {
		t.Helper()
		email := fmt.Sprintf("suppress-%s@example.com", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		for _, listID := range []string{listA.ID, listB.ID} {
			_, err = factory.CreateContactList(workspace.ID,
				testutil.WithContactListEmail(email),
				testutil.WithContactListListID(listID),
				testutil.WithContactListStatus(status))
			require.NoError(t, err)
		}
		return email
	}

	rowState := func(t *testing.T, email, listID string) (domain.ContactListStatus, bool) {
		t.Helper()
		var status string
		var deletedAt *time.Time
		require.NoError(t, workspaceDB.QueryRowContext(context.Background(),
			`SELECT status, deleted_at FROM contact_lists WHERE email = $1 AND list_id = $2`, email, listID).
			Scan(&status, &deletedAt))
		return domain.ContactListStatus(status), deletedAt != nil
	}

	suppress := func(t *testing.T, status string, emails ...string) domain.SuppressContactListsResult {
		t.Helper()
		resp, err := client.Post("/api/contactLists.suppress", map[string]interface{}{
			"workspace_id": workspace.ID,
			"emails":       emails,
			"status":       status,
		})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, "suppress: %s", body)

		var result domain.SuppressContactListsResult
		require.NoError(t, json.Unmarshal(body, &result))
		return result
	}

	t.Run("a bounced write takes an active row on every list", func(t *testing.T) {
		email := member(t, domain.ContactListStatusActive)

		result := suppress(t, "bounced", email)

		assert.Equal(t, int64(2), result.Updated)
		assert.Equal(t, 1, result.Emails)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, deleted := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusBounced, status)
			assert.False(t, deleted)
		}

		// The suppression reaches the timeline the same way a normal status change does
		events, err := factory.GetContactTimelineEvents(workspace.ID, email, "list.bounced")
		require.NoError(t, err)
		assert.Len(t, events, 2, "one timeline row per list the suppression took")
	})

	t.Run("an unsubscribed row keeps the opt-out", func(t *testing.T) {
		email := member(t, domain.ContactListStatusUnsubscribed)

		result := suppress(t, "bounced", email)

		assert.Equal(t, int64(0), result.Updated)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, _ := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusUnsubscribed, status)
		}
	})

	t.Run("a removed row stays removed and keeps its status", func(t *testing.T) {
		email := member(t, domain.ContactListStatusActive)
		_, err := workspaceDB.ExecContext(context.Background(),
			`UPDATE contact_lists SET deleted_at = $1 WHERE email = $2 AND list_id = $3`,
			time.Now().UTC(), email, listA.ID)
		require.NoError(t, err)

		result := suppress(t, "bounced", email)

		// Only the live row on list B took the bounce; the removed one is untouched.
		assert.Equal(t, int64(1), result.Updated)
		status, deleted := rowState(t, email, listA.ID)
		assert.Equal(t, domain.ContactListStatusActive, status, "a removed row's status is unchanged")
		assert.True(t, deleted, "the suppression must not revive the removal")
	})

	t.Run("a complained write escalates a bounced row", func(t *testing.T) {
		email := member(t, domain.ContactListStatusBounced)

		result := suppress(t, "complained", email)

		assert.Equal(t, int64(2), result.Updated)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, _ := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusComplained, status)
		}
	})

	t.Run("a complained row survives a bounced write", func(t *testing.T) {
		email := member(t, domain.ContactListStatusComplained)

		result := suppress(t, "bounced", email)

		assert.Equal(t, int64(0), result.Updated)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, _ := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusComplained, status)
		}
	})

	t.Run("a mixed-case address in the request matches the stored row", func(t *testing.T) {
		email := fmt.Sprintf("Suppress-%s@Example.COM", uuid.New().String()[:8])
		_, err := factory.CreateContact(workspace.ID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		_, err = factory.CreateContactList(workspace.ID,
			testutil.WithContactListEmail(email),
			testutil.WithContactListListID(listA.ID),
			testutil.WithContactListStatus(domain.ContactListStatusActive))
		require.NoError(t, err)

		result := suppress(t, "bounced", email)

		assert.Equal(t, int64(1), result.Updated)
		status, _ := rowState(t, email, listA.ID)
		assert.Equal(t, domain.ContactListStatusBounced, status)
	})

	t.Run("an unsubscribed write takes an active row on every list", func(t *testing.T) {
		email := member(t, domain.ContactListStatusActive)

		result := suppress(t, "unsubscribed", email)

		assert.Equal(t, int64(2), result.Updated)
		assert.Equal(t, 1, result.Emails)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, deleted := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusUnsubscribed, status)
			assert.False(t, deleted)
		}

		// The opt-out reaches the timeline the same way a normal status change does
		events, err := factory.GetContactTimelineEvents(workspace.ID, email, "list.unsubscribed")
		require.NoError(t, err)
		assert.Len(t, events, 2, "one timeline row per list the opt-out took")
	})

	t.Run("an unsubscribed write escalates a bounced row", func(t *testing.T) {
		email := member(t, domain.ContactListStatusBounced)

		result := suppress(t, "unsubscribed", email)

		// An opt-out is the player's choice and wins over a bounce.
		assert.Equal(t, int64(2), result.Updated)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, _ := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusUnsubscribed, status)
		}
	})

	t.Run("a complained row survives an unsubscribed write", func(t *testing.T) {
		email := member(t, domain.ContactListStatusComplained)

		result := suppress(t, "unsubscribed", email)

		assert.Equal(t, int64(0), result.Updated)
		for _, listID := range []string{listA.ID, listB.ID} {
			status, _ := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusComplained, status)
		}
	})

	t.Run("a removed row stays removed and keeps its status under an unsubscribed write", func(t *testing.T) {
		email := member(t, domain.ContactListStatusBounced)
		_, err := workspaceDB.ExecContext(context.Background(),
			`UPDATE contact_lists SET deleted_at = $1 WHERE email = $2 AND list_id = $3`,
			time.Now().UTC(), email, listA.ID)
		require.NoError(t, err)

		result := suppress(t, "unsubscribed", email)

		// Only the live row on list B took the opt-out; the removed one is untouched.
		assert.Equal(t, int64(1), result.Updated)
		status, deleted := rowState(t, email, listA.ID)
		assert.Equal(t, domain.ContactListStatusBounced, status, "a removed row's status is unchanged")
		assert.True(t, deleted, "the opt-out must not revive the removal")
	})

	t.Run("an already unsubscribed row is not rewritten", func(t *testing.T) {
		email := member(t, domain.ContactListStatusUnsubscribed)

		result := suppress(t, "unsubscribed", email)

		assert.Equal(t, int64(0), result.Updated, "the updated count excludes the already-unsubscribed rows")
		for _, listID := range []string{listA.ID, listB.ID} {
			status, deleted := rowState(t, email, listID)
			assert.Equal(t, domain.ContactListStatusUnsubscribed, status)
			assert.False(t, deleted)
		}
	})

	t.Run("an unknown address is not an error", func(t *testing.T) {
		result := suppress(t, "bounced", fmt.Sprintf("nobody-%s@example.com", uuid.New().String()[:8]))

		assert.Equal(t, int64(0), result.Updated)
		assert.Equal(t, 1, result.Emails)
	})

	t.Run("a status other than bounced, complained or unsubscribed is refused", func(t *testing.T) {
		resp, err := client.Post("/api/contactLists.suppress", map[string]interface{}{
			"workspace_id": workspace.ID,
			"emails":       []string{"test@example.com"},
			"status":       "active",
		})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}
