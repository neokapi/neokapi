package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Connector delivery states.
const (
	DeliveryRunning = "running"
	DeliveryDone    = "done"
	DeliveryFailed  = "failed"
)

// ErrConnectorDeliveryNotFound is returned when no delivery matches the
// workspace, connector and id asked for.
var ErrConnectorDeliveryNotFound = errors.New("connector delivery not found")

// deliveryRetention is how long a delivery's row is kept after it started.
const deliveryRetention = 7 * 24 * time.Hour

// deliveryTimeLayout is fixed-width UTC, so the text compares in time order.
const deliveryTimeLayout = "2006-01-02T15:04:05.000000000Z"

func deliveryTime(t time.Time) string { return t.UTC().Format(deliveryTimeLayout) }

// ConnectorDelivery is one client file delivery through a forge connector,
// as the server instance running it last recorded it.
type ConnectorDelivery struct {
	ID          string
	WorkspaceID string
	ConnectorID string
	State       string
	Files       int
	Written     int
	Outcome     string
	Commit      string
	PRNumber    int
	PRURL       string
	Error       string
	Refused     bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ConnectorDeliveryStore records client file deliveries, so a client polling
// for one is answered by whichever server instance it reaches.
type ConnectorDeliveryStore struct {
	db  *sql.DB
	now func() time.Time
}

// NewConnectorDeliveryStore returns the store over the server's database.
func NewConnectorDeliveryStore(db *sql.DB) *ConnectorDeliveryStore {
	return &ConnectorDeliveryStore{db: db, now: time.Now}
}

// DeliveryStale is how long a running delivery's row may go without progress
// before it is taken as failed: the server instance running it stopped. Each
// forge request a delivery makes is bounded well below it.
const DeliveryStale = 5 * time.Minute

// DeliveryAbandoned is the error recorded on a delivery whose server stopped
// before it finished.
const DeliveryAbandoned = "the server stopped before the delivery finished; deliver the files again"

// DeliveryRunningError is returned by Start when the connector is running a
// delivery already. ID names that delivery.
type DeliveryRunningError struct{ ID string }

func (e *DeliveryRunningError) Error() string {
	return "the connector is running delivery " + e.ID
}

// Start records a delivery as running. A connector runs one delivery at a
// time: while another is running, Start records nothing and returns a
// *DeliveryRunningError naming it. A running delivery with no progress for
// DeliveryStale is recorded as failed first, so a stopped server does not
// hold the connector. Start also drops the rows of deliveries that started
// more than a week ago.
func (s *ConnectorDeliveryStore) Start(ctx context.Context, d ConnectorDelivery) error {
	now := s.now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record connector delivery %s: %w", d.ID, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM connector_deliveries WHERE created_at < $1`, deliveryTime(now.Add(-deliveryRetention))); err != nil {
		return fmt.Errorf("drop old connector deliveries: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE connector_deliveries SET state = $1, error = $2, updated_at = $3
		 WHERE workspace_id = $4 AND connector_id = $5 AND state = $6 AND updated_at < $7`,
		DeliveryFailed, DeliveryAbandoned, deliveryTime(now), d.WorkspaceID, d.ConnectorID,
		DeliveryRunning, deliveryTime(now.Add(-DeliveryStale))); err != nil {
		return fmt.Errorf("fail abandoned connector deliveries: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO connector_deliveries (id, workspace_id, connector_id, state, files, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6) ON CONFLICT DO NOTHING`,
		d.ID, d.WorkspaceID, d.ConnectorID, DeliveryRunning, d.Files, deliveryTime(now))
	if err != nil {
		return fmt.Errorf("record connector delivery %s: %w", d.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("record connector delivery %s: %w", d.ID, err)
	} else if n == 0 {
		var running string
		if err := tx.QueryRowContext(ctx,
			`SELECT id FROM connector_deliveries WHERE workspace_id = $1 AND connector_id = $2 AND state = $3`,
			d.WorkspaceID, d.ConnectorID, DeliveryRunning).Scan(&running); err != nil {
			return fmt.Errorf("read the running connector delivery: %w", err)
		}
		return &DeliveryRunningError{ID: running}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record connector delivery %s: %w", d.ID, err)
	}
	return nil
}

// Progress records how many of a running delivery's files are written.
func (s *ConnectorDeliveryStore) Progress(ctx context.Context, id string, written int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE connector_deliveries SET written = $2, updated_at = $3 WHERE id = $1 AND state = $4`,
		id, written, deliveryTime(s.now()), DeliveryRunning)
	if err != nil {
		return fmt.Errorf("record connector delivery progress %s: %w", id, err)
	}
	return nil
}

// Finish records a delivery that ended: done with its outcome, commit and
// pull request, or failed with its error.
func (s *ConnectorDeliveryStore) Finish(ctx context.Context, d ConnectorDelivery) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE connector_deliveries SET state = $2, written = $3, outcome = $4, commit_sha = $5,
		        pr_number = $6, pr_url = $7, error = $8, refused = $9, updated_at = $10
		 WHERE id = $1`,
		d.ID, d.State, d.Written, d.Outcome, d.Commit, d.PRNumber, d.PRURL, d.Error, d.Refused, deliveryTime(s.now()))
	if err != nil {
		return fmt.Errorf("record connector delivery result %s: %w", d.ID, err)
	}
	return nil
}

// Get returns a delivery of the workspace's connector.
func (s *ConnectorDeliveryStore) Get(ctx context.Context, workspaceID, connectorID, id string) (ConnectorDelivery, error) {
	d := ConnectorDelivery{ID: id, WorkspaceID: workspaceID, ConnectorID: connectorID}
	var created, updated string
	err := s.db.QueryRowContext(ctx,
		`SELECT state, files, written, outcome, commit_sha, pr_number, pr_url, error, refused, created_at, updated_at
		 FROM connector_deliveries WHERE id = $1 AND workspace_id = $2 AND connector_id = $3`,
		id, workspaceID, connectorID).Scan(&d.State, &d.Files, &d.Written, &d.Outcome, &d.Commit,
		&d.PRNumber, &d.PRURL, &d.Error, &d.Refused, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorDelivery{}, ErrConnectorDeliveryNotFound
	}
	if err != nil {
		return ConnectorDelivery{}, fmt.Errorf("read connector delivery %s: %w", id, err)
	}
	if d.CreatedAt, err = time.Parse(deliveryTimeLayout, created); err != nil {
		return ConnectorDelivery{}, fmt.Errorf("connector delivery %s: parse created_at: %w", id, err)
	}
	if d.UpdatedAt, err = time.Parse(deliveryTimeLayout, updated); err != nil {
		return ConnectorDelivery{}, fmt.Errorf("connector delivery %s: parse updated_at: %w", id, err)
	}
	return d, nil
}
