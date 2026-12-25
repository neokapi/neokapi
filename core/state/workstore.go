package state

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/storage"
)

// WorkStore is the project's decision ledger and one checkout's view of it.
//
// The ledger is append-only and content-addressed (see ledger.go). It is the
// authority: a decision is durable the moment it is recorded, and nothing is
// ever rewritten in place.
//
// The view answers "which pairing does this unit have HERE". One ledger serves
// every checkout of a project, and several of them are on different branches at
// once, so the store holds one view per checkout and every read goes through
// it. A decision recorded on one branch answers for another exactly when that
// branch's files carry the same source and translation.
//
// WorkStore.Commit writes the checkout's view to shards under .kapi/state/.
// WorkStore.Import reads them. Opening the store leaves them alone.
type WorkStore struct {
	db        *storage.DB
	committed string // this checkout's committed record directory
	checkout  string // the view this handle reads and writes

	// ownsDB records whether Close may close the pool: true when this store
	// opened its own file, false when it adopted the project's merged store,
	// whose owner closes it once for all subsystems.
	ownsDB bool

	// mu guards policy, which a caller may replace while another goroutine
	// records.
	mu     sync.Mutex
	policy Policy

	// now is the clock entries are stamped from. Bound here so a test can pin
	// it and so every stamp in one process comes from one source.
	now func() time.Time

	// journal, when set, is the operation log every ledger entry is recorded
	// in and applied from (core/projector). A store with no journal, which is
	// the embedded layout a test opens, writes its ledger directly.
	journal Journal
}

var workMigrations = []storage.Migration{{
	Version:     1,
	Description: "unit working set",
	SQL: `
CREATE TABLE IF NOT EXISTS unit_state (
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    context_hash TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL,
    staged       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (unit, variant)
);
CREATE INDEX IF NOT EXISTS unit_state_content ON unit_state(content_hash);
CREATE INDEX IF NOT EXISTS unit_state_context ON unit_state(scope, context_hash);
CREATE INDEX IF NOT EXISTS unit_state_staged  ON unit_state(staged) WHERE staged = 1;`,
}, {
	Version:     2,
	Description: "document identity",
	// A document's PATH cannot be derived from the units it holds, and path is
	// the strongest signal for matching a document, so it is recorded. The key
	// is stable across a rename; the path is wherever the file lives now.
	SQL: `
CREATE TABLE IF NOT EXISTS document (
    key  TEXT NOT NULL PRIMARY KEY,
    path TEXT NOT NULL
);`,
}, {
	Version:     3,
	Description: "unit identity carries its document",
	// The document belongs in the key. A unit id is unique inside its document
	// and nowhere wider, so (unit, variant) made two documents that share an id
	// one row, and the second decision recorded overwrote the first.
	SQL: `
CREATE TABLE unit_state_scoped (
    scope        TEXT NOT NULL DEFAULT '',
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    content_hash TEXT NOT NULL DEFAULT '',
    context_hash TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL,
    staged       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (scope, unit, variant)
);
INSERT INTO unit_state_scoped (scope, unit, variant, content_hash, context_hash, payload, staged)
    SELECT scope, unit, variant, content_hash, context_hash, payload, staged FROM unit_state;
DROP TABLE unit_state;
ALTER TABLE unit_state_scoped RENAME TO unit_state;
CREATE INDEX IF NOT EXISTS unit_state_content ON unit_state(content_hash);
CREATE INDEX IF NOT EXISTS unit_state_context ON unit_state(scope, context_hash);
CREATE INDEX IF NOT EXISTS unit_state_staged  ON unit_state(staged) WHERE staged = 1;`,
}, {
	Version:     4,
	Description: "a document records what it held",
	// Path alone cannot recognise a document that moved. What it CONTAINED can:
	// the content hash of each block it held, which is what reconcile grades a
	// candidate against. Without it a rename is indistinguishable from a
	// deletion plus an unrelated new file, and every decision in the file is
	// orphaned, silently, since nothing fails.
	SQL: `
ALTER TABLE document ADD COLUMN content TEXT NOT NULL DEFAULT '[]';
CREATE INDEX IF NOT EXISTS document_path ON document(path);`,
}, {
	Version:     5,
	Description: "the working set records which record it was built from",
	// The committed shards are git-tracked and move under a checkout, so the
	// store holds the digest of the shards it last imported and compares it
	// against the ones on disk.
	SQL: `
CREATE TABLE IF NOT EXISTS state_meta (
    key   TEXT NOT NULL PRIMARY KEY,
    value TEXT NOT NULL
);`,
}, {
	Version:     6,
	Description: "decision ledger and per-checkout view",
	// The ledger is append-only and addressed by content, so recording the same
	// decision twice records it once. The view names the pairing each unit has
	// in one checkout, and every read of a unit's state goes through it: one
	// ledger serves checkouts that sit on different branches at the same time,
	// and a decision answers only where its pairing appears.
	//
	// The document table gains the same dimension for the same reason. Where a
	// document lives is a property of a checkout, not of the project.
	SQL: `
CREATE TABLE IF NOT EXISTS unit_decision (
    id           TEXT NOT NULL PRIMARY KEY,
    scope        TEXT NOT NULL DEFAULT '',
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    content_hash TEXT NOT NULL DEFAULT '',
    target_hash  TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL DEFAULT '',
    origin       TEXT NOT NULL DEFAULT '',
    recorded_at  TEXT NOT NULL,
    revoked      INTEGER NOT NULL DEFAULT 0,
    payload      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS unit_decision_pairing
    ON unit_decision(scope, unit, variant, content_hash, target_hash, recorded_at);
CREATE TABLE IF NOT EXISTS unit_view (
    checkout     TEXT NOT NULL,
    scope        TEXT NOT NULL DEFAULT '',
    unit         TEXT NOT NULL,
    variant      TEXT NOT NULL,
    content_hash TEXT NOT NULL DEFAULT '',
    target_hash  TEXT NOT NULL DEFAULT '',
    exported     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (checkout, scope, unit, variant)
);
CREATE TABLE IF NOT EXISTS checkout (
    id   TEXT NOT NULL PRIMARY KEY,
    path TEXT NOT NULL
);
ALTER TABLE document RENAME TO document_legacy;
CREATE TABLE document (
    checkout TEXT NOT NULL,
    key      TEXT NOT NULL,
    path     TEXT NOT NULL,
    content  TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (checkout, key)
);
CREATE INDEX IF NOT EXISTS document_at_path ON document(checkout, path);`,
}, {
	Version:     7,
	Description: "document adoptions",
	// The key each document has across every checkout of the project, written
	// from the document.adopt operations in the workspace's log (adoption.go).
	// One row per key: where it was most recently read, what it held there,
	// the id of that adoption (AdoptionID), and when it was first adopted.
	SQL: `
CREATE TABLE IF NOT EXISTS document_adoption (
    key      TEXT NOT NULL PRIMARY KEY,
    id       TEXT NOT NULL DEFAULT '',
    path     TEXT NOT NULL,
    digest   TEXT NOT NULL DEFAULT '',
    content  TEXT NOT NULL DEFAULT '[]',
    first_at TEXT NOT NULL,
    at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS document_adoption_path ON document_adoption(path);`,
}, {
	Version:     8,
	Description: "the ledger pairs revisions",
	// A decision binds to the revision of the edition it blesses and to the
	// basis, the revision of the authoritative edition beside it
	// (model.EditionRevision), which count inline codes where the content
	// hashes do not. They join the pairing in the ledger and in each view.
	// Every row written before this migration holds the hashes alone and
	// keeps answering by them: its basis and revision stay empty, and nothing
	// is rewritten.
	SQL: `
ALTER TABLE unit_decision ADD COLUMN basis    TEXT NOT NULL DEFAULT '';
ALTER TABLE unit_decision ADD COLUMN revision TEXT NOT NULL DEFAULT '';
ALTER TABLE unit_view     ADD COLUMN basis    TEXT NOT NULL DEFAULT '';
ALTER TABLE unit_view     ADD COLUMN revision TEXT NOT NULL DEFAULT '';
DROP INDEX IF EXISTS unit_decision_pairing;
CREATE INDEX IF NOT EXISTS unit_decision_pairing
    ON unit_decision(scope, unit, variant, content_hash, target_hash, basis, revision, recorded_at);`,
}, {
	Version:     9,
	Description: "the verdict times a venue reported",
	// When a venue recorded the verdict of each of its records, as the venue
	// last reported it, by the venue's own item and unit keys
	// (verdicttimes.go). A push names it beside each record, and the venue
	// takes a changed verdict only while that time is still its own. It is
	// venue state and never enters the committed shards.
	SQL: `
CREATE TABLE IF NOT EXISTS venue_verdict_time (
    venue      TEXT NOT NULL,
    item       TEXT NOT NULL,
    unit       TEXT NOT NULL,
    variant    TEXT NOT NULL,
    verdict_at TEXT NOT NULL,
    PRIMARY KEY (venue, item, unit, variant)
);`,
}, {
	Version:     10,
	Description: "a view row can name its entry",
	// Set where the latest entry under a row's key and pair is about another
	// text (pin). The index finds a decision under every key of its text.
	SQL: `
ALTER TABLE unit_view ADD COLUMN entry      TEXT NOT NULL DEFAULT '';
ALTER TABLE unit_view ADD COLUMN over_entry TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS unit_decision_text ON unit_decision(scope, basis, content_hash);`,
}}

// metaCommittedDigest keys the digest of the shards a checkout's view was
// imported from. One key per checkout: several checkouts share the ledger and
// each holds its own shards.
func metaCommittedDigest(checkout string) string { return "committed.digest:" + checkout }

// OpenWork opens the store at dbPath for the checkout whose committed record is
// at committedPath.
func OpenWork(ctx context.Context, dbPath, committedPath string) (*WorkStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("state: work dir: %w", err)
	}
	db, err := storage.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("state: open work store: %w", err)
	}
	if err := storage.Migrate(db, "state", workMigrations); err != nil {
		db.Close()
		return nil, fmt.Errorf("state: migrate work store: %w", err)
	}
	w := newStore(db, committedPath)
	w.ownsDB = true
	if err := w.start(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return w, nil
}

// OpenWorkFromDB adopts an already-open database: the project's store, where
// the ledger is one schema among the content memory, the terms store and the
// block cache. Same migrations, same `state` ledger, same import from this
// checkout's shards; only the file is shared.
//
// It is what makes an approve-and-promote atomic: the decision and the wording
// the content memory learns from it are two writes on one connection pool.
//
// The returned store does not own db; its owner closes the pool.
func OpenWorkFromDB(ctx context.Context, db *storage.DB, committedPath string) (*WorkStore, error) {
	if db == nil {
		return nil, errors.New("state: adopt work store: nil database")
	}
	if err := storage.Migrate(db, "state", workMigrations); err != nil {
		return nil, fmt.Errorf("state: migrate work store: %w", err)
	}
	w := newStore(db, committedPath)
	if err := w.start(ctx); err != nil {
		return nil, err
	}
	return w, nil
}

// OpenLedger adopts an already-open context database to read and write the
// decision ledger with no checkout in hand.
//
// A workspace keeps one context store per project, outside every checkout, and
// a project registered there may have no checkout on this machine at all. A
// whole-workspace export or restore therefore reaches the ledger directly:
// this handle registers no checkout, reads no committed record, and points no
// view at what it records. Ledger is what it reads, and a decision it writes
// answers for a checkout as soon as one opens the store and imports its own
// record.
//
// The returned store does not own db; its owner closes the pool.
func OpenLedger(_ context.Context, db *storage.DB) (*WorkStore, error) {
	if db == nil {
		return nil, errors.New("state: open ledger: nil database")
	}
	if err := storage.Migrate(db, "state", workMigrations); err != nil {
		return nil, fmt.Errorf("state: migrate work store: %w", err)
	}
	return newStore(db, ""), nil
}

func newStore(db *storage.DB, committedPath string) *WorkStore {
	return &WorkStore{
		db:        db,
		committed: committedPath,
		checkout:  checkoutID(committedPath),
		policy:    AllowAny,
		now:       time.Now,
	}
}

// start brings a freshly opened handle up: it carries any pre-ledger rows
// across and registers the checkout.
//
// Opening a checkout leaves the shards alone. Otherwise a branch switch
// could change the ledger that all checkouts share.
func (w *WorkStore) start(ctx context.Context) error {
	if err := w.carryLegacyRows(ctx); err != nil {
		return err
	}
	return w.registerCheckout(ctx)
}

// checkoutID names the view a handle reads: the SHA-256 of the absolute path
// its committed record directory would sit at, `.kapi/state/` inside the
// checkout. Two worktrees, two clones and two branches checked out side by side
// each have their own, so each has its own view of one ledger.
//
// The value is the path STRING. Nothing is read there and the directory need
// not exist; what the hash buys is an identity per checkout that survives a
// process, which is what lets a decision recorded on one branch stay out of
// another branch's view.
//
// A handle opened with no committed record directory (OpenLedger) names no
// view. It reads and writes the ledger and leaves every checkout's view alone.
func checkoutID(committedPath string) string {
	if committedPath == "" {
		return ""
	}
	abs, err := filepath.Abs(committedPath)
	if err != nil {
		abs = committedPath
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:16])
}

// SetPolicy replaces the rule that decides whether an actor may record a
// transition. The default is AllowAny.
func (w *WorkStore) SetPolicy(p Policy) {
	if p == nil {
		p = AllowAny
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.policy = p
}

func (w *WorkStore) currentPolicy() Policy {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.policy
}

// SetClock binds the clock entries are stamped from. Tests use it to make
// recorded order explicit.
func (w *WorkStore) SetClock(now func() time.Time) {
	if now == nil {
		now = time.Now
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = now
}

func (w *WorkStore) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now()
}

func (w *WorkStore) Close() error {
	if !w.ownsDB {
		return nil
	}
	return w.db.Close()
}

// registerCheckout records which record directory a view id stands for, so the
// table is readable by someone looking at a project store from outside.
func (w *WorkStore) registerCheckout(ctx context.Context) error {
	abs, err := filepath.Abs(w.committed)
	if err != nil {
		abs = w.committed
	}
	_, err = w.db.ExecContext(ctx, `
INSERT INTO checkout (id, path) VALUES (?, ?)
ON CONFLICT(id) DO UPDATE SET path = excluded.path`, w.checkout, filepath.Clean(abs))
	if err != nil {
		return fmt.Errorf("state: register checkout: %w", err)
	}
	return nil
}

// Import records this checkout's committed shards in the ledger and rebuilds
// its view from them.
//
// Recording is idempotent: a line the ledger already holds has the same content
// address, so importing the same record any number of times holds it once. The
// digest of the shards is stamped per checkout, so an import that would find
// nothing new costs one pass over the directory and stops there.
//
// The view is rebuilt from the shards, because they are git-tracked and a
// branch switch replaces all of them. A row this checkout recorded and has not
// written out survives the rebuild. Its entry answers only where its pairing
// appears, so it claims nothing about another branch's wording.
//
// Commit and RecordDiff call Import first. A branch switch can replace
// the shards while this handle stays open.
func (w *WorkStore) Import(ctx context.Context) error {
	if w.committed == "" {
		// A handle with no checkout (OpenLedger) has no record to read.
		return nil
	}
	digest, err := CommittedDigest(w.committed)
	if err != nil {
		return err
	}
	stamp, stamped, err := w.readMeta(ctx, metaCommittedDigest(w.checkout))
	if err != nil {
		return err
	}
	if stamped && stamp == digest {
		return nil
	}
	units, err := ReadCommitted(w.committed)
	if err != nil {
		return err
	}
	if _, err := w.takeIn(ctx, units, true); err != nil {
		return err
	}
	return w.stampCommitted(ctx, digest)
}

// ReadIn takes the records of a snapshot into the ledger, and into this checkout's
// view beside what it has. Import reads the checkout's own snapshot, which replaces
// the view. It returns how many of the decisions it left out, because a later one or
// a withdrawal has taken their place.
//
// A snapshot can have a line for each pair a unit was decided on. The pair this
// checkout has goes last, so the view comes back to it.
func (w *WorkStore) ReadIn(ctx context.Context, units []UnitState) (left int, err error) {
	return w.takeIn(ctx, units, false)
}

// takeIn records what units, the lines of a snapshot, add to the ledger, and points
// this checkout's view at them. With whole they are the checkout's own record, and
// its other rows go, except those it has not exported yet. Where a line has another
// decision on the text of such a row, the later one stands.
//
// A line older than the entry in force is not recorded. That is the same
// last-writer-wins rule a venue pull follows, and it is what keeps a
// colleague's earlier line from displacing a decision made here since.
func (w *WorkStore) takeIn(ctx context.Context, units []UnitState, whole bool) (left int, err error) {
	// A line that decides nothing (a basis an earlier release wrote out) is
	// not a decision, and the ledger takes none.
	units = slices.DeleteFunc(slices.Clone(units), func(u UnitState) bool { return !u.Decides() })
	// Resolved before the transaction opens: the write gate is not reentrant,
	// so a read that takes a permit cannot run inside one.
	view, err := w.view(ctx)
	if err != nil {
		return 0, err
	}
	keep := slices.Collect(maps.Keys(view))
	var renamed []string
	if whole {
		if keep, err = w.unexportedRows(ctx); err != nil {
			return 0, err
		}
		if renamed, err = w.scopesRenamed(ctx, units, keep); err != nil {
			return 0, err
		}
	} else {
		inView := func(u UnitState) int {
			if _, ok := view[u.Pairing()]; ok {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(units, func(a, b UnitState) int { return inView(a) - inView(b) })
	}
	own, arrived, left, err := w.arrivals(ctx, units, keep, view)
	if err != nil {
		return 0, err
	}
	if whole {
		lines := make(map[Pairing]int, len(units))
		for i, u := range units {
			lines[u.Pairing()] = i
		}
		keep = slices.DeleteFunc(keep, func(p Pairing) bool {
			i, ok := lines[p]
			if !ok || view[p] == own[i] {
				return false // One row, or two that say the same.
			}
			mine, holds := w.applies(ctx, p)
			return !holds || Supersedes(units[i], mine)
		})
	} else {
		for _, u := range arrived {
			if err := w.allowed(ctx, u, u.Decision.By, OriginImport, false); err != nil {
				return 0, err
			}
		}
	}
	now := w.clock()
	if w.journal != nil {
		// The ledger's side goes through the journal first; what is left for
		// this transaction is the checkout's view.
		var entries []JournalEntry
		for _, u := range arrived {
			entry, changes, err := w.entryFor(ctx, u, u.Decision.By, OriginImport, false, now, false)
			if err != nil {
				return 0, err
			}
			if changes {
				entries = append(entries, entry)
			}
		}
		if err := w.journal.RecordEntries(ctx, entries); err != nil {
			return 0, fmt.Errorf("state: import record: %w", err)
		}
		arrived = nil
	}

	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("state: import record: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range arrived {
		if err := insertEntry(ctx, tx, u, u.Decision.By, OriginImport, false, now, false); err != nil {
			return 0, err
		}
	}
	if whole {
		if _, err := tx.ExecContext(ctx, `DELETE FROM unit_view WHERE checkout = ?`, w.checkout); err != nil {
			return 0, fmt.Errorf("state: clear checkout view: %w", err)
		}
		if err := forgetEqualTexts(ctx, tx, w.checkout, renamed); err != nil {
			return 0, err
		}
	}
	if w.checkout != "" {
		for i, u := range units {
			if err := putView(ctx, tx, w.checkout, viewRow{u.Pairing(), own[i]}, whole); err != nil {
				return 0, err
			}
		}
	}
	if whole {
		for _, p := range keep {
			if err := putView(ctx, tx, w.checkout, viewRow{p, view[p]}, false); err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("state: import record: %w", err)
	}
	return left, nil
}

// view returns the rows of this checkout's view.
func (w *WorkStore) view(ctx context.Context) (map[Pairing]pin, error) {
	rows, err := w.db.QueryContext(ctx, `
SELECT scope, unit, variant, content_hash, target_hash, basis, revision FROM unit_view WHERE checkout = ?`, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: read checkout view: %w", err)
	}
	defer rows.Close()
	held, err := scanPairings(rows)
	if err != nil {
		return nil, err
	}
	out := make(map[Pairing]pin, len(held))
	for _, p := range held {
		out[p] = pin{}
	}
	pins, err := w.pins(ctx, "")
	for _, r := range pins {
		out[r.pairing] = r.pin
	}
	return out, err
}

// arrivals returns what an import of units does: the pin of each unit's row, the
// records the ledger takes, and how many units it has another decision for. view has
// this checkout's rows, and keep those that stay beside the units.
func (w *WorkStore) arrivals(ctx context.Context, units []UnitState, keep []Pairing, view map[Pairing]pin) (own []pin, arrived []UnitState, left int, err error) {
	texts, lines, read := map[Pairing][]UnitState{}, map[Pairing]bool{}, map[Pairing]wording{}
	words := func(p Pairing) Pairing {
		p.Key.Unit = ""
		return p
	}
	for _, u := range units {
		lines[u.Pairing()] = true
		texts[words(u.Pairing())] = append(texts[words(u.Pairing())], u)
	}
	for _, p := range keep {
		lines[p] = true
		if _, repeats := texts[words(p)]; !repeats {
			continue
		}
		if u, ok := w.applies(ctx, p); ok {
			texts[words(p)] = append(texts[words(p)], u)
		}
	}
	own = make([]pin, len(units))
	for i, u := range units {
		p := u.Pairing()
		on, ok := read[words(p)]
		if !ok {
			if on, err = w.wordingOf(ctx, p); err != nil {
				return nil, nil, 0, err
			}
			read[words(p)] = on
		}
		shown := texts[words(p)]
		if own[i] = on.pinFor(u, shown, view[p]); own[i] != (pin{}) || !on.admits(u) {
			if !on.has(u, own[i]) {
				left++
			}
			continue
		}
		arrived = append(arrived, u)
		if u.approves() {
			continue
		}
		// What does not approve reaches every key of the decision it takes the
		// place of. A checkout that has the text under one of them, or a snapshot
		// from before, would have the approval back otherwise. Where another text
		// has that decision too, the keys can be that one's.
		if replaced, ok := w.applies(ctx, p); ok && !anothers(shown, u.Unit, replaced) {
			for _, name := range on.names(u.Unit, replaced) {
				if u.Unit = name; !lines[u.Pairing()] {
					arrived = append(arrived, u)
				}
			}
		}
	}
	return own, arrived, left, nil
}

// unexportedRows returns the view rows this checkout has recorded since its
// last export.
func (w *WorkStore) unexportedRows(ctx context.Context) ([]Pairing, error) {
	rows, err := w.db.QueryContext(ctx, `
SELECT scope, unit, variant, content_hash, target_hash, basis, revision
  FROM unit_view WHERE checkout = ? AND exported = 0`, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: read checkout view: %w", err)
	}
	defer rows.Close()
	return scanPairings(rows)
}

// scopesRenamed lists the documents whose view rows an import of units changes,
// where keep are the rows it leaves.
func (w *WorkStore) scopesRenamed(ctx context.Context, units []UnitState, keep []Pairing) ([]string, error) {
	rows, err := w.db.QueryContext(ctx, `
SELECT scope, unit, variant, content_hash, target_hash, basis, revision FROM unit_view WHERE checkout = ?`, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: read checkout view: %w", err)
	}
	defer rows.Close()
	now, err := scanPairings(rows)
	if err != nil {
		return nil, err
	}
	view := map[Key]Pairing{}
	for _, u := range units {
		view[u.Key()] = u.Pairing()
	}
	for _, p := range keep {
		view[p.Key] = p
	}
	changed := map[string]bool{}
	for _, p := range now {
		if view[p.Key] != p {
			changed[p.Key.Scope] = true
		}
		delete(view, p.Key)
	}
	for k := range view {
		changed[k.Scope] = true
	}
	return slices.Sorted(maps.Keys(changed)), nil
}

func scanPairings(rows *sql.Rows) ([]Pairing, error) {
	var out []Pairing
	for rows.Next() {
		var p Pairing
		var variant string
		if err := rows.Scan(&p.Key.Scope, &p.Key.Unit, &variant, &p.ContentHash, &p.TargetHash, &p.Basis, &p.Revision); err != nil {
			return nil, fmt.Errorf("state: scan view row: %w", err)
		}
		if err := p.Key.Variant.UnmarshalText([]byte(variant)); err != nil {
			return nil, fmt.Errorf("state: parse variant %q: %w", variant, err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecordEntry appends one entry to the ledger and points this checkout's view
// at its pairing.
//
// The ledger makes the entry durable. Commit copies the view to disk.
func (w *WorkStore) RecordEntry(ctx context.Context, u UnitState, actor string, origin EntryOrigin) error {
	return w.append(ctx, u, actor, origin, false)
}

// Put records a decision reached in this checkout.
func (w *WorkStore) Put(ctx context.Context, u UnitState) error {
	return w.append(ctx, u, u.Decision.By, OriginLocal, false)
}

// PutAll records decisions from this checkout in order. It applies the
// same policy as Put. The changed entries take one journal write, or one
// transaction without a journal. One transaction points the checkout's
// view at all the pairings.
//
// The entries share one moment, so two decisions on one pairing in a batch
// answer in the order given. When the policy refuses one, nothing is written.
func (w *WorkStore) PutAll(ctx context.Context, units []UnitState) error {
	if len(units) == 0 {
		return nil
	}
	for _, u := range units {
		if !u.Decides() {
			return fmt.Errorf("state: record %s/%s: %w", u.Scope, u.Unit, ErrDecidesNothing)
		}
		p := u.Pairing()
		applies, applied := w.applies(ctx, p)
		err := w.currentPolicy()(Transition{
			Pairing: p, Actor: u.Decision.By, Origin: OriginLocal,
			Applies: applies, Applied: applied, Proposed: u,
		})
		if err != nil {
			return fmt.Errorf("state: record %s/%s: %w", u.Scope, u.Unit, err)
		}
	}
	stamp := w.clock()
	recorded, err := w.underEveryName(ctx, units...)
	if err != nil {
		return err
	}

	if w.journal != nil {
		var entries []JournalEntry
		for _, u := range recorded {
			entry, changes, err := w.entryFor(ctx, u, u.Decision.By, OriginLocal, false, stamp, true)
			if err != nil {
				return err
			}
			if changes {
				entries = append(entries, entry)
			}
		}
		if len(entries) > 0 {
			if err := w.journal.RecordEntries(ctx, entries); err != nil {
				return fmt.Errorf("state: record decisions: %w", err)
			}
		}
		return w.putViews(ctx, units, func(tx *storage.Tx) error {
			for _, u := range recorded {
				if err := filedOver(ctx, tx, w.checkout, u, u.Decision.By, false); err != nil {
					return err
				}
			}
			return nil
		})
	}

	// The entry in force at each pairing is read before the transaction
	// opens, as append reads it.
	answering := make([]string, len(recorded))
	for i, u := range recorded {
		id, err := w.answering(ctx, u.Pairing())
		if err != nil {
			return err
		}
		answering[i] = id
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i, u := range recorded {
		id, err := Address(u, u.Decision.By, false)
		if err != nil {
			return err
		}
		if answering[i] != id {
			if err := insertEntry(ctx, tx, u, u.Decision.By, OriginLocal, false, stamp, true); err != nil {
				return err
			}
		}
		if err := filedOver(ctx, tx, w.checkout, u, u.Decision.By, false); err != nil {
			return err
		}
	}
	if w.checkout != "" {
		for _, u := range units {
			if err := putView(ctx, tx, w.checkout, viewRow{pairing: u.Pairing()}, false); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	return nil
}

// putViews points this checkout's view at each unit's pairing, in one
// transaction with what first writes.
func (w *WorkStore) putViews(ctx context.Context, units []UnitState, first func(*storage.Tx) error) error {
	if w.checkout == "" {
		return nil
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := first(tx); err != nil {
		return err
	}
	for _, u := range units {
		if err := putView(ctx, tx, w.checkout, viewRow{pairing: u.Pairing()}, false); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: record decisions: %w", err)
	}
	return nil
}

// Delete withdraws whatever applies to the unit in this checkout: a revocation
// entry at the unit's current pairing, and the view row removed. The ledger
// keeps everything it held, so the unit's history stays readable and a pairing
// that comes back comes back to what was decided about it.
func (w *WorkStore) Delete(ctx context.Context, k Key) error {
	p, ok, err := w.pairingOf(ctx, k)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	held, _ := w.applies(ctx, p)
	held.Scope, held.Unit, held.Variant = k.Scope, k.Unit, k.Variant
	held.ContentHash, held.TargetHash, held.Basis, held.Revision = p.ContentHash, p.TargetHash, p.Basis, p.Revision
	if err := w.append(ctx, held, held.Decision.By, OriginLocal, true); err != nil {
		return err
	}
	return w.dropView(ctx, k)
}

// append is the one writer: it resolves what applies at the entry's pairing,
// puts the transition to the policy, and records.
//
// Recording the entry that already answers for its pairing changes nothing in
// the ledger: the entry keeps its place and its moment, and only this
// checkout's view is pointed at the pairing. An entry the ledger holds that no
// longer answers is re-asserted, which moves its moment forward so it answers
// again.
func (w *WorkStore) append(ctx context.Context, u UnitState, actor string, origin EntryOrigin, revoked bool) error {
	if !revoked && !u.Decides() {
		return fmt.Errorf("state: record %s/%s: %w", u.Scope, u.Unit, ErrDecidesNothing)
	}
	if err := w.allowed(ctx, u, actor, origin, revoked); err != nil {
		return err
	}
	p := u.Pairing()
	stamp := w.clock()
	recorded, err := w.underEveryName(ctx, u)
	if err != nil {
		return err
	}
	if _, pinned, perr := w.pinAt(ctx, p); perr != nil {
		return perr
	} else if pinned && revoked {
		// The entry that answers under this key is another text's.
		recorded = recorded[1:]
	}

	if w.journal != nil {
		return w.appendJournaled(ctx, recorded, actor, origin, revoked, stamp)
	}

	// The entry in force at each pairing is read before the transaction opens:
	// the write gate is not reentrant.
	answering := make([]string, len(recorded))
	for i, u := range recorded {
		if answering[i], err = w.answering(ctx, u.Pairing()); err != nil {
			return err
		}
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: record decision: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i, u := range recorded {
		id, err := Address(u, actor, revoked)
		if err != nil {
			return err
		}
		if answering[i] != id {
			if err := insertEntry(ctx, tx, u, actor, origin, revoked, stamp, true); err != nil {
				return err
			}
		}
		if err := filedOver(ctx, tx, w.checkout, u, actor, revoked); err != nil {
			return err
		}
	}
	if !revoked && w.checkout != "" {
		if err := putView(ctx, tx, w.checkout, viewRow{pairing: p}, false); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: record decision: %w", err)
	}
	return nil
}

// allowed asks the policy about one entry before it is recorded.
func (w *WorkStore) allowed(ctx context.Context, u UnitState, actor string, origin EntryOrigin, revoked bool) error {
	applies, applied := w.applies(ctx, u.Pairing())
	err := w.currentPolicy()(Transition{
		Pairing: u.Pairing(), Actor: actor, Origin: origin,
		Applies: applies, Applied: applied,
		Proposed: u, Revoke: revoked,
	})
	if err != nil {
		return fmt.Errorf("state: record %s/%s: %w", u.Scope, u.Unit, err)
	}
	return nil
}

// underEveryName returns units, and after them the same records under every
// other key the decision they replace is filed by. Refile leaves a decision at
// the key its text had, where a checkout of another branch, or one that has not
// read the document since, still finds it. What replaces the decision has to
// reach it there too, or a withdrawn approval would answer again as soon as
// something reads the old key.
//
// Two equal texts decided in one moment look like one decision under two keys,
// so no copy decides for a text of its own:
//
//   - A record this checkout holds itself is another text's, and so is one that
//     units decides (otherNames, own).
//   - An approval replaces an approval there and never a rejection or a
//     withdrawal. Where two of units would leave a copy at one key, a rejection
//     goes before an approval.
func (w *WorkStore) underEveryName(ctx context.Context, units ...UnitState) ([]UnitState, error) {
	own := make(map[Pairing]bool, len(units))
	for _, u := range units {
		own[u.Pairing()] = true
	}
	out, copies := slices.Clone(units), map[Pairing]int{}
	for _, u := range units {
		replaced, applied := w.applies(ctx, u.Pairing())
		if u.approves() && (!applied || !replaced.approves()) {
			continue
		}
		names, err := w.otherNames(ctx, u.Pairing())
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			u.Unit = name
			i, copied := copies[u.Pairing()]
			switch {
			case own[u.Pairing()]:
			case !copied:
				copies[u.Pairing()] = len(out)
				out = append(out, u)
			case !u.approves():
				out[i] = u
			}
		}
	}
	return out, nil
}

// otherNames lists the other keys at which the decision that answers at p
// answers too: the same pair, decided the same way by the same person at the
// same time. A key that has a later decision on the pair is not one of them,
// and neither is one this checkout's view points at.
func (w *WorkStore) otherNames(ctx context.Context, p Pairing) ([]string, error) {
	answering, err := w.answering(ctx, p)
	if err != nil {
		return nil, err
	}
	if at, ok, err := w.pinAt(ctx, p); err != nil {
		return nil, err
	} else if ok {
		own, holds, err := w.pinned(ctx, viewRow{p, at})
		if err != nil || !holds {
			return nil, err
		}
		if answering, err = Address(own.State, own.Actor, false); err != nil {
			return nil, err
		}
	}
	if answering == "" {
		return nil, nil
	}
	variant, _ := p.Key.Variant.MarshalText()
	rows, err := w.db.QueryContext(ctx, `
SELECT d.unit, d.actor, d.revoked, d.payload FROM unit_decision d
 WHERE d.scope = ?1 AND d.unit <> ?2 AND d.variant = ?3 AND d.content_hash = ?4 AND d.target_hash = ?5
   AND d.basis = ?6 AND d.revision = ?7
   AND NOT EXISTS (
       SELECT 1 FROM unit_view v
        WHERE v.checkout = ?8 AND v.entry = '' AND v.scope = d.scope AND v.unit = d.unit AND v.variant = d.variant
          AND v.content_hash = d.content_hash AND v.target_hash = d.target_hash
          AND v.basis = d.basis AND v.revision = d.revision)
 ORDER BY d.unit, d.recorded_at, d.rowid`,
		p.Key.Scope, p.Key.Unit, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: read a decision's other names: %w", err)
	}
	defer rows.Close()
	var units []string
	same := map[string]bool{}
	for rows.Next() {
		var unit, actor, payload string
		var revoked bool
		if err := rows.Scan(&unit, &actor, &revoked, &payload); err != nil {
			return nil, fmt.Errorf("state: scan a decision's other name: %w", err)
		}
		if _, seen := same[unit]; !seen {
			units = append(units, unit)
		}
		var u UnitState
		same[unit] = false
		if json.Unmarshal([]byte(payload), &u) == nil {
			// The address covers everything an entry says, its key included.
			u.Unit = p.Key.Unit
			id, err := Address(u, actor, revoked)
			same[unit] = err == nil && id == answering
		}
	}
	return slices.DeleteFunc(units, func(unit string) bool { return !same[unit] }), rows.Err()
}

// insertEntry writes one entry. An address the ledger already holds is left
// exactly as it was, which is what makes an import and a repeated pull cost
// nothing.
func insertEntry(ctx context.Context, tx *storage.Tx, u UnitState, actor string, origin EntryOrigin, revoked bool, stamp time.Time, reassert bool) error {
	id, err := Address(u, actor, revoked)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(u)
	if err != nil {
		return fmt.Errorf("state: marshal unit: %w", err)
	}
	variant, _ := u.Variant.MarshalText()
	flag := 0
	if revoked {
		flag = 1
	}
	conflict := "ON CONFLICT(id) DO NOTHING"
	if reassert {
		conflict = "ON CONFLICT(id) DO UPDATE SET recorded_at = excluded.recorded_at"
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO unit_decision
    (id, scope, unit, variant, content_hash, target_hash, basis, revision, actor, origin, recorded_at, revoked, payload)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`+conflict,
		id, u.Scope, u.Unit, string(variant), u.ContentHash, u.TargetHash, u.Basis, u.Revision,
		actor, string(origin), entryTimeText(stamp), flag, string(payload))
	if err != nil {
		return fmt.Errorf("state: record entry: %w", err)
	}
	return nil
}

// putView points a checkout's view at a pairing, and at an entry of its own
// where the row has one.
func putView(ctx context.Context, tx *storage.Tx, checkout string, r viewRow, exported bool) error {
	p := r.pairing
	variant, _ := p.Key.Variant.MarshalText()
	flag := 0
	if exported {
		flag = 1
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO unit_view (checkout, scope, unit, variant, content_hash, target_hash, basis, revision, exported, entry, over_entry)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(checkout, scope, unit, variant) DO UPDATE SET
    content_hash = excluded.content_hash,
    target_hash  = excluded.target_hash,
    basis        = excluded.basis,
    revision     = excluded.revision,
    exported     = excluded.exported,
    entry        = excluded.entry,
    over_entry   = excluded.over_entry`,
		checkout, p.Key.Scope, p.Key.Unit, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision, flag, r.pin.entry, r.pin.over)
	if err != nil {
		return fmt.Errorf("state: point view at pairing: %w", err)
	}
	return nil
}

// ClearView empties this checkout's view, so the checkout holds no unit state
// until something puts it back. The ledger keeps every entry, and a pairing
// that comes back comes back to what was decided about it.
//
// It is what "replace the project's context with this bundle" means for
// decisions: the bundle decides what the checkout holds, and the decisions it
// does not carry stop answering here without being erased from the record of
// what was decided.
func (w *WorkStore) ClearView(ctx context.Context) error {
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM unit_view WHERE checkout = ?`, w.checkout); err != nil {
		return fmt.Errorf("state: clear checkout view: %w", err)
	}
	return nil
}

// LeaveOut takes the unit out of this checkout's view, for a decision that
// belongs to another text. It revokes nothing: the ledger keeps the decision,
// and it answers in every other checkout that has it.
func (w *WorkStore) LeaveOut(ctx context.Context, k Key) error { return w.dropView(ctx, k) }

func (w *WorkStore) dropView(ctx context.Context, k Key) error {
	variant, _ := k.Variant.MarshalText()
	_, err := w.db.ExecContext(ctx,
		`DELETE FROM unit_view WHERE checkout = ? AND scope = ? AND unit = ? AND variant = ?`,
		w.checkout, k.Scope, k.Unit, string(variant))
	if err != nil {
		return fmt.Errorf("state: drop view row: %w", err)
	}
	return nil
}

// pairingOf returns the pairing a unit has in this checkout.
func (w *WorkStore) pairingOf(ctx context.Context, k Key) (Pairing, bool, error) {
	variant, _ := k.Variant.MarshalText()
	p := Pairing{Key: k}
	err := w.db.QueryRowContext(ctx, `
SELECT content_hash, target_hash, basis, revision FROM unit_view
 WHERE checkout = ? AND scope = ? AND unit = ? AND variant = ?`,
		w.checkout, k.Scope, k.Unit, string(variant)).Scan(&p.ContentHash, &p.TargetHash, &p.Basis, &p.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Pairing{}, false, nil
	}
	if err != nil {
		return Pairing{}, false, fmt.Errorf("state: read view row: %w", err)
	}
	return p, true, nil
}

// applies returns the record in force at a pairing in this checkout: the one
// its view names there, or else the latest.
func (w *WorkStore) applies(ctx context.Context, p Pairing) (UnitState, bool) {
	at, ok, err := w.pinAt(ctx, p)
	if err != nil {
		return UnitState{}, false
	}
	if !ok {
		return w.latest(ctx, p)
	}
	own, holds, err := w.pinned(ctx, viewRow{p, at})
	if err != nil || !holds {
		return UnitState{}, false
	}
	return own.State, true
}

// latest returns the most recent record at a pairing, unless its entry
// withdraws.
func (w *WorkStore) latest(ctx context.Context, p Pairing) (UnitState, bool) {
	variant, _ := p.Key.Variant.MarshalText()
	var payload string
	var revoked int
	err := w.db.QueryRowContext(ctx, `
SELECT payload, revoked FROM unit_decision
 WHERE scope = ? AND unit = ? AND variant = ? AND content_hash = ? AND target_hash = ?
   AND basis = ? AND revision = ?
 ORDER BY recorded_at DESC, rowid DESC LIMIT 1`,
		p.Key.Scope, p.Key.Unit, string(variant), p.ContentHash, p.TargetHash, p.Basis, p.Revision).Scan(&payload, &revoked)
	if err != nil || revoked == 1 {
		return UnitState{}, false
	}
	var u UnitState
	if json.Unmarshal([]byte(payload), &u) != nil {
		return UnitState{}, false
	}
	return u, true
}

// Lookup answers what has been decided about a unit whose content (source and
// translation) reads r.
//
// A caller holding the file content passes its reading (ReadTarget) and gets
// the entry that blessed exactly that pairing, whatever any other checkout has
// decided about the same unit. An entry recorded with revisions answers where
// they are the content's. One recorded before revisions answers where its
// hashes are, until a later entry naming an empty half is recorded for the
// same hashes; that entry then speaks for the text. Of the entries that answer, the latest
// does. A decision recorded since revisions is therefore never shadowed by an
// older entry for the same text, and its withdrawal is never undone by one,
// even after an inline code moves under it.
func (w *WorkStore) Lookup(ctx context.Context, k Key, r Reading) (UnitState, bool) {
	variant, _ := k.Variant.MarshalText()
	bases := []any{""}
	if r.Basis != "" {
		bases = append(bases, r.Basis)
	}
	for _, b := range r.Bases {
		if b != r.Basis {
			bases = append(bases, b)
		}
	}
	args := append([]any{k.Scope, k.Unit, string(variant), r.ContentHash, r.TargetHash, r.Revision}, bases...)
	var payload string
	var revoked int
	err := w.db.QueryRowContext(ctx, `
SELECT d.payload, d.revoked FROM unit_decision d
 WHERE d.scope = ? AND d.unit = ? AND d.variant = ? AND d.content_hash = ? AND d.target_hash = ?
   AND d.revision IN (?, '') AND d.basis IN (?`+strings.Repeat(", ?", len(bases)-1)+`)
   AND NOT EXISTS (
       SELECT 1 FROM unit_decision n
        WHERE n.scope = d.scope AND n.unit = d.unit AND n.variant = d.variant
          AND n.content_hash = d.content_hash AND n.target_hash = d.target_hash
          AND ((d.revision = '' AND n.revision <> '') OR (d.basis = '' AND n.basis <> ''))
          AND (n.recorded_at > d.recorded_at OR (n.recorded_at = d.recorded_at AND n.rowid > d.rowid)))
 ORDER BY d.recorded_at DESC, d.rowid DESC LIMIT 1`,
		args...).Scan(&payload, &revoked)
	if err != nil || revoked == 1 {
		return UnitState{}, false
	}
	var u UnitState
	if json.Unmarshal([]byte(payload), &u) != nil {
		return UnitState{}, false
	}
	return u, true
}

// Get returns what applies to a unit in this checkout: the entry recorded for
// the pairing the unit has here. A unit this checkout does not hold has no
// answer, however much the ledger holds about it under another branch's
// pairing.
func (w *WorkStore) Get(ctx context.Context, k Key) (UnitState, bool) {
	p, ok, err := w.pairingOf(ctx, k)
	if err != nil || !ok {
		return UnitState{}, false
	}
	return w.applies(ctx, p)
}

// All returns what applies to every unit in this checkout, ordered by the
// identity key so a serialization of it is stable.
func (w *WorkStore) All(ctx context.Context) ([]UnitState, error) {
	return w.resolveView(ctx, "")
}

// Ledger returns the entry in force at every pairing the ledger holds,
// whatever checkout recorded it and whether or not a view still points at it.
// A pairing whose most recent entry revokes it is left out. Ordered by
// identity, so a serialization of the result is stable.
//
// It is what a backup of a project's decisions carries. A view belongs to one
// checkout, and a workspace holds projects whose checkouts sit on another
// machine or nowhere, so the ledger is the only reading of "what this project
// has decided" that does not need a working tree in hand.
func (w *WorkStore) Ledger(ctx context.Context) ([]UnitState, error) {
	const query = `
WITH latest AS (
  SELECT scope, unit, variant, payload, revoked,
         ROW_NUMBER() OVER (
             PARTITION BY scope, unit, variant, content_hash, target_hash, basis, revision
             ORDER BY recorded_at DESC, rowid DESC) AS nth
    FROM unit_decision
)
SELECT payload FROM latest
 WHERE nth = 1 AND revoked = 0
 ORDER BY scope, unit, variant`
	rows, err := w.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("state: read the decision ledger: %w", err)
	}
	defer rows.Close()
	units, err := scanUnits(rows)
	if err != nil {
		return nil, err
	}
	sortUnits(units)
	return units, nil
}

// Priors returns the identity signals for every unit in a document, which is
// what core/reconcile matches a fresh read against.
//
// Scoped to one document because that is how reconcile is called, but content
// matching stays project-wide: pass the whole project's units when text may
// have moved between files.
func (w *WorkStore) Priors(ctx context.Context, scope string) ([]UnitState, error) {
	return w.resolveView(ctx, scope)
}

// Pairings returns the pairing of each unit of a document in one variant as
// this checkout's view holds it: the source and the translation a person
// decided on, by hash and revision, and nothing of the decision. It reads the
// view alone, so a caller that asks only what was translated from what pays
// for no entry.
func (w *WorkStore) Pairings(ctx context.Context, scope string, variant model.EditionKey) ([]UnitState, error) {
	text, _ := variant.MarshalText()
	rows, err := w.db.QueryContext(ctx, `
SELECT unit, content_hash, target_hash, basis, revision FROM unit_view
 WHERE checkout = ? AND scope = ? AND variant = ? ORDER BY unit`, w.checkout, scope, string(text))
	if err != nil {
		return nil, fmt.Errorf("state: read the pairings of %s: %w", scope, err)
	}
	defer rows.Close()
	var out []UnitState
	for rows.Next() {
		u := UnitState{Scope: scope, Variant: variant}
		if err := rows.Scan(&u.Unit, &u.ContentHash, &u.TargetHash, &u.Basis, &u.Revision); err != nil {
			return nil, fmt.Errorf("state: scan pairing: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// resolveView answers this checkout's view against the ledger. scope limits it
// to one document; empty takes the whole view.
func (w *WorkStore) resolveView(ctx context.Context, scope string) ([]UnitState, error) {
	// The window function picks each pairing's most recent entry once, over the
	// ledger's entries on the document, or the whole ledger, rather than asking
	// the same question again for every unit in the view.
	document, args := "", []any{w.checkout}
	if scope != "" {
		document, args = "WHERE scope = ?2", append(args, scope)
	}
	query := `
WITH latest AS (
  SELECT scope, unit, variant, content_hash, target_hash, basis, revision, payload, revoked,
         ROW_NUMBER() OVER (
             PARTITION BY scope, unit, variant, content_hash, target_hash, basis, revision
             ORDER BY recorded_at DESC, rowid DESC) AS nth
    FROM unit_decision ` + document + `
)
SELECT l.payload
  FROM unit_view v
  JOIN latest l
    ON l.scope = v.scope AND l.unit = v.unit AND l.variant = v.variant
   AND l.content_hash = v.content_hash AND l.target_hash = v.target_hash
   AND l.basis = v.basis AND l.revision = v.revision
 WHERE v.checkout = ?1 AND v.entry = '' AND l.nth = 1 AND l.revoked = 0
 ORDER BY v.scope, v.unit, v.variant`
	rows, err := w.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("state: read checkout record: %w", err)
	}
	defer rows.Close()
	units, err := scanUnits(rows)
	if err != nil {
		return nil, err
	}
	pinned, err := w.pinnedUnits(ctx, scope)
	if err != nil || len(pinned) == 0 {
		return units, err
	}
	units = append(units, pinned...)
	sortUnits(units)
	return units, nil
}

// Entries returns every entry the ledger holds for a unit, most recent first.
// It is the unit's decision history, which the ledger keeps because nothing is
// ever rewritten.
func (w *WorkStore) Entries(ctx context.Context, k Key) ([]Entry, error) {
	variant, _ := k.Variant.MarshalText()
	rows, err := w.db.QueryContext(ctx, `
SELECT id, actor, origin, recorded_at, revoked, payload FROM unit_decision
 WHERE scope = ? AND unit = ? AND variant = ?
 ORDER BY recorded_at DESC, rowid DESC`, k.Scope, k.Unit, string(variant))
	if err != nil {
		return nil, fmt.Errorf("state: read unit history: %w", err)
	}
	defer rows.Close()

	var out []Entry
	for rows.Next() {
		var e Entry
		var origin, stamp, payload string
		var revoked int
		if err := rows.Scan(&e.ID, &e.Actor, &origin, &stamp, &revoked, &payload); err != nil {
			return nil, fmt.Errorf("state: scan entry: %w", err)
		}
		if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
			return nil, fmt.Errorf("state: parse entry: %w", err)
		}
		e.Origin = EntryOrigin(origin)
		e.Revoked = revoked == 1
		e.Recorded, _ = time.Parse(entryTimeLayout, stamp)
		out = append(out, e)
	}
	return out, rows.Err()
}

// EntriesInScope returns every entry the ledger holds for the units of one
// document, most recent first: the decision history of a whole file in one
// read, for a caller that asks about each of its units.
func (w *WorkStore) EntriesInScope(ctx context.Context, scope string) ([]Entry, error) {
	rows, err := w.db.QueryContext(ctx, `
SELECT id, actor, origin, recorded_at, revoked, payload FROM unit_decision
 WHERE scope = ?
 ORDER BY recorded_at DESC, rowid DESC`, scope)
	if err != nil {
		return nil, fmt.Errorf("state: read document history: %w", err)
	}
	defer rows.Close()

	var out []Entry
	for rows.Next() {
		var e Entry
		var origin, stamp, payload string
		var revoked int
		if err := rows.Scan(&e.ID, &e.Actor, &origin, &stamp, &revoked, &payload); err != nil {
			return nil, fmt.Errorf("state: scan entry: %w", err)
		}
		if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
			return nil, fmt.Errorf("state: parse entry: %w", err)
		}
		e.Origin = EntryOrigin(origin)
		e.Revoked = revoked == 1
		e.Recorded, _ = time.Parse(entryTimeLayout, stamp)
		out = append(out, e)
	}
	return out, rows.Err()
}

// UnitDecisions returns the most recent entry the ledger holds for each variant
// of one unit, whatever pairing it was recorded under, leaving out a variant
// whose latest entry revokes it. It reads the unit's own rows through the
// pairing index.
func (w *WorkStore) UnitDecisions(ctx context.Context, scope, unit string) ([]Entry, error) {
	rows, err := w.db.QueryContext(ctx, `
SELECT id, actor, origin, recorded_at, revoked, payload FROM unit_decision
 WHERE scope = ? AND unit = ?
 ORDER BY recorded_at DESC, rowid DESC`, scope, unit)
	if err != nil {
		return nil, fmt.Errorf("state: read unit decisions: %w", err)
	}
	defer rows.Close()
	all, err := scanEntries(rows)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []Entry
	for _, e := range all {
		variant, _ := e.State.Variant.MarshalText()
		if seen[string(variant)] {
			continue
		}
		seen[string(variant)] = true
		if !e.Revoked {
			out = append(out, e)
		}
	}
	return out, nil
}

// GoverningTally counts the records in force in this checkout on one document,
// in one variant, with one review state, that stand under one governing basis
// (UnitState.GoverningBasis).
type GoverningTally struct {
	Scope       string
	Variant     model.EditionKey
	ReviewState string
	Basis       string
	Count       int
}

// GoverningTallies tallies what applies in this checkout by document, variant,
// review state and governing basis, in one grouped query over the view, so a
// caller grading the ledger against the context in force never loads it.
//
// The query groups by the fields the basis is read from; the basis itself is
// UnitState.GoverningBasis, applied once per group, so the grading here and
// the staleness gate's read one definition.
//
// Each view row finds the entry in force at its pairing (the most recent, as
// applies reads it) through the pairing index, rather than ranking the whole
// ledger first: on a 29k-unit checkout the ranking took twice as long as the
// lookups.
func (w *WorkStore) GoverningTallies(ctx context.Context) ([]GoverningTally, error) {
	const query = `
SELECT v.scope, v.variant,
       COALESCE(json_extract(d.payload, '$.status'), ''),
       COALESCE(json_extract(d.payload, '$.decision.reviewState'), ''),
       COALESCE(json_extract(d.payload, '$.governingFingerprint'), ''),
       COALESCE(json_extract(d.payload, '$.origin.context_fingerprint'), ''),
       COUNT(*)
  FROM unit_view v
  JOIN unit_decision d ON d.rowid = (
       SELECT x.rowid FROM unit_decision x
        WHERE x.scope = v.scope AND x.unit = v.unit AND x.variant = v.variant
          AND x.content_hash = v.content_hash AND x.target_hash = v.target_hash
          AND x.basis = v.basis AND x.revision = v.revision
        ORDER BY x.recorded_at DESC, x.rowid DESC LIMIT 1)
 WHERE v.checkout = ? AND v.entry = '' AND d.revoked = 0
 GROUP BY 1, 2, 3, 4, 5, 6`
	rows, err := w.db.QueryContext(ctx, query, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: tally governing bases: %w", err)
	}
	defer rows.Close()

	type groupKey struct {
		scope, variant, review, basis string
	}
	index := map[groupKey]int{}
	var out []GoverningTally
	add := func(scope, variant string, u UnitState, n int) {
		k := groupKey{scope: scope, variant: variant, review: u.Decision.ReviewState, basis: u.GoverningBasis()}
		if i, ok := index[k]; ok {
			out[i].Count += n
			return
		}
		var ek model.EditionKey
		if err := ek.UnmarshalText([]byte(variant)); err != nil {
			return
		}
		index[k] = len(out)
		out = append(out, GoverningTally{Scope: scope, Variant: ek, ReviewState: k.review, Basis: k.basis, Count: n})
	}
	for rows.Next() {
		var scope, variant, status, review, governing, stamp string
		var n int
		if err := rows.Scan(&scope, &variant, &status, &review, &governing, &stamp, &n); err != nil {
			return nil, fmt.Errorf("state: scan governing tally: %w", err)
		}
		add(scope, variant, UnitState{
			Status:               model.TargetStatus(status),
			Decision:             Decision{ReviewState: review},
			GoverningFingerprint: governing,
			Origin:               model.Origin{ContextFingerprint: stamp},
		}, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pinned, err := w.pinnedUnits(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, u := range pinned {
		variant, _ := u.Variant.MarshalText()
		add(u.Scope, string(variant), u, 1)
	}
	return out, nil
}

// EntriesBy returns a page of the entries one actor recorded, the newest first,
// and how many the actor recorded in all. Revocations are left out. An empty
// actor is the person at the keyboard of a single-player project.
func (w *WorkStore) EntriesBy(ctx context.Context, actor string, limit int) ([]Entry, int, error) {
	if limit <= 0 {
		return nil, 0, errors.New("state: a page of entries needs a positive limit")
	}
	var total int
	if err := w.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM unit_decision WHERE actor = ? AND revoked = 0`, actor).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("state: count entries by %q: %w", actor, err)
	}
	rows, err := w.db.QueryContext(ctx, `
SELECT id, actor, origin, recorded_at, revoked, payload FROM unit_decision
 WHERE actor = ? AND revoked = 0
 ORDER BY recorded_at DESC, rowid DESC LIMIT ?`, actor, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("state: read entries by %q: %w", actor, err)
	}
	defer rows.Close()
	out, err := scanEntries(rows)
	return out, total, err
}

// scanEntries reads rows of (id, actor, origin, recorded_at, revoked, payload).
func scanEntries(rows *sql.Rows) ([]Entry, error) {
	var out []Entry
	for rows.Next() {
		var e Entry
		var origin, stamp, payload string
		var revoked int
		if err := rows.Scan(&e.ID, &e.Actor, &origin, &stamp, &revoked, &payload); err != nil {
			return nil, fmt.Errorf("state: scan entry: %w", err)
		}
		if err := json.Unmarshal([]byte(payload), &e.State); err != nil {
			return nil, fmt.Errorf("state: parse entry: %w", err)
		}
		e.Origin = EntryOrigin(origin)
		e.Revoked = revoked == 1
		e.Recorded, _ = time.Parse(entryTimeLayout, stamp)
		out = append(out, e)
	}
	return out, rows.Err()
}

func scanUnits(rows *sql.Rows) ([]UnitState, error) {
	var out []UnitState
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("state: scan unit: %w", err)
		}
		var u UnitState
		if err := json.Unmarshal([]byte(payload), &u); err != nil {
			return nil, fmt.Errorf("state: parse unit: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// readMeta reads one of this store's own stamps. ok is false when the key was
// never written.
func (w *WorkStore) readMeta(ctx context.Context, key string) (value string, ok bool, err error) {
	err = w.db.QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("state: read %q: %w", key, err)
	}
	return value, true, nil
}

// RepeatedDrafts is how many drafts of unit k, made from the source revision
// basis, repeated wording a reviewer had rejected (NoteRepeatedDraft).
func (w *WorkStore) RepeatedDrafts(ctx context.Context, k Key, basis string) (int, error) {
	v, ok, err := w.readMeta(ctx, metaRepeatedDrafts(k, basis))
	if err != nil || !ok {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("state: read repeated drafts of %s: %w", k.Unit, err)
	}
	return n, nil
}

// NoteRepeatedDraft counts one more draft of unit k, made from the source
// revision basis, that repeated wording a reviewer had rejected, and returns
// the count. It is this checkout's tally of the loop's own attempts, which
// counts towards the unit's stop beside the rejections. It records no
// decision, and the committed shards never carry it.
func (w *WorkStore) NoteRepeatedDraft(ctx context.Context, k Key, basis string) (int, error) {
	var n int
	err := w.db.QueryRowContext(ctx, `
INSERT INTO state_meta (key, value) VALUES (?, '1')
ON CONFLICT(key) DO UPDATE SET value = CAST(CAST(value AS INTEGER) + 1 AS TEXT)
RETURNING CAST(value AS INTEGER)`, metaRepeatedDrafts(k, basis)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("state: count repeated draft of %s: %w", k.Unit, err)
	}
	return n, nil
}

// metaRepeatedDrafts is the state_meta key a unit's repeated drafts are
// counted under, per source revision, so a rewritten source starts afresh.
func metaRepeatedDrafts(k Key, basis string) string {
	variant, _ := k.Variant.Canonical().MarshalText()
	return strings.Join([]string{"repeated_drafts", k.Scope, k.Unit, string(variant), basis}, "\x00")
}

// equalTexts is the state_meta value that notes the texts of a document that say
// the same: the words, one translation of them, and the keys of the blocks that had
// both, in document order. For a text beside them it holds the words and the key.
type equalTexts struct {
	Basis       string   `json:"basis,omitempty"`
	ContentHash string   `json:"content_hash,omitempty"`
	Revision    string   `json:"revision,omitempty"`
	TargetHash  string   `json:"target_hash,omitempty"`
	Units       []string `json:"units"`
}

// metaEqualTexts is the state_meta key of the equal texts of one document in one
// variant, as this checkout last filed its records.
func metaEqualTexts(checkout, scope string, variant model.EditionKey) string {
	v, _ := variant.Canonical().MarshalText()
	return strings.Join([]string{"equal_texts", checkout, scope, string(v)}, "\x00")
}

// NoteEqualTexts notes the texts of a document that have the words of another one,
// each with its translation, and the words of the texts beside them, by the keys
// they have now. A caller notes them when it has filed the records of the document,
// so records and note use the same keys.
//
// The ledger holds the texts somebody decided. The note says beside it which equal
// texts nobody decided and what stands around them, so a verdict on the second of
// two equal texts stays the second's when both take other names (Follow). It belongs
// to this checkout, as the view does, and no decision is read from it.
func (w *WorkStore) NoteEqualTexts(ctx context.Context, scope string, variant model.EditionKey, doc Document) error {
	words := func(i int) string { r := doc.Read(i); return cmp.Or(r.Basis, r.ContentHash) }
	times := map[string]int{}
	for i := range doc.Units {
		times[words(i)]++
	}
	equal := func(i int) bool { return i >= 0 && i < len(doc.Units) && times[words(i)] > 1 }
	type pair struct{ source, target string }
	at := map[pair]int{}
	var groups []equalTexts
	for i, unit := range doc.Units {
		r := doc.Read(i)
		g := equalTexts{Basis: r.Basis, ContentHash: r.ContentHash}
		switch {
		case equal(i):
			g.Revision, g.TargetHash = r.Revision, r.TargetHash
		case !equal(i-1) && !equal(i+1):
			continue
		}
		p := pair{words(i), cmp.Or(g.Revision, g.TargetHash)}
		n, ok := at[p]
		if !ok {
			n = len(groups)
			at[p], groups = n, append(groups, g)
		}
		groups[n].Units = append(groups[n].Units, unit)
	}
	value := ""
	if len(groups) > 0 {
		text, err := json.Marshal(groups)
		if err != nil {
			return fmt.Errorf("state: note equal texts: %w", err)
		}
		value = string(text)
	}
	key := metaEqualTexts(w.checkout, scope, variant)
	was, _, err := w.readMeta(ctx, key)
	if err != nil || was == value {
		return err
	}
	if _, err := w.db.ExecContext(ctx, `
INSERT INTO state_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fmt.Errorf("state: note equal texts: %w", err)
	}
	return nil
}

// EqualTexts reads the last note of the equal texts of a document and those beside
// them (NoteEqualTexts), in the form of the records they have none of. It is empty
// where there was no equal text, and where nobody noted them since this checkout
// last read another record of the document from its committed one.
func (w *WorkStore) EqualTexts(ctx context.Context, scope string, variant model.EditionKey) ([]UnitState, error) {
	value, _, err := w.readMeta(ctx, metaEqualTexts(w.checkout, scope, variant))
	if err != nil || value == "" {
		return nil, err
	}
	var groups []equalTexts
	if err := json.Unmarshal([]byte(value), &groups); err != nil {
		return nil, fmt.Errorf("state: read equal texts: %w", err)
	}
	var out []UnitState
	for _, g := range groups {
		for _, unit := range g.Units {
			out = append(out, UnitState{
				Scope: scope, Unit: unit, Variant: variant,
				Basis: g.Basis, ContentHash: g.ContentHash, Revision: g.Revision, TargetHash: g.TargetHash,
			})
		}
	}
	return out, nil
}

// forgetEqualTexts drops the notes of this checkout's equal texts in the documents
// of scopes, whose keys are those of the records it had.
func forgetEqualTexts(ctx context.Context, tx *storage.Tx, checkout string, scopes []string) error {
	for _, scope := range scopes {
		from := strings.Join([]string{"equal_texts", checkout, scope}, "\x00")
		if _, err := tx.ExecContext(ctx, `DELETE FROM state_meta WHERE key > ? AND key < ?`, from+"\x00", from+"\x01"); err != nil {
			return fmt.Errorf("state: forget equal texts: %w", err)
		}
	}
	return nil
}

// stampCommitted records the digest of the shards this checkout's view now
// projects.
func (w *WorkStore) stampCommitted(ctx context.Context, digest string) error {
	_, err := w.db.ExecContext(ctx, `
INSERT INTO state_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaCommittedDigest(w.checkout), digest)
	if err != nil {
		return fmt.Errorf("state: stamp committed record: %w", err)
	}
	return nil
}

// RecordDiff is what writing the committed shards would change in them.
type RecordDiff struct {
	// Written are the records this checkout holds that the shards do not carry
	// line for line: a decision made since the last write, a record a pull
	// brought in, a basis a run produced.
	Written []UnitState
	// Removed counts the lines the shards carry for units this checkout no
	// longer holds, which a write drops.
	Removed int
}

// Changed reports how many lines a write of the record would touch.
func (d RecordDiff) Changed() int { return len(d.Written) + d.Removed }

// RecordDiff imports any changes on disk and reports what Commit would write.
func (w *WorkStore) RecordDiff(ctx context.Context) (RecordDiff, error) {
	if err := w.Import(ctx); err != nil {
		return RecordDiff{}, err
	}
	return w.recordDiff(ctx)
}

func (w *WorkStore) recordDiff(ctx context.Context) (RecordDiff, error) {
	held, err := w.All(ctx)
	if err != nil {
		return RecordDiff{}, err
	}
	onDisk, err := ReadCommitted(w.committed)
	if err != nil {
		return RecordDiff{}, err
	}
	lines := make(map[Key]string, len(onDisk))
	for _, u := range onDisk {
		line, merr := json.Marshal(u)
		if merr != nil {
			return RecordDiff{}, fmt.Errorf("state: marshal unit %s: %w", u.Unit, merr)
		}
		lines[u.Key()] = string(line)
	}
	var diff RecordDiff
	for _, u := range held {
		line, merr := json.Marshal(u)
		if merr != nil {
			return RecordDiff{}, fmt.Errorf("state: marshal unit %s: %w", u.Unit, merr)
		}
		if lines[u.Key()] != string(line) {
			diff.Written = append(diff.Written, u)
		}
		delete(lines, u.Key())
	}
	diff.Removed = len(lines)
	return diff, nil
}

// Staged returns the records this checkout holds that its committed shards do
// not carry.
//
// It exists so a predecessor store's work can be carried into a replacement
// before the old one is deleted: everything the shards supply comes back by
// import, and this is what they do not supply.
func (w *WorkStore) Staged(ctx context.Context) ([]UnitState, error) {
	diff, err := w.recordDiff(ctx)
	return diff.Written, err
}

// Commit writes this checkout's record to the committed shards: for every unit
// the checkout holds, the ledger entry that applies to its current pairing.
//
// The write is deterministic. Lines are sorted within a shard, a shard whose
// bytes are unchanged is left untouched, and the payload is the record as it
// was decided, so running it twice over an unchanged project writes the same
// bytes and leaves the same files.
//
// It never prunes on another checkout's behalf: the units it covers are the
// ones in this checkout's view, and the shards it removes are the ones that
// view no longer names.
func (w *WorkStore) Commit(ctx context.Context) error {
	if w.committed == "" {
		// A handle with no checkout (OpenLedger) has no record to write, and
		// the directory it would write into is the process's own.
		return nil
	}
	if err := w.Import(ctx); err != nil {
		return err
	}
	units, err := w.All(ctx)
	if err != nil {
		return err
	}
	if err := WriteCommitted(w.committed, units); err != nil {
		return err
	}
	if err := w.markExported(ctx); err != nil {
		return err
	}
	return w.restamp(ctx)
}

// PersistRecords writes the committed shards from what this checkout holds. It
// is Commit under the name a convergence pass calls it by, so a run makes its
// own output durable through the same one write.
func (w *WorkStore) PersistRecords(ctx context.Context) error { return w.Commit(ctx) }

// markExported records that the shards now carry every row of this checkout's
// view, so a later import rebuilds the view from them rather than treating them
// as work recorded since.
func (w *WorkStore) markExported(ctx context.Context) error {
	_, err := w.db.ExecContext(ctx,
		`UPDATE unit_view SET exported = 1 WHERE checkout = ? AND exported = 0`, w.checkout)
	if err != nil {
		return fmt.Errorf("state: mark view exported: %w", err)
	}
	return nil
}

// restamp records the digest of the shards as they stand after this store wrote
// them, so the next open reads the view as current rather than as moved.
func (w *WorkStore) restamp(ctx context.Context) error {
	digest, err := CommittedDigest(w.committed)
	if err != nil {
		return err
	}
	return w.stampCommitted(ctx, digest)
}

// Documents returns the documents this checkout knows, as identity resolution
// needs them: a durable key, the path it was last seen at, and the content
// hashes it held there.
func (w *WorkStore) Documents(ctx context.Context) ([]reconcile.DocUnit, error) {
	rows, err := w.db.QueryContext(ctx,
		`SELECT key, path, content FROM document WHERE checkout = ? ORDER BY key`, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: list documents: %w", err)
	}
	defer rows.Close()

	var out []reconcile.DocUnit
	for rows.Next() {
		var u reconcile.DocUnit
		var content string
		if err := rows.Scan(&u.Key, &u.Path, &content); err != nil {
			return nil, fmt.Errorf("state: scan document: %w", err)
		}
		// A document written before content was recorded reads as holding
		// nothing, which grades as "not a rename" rather than as an error: the
		// path pass still recognises it where it stands, and the next read
		// records what it holds.
		if content != "" && content != "[]" {
			if uerr := json.Unmarshal([]byte(content), &u.Content); uerr != nil {
				return nil, fmt.Errorf("state: parse document %q content: %w", u.Key, uerr)
			}
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AdoptDocuments resolves a fresh read against the documents this checkout
// knows, records the result, and returns each current path's durable key.
//
// It is the local half of what a venue does on a push. A decision is filed
// against the document it was made in, so a path-keyed identity would orphan
// every approval in a renamed file. Resolution matches on path first and on
// surviving content second, so a moved file keeps its key and its decisions.
//
// The documents this checkout knows come first. After them come the adoptions every checkout of the project recorded
// (AdoptedDocuments). A checkout that has not seen a document finds the key
// the project already uses, by path or by content, before it mints one. Each
// new resolution is recorded as an adoption.
//
// current is what was just read, in any order; the result is keyed by
// DocUnit.Path.
func (w *WorkStore) AdoptDocuments(ctx context.Context, current []reconcile.DocUnit) (map[string]string, error) {
	prior, err := w.Documents(ctx)
	if err != nil {
		return nil, err
	}
	held, err := w.adoptions(ctx)
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(prior))
	for _, u := range prior {
		known[u.Key] = true
	}
	candidates := slices.Clone(prior)
	for _, a := range held {
		if !known[a.Key] {
			candidates = append(candidates, a.DocUnit)
		}
	}
	resolved := reconcile.DocumentUnits(current, candidates)

	// Each key's previous path, so a key resolved at a new path can carry
	// the decisions filed under the old one.
	priorPath := make(map[string]string, len(prior))
	for _, u := range prior {
		priorPath[u.Key] = u.Path
	}

	out := make(map[string]string, len(resolved))
	for i, r := range resolved {
		out[r.Path] = r.Key
		content := current[i].Content

		// The address is swept every time, not only on first sight. Anything
		// that could not resolve a key (a fresh checkout, a build with no
		// store, a surface reading a project before its first extraction)
		// files its decision under the path, so the path keeps acquiring
		// decisions that belong to the identity long after it has one.
		if rerr := w.rekeyScope(ctx, r.Path, r.Key); rerr != nil {
			return nil, rerr
		}
		// And a key that moved carries its decisions with it.
		if was, known := priorPath[r.Key]; known && was != r.Path {
			if rerr := w.rekeyScope(ctx, was, r.Key); rerr != nil {
				return nil, rerr
			}
		}
		if perr := w.putDocument(ctx, r.Key, r.Path, content); perr != nil {
			return nil, perr
		}
	}
	if rerr := w.recordAdoptions(ctx, held, resolved, current); rerr != nil {
		return nil, rerr
	}
	return out, nil
}

// rekeyScope moves every decision this checkout holds under one scope onto
// another. A no-op when they are already the same, which is the ordinary case:
// a document whose key equals its path (nothing recorded yet) and a document
// that did not move.
//
// The ledger is append-only, so the move is a fresh entry per unit carrying the
// record under its new scope, and the view row follows. Where the identity
// already holds a record for the unit, the one with the later Updated stays
// and the other leaves the view. A pull files the venue's verdict under the
// address on a checkout that has not resolved the document, so the address can
// hold a rejection given after the approval the identity holds. At an equal or
// unknown time the identity's record stays.
func (w *WorkStore) rekeyScope(ctx context.Context, from, to string) error {
	if from == "" || to == "" || from == to {
		return nil
	}
	moving, err := w.Priors(ctx, from)
	if err != nil {
		return err
	}
	if len(moving) == 0 {
		return nil
	}
	for _, u := range moving {
		k := Key{Scope: to, Unit: u.Unit, Variant: u.Variant}
		if p, taken, perr := w.pairingOf(ctx, k); perr != nil {
			return perr
		} else if taken {
			held, _ := w.applies(ctx, p)
			if !UpdatedBefore(held.Updated, u.Updated) {
				// Leaving the address's copy would make the same unit answer
				// twice.
				if derr := w.dropView(ctx, u.Key()); derr != nil {
					return derr
				}
				continue
			}
		}
		moved := u
		moved.Scope = to
		if aerr := w.append(ctx, moved, moved.Decision.By, OriginLocal, false); aerr != nil {
			return aerr
		}
		if derr := w.dropView(ctx, u.Key()); derr != nil {
			return derr
		}
	}
	return nil
}

// RekeyAddresses files every record this checkout holds under a document's
// path under the key keyFor gives the path, as AdoptDocuments does for the
// documents an extraction reads. A scope that is already a key, and a path
// keyFor answers with "" or the path itself, stay where they are.
func (w *WorkStore) RekeyAddresses(ctx context.Context, keyFor func(path string) string) error {
	rows, err := w.db.QueryContext(ctx,
		`SELECT DISTINCT scope FROM unit_view WHERE checkout = ? ORDER BY scope`, w.checkout)
	if err != nil {
		return fmt.Errorf("state: list scopes: %w", err)
	}
	var scopes []string
	for rows.Next() {
		var scope string
		if err := rows.Scan(&scope); err != nil {
			rows.Close()
			return fmt.Errorf("state: scan scope: %w", err)
		}
		scopes = append(scopes, scope)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("state: list scopes: %w", err)
	}
	for _, scope := range scopes {
		if scope == "" || reconcile.IsDocumentKey(scope) {
			continue
		}
		if err := w.rekeyScope(ctx, scope, keyFor(scope)); err != nil {
			return err
		}
	}
	return nil
}

// UpdatedBefore reports whether record time a is earlier than b. Times that
// parse are compared as instants, since a venue writes fractional seconds and
// a checkout whole ones. When either is empty the answer is false; other text
// is compared as text.
func UpdatedBefore(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	if errA == nil && errB == nil {
		return ta.Before(tb)
	}
	return a < b
}

// putDocument records where a document currently lives in this checkout and
// what it held. The key is its durable identity; the path is only its address,
// and moves without it.
func (w *WorkStore) putDocument(ctx context.Context, key, path string, content []string) error {
	encoded, err := json.Marshal(content)
	if err != nil {
		return fmt.Errorf("state: encode document %q content: %w", key, err)
	}
	_, err = w.db.ExecContext(ctx, `
INSERT INTO document (checkout, key, path, content) VALUES (?, ?, ?, ?)
ON CONFLICT(checkout, key) DO UPDATE SET path = excluded.path, content = excluded.content`,
		w.checkout, key, path, string(encoded))
	if err != nil {
		return fmt.Errorf("state: put document: %w", err)
	}
	return nil
}

// DocumentKey returns the key of the document at path as the project names
// it: the key this checkout resolved for the path, else the key of the
// earliest adoption the project recorded there. found is false when neither
// names one. It answers for one path what reading Documents and then
// AdoptedDocuments answers for every path, so a caller naming a single
// document reads the two rows that concern it rather than every document the
// project holds.
func (w *WorkStore) DocumentKey(ctx context.Context, path string) (key string, found bool, err error) {
	if w.db == nil {
		return "", false, nil
	}
	// Documents lists this checkout's documents by key and a later one at the
	// same path wins, so the greatest key does here.
	err = w.db.QueryRowContext(ctx,
		`SELECT key FROM document WHERE checkout = ? AND path = ? ORDER BY key DESC LIMIT 1`, w.checkout, path).Scan(&key)
	switch {
	case err == nil:
		return key, true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", false, fmt.Errorf("state: find the document at %s: %w", path, err)
	}
	err = w.db.QueryRowContext(ctx,
		`SELECT key FROM document_adoption WHERE path = ? ORDER BY first_at, key LIMIT 1`, path).Scan(&key)
	switch {
	case err == nil:
		return key, true, nil
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	default:
		return "", false, fmt.Errorf("state: find the adoption at %s: %w", path, err)
	}
}

// Checkout is the id of the checkout whose view this handle reads, the value
// unit_view.checkout and document.checkout hold for it. A query that joins the
// ledger's tables to another store's (projectdb.DB.Join) narrows to it.
func (w *WorkStore) Checkout() string { return w.checkout }

// DocumentPaths returns the documents this checkout knows as key to current
// path.
func (w *WorkStore) DocumentPaths(ctx context.Context) (map[string]string, error) {
	rows, err := w.db.QueryContext(ctx,
		`SELECT key, path FROM document WHERE checkout = ? ORDER BY key`, w.checkout)
	if err != nil {
		return nil, fmt.Errorf("state: list documents: %w", err)
	}
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var key, path string
		if err := rows.Scan(&key, &path); err != nil {
			return nil, fmt.Errorf("state: scan document: %w", err)
		}
		out[key] = path
	}
	return out, rows.Err()
}

// carryLegacyRows moves a pre-ledger database across: every unit row becomes a
// ledger entry and a view row for this checkout, and every document row becomes
// this checkout's.
//
// The rows are authored work, so they are carried rather than reset. A row that
// was staged and never committed has no other copy, and the ledger is where it
// belongs now.
func (w *WorkStore) carryLegacyRows(ctx context.Context) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: carry pre-ledger rows: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	carried, err := carryLegacyUnits(ctx, tx, w.checkout, w.clock())
	if err != nil {
		return err
	}
	moved, err := carryLegacyDocuments(ctx, tx, w.checkout)
	if err != nil {
		return err
	}
	if !carried && !moved {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: carry pre-ledger rows: %w", err)
	}
	return nil
}

func carryLegacyUnits(ctx context.Context, tx *storage.Tx, checkout string, now time.Time) (bool, error) {
	present, err := tableExists(ctx, tx, "unit_state")
	if err != nil || !present {
		return false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT payload, staged FROM unit_state`)
	if err != nil {
		return false, fmt.Errorf("state: read pre-ledger units: %w", err)
	}
	type legacy struct {
		unit   UnitState
		staged bool
	}
	var held []legacy
	for rows.Next() {
		var payload string
		var staged int
		if serr := rows.Scan(&payload, &staged); serr != nil {
			rows.Close()
			return false, fmt.Errorf("state: scan pre-ledger unit: %w", serr)
		}
		var u UnitState
		if uerr := json.Unmarshal([]byte(payload), &u); uerr != nil {
			rows.Close()
			return false, fmt.Errorf("state: parse pre-ledger unit: %w", uerr)
		}
		held = append(held, legacy{unit: u, staged: staged == 1})
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		return false, fmt.Errorf("state: read pre-ledger units: %w", rerr)
	}
	rows.Close()

	for _, l := range held {
		origin := OriginImport
		if l.staged {
			origin = OriginLocal
		}
		if ierr := insertEntry(ctx, tx, l.unit, l.unit.Decision.By, origin, false, now, false); ierr != nil {
			return false, ierr
		}
		if verr := putView(ctx, tx, checkout, viewRow{pairing: l.unit.Pairing()}, !l.staged); verr != nil {
			return false, verr
		}
	}
	if _, derr := tx.ExecContext(ctx, `DROP TABLE unit_state`); derr != nil {
		return false, fmt.Errorf("state: retire pre-ledger units: %w", derr)
	}
	return true, nil
}

func carryLegacyDocuments(ctx context.Context, tx *storage.Tx, checkout string) (bool, error) {
	present, err := tableExists(ctx, tx, "document_legacy")
	if err != nil || !present {
		return false, err
	}
	// The WHERE clause is what tells SQLite that ON CONFLICT belongs to the
	// INSERT rather than to the SELECT it takes its rows from.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO document (checkout, key, path, content)
SELECT ?, key, path, content FROM document_legacy WHERE true
ON CONFLICT(checkout, key) DO NOTHING`, checkout); err != nil {
		return false, fmt.Errorf("state: carry pre-ledger documents: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE document_legacy`); err != nil {
		return false, fmt.Errorf("state: retire pre-ledger documents: %w", err)
	}
	return true, nil
}

func tableExists(ctx context.Context, tx *storage.Tx, name string) (bool, error) {
	var found string
	err := tx.QueryRowContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("state: look for table %q: %w", name, err)
	}
	return true, nil
}

// shardOf groups units into one file per document scope, so editing the docs
// does not rewrite the shard holding the interface strings. Units with no scope
// yet land in a shared shard rather than being dropped.
func shardOf(u UnitState) string {
	if s := strings.TrimSpace(u.Scope); s != "" {
		return s
	}
	return "unscoped"
}

// sortUnits orders by the identity key, (scope, unit, variant), so a shard's
// bytes depend only on its contents.
func sortUnits(units []UnitState) {
	sort.Slice(units, func(i, j int) bool { return unitLess(units[i], units[j]) })
}

// unitLess is the one ordering over unit records: the identity key, field by
// field, then the pairing's hashes and revisions.
//
// The hashes settle an order the key alone leaves open. A checkout's view holds
// one row per key, so they never decide anything there; the ledger holds an
// entry per PAIRING, so one unit can appear under several, and a serialization
// of the ledger needs a total order to be stable.
func unitLess(a, b UnitState) bool {
	if a.Scope != b.Scope {
		return a.Scope < b.Scope
	}
	if a.Unit != b.Unit {
		return a.Unit < b.Unit
	}
	ka, _ := a.Variant.MarshalText()
	kb, _ := b.Variant.MarshalText()
	if string(ka) != string(kb) {
		return string(ka) < string(kb)
	}
	if a.ContentHash != b.ContentHash {
		return a.ContentHash < b.ContentHash
	}
	if a.TargetHash != b.TargetHash {
		return a.TargetHash < b.TargetHash
	}
	if a.Basis != b.Basis {
		return a.Basis < b.Basis
	}
	return a.Revision < b.Revision
}
