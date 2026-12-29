package storage

import (
	"context"
	"database/sql"
	"fmt"
)

// TxBeginner opens a transaction: a *sql.DB.
type TxBeginner interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// WholeSetRead runs fn in a read-only PostgreSQL transaction that plans its
// joins as hash joins, for a read that aggregates a project's whole block set
// or decision ledger.
//
// Such a read joins every row of one table to its partner rows in another,
// which a hash join answers in one pass at any size. The planner picks the
// join from its statistics, and right after a large push those still describe
// the project as a handful of rows. It then chose a nested loop or a merge
// join on one key of a two-key join, which compared every block of a file with
// every decision of it: 23 million rows filtered for 4,800 decisions, about
// four seconds for the context map, until autovacuum analyzed the tables
// (#4095). Turning the other two join methods off for the transaction leaves
// the hash join, whatever the statistics say. Correlated subqueries are not
// joins and still use their indexes.
//
// A join method turned off still costs its plan a fixed penalty of ten
// billion, which passes every threshold for compiling the query, so a
// database with JIT compilation on spent about a second compiling a read
// that runs in a quarter of that. The transaction turns JIT off too.
func WholeSetRead(ctx context.Context, db TxBeginner, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("storage: begin whole-set read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, planWholeSets); err != nil {
		return fmt.Errorf("storage: plan whole-set read: %w", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const (
	// planWholeSets sets how WholeSetRead plans, until the transaction ends.
	planWholeSets = `SELECT set_config(s, 'off', true) FROM unnest(ARRAY['enable_nestloop', 'enable_mergejoin', 'jit']) s`
	// planAsBefore sets the three back to what the session has.
	planAsBefore = `SELECT set_config(s, NULL, true) FROM unnest(ARRAY['enable_nestloop', 'enable_mergejoin', 'jit']) s`
)

// WholeSetPlan runs reads that fn makes on a transaction that is open already,
// planned as WholeSetRead plans. The statements after it are planned as before.
// After an error of fn the settings stay, because the caller rolls back.
func WholeSetPlan(ctx context.Context, tx Execer, fn func() error) error {
	if _, err := tx.ExecContext(ctx, planWholeSets); err != nil {
		return fmt.Errorf("storage: plan whole-set read: %w", err)
	}
	if err := fn(); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, planAsBefore); err != nil {
		return fmt.Errorf("storage: plan as before a whole-set read: %w", err)
	}
	return nil
}
