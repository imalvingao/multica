package collabv1

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type contextTxKey struct{}

// withContextTx makes the request transaction visible to every DB-backed
// collabv1 store operating on the request context.
func withContextTx(ctx context.Context, tx pgx.Tx) context.Context {
	if tx == nil {
		return ctx
	}
	return context.WithValue(ctx, contextTxKey{}, tx)
}

func contextTxFrom(ctx context.Context) pgx.Tx {
	tx, _ := ctx.Value(contextTxKey{}).(pgx.Tx)
	return tx
}

// contextTxDB routes statements through the active request transaction when
// one is present in ctx. Stores built over it join the middleware's
// idempotency transaction instead of committing business writes separately
// from the stored replay response.
type contextTxDB struct {
	db PeopleDB
}

func bindTxDB(db PeopleDB) PeopleDB {
	if db == nil {
		return nil
	}
	if _, ok := db.(*contextTxDB); ok {
		return db
	}
	// An explicitly supplied transaction takes precedence over any ambient
	// request transaction in ctx (for example nested readers built from tx).
	if _, ok := db.(pgx.Tx); ok {
		return db
	}
	return &contextTxDB{db: db}
}

func (d *contextTxDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.Exec(ctx, sql, args...)
	}
	return d.db.Exec(ctx, sql, args...)
}

func (d *contextTxDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.Query(ctx, sql, args...)
	}
	return d.db.Query(ctx, sql, args...)
}

func (d *contextTxDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.QueryRow(ctx, sql, args...)
	}
	return d.db.QueryRow(ctx, sql, args...)
}

// Begin joins the request transaction when present by opening a pgx pseudo
// nested transaction (savepoint), so a store's inner commit releases only its
// savepoint and an inner rollback undoes only that store's partial writes while
// leaving the outer request transaction usable for audit/error handling.
// Non-transactional DB fakes keep working through a passthrough transaction.
func (d *contextTxDB) Begin(ctx context.Context) (pgx.Tx, error) {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.Begin(ctx)
	}
	if beginner, ok := d.db.(planningTxBeginner); ok {
		return beginner.Begin(ctx)
	}
	return &passthroughTx{db: d}, nil
}

type boundTxStarter struct {
	tx PGTxBeginner
}

func bindTxStarter(tx PGTxBeginner) PGTxBeginner {
	if tx == nil {
		return nil
	}
	if _, ok := tx.(*boundTxStarter); ok {
		return tx
	}
	return &boundTxStarter{tx: tx}
}

func (b *boundTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	if tx := contextTxFrom(ctx); tx != nil {
		return tx.Begin(ctx)
	}
	if b == nil || b.tx == nil {
		return nil, errors.New("collabv1: transaction starter unavailable")
	}
	return b.tx.Begin(ctx)
}

// passthroughTx preserves the previous non-transactional behavior for minimal
// fake DBs that do not implement Begin.
type passthroughTx struct {
	pgx.Tx
	db *contextTxDB
}

func (t *passthroughTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.db.Exec(ctx, sql, args...)
}

func (t *passthroughTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.db.Query(ctx, sql, args...)
}

func (t *passthroughTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.db.QueryRow(ctx, sql, args...)
}

func (t *passthroughTx) Commit(context.Context) error   { return nil }
func (t *passthroughTx) Rollback(context.Context) error { return nil }
func (t *passthroughTx) Begin(context.Context) (pgx.Tx, error) {
	return t, nil
}
