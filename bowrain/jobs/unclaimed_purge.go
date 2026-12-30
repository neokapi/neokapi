package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
)

// defaultUnclaimedPurgeInterval is how often the purge job runs by default.
const defaultUnclaimedPurgeInterval = time.Hour

// UnclaimedRecords holds the claim record of each anonymous project. Satisfied
// by bowrain/auth.AuthStore.
type UnclaimedRecords interface {
	DeleteExpiredUnclaimed(ctx context.Context, projectID string) error
}

// ExpiredUnclaimedLister lists the project IDs of anonymous projects whose
// claim window has expired (see PgUnclaimedLister).
type ExpiredUnclaimedLister interface {
	ListExpiredUnclaimedProjectIDs(ctx context.Context) ([]string, error)
}

// UnclaimedProjects deletes an expired project that is in no workspace, with its
// claim record. Satisfied by store.ContentStore.
type UnclaimedProjects interface {
	DeleteUnclaimedProject(ctx context.Context, id string) (deleted bool, err error)
}

// PgUnclaimedLister reads expired unclaimed project IDs directly from the
// shared PostgreSQL database. It reads the bowrain/auth-owned unclaimed_projects
// table on purpose: auth exposes no ID-returning lister and is out of scope to
// change here, and the content-project cleanup needs the exact IDs so it never
// touches a legitimate WorkspaceID-less project created by another path.
type PgUnclaimedLister struct{ db *storage.PgDB }

// NewPgUnclaimedLister binds a lister to the shared database.
func NewPgUnclaimedLister(db *storage.PgDB) *PgUnclaimedLister {
	return &PgUnclaimedLister{db: db}
}

// ListExpiredUnclaimedProjectIDs returns the project IDs whose claim window has
// elapsed (expires_at < now).
func (l *PgUnclaimedLister) ListExpiredUnclaimedProjectIDs(ctx context.Context) ([]string, error) {
	rows, err := l.db.QueryContext(ctx,
		`SELECT project_id FROM unclaimed_projects WHERE expires_at < NOW()`)
	if err != nil {
		return nil, fmt.Errorf("query expired unclaimed projects: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan unclaimed project id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// UnclaimedPurgeConfig configures the periodic purge job.
type UnclaimedPurgeConfig struct {
	Lister   ExpiredUnclaimedLister
	Records  UnclaimedRecords
	Projects UnclaimedProjects
	Interval time.Duration
}

// UnclaimedProjectPurger periodically removes expired anonymous projects: the
// project, unless a workspace holds it, and its claim record.
type UnclaimedProjectPurger struct {
	cfg  UnclaimedPurgeConfig
	done chan struct{}
}

// NewUnclaimedProjectPurger starts the purge loop and returns the handle; Close
// stops it. Mirrors the RunRetentionCleaner lifecycle used by the server's
// other periodic cleaners.
func NewUnclaimedProjectPurger(cfg UnclaimedPurgeConfig) *UnclaimedProjectPurger {
	if cfg.Interval <= 0 {
		cfg.Interval = defaultUnclaimedPurgeInterval
	}
	p := &UnclaimedProjectPurger{cfg: cfg, done: make(chan struct{})}
	go p.loop()
	return p
}

// Close stops the purge loop.
func (p *UnclaimedProjectPurger) Close() { close(p.done) }

func (p *UnclaimedProjectPurger) loop() {
	ticker := time.NewTicker(p.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-ticker.C:
			purged, deleted, err := p.purgeOnce(context.Background())
			if err != nil {
				slog.Warn("unclaimed-purge: error", "error", err)
			} else if purged > 0 || deleted > 0 {
				slog.Info("unclaimed-purge: cleaned expired anonymous projects",
					"claim_records", purged, "projects", deleted)
			}
		}
	}
}

// purgeOnce runs a single purge cycle over the expired claim records. A project
// goes together with its record: when it could not be deleted the record stays,
// and the next cycle finds the project again. A project a workspace holds was
// claimed, and only its record goes. A project that fails does not stop the
// others. Each server runs this, and a project can be made again with the id
// between the list and the deletion, so both deletions look at the time again.
func (p *UnclaimedProjectPurger) purgeOnce(ctx context.Context) (records, projects int, err error) {
	ids, err := p.cfg.Lister.ListExpiredUnclaimedProjectIDs(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("list expired unclaimed: %w", err)
	}
	for _, id := range ids {
		deleted, err := p.cfg.Projects.DeleteUnclaimedProject(ctx, id)
		if err != nil {
			slog.WarnContext(ctx, "unclaimed-purge: the project could not be deleted, the next cycle tries again",
				"project_id", id, "error", err)
			continue
		}
		if deleted {
			projects++
		}
		if err := p.cfg.Records.DeleteExpiredUnclaimed(ctx, id); err != nil {
			slog.WarnContext(ctx, "unclaimed-purge: the claim record could not be deleted, the next cycle tries again",
				"project_id", id, "error", err)
			continue
		}
		records++
	}
	return records, projects, nil
}
