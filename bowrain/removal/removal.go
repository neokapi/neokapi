// Package removal deletes what a deleted workspace, a deleted project and a deleted
// account leave behind.
//
// auth.DeleteWorkspace closes a workspace in one transaction and writes a
// WorkspaceDeletion. From then on nobody has access. The Remover of the worker
// takes the deletion from there: it ends the subscription, takes the
// publications down, and deletes the files and the rows. Every step can run
// again and finds only what is left, so an attempt that stops in the middle
// leaves nothing half open: the next one continues.
//
// An attempt that leaves nothing behind is repeated for a day (settleFor). A
// request, a job or an event from Stripe that was on its way when the workspace
// closed can still write a row, and a later attempt deletes it.
//
// auth.EmptyAccount writes an AccountDeletion, and the Remover deletes the rows of
// the person in the same way (people.go). It deletes the files of a deleted project too
// (projects.go).
package removal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/storage"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

const (
	// lookEvery is how often the worker looks for a deletion.
	lookEvery = 15 * time.Second
	// hold keeps a deletion from a second worker. It is renewed between the steps
	// and is longer than the longest of them, which takes the publications down
	// (delivery.TakeWorkspaceDown). It is how long a deletion waits after a worker
	// that crashed.
	hold = 20 * time.Minute
	// repeatEvery and settleFor are how often and for how long an empty
	// workspace is looked at again.
	repeatEvery = time.Hour
	settleFor   = 24 * time.Hour
	// The wait after a failed attempt doubles from firstWait to maxWait.
	firstWait = time.Minute
	maxWait   = time.Hour
	// tellAfter is the number of failed attempts in a row that is reported as
	// an error.
	tellAfter = 5
	// batch is the number of rows deleted at once.
	batch = 5000
)

// Deletions is the bookkeeping of the deletions. auth.PostgresAuthStore
// implements it.
type Deletions interface {
	NextWorkspaceDeletion(ctx context.Context, hold time.Duration) (*auth.WorkspaceDeletion, error)
	HoldWorkspaceDeletion(ctx context.Context, id string, hold time.Duration) error
	AddToDeletion(ctx context.Context, id string, projectIDs, customerIDs []string) (*auth.WorkspaceDeletion, error)
	RetryWorkspaceDeletion(ctx context.Context, id string, cause error, wait time.Duration) error
	RepeatWorkspaceDeletion(ctx context.Context, id string, wait time.Duration) error
	FinishWorkspaceDeletion(ctx context.Context, id string) error
}

// Payments ends what a customer pays for. billing.StripeClient implements it.
type Payments interface {
	EndCustomer(ctx context.Context, customerID string) error
	// ReplaceEmail gives a customer another email address, if it has the former one.
	ReplaceEmail(ctx context.Context, customerID, former, email string) error
}

// Remover deletes what deleted workspaces and deleted accounts leave behind.
type Remover struct {
	// DB holds the tables of every store.
	DB        *storage.PgDB
	Deletions Deletions
	Accounts  Accounts
	// Files is nil on a worker without a file store. A workspace with files
	// then stays unfinished.
	Files corestorage.BlobStore
	// Payments is nil on a worker without a key for Stripe. A workspace with a
	// customer there then stays unfinished.
	Payments Payments
	// TakeDown takes the publications of a workspace down, and first is set until
	// it has worked once. It is nil on a worker that publishes nothing.
	TakeDown func(ctx context.Context, workspaceID string, first bool) error

	now func() time.Time
}

// Run deletes what is due until ctx ends.
func (r *Remover) Run(ctx context.Context) error {
	ticker := time.NewTicker(lookEvery)
	defer ticker.Stop()
	for {
		_ = observe.Contain(ctx, "workspace removal", func() error {
			r.Sweep(ctx)
			return nil
		})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Sweep makes one attempt at every deletion that is due.
func (r *Remover) Sweep(ctx context.Context) {
	for _, next := range []func(context.Context) (*work, error){r.nextProject, r.nextWorkspace, r.nextAccount} {
		for ctx.Err() == nil {
			w, err := next(ctx)
			if err != nil {
				slog.WarnContext(ctx, "cannot read what was deleted", "error", err)
				break
			}
			if w == nil {
				break
			}
			r.attempt(ctx, w)
		}
	}
}

// work is one deletion that is due, with its steps and its bookkeeping.
type work struct {
	// what is project, workspace or account.
	what, id    string
	requestedAt time.Time
	emptiedAt   *time.Time
	attempts    int
	steps       func(ctx context.Context) error
	hold        func(ctx context.Context, id string, hold time.Duration) error
	retry       func(ctx context.Context, id string, cause error, wait time.Duration) error
	repeat      func(ctx context.Context, id string, wait time.Duration) error
	finish      func(ctx context.Context, id string) error
}

func (r *Remover) nextWorkspace(ctx context.Context) (*work, error) {
	d, err := r.Deletions.NextWorkspaceDeletion(ctx, hold)
	if d == nil || err != nil {
		return nil, err
	}
	return r.workspaceWork(d), nil
}

func (r *Remover) workspaceWork(d *auth.WorkspaceDeletion) *work {
	return &work{
		what: "workspace", id: d.WorkspaceID, requestedAt: d.RequestedAt, emptiedAt: d.EmptiedAt, attempts: d.Attempts,
		steps: func(ctx context.Context) error { return r.remove(ctx, d) },
		hold:  r.Deletions.HoldWorkspaceDeletion, retry: r.Deletions.RetryWorkspaceDeletion,
		repeat: r.Deletions.RepeatWorkspaceDeletion, finish: r.Deletions.FinishWorkspaceDeletion,
	}
}

// attempt runs the steps of one deletion and records the result.
func (r *Remover) attempt(ctx context.Context, w *work) {
	err := observe.Contain(ctx, w.what+" removal", func() error { return w.steps(ctx) })
	// The worker is stopping. The next one continues at once.
	if ctx.Err() != nil {
		stopped, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := w.hold(stopped, w.id, 0); err != nil {
			slog.WarnContext(stopped, "cannot release a deletion", "what", w.what, "id", w.id, "error", err)
		}
		return
	}
	switch {
	case errors.Is(err, auth.ErrDeletionFinished):
		// This attempt took longer than hold, and another worker finished it.
		slog.InfoContext(ctx, "a deletion was finished by another worker", "what", w.what, "id", w.id)
		return
	case errors.Is(err, auth.ErrAccountInUse):
		slog.InfoContext(ctx, "the person kept the account", "id", w.id)
		return
	case errors.Is(err, errAbandoned), errors.Is(err, errAgain):
		// It is due again at once.
		return
	case errors.Is(err, errOpen):
		err = w.hold(ctx, w.id, repeatEvery)
	case err != nil:
		report := slog.WarnContext
		if w.attempts+1 >= tellAfter {
			report = slog.ErrorContext
		}
		report(ctx, "a deletion is not finished yet", "what", w.what, "id", w.id, "attempts", w.attempts+1, "error", err)
		err = w.retry(ctx, w.id, err, waitAfter(w.attempts))
	case r.clock().Sub(w.requestedAt) < settleFor:
		if w.emptiedAt == nil {
			slog.InfoContext(ctx, "nothing is left of what was deleted", "what", w.what, "id", w.id)
		}
		err = w.repeat(ctx, w.id, repeatEvery)
	default:
		err = w.finish(ctx, w.id)
	}
	if err != nil {
		slog.WarnContext(ctx, "cannot record an attempt at a deletion", "what", w.what, "id", w.id, "error", err)
	}
}

func (r *Remover) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// waitAfter is the wait before the next attempt, after a number of failed ones.
func waitAfter(failed int) time.Duration {
	wait := firstWait
	for range failed {
		if wait *= 2; wait >= maxWait {
			return maxWait
		}
	}
	return wait
}

// remove runs the steps. One that fails does not stop the others, except that the
// rows that a step finds its work in stay until it is done.
func (r *Remover) remove(ctx context.Context, d *auth.WorkspaceDeletion) error {
	if err := r.check(ctx, d); err != nil {
		return err
	}
	d, err := r.collect(ctx, d)
	if err != nil {
		return err
	}
	paid := r.endPayments(ctx, d)
	down := r.takeDown(ctx, d)
	if err := r.renew(ctx, d); err != nil {
		return errors.Join(paid, down, err)
	}
	if err := r.deleteFiles(ctx, d); err != nil {
		return errors.Join(paid, down, err)
	}
	return errors.Join(paid, down, r.deleteRows(ctx, d))
}

// check rejects a deletion that would reach the rows of another workspace: one that
// is not complete, or one whose id or key is the id or the key of a workspace that
// exists. auth.CreateWorkspace gives out neither before the deletion is finished.
func (r *Remover) check(ctx context.Context, d *auth.WorkspaceDeletion) error {
	if err := complete(d); err != nil {
		return err
	}
	var shared bool
	if err := r.DB.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = ANY($1) OR COALESCE(NULLIF(store_key, ''), slug) = ANY($1))`,
		[]string{d.WorkspaceID, d.StoreKey}).Scan(&shared); err != nil {
		return fmt.Errorf("look for a workspace with the same key: %w", err)
	}
	if shared {
		return errors.New("another workspace has the id or the key of the deleted one")
	}
	return nil
}

// complete rejects a deletion without an id or a key, and one with an empty value
// in a list. Rows that belong to no workspace or to no project have an empty value
// there.
func complete(d *auth.WorkspaceDeletion) error {
	if d.WorkspaceID == "" || d.StoreKey == "" {
		return errors.New("the deletion has no id or no key of a workspace")
	}
	if slices.Contains(d.ProjectIDs, "") {
		return errors.New("the deletion has an empty project")
	}
	if slices.ContainsFunc(d.Addresses, func(had auth.AddressStay) bool { return had.Slug == "" }) {
		return errors.New("the deletion has an empty address")
	}
	return nil
}

// collect adds the projects and the customers that the workspace has rows for to
// its deletion. They are in the deletion before the first row is deleted.
func (r *Remover) collect(ctx context.Context, d *auth.WorkspaceDeletion) (*auth.WorkspaceDeletion, error) {
	projects, err := r.strings(ctx, `SELECT id FROM projects WHERE workspace_id = $1`, d.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the projects of a deleted workspace: %w", err)
	}
	customers, err := r.strings(ctx,
		`SELECT stripe_customer_id FROM subscriptions WHERE workspace_id = $1 AND stripe_customer_id <> ''`, d.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("list the customers of a deleted workspace: %w", err)
	}
	return r.Deletions.AddToDeletion(ctx, d.WorkspaceID, projects, customers)
}

func (r *Remover) endPayments(ctx context.Context, d *auth.WorkspaceDeletion) error {
	var failed []error
	for _, customer := range d.CustomerIDs {
		if r.Payments == nil {
			return errors.New("the workspace has a customer in Stripe, and this worker has no key for Stripe")
		}
		if err := r.Payments.EndCustomer(ctx, customer); err != nil {
			failed = append(failed, fmt.Errorf("end the payments of %s: %w", customer, err))
		}
	}
	return errors.Join(failed...)
}

func (r *Remover) takeDown(ctx context.Context, d *auth.WorkspaceDeletion) error {
	if r.TakeDown == nil {
		return nil
	}
	if err := r.TakeDown(ctx, d.WorkspaceID, d.EmptiedAt == nil); err != nil {
		return fmt.Errorf("take the publications down: %w", err)
	}
	return nil
}

// renew holds the deletion for a further time.
func (r *Remover) renew(ctx context.Context, d *auth.WorkspaceDeletion) error {
	return r.Deletions.HoldWorkspaceDeletion(ctx, d.WorkspaceID, hold)
}

// deleteRows empties the tables and deletes the projects, each with everything a
// foreign key ties to it.
func (r *Remover) deleteRows(ctx context.Context, d *auth.WorkspaceDeletion) error {
	for _, t := range tables {
		// The rows that these are found through go with the projects.
		if t.name == auditLog {
			if err := r.deleteProjects(ctx, d); err != nil {
				return err
			}
		}
		if err := r.empty(ctx, t, d); err != nil {
			return fmt.Errorf("empty %s: %w", t.name, err)
		}
	}
	return nil
}

func (r *Remover) deleteProjects(ctx context.Context, d *auth.WorkspaceDeletion) error {
	for _, id := range d.ProjectIDs {
		if err := r.renew(ctx, d); err != nil {
			return err
		}
		if _, err := r.DB.ExecContext(ctx, `DELETE FROM projects WHERE id = $1 AND workspace_id = $2`, id, d.WorkspaceID); err != nil {
			return fmt.Errorf("delete project %s: %w", id, err)
		}
	}
	return nil
}

// empty deletes the rows of the workspace from a table, a batch at a time.
func (r *Remover) empty(ctx context.Context, t table, d *auth.WorkspaceDeletion) error {
	// The server creates the tables of the graph when it starts, so a database can
	// be without them.
	var there bool
	if err := r.DB.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, t.name).Scan(&there); err != nil || !there {
		return err
	}
	where, args, err := bind(t.where, d)
	if err != nil {
		return err
	}
	query := `DELETE FROM ` + t.name + ` WHERE ctid = ANY(ARRAY(SELECT ctid FROM ` + t.name +
		` WHERE ` + where + ` LIMIT ` + strconv.Itoa(batch) + `))`
	for {
		if err := r.renew(ctx, d); err != nil {
			return err
		}
		n, err := r.deleteBatch(ctx, d, query, args, t.name == auditLog)
		if err != nil {
			return err
		}
		if n < batch {
			return nil
		}
	}
}

func (r *Remover) deleteBatch(ctx context.Context, d *auth.WorkspaceDeletion, query string, args []any, audit bool) (int64, error) {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := auth.LockWorkspaceDeletion(ctx, tx, d.WorkspaceID); err != nil {
		return 0, err
	}
	if audit {
		// The trigger on the table rejects any other deletion.
		if _, err := tx.ExecContext(ctx, `SET LOCAL bowrain.audit_allow_delete = 'on'`); err != nil {
			return 0, err
		}
	}
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

var scopeName = regexp.MustCompile(`\{[a-z]+\}`)

// stillGone leaves out an id that another project has. kapi.yaml keeps the id of a
// deleted project, and a push to another workspace creates a project with it. A statement
// that sees a row of the new project sees the project too, so this needs no lock.
const stillGone = `ARRAY(SELECT h.id FROM unnest({had}::text[]) AS h(id)` +
	` WHERE NOT EXISTS (SELECT 1 FROM projects p WHERE p.id = h.id AND p.workspace_id <> {id}))`

// bind puts parameters in place of the braces in a condition, and returns them:
//
//	id         the id of the workspace
//	keys       its key (package storekey) and its id
//	projects   its projects, without those whose id is of another project now
//	addresses  the addresses that it had, with their times, as JSON
func bind(where string, d *auth.WorkspaceDeletion) (string, []any, error) {
	if err := complete(d); err != nil {
		return "", nil, err
	}
	addresses, err := json.Marshal(d.Addresses)
	if err != nil {
		return "", nil, err
	}
	scope := map[string]any{
		"{id}":        d.WorkspaceID,
		"{keys}":      []string{d.StoreKey, d.WorkspaceID},
		"{had}":       d.ProjectIDs,
		"{addresses}": string(addresses),
	}
	var used []string
	var args []any
	bound := scopeName.ReplaceAllStringFunc(strings.ReplaceAll(where, "{projects}", stillGone), func(name string) string {
		at := slices.Index(used, name)
		if at < 0 {
			value, ok := scope[name]
			if !ok {
				panic("removal: unknown name " + name + " in " + strings.TrimSpace(where))
			}
			at, used, args = len(used), append(used, name), append(args, value)
		}
		return "$" + strconv.Itoa(at+1)
	})
	return bound, args, nil
}

// inTx runs do in a transaction.
func (r *Remover) inTx(ctx context.Context, do func(tx *sql.Tx) error) error {
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// pairs runs a query for two columns of text.
func (r *Remover) pairs(ctx context.Context, query string, args ...any) ([][2]string, error) {
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return nil, err
		}
		list = append(list, pair)
	}
	return list, rows.Err()
}

// strings runs a query for one column of text.
func (r *Remover) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := r.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	return list, rows.Err()
}
