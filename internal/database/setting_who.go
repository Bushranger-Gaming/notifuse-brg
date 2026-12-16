package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
)

// The record of changes (docs/setting-changes.md) is written by a trigger in the database, which cannot know who is asking. Whoever writes
// one of the watched tables says it first, in the same transaction, with set_config(..., true): the values are gone when the transaction
// ends, so the next one on the same pooled connection says nothing and is written as "direct".
//
// SetChangeWho is the one place that does it, for every writer. A writer that already has a transaction calls it as its first statement; one
// that wrote with a single statement before opens a transaction with InChangeTx.

// ChangeTx is what the record needs of a transaction. Only a transaction has Commit, so a connection or a pool, where the values would be
// gone after the statement, cannot be handed over.
type ChangeTx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	Commit() error
}

// The settings the trigger reads, one statement for all of them.
const setChangeWhoSQL = `SELECT set_config('brg.who', $1, true), set_config('brg.who_name', $2, true), set_config('brg.who_kind', $3, true),
	set_config('brg.route', $4, true), set_config('brg.request_id', $5, true), set_config('brg.reason', $6, true),
	set_config('brg.workspace_id', $7, true)`

// ChangeWhoFor says who the next writes of the transaction are made by. A user or a key that the context carries is named as such; a write
// with nobody behind it is the engine's, under the name of the part that makes it, or under the name the context already gives it (AsEngine).
func ChangeWhoFor(ctx context.Context, part string) domain.ChangeWho {
	who, _ := domain.ChangeWhoFromContext(ctx)
	if (who.Kind == domain.ChangeKindUser || who.Kind == domain.ChangeKindKey || who.Kind == domain.ChangeKindEngine) && who.ID != "" {
		return who
	}
	if part == "" {
		part = "unnamed"
	}
	return domain.ChangeWho{ID: part, Kind: domain.ChangeKindEngine, Route: who.Route, RequestID: who.RequestID, Reason: who.Reason}
}

// AsEngine returns a context for what the server does by itself with a request's context in its hand: the repair of a change that could not
// be finished, which runs detached from the request but still carries its values. The writes made with it are the engine's, under the
// name of the part, and not the person's or the key's whose request it was; the route and the request id stay, so the row still says which
// request led to it. The person's name goes too: they did not make this change.
func AsEngine(ctx context.Context, part string) context.Context {
	who, _ := domain.ChangeWhoFromContext(ctx)
	return domain.WithChangeWho(ctx, domain.ChangeWho{ID: part, Kind: domain.ChangeKindEngine, Route: who.Route, RequestID: who.RequestID})
}

// SetChangeWho names who makes the next writes of tx. part names the engine's part, for a write made with no user or key behind it.
// workspaceID is the workspace whose database the transaction is on, for the tables that have no workspace column of their own; it may be
// empty in the system database.
func SetChangeWho(ctx context.Context, tx ChangeTx, workspaceID, part string) error {
	return execChangeWho(ctx, tx, workspaceID, ChangeWhoFor(ctx, part))
}

// SetMigrationWho names a migration as the one that makes the next writes of tx.
func SetMigrationWho(ctx context.Context, tx ChangeTx, version float64) error {
	return execChangeWho(ctx, tx, "", domain.ChangeWho{ID: fmt.Sprintf("v%.0f", version), Kind: domain.ChangeKindMigration})
}

func execChangeWho(ctx context.Context, tx ChangeTx, workspaceID string, who domain.ChangeWho) error {
	if _, err := tx.ExecContext(ctx, setChangeWhoSQL,
		plainChangeText(who.ID, 100), plainChangeText(who.Name, 200), string(who.Kind), plainChangeText(who.Route, 200),
		plainChangeText(who.RequestID, 64), plainChangeText(who.Reason, 500), plainChangeText(workspaceID, 64)); err != nil {
		return fmt.Errorf("failed to say who makes the change: %w", err)
	}
	return nil
}

// plainChangeText makes a text the database takes as a setting: valid UTF-8 with no NUL, and at most max characters. What a client sends
// as a route or a reason must never be the reason a save fails.
func plainChangeText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\x00", "")
	if runes := []rune(s); len(runes) > max {
		s = string(runes[:max])
	}
	return s
}

// InChangeTx runs fn in a transaction that says who makes its writes, and commits it. A failure of fn or of the commit rolls it back.
func InChangeTx(ctx context.Context, db *sql.DB, workspaceID, part string, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := SetChangeWho(ctx, tx, workspaceID, part); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}
	return nil
}
