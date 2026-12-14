package database

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// Who a write is made by, as the database layer names it (docs/setting-changes.md): a user or a key that the context carries, else the engine
// under the name of a part, with the route and the request id of the request kept in both cases.
func TestChangeWhoFor(t *testing.T) {
	route := domain.ChangeWho{Route: "/api/x", RequestID: "req-1", Reason: "why"}
	withActor := func(id, userType string) context.Context {
		return domain.WithChangeActor(domain.WithChangeWho(context.Background(), route), id, userType)
	}

	t.Run("a user", func(t *testing.T) {
		who := ChangeWhoFor(withActor("user-1", "user"), "part")
		assert.Equal(t, domain.ChangeWho{ID: "user-1", Kind: domain.ChangeKindUser, Route: "/api/x", RequestID: "req-1", Reason: "why"}, who)
	})
	t.Run("a key", func(t *testing.T) {
		who := ChangeWhoFor(withActor("key-1", string(domain.UserTypeAPIKey)), "part")
		assert.Equal(t, domain.ChangeKindKey, who.Kind)
		assert.Equal(t, "key-1", who.ID)
	})
	t.Run("nobody: the engine, under the part's name, with the route of the request", func(t *testing.T) {
		who := ChangeWhoFor(domain.WithChangeWho(context.Background(), route), "warmup_judging")
		assert.Equal(t, domain.ChangeKindEngine, who.Kind)
		assert.Equal(t, "warmup_judging", who.ID)
		assert.Equal(t, "/api/x", who.Route)
		assert.Equal(t, "req-1", who.RequestID)
	})
	t.Run("a context with nothing in it, and no part", func(t *testing.T) {
		who := ChangeWhoFor(context.Background(), "")
		assert.Equal(t, domain.ChangeKindEngine, who.Kind)
		assert.Equal(t, "unnamed", who.ID)
	})
	t.Run("a user with no id is nobody", func(t *testing.T) {
		who := ChangeWhoFor(domain.WithChangeWho(context.Background(), domain.ChangeWho{Kind: domain.ChangeKindUser}), "part")
		assert.Equal(t, domain.ChangeKindEngine, who.Kind)
		assert.Equal(t, "part", who.ID)
	})
}

// What the server repairs by itself is the engine's, whoever's request it holds in its hand: the person is dropped, the part is the name, and
// the route and the request id stay. The write that follows names the engine whatever part its repository gives it.
func TestAsEngine(t *testing.T) {
	owner := domain.ChangeWho{ID: "user-1", Kind: domain.ChangeKindUser, Name: "owner@example.test", Route: "/api/automations.update", RequestID: "req-1", Reason: "a reason"}
	ctx := AsEngine(domain.WithChangeWho(context.Background(), owner), domain.ChangePartFlowRestore)

	who, ok := domain.ChangeWhoFromContext(ctx)
	require.True(t, ok)
	assert.Equal(t, domain.ChangeWho{ID: domain.ChangePartFlowRestore, Kind: domain.ChangeKindEngine, Route: "/api/automations.update", RequestID: "req-1"}, who)

	named := ChangeWhoFor(ctx, domain.ChangePartAutomation)
	assert.Equal(t, domain.ChangeKindEngine, named.Kind)
	assert.Equal(t, domain.ChangePartFlowRestore, named.ID, "the part the context names wins over the one the repository gives")
	assert.Empty(t, named.Name)

	t.Run("without a request in its hand", func(t *testing.T) {
		who, _ := domain.ChangeWhoFromContext(AsEngine(context.Background(), "part"))
		assert.Equal(t, domain.ChangeWho{ID: "part", Kind: domain.ChangeKindEngine}, who)
	})
}

// The one statement that says who: every setting, in the transaction, and the engine's name for a write with nobody behind it.
func TestSetChangeWho_SaysWhoInTheTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs("user-1", "owner@example.test", "user", "/api/x", "req-1", "a reason", "ws1").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs("bounce_stop", "", "engine", "", "", "", "ws1").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SELECT set_config\('brg\.who'`).
		WithArgs("v7", "", "migration", "", "", "", "").
		WillReturnResult(sqlmock.NewResult(0, 0))

	tx, err := db.Begin()
	require.NoError(t, err)
	ctx := domain.WithChangeActorName(domain.WithChangeActor(domain.WithChangeReason(domain.WithChangeWho(context.Background(),
		domain.ChangeWho{Route: "/api/x", RequestID: "req-1"}), "a reason"), "user-1", "user"), "owner@example.test")
	require.NoError(t, SetChangeWho(ctx, tx, "ws1", "part"))
	require.NoError(t, SetChangeWho(context.Background(), tx, "ws1", domain.ChangePartBounceStop))
	require.NoError(t, SetMigrationWho(context.Background(), tx, 7.0))
	assert.NoError(t, mock.ExpectationsWereMet())
}
