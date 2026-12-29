package server

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/auth"
	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	platgraph "github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	coreg "github.com/neokapi/neokapi/core/graph"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// pgStores holds all PostgreSQL-backed stores opened from a shared connection pool.
type pgStores struct {
	Content        store.ContentStore
	Auth           auth.AuthStore
	Job            jobs.JobStore
	Extraction     jobs.ExtractionJobStore
	ContextScan    jobs.ContextScanJobStore
	Quota          jobs.QuotaStore
	Sweep          jobs.ModelSweepStore
	Brand          coreprofile.Store
	Knowledge      knowledge.Store
	GraphStore     coreg.GraphStore
	Billing        billing.BillingStore
	PlatformConfig *platformconfig.Store
	TermProposals  *termproposal.Store
	DB             *storage.PgDB // shared connection pool for Memory/TB
}

func openPostgresStores(databaseURL string) (*pgStores, error) {
	// The brand knowledge graph runs on the plain-SQL backend over standard
	// PostgreSQL (Epic 014), so no AfterConnect hook is needed and a stock
	// Postgres/RDS instance works as it is (bowrain/graph/NOTES.md).
	db, err := storage.OpenPostgresWithPool(databaseURL, nil)
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL: %w", err)
	}
	stores, err := initPostgresStores(db)
	if err != nil {
		db.Close()
		return nil, err
	}
	return stores, nil
}

func initPostgresStores(db *storage.PgDB) (*pgStores, error) {
	if err := refuseNewerDatabase(db); err != nil {
		return nil, err
	}
	cs, err := bstore.NewPostgresStoreFromDB(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL content store: %w", err)
	}
	if name, err := cs.ClusterName(context.Background()); err != nil {
		slog.Warn("could not read the identifier of the database cluster", "error", err)
	} else if name == "" {
		slog.Warn("the database role may not read pg_control_system(): a merge may not notice that the database was restored from a dump")
	}

	as, err := auth.NewAuthStoreFromDB(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL auth store: %w", err)
	}
	as.SetRowsUnder(hasRowsUnderAddress)

	tps, err := termproposal.NewStore(context.Background(), db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL term proposals store: %w", err)
	}

	js, err := jobs.NewJobStore(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL job store: %w", err)
	}

	qs, err := jobs.NewQuotaStore(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL quota store: %w", err)
	}

	bs, err := platvoice.NewPostgresVoiceStore(db)
	if err != nil {
		slog.Warn("failed to init voice store (voice features disabled)", "error", err)
	}

	ks, err := knowledge.NewPostgresKnowledgeStore(db)
	if err != nil {
		slog.Warn("failed to init knowledge store (brand knowledge graph disabled)", "error", err)
		ks = nil
	}

	es, err := jobs.NewExtractionJobStore(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL extraction job store: %w", err)
	}

	bsj, err := jobs.NewContextScanJobStore(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL brand-scan job store: %w", err)
	}

	sws, err := jobs.NewModelSweepStore(db)
	if err != nil {
		return nil, fmt.Errorf("init PostgreSQL model-sweep store: %w", err)
	}

	// The terms and the content memory of every workspace share one schema
	// each. A workspace's own store opens with the first request that needs
	// it, and a request that reads across workspaces can come before that.
	if err := sqlterms.MigratePostgres(context.Background(), db); err != nil {
		return nil, fmt.Errorf("init PostgreSQL terms: %w", err)
	}
	if err := sqlmemory.MigratePostgres(context.Background(), db); err != nil {
		return nil, fmt.Errorf("init PostgreSQL content memory: %w", err)
	}

	stores := &pgStores{Content: cs, Auth: as, Job: js, Extraction: es, ContextScan: bsj, Quota: qs, Sweep: sws, Brand: bs, TermProposals: tps, DB: db}
	if ks != nil {
		stores.Knowledge = ks
	}

	// Initialize the graph store if a pgxpool is available. The plain-SQL
	// backend (relational adjacency tables on standard PostgreSQL/RDS) is the
	// only backend. The graph is optional and derived (GraphSyncer rebuilds it
	// from events), so a schema-setup failure degrades to a nil GraphStore
	// rather than failing server startup.
	if pool := db.Pool(); pool != nil {
		gs := platgraph.NewSQLGraphStore(pool)
		if err := gs.EnsureGraph(context.Background()); err != nil {
			slog.Warn("failed to ensure SQL graph schema (brand knowledge graph disabled)", "error", err)
		} else {
			stores.GraphStore = gs
		}
	}

	// Tables a removed feature left behind. Nothing reads them, so a failure
	// here takes nothing away from the server.
	if err := migrations.ApplyRetired(db); err != nil {
		slog.Warn("failed to migrate a retired schema", "error", err)
	}

	// Initialize billing store (Bowrain AD-018).
	bils, err := billing.NewPgBillingStore(db)
	if err != nil {
		slog.Warn("failed to init billing store (billing features disabled)", "error", err)
	} else {
		bils.LimitTrials(qs)
		qs.LeaveOutPaidCalls(bils)
		stores.Billing = bils
	}

	// Initialize the instance-wide platform_config store (ctrl-managed settings).
	pcs, err := platformconfig.NewStore(db)
	if err != nil {
		slog.Warn("failed to init platform_config store (using env defaults only)", "error", err)
	} else {
		stores.PlatformConfig = pcs
	}

	return stores, nil
}

// refuseNewerDatabase compares, at start and before any store is built, every
// ledger with the code. A database a newer release migrated fails the start
// whichever ledger moved ahead, including one whose store the server would
// otherwise run without (voice, billing): this build would read and write
// that store in a shape it does not know. Any other disagreement is reported
// when the ledger is migrated.
func refuseNewerDatabase(db *storage.PgDB) error {
	ctx, cancel := context.WithTimeout(context.Background(), storage.DefaultMigrationTimeout)
	defer cancel()
	return migrations.RefuseNewer(ctx, db)
}
