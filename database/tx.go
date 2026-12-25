package database

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/jmoiron/sqlx"
)

// WithTxContext runs fn inside a transaction on db: it commits when fn
// returns nil, and rolls back when fn returns an error or panics.
//
// ctx governs the whole transaction, not just the BEGIN: when it ends,
// database/sql rolls the transaction back at once and releases its row
// locks, and later statements fail. Fiber's request context never ends on
// its own, so it needs server.Deadline to bound a transaction at all.
//
// On SQL Server, end ctx by a deadline rather than a cancel. go-mssqldb
// v1.12.0 hands the connection of a cancelled transaction back before the
// server has answered its rollback, and the next query on it can fail with
// "EOF"; after a deadline it closes the connection instead.
//
// opts nil keeps the engine's default isolation level: READ COMMITTED on
// SQL Server, REPEATABLE READ on MySQL's InnoDB. Two options work on one
// engine only and fail at BEGIN on the other: LevelSnapshot is SQL
// Server's, and needs ALLOW_SNAPSHOT_ISOLATION on the database, and
// ReadOnly is MySQL's. MySQL sets a level in its own round trip before
// START TRANSACTION, so if the start fails, the level stays armed on the
// pooled connection for whichever transaction takes it next.
//
// Transactions do not nest. Calling WithTxContext inside fn takes a second
// connection, which waits on the outer transaction's locks until the lock
// timeout. Pass the *sqlx.Tx down instead, through each repository's own
// WithTx:
//
//	err := database.WithTxContext(ctx, db, nil, func(tx *sqlx.Tx) error {
//	    if err := repoA.WithTx(tx).Delete(ctx, id); err != nil {
//	        return err
//	    }
//	    return repoB.WithTx(tx).Delete(ctx, id)
//	})
//
// The error is fn's, or Commit's, as it came, so errors.Is still finds a
// caller's own sentinel; only a failed BEGIN is wrapped, as "begin tx". A
// panic in fn rolls back and is re-raised unchanged, so a recovered panic
// does not leave the connection, and its locks, checked out for good.
func WithTxContext(
	ctx context.Context,
	db *sqlx.DB,
	opts *sql.TxOptions,
	fn func(tx *sqlx.Tx) error,
) (err error) {
	// := assigns the named result here, which the deferred rollback reads.
	tx, err := db.BeginTxx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
