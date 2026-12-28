// Package history is the block history of a project: every recorded change to
// an edition of a block, as the context store keeps it.
//
// An edit is recorded as a content.edit operation in the workspace's log
// (core/projector). The projector projects each operation into the
// block_history table this package owns, one row per edition the edit changed.
// A row carries the revisions around the change, the basis a derived edition was
// made from, the identity evidence reconciliation matches on, and who made the
// change through which surface. The table answers "who changed this edition,
// when, and from what", and a rebuild writes the same rows again from the log.
//
// The projector is the only writer. Everything else reads.
package history

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/storage"
)

// Row is one recorded change to one edition of one block.
type Row struct {
	// Op is the id of the content.edit operation that recorded the change.
	Op string
	// Address is that operation's content address, which every log holding
	// the operation agrees on, whatever id each recorded it under first.
	Address string
	// Doc is the document's key.
	Doc string
	// Block is the block as the read reported it: its durable key where
	// reconciliation assigned one, else the structural name the format gives.
	Block string
	// Key is the durable key reconciliation assigned, when it assigned one.
	Key string
	// Edition is the edition's key in its text form ("en", "fr",
	// "en;channel=short").
	Edition string
	// Before and After are the edition revisions around the change. Before
	// is "absent" for an edition the change created, and After for one it
	// removed.
	Before string
	After  string
	// Basis is the authoritative edition's revision a derived edition was made
	// from, when the change recorded one.
	Basis string
	// ContentHash and ContextHash are the block's identity signals after the
	// change, what core/reconcile matches a later read against.
	ContentHash string
	ContextHash string
	// Actor is who made the change: person, agent or tool, or ActorExternal
	// for an edit made outside kapi that a read observed. ActorName and
	// Session say which one.
	Actor     string
	ActorName string
	Session   string
	// Origin is the surface that applied the change: apply, desktop,
	// flow:<name>, merge, pull or observed.
	Origin string
	// Producer is how a tool in a flow produced a derived edition: the
	// provider and model behind it and the governing context it was produced
	// under (model.Origin). A translation a person or an agent wrote has the
	// governing context its commit check held it to, and an agent's names the
	// agent. The zero value for any other edit, and for a tool that stamped
	// nothing.
	Producer model.Origin
	// Ops are the kinds of the operations that changed the edition, in the
	// order they applied: set_content, replace_text, remove_edition and the
	// rest of the change contract's kinds. Empty for a change no operation
	// explains, such as an edit made outside kapi.
	Ops []string
	// Tool is the tool in a flow that changed the edition, where the record
	// names one.
	Tool string
	// At is when the operation was accepted.
	At time.Time
}

// ActorExternal is the actor of a change kapi observed rather than applied:
// an edit made outside kapi (an editor's save, a checkout of another
// revision), whose author nobody knows. Only an observed record names it; no
// surface sends a change as it.
const ActorExternal = "external"

// OriginObserved is the origin of an observed change.
const OriginObserved = "observed"

// OriginPull is the origin of a change kapi pull applied: a venue's
// translation brought into the checkout. The venue made it from a source the
// checkout never recorded, so the change records no basis.
const OriginPull = "pull"

// EditionRef names one edition of one block inside a document.
type EditionRef struct {
	Block   string
	Edition string
}

// Store is the block history kept in a project's context store.
type Store struct {
	db *storage.DB
}

var migrations = []storage.Migration{{
	Version:     1,
	Description: "block history",
	// One row per edition an edit changed. The document, the block, the
	// edition and the operation identify it, and the key in that order is also
	// the index every read of one edition's history walks.
	// block_history_reached answers which operation left an edition at a
	// revision without reading the rest of the document.
	//
	// block_history_op holds one row per operation: its content address, which
	// every log holding the operation agrees on, and its document. Two merged
	// logs that recorded one edit under different ids keep the older id, and
	// its operation takes the other's place.
	SQL: `
CREATE TABLE IF NOT EXISTS block_history (
    op           TEXT NOT NULL,
    doc          TEXT NOT NULL,
    block        TEXT NOT NULL,
    key          TEXT NOT NULL DEFAULT '',
    edition      TEXT NOT NULL DEFAULT '',
    before       TEXT NOT NULL DEFAULT '',
    after        TEXT NOT NULL DEFAULT '',
    basis        TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    context_hash TEXT NOT NULL DEFAULT '',
    actor        TEXT NOT NULL DEFAULT '',
    actor_name   TEXT NOT NULL DEFAULT '',
    session      TEXT NOT NULL DEFAULT '',
    origin       TEXT NOT NULL DEFAULT '',
    at           TEXT NOT NULL,
    PRIMARY KEY (doc, block, edition, op)
);
CREATE INDEX IF NOT EXISTS block_history_doc ON block_history(doc, op);
CREATE INDEX IF NOT EXISTS block_history_reached ON block_history(doc, block, edition, after, op);
CREATE TABLE IF NOT EXISTS block_history_op (
    op      TEXT NOT NULL PRIMARY KEY,
    address TEXT NOT NULL UNIQUE,
    doc     TEXT NOT NULL
);`,
}, {
	Version:     2,
	Description: "the producer of a derived edition",
	// The producer's stamp, as JSON, empty when the change carried none.
	SQL: `ALTER TABLE block_history ADD COLUMN producer TEXT NOT NULL DEFAULT '';`,
}, {
	Version:     3,
	Description: "the operation kinds and the tool behind a change",
	// The kinds as a comma-separated list, empty when the change named none.
	SQL: `ALTER TABLE block_history ADD COLUMN ops TEXT NOT NULL DEFAULT '';
ALTER TABLE block_history ADD COLUMN tool TEXT NOT NULL DEFAULT '';`,
}}

// migrationsTable is the history's ledger.
const migrationsTable = "history"

// Check reports why this build cannot open the block history in db, such as one
// a newer release wrote. It writes nothing.
func Check(ctx context.Context, db *storage.DB) error {
	return storage.Check(ctx, db, migrationsTable, migrations)
}

// Open binds the block history to a context database, creating its table.
func Open(db *storage.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("history: no database")
	}
	if err := storage.Migrate(db, migrationsTable, migrations); err != nil {
		return nil, fmt.Errorf("history: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// timeLayout is how an instant is stored: RFC 3339 with nanoseconds in UTC,
// which sorts lexically in time order.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// Put writes rows in one transaction, each operation's rows after its
// address. An operation that arrives for an address another operation holds
// takes that operation's place: its rows are removed, which is what a merge
// that kept the older of two ids for one edit leaves a rebuild to write. A row
// the store already holds, by its document, block, edition and operation, is
// written again with the arriving values.
func (s *Store) Put(ctx context.Context, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("history: put: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `
INSERT INTO block_history (op, doc, block, key, edition, before, after, basis,
    content_hash, context_hash, actor, actor_name, session, origin, producer, ops, tool, at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(doc, block, edition, op) DO UPDATE SET
    key = excluded.key, before = excluded.before, after = excluded.after,
    basis = excluded.basis, content_hash = excluded.content_hash, context_hash = excluded.context_hash,
    actor = excluded.actor, actor_name = excluded.actor_name, session = excluded.session,
    origin = excluded.origin, producer = excluded.producer, ops = excluded.ops, tool = excluded.tool,
    at = excluded.at`)
	if err != nil {
		return fmt.Errorf("history: put: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	op := ""
	for _, r := range rows {
		if r.Op != op {
			if err := putOp(ctx, tx, r); err != nil {
				return err
			}
			op = r.Op
		}
		producer, err := producerText(r.Producer)
		if err != nil {
			return fmt.Errorf("history: put %s %s@%s: %w", r.Doc, r.Block, r.Edition, err)
		}
		if _, err := stmt.ExecContext(ctx,
			r.Op, r.Doc, r.Block, r.Key, r.Edition, r.Before, r.After, r.Basis,
			r.ContentHash, r.ContextHash, r.Actor, r.ActorName, r.Session, r.Origin, producer,
			strings.Join(r.Ops, ","), r.Tool, r.At.UTC().Format(timeLayout)); err != nil {
			return fmt.Errorf("history: put %s %s@%s: %w", r.Doc, r.Block, r.Edition, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("history: put: %w", err)
	}
	return nil
}

// putOp records the operation a row belongs to under its address, removing
// the rows of another operation that held the address.
func putOp(ctx context.Context, tx *storage.Tx, r Row) error {
	if r.Address == "" {
		return fmt.Errorf("history: put %s: the operation has no address", r.Op)
	}
	var held, doc string
	switch err := tx.QueryRowContext(ctx, `SELECT op, doc FROM block_history_op WHERE address = ?`, r.Address).Scan(&held, &doc); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("history: put %s: %w", r.Op, err)
	case held != r.Op:
		if _, err := tx.ExecContext(ctx, `DELETE FROM block_history WHERE doc = ? AND op = ?`, doc, held); err != nil {
			return fmt.Errorf("history: replace %s: %w", held, err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM block_history_op WHERE op = ?`, held); err != nil {
			return fmt.Errorf("history: replace %s: %w", held, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO block_history_op (op, address, doc) VALUES (?, ?, ?)
ON CONFLICT(op) DO NOTHING`, r.Op, r.Address, r.Doc); err != nil {
		return fmt.Errorf("history: put %s: %w", r.Op, err)
	}
	return nil
}

const columns = `h.op, COALESCE(o.address, ''), h.doc, h.block, h.key, h.edition, h.before, h.after, h.basis,
    h.content_hash, h.context_hash, h.actor, h.actor_name, h.session, h.origin, h.producer, h.ops, h.tool, h.at`

// from is the rows read with columns: the history with each operation's
// address.
const from = ` FROM block_history h LEFT JOIN block_history_op o ON o.op = h.op`

// Edition returns the recorded changes to one edition of one block, most
// recent first: at most limit of them, or every one when limit is zero.
func (s *Store) Edition(ctx context.Context, doc, block, edition string, limit int) ([]Row, error) {
	if limit <= 0 {
		limit = -1 // SQLite reads a negative LIMIT as none
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+`
WHERE h.doc = ? AND h.block = ? AND h.edition = ? ORDER BY h.op DESC LIMIT ?`, doc, block, edition, limit)
	if err != nil {
		return nil, fmt.Errorf("history: read %s %s@%s: %w", doc, block, edition, err)
	}
	return scan(rows)
}

// LastWrite returns the most recent recorded change to one edition of one
// block: who last wrote it, when, and through which surface. found is false
// when nothing has been recorded for it.
func (s *Store) LastWrite(ctx context.Context, doc, block, edition string) (row Row, found bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+`
WHERE h.doc = ? AND h.block = ? AND h.edition = ? ORDER BY h.op DESC LIMIT 1`, doc, block, edition)
	if err != nil {
		return Row{}, false, fmt.Errorf("history: read %s %s@%s: %w", doc, block, edition, err)
	}
	out, err := scan(rows)
	if err != nil || len(out) == 0 {
		return Row{}, false, err
	}
	return out[0], true, nil
}

// Wrote returns the recorded change that left one edition of one block at
// revision rev: the most recent one a writer recorded, or, when only reads
// observed the edition at rev, the most recent observed one. found is false
// when no recorded change left the edition at rev.
//
// The history is shared by every branch of a checkout, so the change that
// wrote the content an edition holds now is not always the latest: a checkout
// of another branch brings back a revision an earlier change left. And an
// observed change never takes a revision from the writer that recorded it,
// which is what a read that overlapped that writer's commit records.
func (s *Store) Wrote(ctx context.Context, doc, block, edition, rev string) (row Row, found bool, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+`
WHERE h.doc = ? AND h.block = ? AND h.edition = ? AND h.after = ?
ORDER BY h.origin = ?, h.op DESC LIMIT 1`, doc, block, edition, rev, OriginObserved)
	if err != nil {
		return Row{}, false, fmt.Errorf("history: read %s %s@%s at %s: %w", doc, block, edition, rev, err)
	}
	out, err := scan(rows)
	if err != nil || len(out) == 0 {
		return Row{}, false, err
	}
	return out[0], true, nil
}

// Empty reports whether the history holds no change at all.
func (s *Store) Empty(ctx context.Context) (bool, error) {
	var one int
	switch err := s.db.QueryRowContext(ctx, `SELECT 1 FROM block_history LIMIT 1`).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("history: %w", err)
	}
	return false, nil
}

// Latest returns the most recent recorded change to each edition of each
// block in one document: one row per edition, however long its history. Named
// editions limit it to those editions. It finds each edition's most recent
// operation in one pass over the document's entries in the primary key, then
// reads that one row of each.
func (s *Store) Latest(ctx context.Context, doc string, editions ...string) ([]Row, error) {
	args := []any{doc}
	for _, e := range editions {
		args = append(args, e)
	}
	rows, err := s.db.QueryContext(ctx, latestQuery(len(editions)), args...)
	if err != nil {
		return nil, fmt.Errorf("history: read the latest of %s: %w", doc, err)
	}
	return scan(rows)
}

// Translation is a derived edition a recorded change left, and the source it
// was made from.
type Translation struct {
	Block string
	// Revision is the edition's revision after the change.
	Revision string
	// Basis is the revision of the source, and ContentHash the hash of its
	// text.
	Basis, ContentHash string
}

// Translations returns, for every block of a document with a recorded change to
// edition that names the source it was made from, the most recent such change:
// that source and what the change left. An edition the change removed is left
// out.
func (s *Store) Translations(ctx context.Context, doc, edition string) ([]Translation, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT h.block, h.after, h.basis, h.content_hash
  FROM (SELECT DISTINCT block FROM block_history WHERE doc = ?1 AND edition = ?2) l
 CROSS JOIN block_history h ON h.doc = ?1 AND h.block = l.block AND h.edition = ?2
        AND h.op = (SELECT o.op FROM block_history o
                     WHERE o.doc = ?1 AND o.block = l.block AND o.edition = ?2 AND o.basis <> ''
                     ORDER BY o.op DESC LIMIT 1)
 WHERE h.after <> ?3`, doc, edition, model.AbsentRevision)
	if err != nil {
		return nil, fmt.Errorf("history: read the translations of %s: %w", doc, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Translation
	for rows.Next() {
		var t Translation
		if err := rows.Scan(&t.Block, &t.Revision, &t.Basis, &t.ContentHash); err != nil {
			return nil, fmt.Errorf("history: scan: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Made returns every translation a recorded change to edition left in a
// document, once with each source it was made from: the most recent change that
// left it so, under the name its block had then. A block takes another name when
// a text is added above it, and the next change recorded under its old name is
// about another text.
func (s *Store) Made(ctx context.Context, doc, edition string) ([]Row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+`
  FROM (SELECT block, MAX(op) AS op FROM block_history
         WHERE doc = ?1 AND edition = ?2 AND basis <> '' AND after <> ?3 GROUP BY after, basis, content_hash) l
 CROSS JOIN block_history h ON h.doc = ?1 AND h.block = l.block AND h.edition = ?2 AND h.op = l.op
  LEFT JOIN block_history_op o ON o.op = h.op
 ORDER BY h.op DESC, h.block`, doc, edition, model.AbsentRevision)
	if err != nil {
		return nil, fmt.Errorf("history: read what was made of %s: %w", doc, err)
	}
	return scan(rows)
}

// Unsourced returns every change to one edition of a document that names no
// source the text was made from, most recent first. A change that removed the
// text is left out.
func (s *Store) Unsourced(ctx context.Context, doc, edition string) ([]Row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+`
WHERE h.doc = ? AND h.edition = ? AND h.basis = '' AND h.after <> ?
ORDER BY h.op DESC, h.block`, doc, edition, model.AbsentRevision)
	if err != nil {
		return nil, fmt.Errorf("history: read the changes of %s without a source: %w", doc, err)
	}
	return scan(rows)
}

// latestQuery is what Latest runs for a document (?1) and the editions named
// after it, or every edition when editions is zero. The heads come first, so
// each is one seek of the primary key rather than a scan of the document's
// history joined to them (CROSS JOIN fixes the order).
func latestQuery(editions int) string {
	only := ""
	if editions > 0 {
		only = ` AND edition IN (?` + strings.Repeat(`, ?`, editions-1) + `)`
	}
	return `SELECT ` + columns + `
  FROM (SELECT block, edition, MAX(op) AS op FROM block_history
         WHERE doc = ?1` + only + ` GROUP BY block, edition) l
 CROSS JOIN block_history h ON h.doc = ?1 AND h.block = l.block AND h.edition = l.edition AND h.op = l.op
  LEFT JOIN block_history_op o ON o.op = h.op`
}

// Document returns every recorded change in one document, most recent first.
func (s *Store) Document(ctx context.Context, doc string) ([]Row, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+from+`
WHERE h.doc = ? ORDER BY h.op DESC, h.block, h.edition`, doc)
	if err != nil {
		return nil, fmt.Errorf("history: read %s: %w", doc, err)
	}
	return scan(rows)
}

// Heads returns, for each edition of a document that has a recorded change,
// the operation that recorded its most recent one.
func (s *Store) Heads(ctx context.Context, doc string) (map[EditionRef]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT block, edition, MAX(op) FROM block_history
WHERE doc = ? GROUP BY block, edition`, doc)
	if err != nil {
		return nil, fmt.Errorf("history: read the heads of %s: %w", doc, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[EditionRef]string{}
	for rows.Next() {
		var ref EditionRef
		var op string
		if err := rows.Scan(&ref.Block, &ref.Edition, &op); err != nil {
			return nil, fmt.Errorf("history: read the heads of %s: %w", doc, err)
		}
		out[ref] = op
	}
	return out, rows.Err()
}

// Reach names an edition of a block at one revision.
type Reach struct {
	Block   string
	Edition string
	Rev     string
}

// Reached returns, for each revision named, the content address of the
// operation that most recently left that edition of a document at it. A
// change that starts from a revision extends that operation. A revision no
// recorded change reached is left out.
//
// Each revision is looked up on its own through the block_history_reached
// index, so the cost follows the revisions asked about rather than the length
// of the document's history.
func (s *Store) Reached(ctx context.Context, doc string, revs []Reach) (map[Reach]string, error) {
	out := map[Reach]string{}
	if len(revs) == 0 {
		return out, nil
	}
	type want struct {
		B string `json:"b"`
		E string `json:"e"`
		R string `json:"r"`
	}
	wants := make([]want, len(revs))
	for i, r := range revs {
		wants[i] = want{B: r.Block, E: r.Edition, R: r.Rev}
	}
	list, err := json.Marshal(wants)
	if err != nil {
		return nil, fmt.Errorf("history: read the revisions of %s: %w", doc, err)
	}
	rows, err := s.db.QueryContext(ctx, reachedQuery, string(list), doc)
	if err != nil {
		return nil, fmt.Errorf("history: read the revisions of %s: %w", doc, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r Reach
		var address sql.NullString
		if err := rows.Scan(&r.Block, &r.Edition, &r.Rev, &address); err != nil {
			return nil, fmt.Errorf("history: read the revisions of %s: %w", doc, err)
		}
		if address.Valid {
			out[r] = address.String
		}
	}
	return out, rows.Err()
}

// reachedQuery is what Reached runs: each revision of a JSON list (?1) looked
// up in one document (?2).
const reachedQuery = `
SELECT json_extract(w.value, '$.b'), json_extract(w.value, '$.e'), json_extract(w.value, '$.r'),
       (SELECT o.address FROM block_history h JOIN block_history_op o ON o.op = h.op
         WHERE h.doc = ?2
           AND h.block = json_extract(w.value, '$.b')
           AND h.edition = json_extract(w.value, '$.e')
           AND h.after = json_extract(w.value, '$.r')
         ORDER BY h.op DESC LIMIT 1)
  FROM json_each(?1) w`

// DocumentHead returns the operation that recorded the most recent change in a
// document, and "" when none is recorded. A reader caching what it derived
// from a document's history keys the cache by it.
func (s *Store) DocumentHead(ctx context.Context, doc string) (string, error) {
	var op sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(op) FROM block_history WHERE doc = ?`, doc).Scan(&op); err != nil {
		return "", fmt.Errorf("history: read the head of %s: %w", doc, err)
	}
	return op.String, nil
}

// Priors returns the identity evidence of every block a document's history
// names, as core/reconcile takes it: one unit per block, keyed by its durable
// key (or its name, where it had none), with the content and context hashes
// of its most recent change.
func (s *Store) Priors(ctx context.Context, doc string) ([]reconcile.Prior, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT CASE WHEN key <> '' THEN key ELSE block END AS k, content_hash, context_hash, MAX(op)
  FROM block_history
 WHERE doc = ? AND content_hash <> ''
 GROUP BY k
 ORDER BY k`, doc)
	if err != nil {
		return nil, fmt.Errorf("history: read the priors of %s: %w", doc, err)
	}
	defer func() { _ = rows.Close() }()
	var out []reconcile.Prior
	for rows.Next() {
		var u reconcile.Prior
		var op string
		if err := rows.Scan(&u.Key, &u.ContentHash, &u.ContextHash, &op); err != nil {
			return nil, fmt.Errorf("history: read the priors of %s: %w", doc, err)
		}
		u.Scope = doc
		out = append(out, u)
	}
	return out, rows.Err()
}

// scan reads rows selected with columns, and closes them.
func scan(rows *sql.Rows) ([]Row, error) {
	defer func() { _ = rows.Close() }()
	var out []Row
	for rows.Next() {
		var r Row
		var at, producer, ops string
		if err := rows.Scan(&r.Op, &r.Address, &r.Doc, &r.Block, &r.Key, &r.Edition, &r.Before, &r.After, &r.Basis,
			&r.ContentHash, &r.ContextHash, &r.Actor, &r.ActorName, &r.Session, &r.Origin, &producer, &ops, &r.Tool, &at); err != nil {
			return nil, fmt.Errorf("history: scan: %w", err)
		}
		if ops != "" {
			r.Ops = strings.Split(ops, ",")
		}
		if producer != "" {
			if err := json.Unmarshal([]byte(producer), &r.Producer); err != nil {
				return nil, fmt.Errorf("history: read the producer of %s: %w", r.Op, err)
			}
		}
		t, err := time.Parse(timeLayout, at)
		if err != nil {
			return nil, fmt.Errorf("history: read the moment of %s: %w", r.Op, err)
		}
		r.At = t
		out = append(out, r)
	}
	return out, rows.Err()
}

// producerText is a producer's stamp as the store keeps it: JSON, or "" for
// none.
func producerText(o model.Origin) (string, error) {
	if o == (model.Origin{}) {
		return "", nil
	}
	data, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
