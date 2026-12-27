package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/storage"
)

// Sync moves one project's operations between this workspace and a remote.
//
// Pull merges the remote's unseen segments into the log by id and hands them
// to the Applier. Push writes what the remote lacks as one new segment under
// this workspace's writer id for the project and remote. What the workspace knows about a remote is kept
// in the registry database per project and remote, so another remote starts
// afresh.
//
// A remote belongs to one project. The kinds in SyncOptions.LocalKinds (the
// registration, the checkpoints) stay on the machine that recorded them.

// syncMigrationsTable is the sync state's own migration ledger inside
// `workspace.db`.
const syncMigrationsTable = "workspace_sync_migrations"

var syncMigrations = []storage.Migration{{
	Version:     1,
	Description: "context sync state",
	SQL: `
CREATE TABLE IF NOT EXISTS workspace_sync_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS workspace_sync_known (
    remote TEXT NOT NULL,
    id     TEXT NOT NULL,
    PRIMARY KEY (remote, id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS workspace_sync_segments (
    remote  TEXT NOT NULL,
    name    TEXT NOT NULL,
    pending INTEGER NOT NULL,
    applied INTEGER NOT NULL,
    blob    TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (remote, name)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS workspace_sync_contact (
    remote TEXT PRIMARY KEY,
    at     TEXT NOT NULL,
    error  TEXT NOT NULL DEFAULT ''
);`,
}, {
	Version:     2,
	Description: "admitted markers read from a governing remote",
	SQL: `
CREATE TABLE IF NOT EXISTS workspace_sync_judgements (
    remote TEXT NOT NULL,
    name   TEXT NOT NULL,
    PRIMARY KEY (remote, name)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS workspace_sync_admitted (
    remote TEXT NOT NULL,
    id     TEXT NOT NULL,
    PRIMARY KEY (remote, id)
) WITHOUT ROWID;`,
}, {
	// Which segments this workspace wrote. A remote segment's name carries a
	// writer id, and anyone who can write to the remote can choose it, so the
	// origin of an operation is read from what this workspace recorded when a
	// push was confirmed, never from a name. A row from before the column
	// reads as pulled: nothing this workspace kept says otherwise, and its
	// next push of new operations marks those.
	Version:     3,
	Description: "segments this workspace pushed",
	SQL:         `ALTER TABLE workspace_sync_segments ADD COLUMN pushed INTEGER NOT NULL DEFAULT 0;`,
}}

// syncTables are the tables of the sync state, each keyed by Sync.rid.
var syncTables = []string{"workspace_sync_known", "workspace_sync_segments", "workspace_sync_contact", "workspace_sync_judgements", "workspace_sync_admitted"}

// SegmentOps bounds the operations one segment carries, so a push after a
// long time offline writes several moderate files rather than one large one.
const SegmentOps = 1000

// CheckpointEvery is how many operations a remote may gain after its newest
// checkpoint before a push adds another, for a fast first pull.
const CheckpointEvery = 5000

// RelistEvery is how long a pull lists only what a remote created since the
// last pull (RemoteChanges) before it lists every name again. A position
// cannot show that the remote's history was replaced, as a restore from a
// backup replaces it, so the whole list is compared at this interval.
const RelistEvery = 24 * time.Hour

// Applier brings a project's stores up to date with its log, and reads and
// writes the checkpoints a remote carries. core/projector implements it.
type Applier interface {
	// Apply applies the operations merged into the log. rebuild asks for the
	// stores to be written again from the log in id order, which is needed
	// when a merged operation sorts before one already applied.
	Apply(ctx context.Context, rebuild bool) error
	// Checkpoint writes the project's projections as a checkpoint file that
	// includes the operations of the segments named, and reports the last
	// operation it includes.
	Checkpoint(ctx context.Context, segments []string) (data []byte, through string, err error)
	// CheckpointMark reads which operation a checkpoint file stands at, the
	// segments it includes, and the blobs of this workspace it names, which
	// travel with it.
	CheckpointMark(data []byte) (through string, segments, blobs []string, err error)
	// InstallCheckpoint records a checkpoint file in the log, as of the
	// operations the log holds now, so the next rebuild starts from it.
	InstallCheckpoint(ctx context.Context, data []byte) error
}

// JudgedKinds is an Applier that names the operation kinds a governing
// remote judges (Governed): the kinds that take effect from such a remote
// only when an admitted marker names them. core/projector implements it. A
// pull from a governing remote through an Applier that does not is refused,
// so no judged operation takes effect for want of knowing it is judged.
type JudgedKinds interface {
	Judged(kind string) bool
}

// SyncOptions configures a Sync.
type SyncOptions struct {
	// LocalKinds are the operation kinds that never leave this machine.
	LocalKinds []string
	// CheckpointEvery overrides CheckpointEvery; zero keeps it, a negative
	// value never writes one.
	CheckpointEvery int
	// RelistEvery overrides RelistEvery; zero keeps it, a negative value
	// lists every name on each pull.
	RelistEvery time.Duration
	// Judge decides which operations pulled from a remote that does not
	// govern what it holds stand as suggestions. Such a remote carries no
	// verdict anyone may trust (fromRemote), so the workspace judges what it
	// merges from one itself and records a verdict naming what Judge demotes
	// beside it. It reads the log through w, which holds the operations'
	// blobs by then. A pull from such a remote with no Judge is refused.
	Judge func(ctx context.Context, w *Workspace, pulled []Op) (demoted []string, err error)
}

// ErrNoJudge refuses a pull from a remote that does not govern what it holds
// when the sync has nothing to judge its operations with (SyncOptions.Judge).
var ErrNoJudge = errors.New("workspace: a pull from a remote that does not govern what it holds needs a judge")

// Sync is one project's link to one remote.
type Sync struct {
	w       *Workspace
	remote  Remote
	key     ProjectKey
	applier Applier
	opts    SyncOptions
	// rid keys the sync state: the project and the remote.
	rid string
	// pulled holds the segment names the last pull listed, for the push that
	// follows it (Push), and is nil when no pull has run since the last push.
	pulled []string
}

// Remote is the remote the sync reaches.
func (s *Sync) Remote() Remote { return s.remote }

// SyncStatus says how far this workspace and the remote are apart.
type SyncStatus struct {
	// Remote describes the remote.
	Remote RemoteDescriptor `json:"remote"`
	// ToPush counts the project's operations the remote is not known to hold.
	ToPush int `json:"to_push"`
	// ToPushLogged counts the context operations among them, the ones `kapi
	// context log` lists. The rest are the writes to the project's stores that
	// keeping a rule or importing a voice or terms made.
	ToPushLogged int `json:"to_push_logged"`
	// ToPull counts the operations in segments read from the remote and not
	// yet merged.
	ToPull int `json:"to_pull"`
	// Contacted is when the remote was last reached; zero when never.
	Contacted time.Time `json:"contacted,omitzero"`
	// Error is what the last attempt to reach it reported, empty when it
	// succeeded.
	Error string `json:"error,omitempty"`
}

// PullReport says what a pull merged.
type PullReport struct {
	SyncStatus
	// Segments counts the segments read.
	Segments int `json:"segments"`
	// Merged counts the operations the log did not hold before.
	Merged int `json:"merged"`
	// Rebuilt reports that the stores were written again from the log.
	Rebuilt bool `json:"rebuilt,omitempty"`
	// Checkpoint is the operation a first pull started from, when the remote
	// held a checkpoint it could use.
	Checkpoint string `json:"checkpoint,omitempty"`
	// Empty reports that the remote lists no segments at all: nothing has
	// been pushed to it yet.
	Empty bool `json:"empty,omitempty"`
	// PassedOver names what the remote's listing left out because it is not
	// a file the layout writes, such as a link placed in a shared folder: at
	// most FileRemote's PassedOverShown names, as the folder spells them.
	// PassedOverTotal counts them all.
	PassedOver      []string `json:"passed_over,omitempty"`
	PassedOverTotal int      `json:"passed_over_total,omitempty"`
}

// passedOverReporter is a remote that leaves entries out of a listing and
// can say which (FileRemote).
type passedOverReporter interface {
	TakePassedOver() ([]string, int)
}

// PushReport says what a push wrote.
type PushReport struct {
	SyncStatus
	// Pushed counts the operations written.
	Pushed int `json:"pushed"`
	// PushedLogged counts the context operations among them (ToPushLogged).
	PushedLogged int `json:"pushed_logged"`
	// Segments counts the segment files written.
	Segments int `json:"segments"`
	// Blobs counts the blobs written.
	Blobs int `json:"blobs"`
	// Checkpoint is the operation of the checkpoint written, when one was.
	Checkpoint string `json:"checkpoint,omitempty"`

	written []string
}

// NewSync links a project to a remote.
func (w *Workspace) NewSync(remote Remote, key ProjectKey, applier Applier, opts SyncOptions) *Sync {
	return &Sync{
		w: w, remote: remote, key: key, applier: applier, opts: opts,
		rid: syncRID(key, remote.Describe()),
	}
}

// syncRID keys the sync state of a project with one remote.
func syncRID(key ProjectKey, remote RemoteDescriptor) string {
	return string(key) + " " + remote.ID()
}

// sync brings the sync state's schema up to date on first use.
func (w *Workspace) sync() (*storage.DB, error) {
	if w.backend.Describe().ReadOnly {
		return w.registry, nil
	}
	w.syncOnce.Do(func() {
		w.syncErr = storage.Migrate(w.registry, syncMigrationsTable, syncMigrations)
	})
	if w.syncErr != nil {
		return nil, fmt.Errorf("workspace: migrate sync state: %w", w.syncErr)
	}
	return w.registry, nil
}

// WriterID returns the id this workspace writes the project's segments under
// on one remote, minting one the first time it is asked for. Each project and
// remote gets an id of its own, so an id the readers of one remote project
// see in its log names nothing this workspace writes anywhere else before it
// pushes there.
func (w *Workspace) WriterID(ctx context.Context, project ProjectKey, remote RemoteDescriptor) (string, error) {
	if project == "" || remote.ID() == ":" {
		return "", errors.New("workspace: a writer id needs a project and a remote")
	}
	db, err := w.sync()
	if err != nil {
		return "", err
	}
	key := writerMetaKey(syncRID(project, remote))
	id, err := heldWriterID(ctx, db, key)
	if err != nil || id != "" {
		return id, err
	}
	var raw [10]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	id = encodeCrockford(raw[:])
	if _, err := db.ExecContext(ctx,
		`INSERT INTO workspace_sync_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`, key, id); err != nil {
		return "", fmt.Errorf("workspace: record the writer id: %w", err)
	}
	return heldWriterID(ctx, db, key)
}

// WriterID returns the id this workspace writes the project's segments under
// on the sync's remote (Workspace.WriterID).
func (s *Sync) WriterID(ctx context.Context) (string, error) {
	return s.w.WriterID(ctx, s.key, s.remote.Describe())
}

// writerMetaKey names the sync meta row holding the writer id of one
// project and remote (Sync.rid).
func writerMetaKey(rid string) string {
	return "writer/" + rid
}

// heldWriterID reads the writer id stored under key, empty when none is
// minted.
func heldWriterID(ctx context.Context, db *storage.DB, key string) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, `SELECT value FROM workspace_sync_meta WHERE key = ?`, key).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("workspace: read the writer id: %w", err)
	}
	return id, nil
}

// encodeCrockford writes bytes in the alphabet operation ids use.
func encodeCrockford(b []byte) string {
	var sb strings.Builder
	var acc uint64
	bits := 0
	for _, c := range b {
		acc = acc<<8 | uint64(c)
		bits += 8
		for bits >= 5 {
			sb.WriteByte(crockford[(acc>>(bits-5))&31])
			bits -= 5
		}
	}
	if bits > 0 {
		sb.WriteByte(crockford[(acc<<(5-bits))&31])
	}
	return sb.String()
}

// Status reports how far apart this workspace and the remote were at the last
// contact, without reaching the remote.
func (s *Sync) Status(ctx context.Context) (SyncStatus, error) {
	st := SyncStatus{Remote: s.remote.Describe()}
	db, err := s.w.sync()
	if err != nil {
		return st, err
	}
	if st.ToPush, st.ToPushLogged, err = s.countToPush(ctx, db); err != nil {
		return st, err
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(pending), 0) FROM workspace_sync_segments WHERE remote = ? AND applied = 0`,
		s.rid).Scan(&st.ToPull); err != nil {
		return st, fmt.Errorf("workspace: read sync state: %w", err)
	}
	var at string
	switch err := db.QueryRowContext(ctx,
		`SELECT at, error FROM workspace_sync_contact WHERE remote = ?`, s.rid).Scan(&at, &st.Error); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return st, fmt.Errorf("workspace: read sync state: %w", err)
	default:
		st.Contacted, _ = time.Parse(time.RFC3339Nano, at)
	}
	return st, nil
}

// localKindsClause renders the kinds that stay here as a SQL exclusion.
func (s *Sync) localKindsClause() (string, []any) {
	if len(s.opts.LocalKinds) == 0 {
		return "", nil
	}
	args := make([]any, len(s.opts.LocalKinds))
	for i, k := range s.opts.LocalKinds {
		args[i] = k
	}
	return " AND o.kind NOT IN (" + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + ")", args
}

// The operations to push are the project's that travel, recorded since its
// latest removal from the workspace (the ones before it built a context the
// removal deleted), that do not record what the venue sent (Op.Received) and
// that the remote is not known to hold.

func (s *Sync) countToPush(ctx context.Context, db *storage.DB) (total, logged int, err error) {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return 0, 0, err
	}
	clause, kindArgs := s.localKindsClause()
	args := append([]any{contextKindPattern, string(s.key), removed}, kindArgs...)
	args = append(args, s.rid)
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN o.kind LIKE ? THEN 1 ELSE 0 END), 0)
FROM workspace_ops o WHERE o.project = ? AND o.seq > ? AND o.received = 0`+clause+`
AND NOT EXISTS (SELECT 1 FROM workspace_sync_known k WHERE k.remote = ? AND k.id = o.id)`, args...).Scan(&total, &logged); err != nil {
		return 0, 0, fmt.Errorf("workspace: count operations to push: %w", err)
	}
	return total, logged, nil
}

// contextKindPattern matches the kinds of the context operations
// (core/contextop.OpKindPrefix), the ones a context log lists.
const contextKindPattern = "context.%"

// countLogged counts the context operations among ops.
func countLogged(ops []Op) int {
	n := 0
	for _, op := range ops {
		if strings.HasPrefix(op.Kind, strings.TrimSuffix(contextKindPattern, "%")) {
			n++
		}
	}
	return n
}

func (s *Sync) opsToPush(ctx context.Context, db *storage.DB) ([]Op, error) {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return nil, err
	}
	clause, kindArgs := s.localKindsClause()
	args := append([]any{string(s.key), removed}, kindArgs...)
	args = append(args, s.rid)
	rows, err := db.QueryContext(ctx, `SELECT `+opColumns+` FROM workspace_ops o WHERE o.project = ? AND o.seq > ? AND o.received = 0`+clause+`
AND NOT EXISTS (SELECT 1 FROM workspace_sync_known k WHERE k.remote = ? AND k.id = o.id) ORDER BY o.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("workspace: read operations to push: %w", err)
	}
	return scanOps(rows)
}

// noteContact records a reach of the remote, or the failure to reach it.
func (s *Sync) noteContact(ctx context.Context, db *storage.DB, cause error) {
	msg := ""
	if cause != nil {
		msg = cause.Error()
	}
	_, _ = db.ExecContext(ctx, `INSERT INTO workspace_sync_contact (remote, at, error) VALUES (?, ?, ?)
ON CONFLICT(remote) DO UPDATE SET at = excluded.at, error = excluded.error`,
		s.rid, time.Now().UTC().Format(time.RFC3339Nano), msg)
}

// segmentLine is one operation as a segment carries it.
type segmentLine struct {
	ID      string          `json:"id"`
	Address string          `json:"address,omitempty"`
	Project string          `json:"project"`
	Kind    string          `json:"kind"`
	Subject string          `json:"subject,omitempty"`
	At      string          `json:"at"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// EncodeSegment writes operations as a segment file, one JSON object a line.
func EncodeSegment(ops []Op) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, op := range ops {
		line := segmentLine{
			ID: op.ID, Address: op.Address, Project: string(op.Project), Kind: op.Kind, Subject: op.Subject,
			At: op.At.UTC().Format(time.RFC3339Nano),
		}
		if len(op.Payload) > 0 {
			if !json.Valid(op.Payload) {
				return nil, fmt.Errorf("workspace: %s %s carries a payload that is not JSON", op.Kind, ShortOpID(op.ID))
			}
			line.Payload = op.Payload
		}
		if err := enc.Encode(line); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// ForeignProjectError is DecodeSegment's answer to a segment that holds an
// operation of another project: the remote records its context under one key
// (Segment) and the reader under another (Project).
type ForeignProjectError struct {
	Line    int
	Segment ProjectKey
	Project ProjectKey
}

func (e *ForeignProjectError) Error() string {
	return fmt.Sprintf("line %d: an operation of project %q, not %q", e.Line, e.Segment, e.Project)
}

// DecodeSegment reads a segment file back into operations, refusing one that
// holds anything but operations of the project named.
func DecodeSegment(data []byte, project ProjectKey) ([]Op, error) {
	var out []Op
	for n, raw := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var line segmentLine
		if err := json.Unmarshal(raw, &line); err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		if !ValidOpID(line.ID) || line.Kind == "" {
			return nil, fmt.Errorf("line %d: not an operation", n+1)
		}
		if ProjectKey(line.Project) != project {
			return nil, &ForeignProjectError{Line: n + 1, Segment: ProjectKey(line.Project), Project: project}
		}
		at, err := time.Parse(time.RFC3339Nano, line.At)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		out = append(out, Op{
			ID: line.ID, Address: line.Address, Project: project, Kind: line.Kind, Subject: line.Subject,
			Payload: []byte(line.Payload), At: at.UTC(),
		})
	}
	return out, nil
}

// BlobRefs returns the blobs an operation names. An operation names a blob in
// its payload's top-level "blob" field, and every further blob it depends on
// (one the first blob names, the runs a recorded edit keeps) in its top-level
// "blobs" list, so a push carries each and a pull fetches each.
func BlobRefs(op Op) []string {
	if len(op.Payload) == 0 || !bytes.Contains(op.Payload, []byte(`"blob`)) {
		return nil
	}
	var body struct {
		Blob  string   `json:"blob"`
		Blobs []string `json:"blobs"`
	}
	if json.Unmarshal(op.Payload, &body) != nil {
		return nil
	}
	var out []string
	for _, ref := range append([]string{body.Blob}, body.Blobs...) {
		if validBlobAddress(ref) && !slices.Contains(out, ref) {
			out = append(out, ref)
		}
	}
	return out
}

// Fetch reaches the remote, reads the segments this workspace has not seen,
// and records what they hold, without merging anything.
func (s *Sync) Fetch(ctx context.Context) (SyncStatus, error) {
	db, err := s.w.sync()
	if err != nil {
		return SyncStatus{Remote: s.remote.Describe()}, err
	}
	_, ferr := s.fetch(ctx, db)
	s.noteContact(ctx, db, ferr)
	st, err := s.Status(ctx)
	if ferr != nil {
		return st, ferr
	}
	return st, err
}

// fetched is one segment read and not yet merged.
type fetched struct {
	name string
	ops  []Op
}

// fetch lists the remote's segments and reads the ones not seen before,
// keeping their bytes as local blobs until a pull merges them. It returns the
// names of every segment the remote lists.
func (s *Sync) fetch(ctx context.Context, db *storage.DB) ([]string, error) {
	seen, err := s.seenNames(ctx, db, RemoteLogDir)
	if err != nil {
		return nil, err
	}
	names, listed, err := s.list(ctx, db, RemoteLogDir, seen)
	if err != nil {
		return nil, err
	}
	// A governing remote records an operation's admitted marker in the
	// transaction that stores it, so the markers listed after the segments
	// cover every segment listed.
	admitted, err := s.fetchAdmitted(ctx, db)
	if err != nil {
		return nil, err
	}
	var unseen []string
	for _, name := range names {
		if !seen[name] {
			unseen = append(unseen, name)
		}
	}
	err = GetEach(ctx, s.remote, unseen, func(name string, data []byte) error {
		if len(data) > MaxBlobSize {
			return fmt.Errorf("workspace: %s holds %d bytes, over the %d a segment may", name, len(data), MaxBlobSize)
		}
		ops, err := DecodeSegment(data, s.key)
		if err != nil {
			return fmt.Errorf("workspace: read %s from %s: %w", name, s.remote.Describe().Location, err)
		}
		ops = s.fromRemote(ops)
		if err := s.keepUnadmitted(ctx, db, name, ops, admitted); err != nil {
			return err
		}
		address, err := s.w.PutBlob(ctx, data)
		if err != nil {
			return err
		}
		pending, err := s.notHeld(ctx, db, ops)
		if err != nil {
			return err
		}
		if err := s.noteKnown(ctx, db, ops); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO workspace_sync_segments (remote, name, pending, applied, blob)
VALUES (?, ?, ?, ?, ?) ON CONFLICT(remote, name) DO NOTHING`, s.rid, name, pending, boolInt(pending == 0), address); err != nil {
			return fmt.Errorf("workspace: record %s: %w", name, err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The position covers the segments listed, so it is kept once each of
	// them is recorded.
	if err := s.keepListed(ctx, db, RemoteLogDir, listed); err != nil {
		return nil, err
	}
	return names, nil
}

// listedAt is how far a pull has listed one directory of a remote.
type listedAt struct {
	// Position is what the remote lists from next (Listing.Position).
	Position string `json:"position"`
	// At is when every name was last listed.
	At time.Time `json:"at"`
	// Held counts the names recorded for the directory when the position was
	// kept. Fewer recorded names mean the records were discarded since, and
	// the position covers names this workspace no longer knows.
	Held int `json:"held"`
}

// listedPrefix starts the workspace_sync_meta key a listedAt is kept under,
// followed by Sync.rid and the directory. The table is keyed by name alone,
// so it holds the position without a change to the sync state's schema, which
// an older kapi sharing the workspace would refuse to open.
const listedPrefix = "listed "

func (s *Sync) listedKey(dir string) string { return listedPrefix + s.rid + " " + dir }

// forgetListed deletes the listing positions of every remote whose Sync.rid
// starts with prefix.
func forgetListed(ctx context.Context, db interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, prefix string) error {
	prefix = listedPrefix + prefix
	if _, err := db.ExecContext(ctx,
		`DELETE FROM workspace_sync_meta WHERE substr(key, 1, length(?)) = ?`, prefix, prefix); err != nil {
		return fmt.Errorf("workspace: forget the listing positions: %w", err)
	}
	return nil
}

// seenTable is the table that records the names seen under dir.
func seenTable(dir string) string {
	if dir == RemoteJudgedDir {
		return "workspace_sync_judgements"
	}
	return "workspace_sync_segments"
}

// seenNames returns the names this workspace has recorded under dir, the log
// or the admitted markers.
func (s *Sync) seenNames(ctx context.Context, db *storage.DB, dir string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, `SELECT name FROM `+seenTable(dir)+` WHERE remote = ?`, s.rid)
	if err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	defer func() { _ = rows.Close() }()
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("workspace: read sync state: %w", err)
		}
		seen[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	return seen, nil
}

// list returns every name the remote holds under dir. A remote that lists
// from a position (RemoteChanges) is asked for what it created since the last
// pull, which list adds to the names seen. The listedAt returned is for
// keepListed once the names are recorded; its position is empty when there is
// none to keep.
func (s *Sync) list(ctx context.Context, db *storage.DB, dir string, seen map[string]bool) ([]string, listedAt, error) {
	rc, ok := s.remote.(RemoteChanges)
	if !ok {
		names, err := s.remote.List(ctx, dir)
		return names, listedAt{}, err
	}
	last, err := s.lastListed(ctx, db, dir, len(seen))
	if err != nil {
		return nil, listedAt{}, err
	}
	asked := time.Now().UTC()
	listing, err := rc.ListSince(ctx, dir, last.Position)
	if err != nil {
		return nil, listedAt{}, err
	}
	if !listing.Changes {
		return listing.Names, listedAt{Position: listing.Position, At: asked}, nil
	}
	names := slices.Clone(listing.Names)
	for name := range seen {
		// The records hold names of this workspace's own (unadmittedSuffix).
		if ValidObjectName(name) || ValidJudgementName(name) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), listedAt{Position: listing.Position, At: last.At}, nil
}

// lastListed reads the position to list dir from, and the zero value when
// every name is to be listed: none is kept, it has stood for RelistEvery, or
// records it covers were discarded.
func (s *Sync) lastListed(ctx context.Context, db *storage.DB, dir string, held int) (listedAt, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM workspace_sync_meta WHERE key = ?`, s.listedKey(dir)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return listedAt{}, nil
	}
	if err != nil {
		return listedAt{}, fmt.Errorf("workspace: read sync state: %w", err)
	}
	every := s.opts.RelistEvery
	if every == 0 {
		every = RelistEvery
	}
	var last listedAt
	if json.Unmarshal([]byte(raw), &last) != nil || held < last.Held {
		return listedAt{}, nil
	}
	if age := time.Since(last.At); age < 0 || age >= every {
		return listedAt{}, nil
	}
	return last, nil
}

// keepListed records the position to list dir from next, or that there is
// none.
func (s *Sync) keepListed(ctx context.Context, db *storage.DB, dir string, at listedAt) error {
	if at.Position == "" {
		if _, err := db.ExecContext(ctx, `DELETE FROM workspace_sync_meta WHERE key = ?`, s.listedKey(dir)); err != nil {
			return fmt.Errorf("workspace: record sync state: %w", err)
		}
		return nil
	}
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+seenTable(dir)+` WHERE remote = ?`, s.rid).Scan(&at.Held); err != nil {
		return fmt.Errorf("workspace: read sync state: %w", err)
	}
	raw, err := json.Marshal(at)
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace_sync_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, s.listedKey(dir), string(raw)); err != nil {
		return fmt.Errorf("workspace: record sync state: %w", err)
	}
	return nil
}

// fetchAdmitted reads the admitted markers of a governing remote this
// workspace has not read before, and returns every operation the remote has
// marked admitted. A remote that does not govern what it holds has none: a
// marker from it would be anyone's to write.
func (s *Sync) fetchAdmitted(ctx context.Context, db *storage.DB) (func(id string) (bool, error), error) {
	if !s.remote.Describe().Governed {
		return nil, nil
	}
	if _, ok := s.applier.(JudgedKinds); !ok {
		return nil, errors.New("workspace: a pull from a governing remote needs the operation kinds it judges")
	}
	seen, err := s.seenNames(ctx, db, RemoteJudgedDir)
	if err != nil {
		return nil, err
	}
	names, listed, err := s.list(ctx, db, RemoteJudgedDir, seen)
	if errors.Is(err, ErrNoJudgements) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var unseen []string
	for _, name := range names {
		if !seen[name] && ValidJudgementName(name) {
			unseen = append(unseen, name)
		}
	}
	if err := GetEach(ctx, s.remote, unseen, func(name string, data []byte) error {
		ids, err := DecodeJudgement(data)
		if err != nil {
			return fmt.Errorf("workspace: read %s from %s: %w", name, s.remote.Describe().Location, err)
		}
		return s.noteAdmitted(ctx, db, name, ids)
	}); err != nil {
		return nil, err
	}
	if err := s.keepListed(ctx, db, RemoteJudgedDir, listed); err != nil {
		return nil, err
	}
	return func(id string) (bool, error) {
		var one int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM workspace_sync_admitted WHERE remote = ? AND id = ?`, s.rid, id).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("workspace: read sync state: %w", err)
		}
		return true, nil
	}, nil
}

// noteAdmitted records one judgement object and the operations it marks.
func (s *Sync) noteAdmitted(ctx context.Context, db *storage.DB, name string, ids []string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO workspace_sync_admitted (remote, id) VALUES (?, ?) ON CONFLICT DO NOTHING`, s.rid, id); err != nil {
			return fmt.Errorf("workspace: record sync state: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workspace_sync_judgements (remote, name) VALUES (?, ?) ON CONFLICT DO NOTHING`, s.rid, name); err != nil {
		return fmt.Errorf("workspace: record sync state: %w", err)
	}
	return tx.Commit()
}

// unadmittedSuffix names the verdict a workspace keeps beside a segment of a
// governing remote, for the judged operations no admitted marker names. The
// name is no object of the layout, so no remote lists it.
const unadmittedSuffix = "#unadmitted"

// keepUnadmitted keeps each judged operation of a governing remote's segment
// that no admitted marker names as a suggestion: it records, beside the
// segment, a verdict demoting them, which every reader of the log applies
// (Demoted). The verdict is this workspace's reading of the remote's markers
// and never travels: it is noted as one the remote holds, so no push sends
// it. Its id sorts just after the newest operation it names, so a verdict
// the remote records later, reinstating one of them, sorts after it.
func (s *Sync) keepUnadmitted(ctx context.Context, db *storage.DB, name string, ops []Op, admitted func(string) (bool, error)) error {
	if admitted == nil {
		return nil
	}
	judged := s.applier.(JudgedKinds)
	var ids []string
	var newest Op
	for _, op := range ops {
		if op.Kind == OpGateVerdict || !judged.Judged(op.Kind) {
			continue
		}
		ok, err := admitted(op.ID)
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		ids = append(ids, op.ID)
		if op.ID > newest.ID {
			newest = op
		}
	}
	if len(ids) == 0 {
		return nil
	}
	verdict, err := GateVerdict(s.key, newest.At, ids)
	if err != nil {
		return err
	}
	verdict.ID = NewOpID(newest.At, newest.ID)
	data, err := EncodeSegment([]Op{verdict})
	if err != nil {
		return err
	}
	address, err := s.w.PutBlob(ctx, data)
	if err != nil {
		return err
	}
	if err := s.noteKnown(ctx, db, []Op{verdict}); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace_sync_segments (remote, name, pending, applied, blob)
VALUES (?, ?, 1, 0, ?) ON CONFLICT(remote, name) DO NOTHING`, s.rid, name+unadmittedSuffix, address); err != nil {
		return fmt.Errorf("workspace: record %s: %w", name+unadmittedSuffix, err)
	}
	return nil
}

// fromRemote returns the operations of a segment this workspace takes from
// the remote: all of them, less any verdict (OpGateVerdict) from a remote
// that does not govern what it holds.
func (s *Sync) fromRemote(ops []Op) []Op {
	if s.remote.Describe().Governed {
		return ops
	}
	out := ops[:0:0]
	for _, op := range ops {
		if op.Kind != OpGateVerdict {
			out = append(out, op)
		}
	}
	return out
}

// judged returns the operations a pull merges from the remote. From a
// remote that does not govern what it holds, they come with a verdict this
// workspace records beside them, naming what SyncOptions.Judge demotes, and
// judged reports that it added one, which the pull does not count as merged.
// Judge sees every operation whose id the log does not hold, so a judgement
// made before is never downgraded and nothing the log would record or
// replace escapes it, whatever its content address. From a governed remote ops come back as they
// are, with the remote's own verdicts among them.
func (s *Sync) judged(ctx context.Context, db *storage.DB, ops []Op) ([]Op, bool, error) {
	if len(ops) == 0 || s.remote.Describe().Governed {
		return ops, false, nil
	}
	if s.opts.Judge == nil {
		return nil, false, ErrNoJudge
	}
	var fresh []Op
	for _, op := range ops {
		held, err := s.holdsID(ctx, db, op.ID)
		if err != nil {
			return nil, false, err
		}
		if !held {
			fresh = append(fresh, op)
		}
	}
	if len(fresh) == 0 {
		return ops, false, nil
	}
	named, err := s.opts.Judge(ctx, s.w, fresh)
	if err != nil {
		return nil, false, fmt.Errorf("workspace: judge what %s holds: %w", s.remote.Describe().Location, err)
	}
	judgeable := make(map[string]bool, len(fresh))
	for _, op := range fresh {
		judgeable[op.ID] = true
	}
	var demoted []string
	for _, id := range named {
		if judgeable[id] {
			demoted = append(demoted, id)
		}
	}
	if len(demoted) == 0 {
		return ops, false, nil
	}
	now := time.Now()
	verdict, err := GateVerdict(s.key, now, demoted)
	if err != nil {
		return nil, false, err
	}
	newest, err := s.w.NewestOpID(ctx)
	if err != nil {
		return nil, false, err
	}
	for _, op := range ops {
		newest = max(newest, op.ID)
	}
	verdict.ID = NewOpID(now, newest)
	return append(slices.Clone(ops), verdict), true, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// notHeld counts the operations the log does not hold, by id or content
// address. One held only before the project's latest removal from the
// workspace counts as not held, as Record counts it.
func (s *Sync) notHeld(ctx context.Context, db *storage.DB, ops []Op) (int, error) {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, op := range ops {
		var one int
		err := db.QueryRowContext(ctx, `SELECT 1 FROM workspace_ops
WHERE (id = ? OR (? <> '' AND address = ?)) AND (project <> ? OR seq > ? OR kind = ?) LIMIT 1`,
			op.ID, op.Address, op.Address, string(s.key), removed, OpForgetProject).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			n++
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("workspace: look up %s: %w", op.ID, err)
		}
	}
	return n, nil
}

// holdsID reports whether the log holds an operation of the project with
// exactly this id, since the project's latest removal from the workspace.
// Unlike notHeld it does not match by content address: an operation under a
// new id is judged, whatever it says.
func (s *Sync) holdsID(ctx context.Context, db *storage.DB, id string) (bool, error) {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return false, err
	}
	var one int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM workspace_ops WHERE id = ? AND (project <> ? OR seq > ? OR kind = ?) LIMIT 1`,
		id, string(s.key), removed, OpForgetProject).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("workspace: look up %s: %w", id, err)
	}
	return true, nil
}

// noteKnown records that the remote holds these operations.
func (s *Sync) noteKnown(ctx context.Context, db *storage.DB, ops []Op) error {
	if len(ops) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, op := range ops {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO workspace_sync_known (remote, id) VALUES (?, ?) ON CONFLICT DO NOTHING`, s.rid, op.ID); err != nil {
			return fmt.Errorf("workspace: record sync state: %w", err)
		}
	}
	return tx.Commit()
}

// unapplied reads the fetched segments not yet merged, in name order.
func (s *Sync) unapplied(ctx context.Context, db *storage.DB) ([]fetched, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT name, blob FROM workspace_sync_segments WHERE remote = ? AND applied = 0 ORDER BY name`, s.rid)
	if err != nil {
		return nil, fmt.Errorf("workspace: read sync state: %w", err)
	}
	type pair struct{ name, blob string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.name, &p.blob); err != nil {
			_ = rows.Close()
			return nil, err
		}
		pairs = append(pairs, p)
	}
	_ = rows.Close()
	out := make([]fetched, 0, len(pairs))
	for _, p := range pairs {
		data, err := s.w.Blob(ctx, p.blob)
		if err != nil {
			return nil, err
		}
		ops, err := DecodeSegment(data, s.key)
		if err != nil {
			return nil, fmt.Errorf("workspace: read %s: %w", p.name, err)
		}
		out = append(out, fetched{name: p.name, ops: s.fromRemote(ops)})
	}
	return out, nil
}

// Pull fetches the segments this workspace has not seen, merges their
// operations into the log and applies them.
func (s *Sync) Pull(ctx context.Context) (PullReport, error) {
	var report PullReport
	report.Remote = s.remote.Describe()
	if !report.Remote.Governed && s.opts.Judge == nil {
		return report, ErrNoJudge
	}
	db, err := s.w.sync()
	if err != nil {
		return report, err
	}
	first, err := s.isFirstPull(ctx, db)
	if err != nil {
		return report, err
	}
	names, ferr := s.fetch(ctx, db)
	if p, ok := s.remote.(passedOverReporter); ok {
		report.PassedOver, report.PassedOverTotal = p.TakePassedOver()
	}
	s.noteContact(ctx, db, ferr)
	if ferr != nil {
		report.SyncStatus, _ = s.Status(ctx)
		return report, ferr
	}
	report.Empty = len(names) == 0
	s.pulled = slices.Clone(names)
	if s.pulled == nil {
		s.pulled = []string{}
	}
	segs, err := s.unapplied(ctx, db)
	if err != nil {
		return report, err
	}
	report.Segments = len(segs)
	if len(segs) > 0 {
		if first {
			report.Checkpoint = s.firstPull(ctx, db, names, segs, &report)
		} else if err := s.merge(ctx, db, segs, &report); err != nil {
			return report, err
		}
	}
	report.SyncStatus, err = s.Status(ctx)
	return report, err
}

// isFirstPull reports whether the log holds none of the project's operations
// that travel since its latest removal from the workspace, which is when a
// remote checkpoint can stand in for replaying the whole log.
func (s *Sync) isFirstPull(ctx context.Context, db *storage.DB) (bool, error) {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return false, err
	}
	clause, kindArgs := s.localKindsClause()
	var one int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM workspace_ops o WHERE o.project = ? AND o.seq > ?`+clause+` LIMIT 1`,
		append([]any{string(s.key), removed}, kindArgs...)...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

// merge records the segments' operations and applies them, rebuilding the
// stores when one sorts before an operation already applied.
func (s *Sync) merge(ctx context.Context, db *storage.DB, segs []fetched, report *PullReport) error {
	removed, err := removalAt(ctx, db, s.key)
	if err != nil {
		return err
	}
	var newest string
	clause, kindArgs := s.localKindsClause()
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(o.id), '') FROM workspace_ops o WHERE o.project = ? AND o.seq > ?`+clause,
		append([]any{string(s.key), removed}, kindArgs...)...).Scan(&newest); err != nil {
		return fmt.Errorf("workspace: read the newest operation: %w", err)
	}
	var ops []Op
	for _, seg := range segs {
		ops = append(ops, seg.ops...)
	}
	if err := s.fetchBlobs(ctx, ops); err != nil {
		return err
	}
	ops, verdict, err := s.judged(ctx, db, ops)
	if err != nil {
		return err
	}
	for _, op := range ops {
		if op.ID < newest && !slices.Contains(s.opts.LocalKinds, op.Kind) {
			held, err := s.notHeld(ctx, db, []Op{op})
			if err != nil {
				return err
			}
			if held == 1 {
				report.Rebuilt = true
				break
			}
		}
	}
	added, err := Merge(ctx, s.w.backend, ops)
	if err != nil {
		return err
	}
	if verdict {
		added--
	}
	report.Merged += added
	if err := s.markApplied(ctx, db, segs); err != nil {
		return err
	}
	if added == 0 && !report.Rebuilt {
		return nil
	}
	return s.applier.Apply(ctx, report.Rebuilt)
}

// firstPull merges a remote into a log that holds nothing of the project,
// starting from the remote's newest checkpoint when it covers every
// operation it claims to. It returns the checkpoint used, empty when none.
func (s *Sync) firstPull(ctx context.Context, db *storage.DB, names []string, segs []fetched, report *PullReport) string {
	var used string
	err := func() error {
		if !s.remote.Describe().Governed {
			// A checkpoint is the stores as the machine that wrote it folded
			// them, which no judgement here reads. From a remote that does
			// not govern what it holds, the pull replays the judged log.
			return nil
		}
		cps, err := s.remote.List(ctx, RemoteCheckpointsDir)
		if err != nil || len(cps) == 0 {
			return err
		}
		newest := cps[len(cps)-1]
		data, err := s.remote.Get(ctx, newest)
		if err != nil {
			return err
		}
		through, included, blobs, err := s.applier.CheckpointMark(data)
		if err != nil {
			return err
		}
		in := map[string]bool{}
		for _, n := range included {
			in[n] = true
		}
		for _, n := range included {
			if !slices.Contains(names, n) {
				return nil
			}
		}
		var before, after []fetched
		for _, seg := range segs {
			if in[seg.name] {
				before = append(before, seg)
				continue
			}
			for _, op := range seg.ops {
				if op.ID <= through {
					// The checkpoint does not include an operation it would
					// have to: replay everything instead.
					return nil
				}
			}
			after = append(after, seg)
		}
		// The checkpoint's own blobs come first: without them it cannot be
		// loaded, and the pull replays everything instead.
		for _, ref := range blobs {
			if err := s.fetchBlob(ctx, ref); err != nil {
				return fmt.Errorf("workspace: checkpoint %s refers to blob %s: %w", ShortOpID(through), ref, err)
			}
		}
		var ops []Op
		for _, seg := range before {
			ops = append(ops, seg.ops...)
		}
		if err := s.fetchBlobs(ctx, ops); err != nil {
			return err
		}
		ops, verdict, err := s.judged(ctx, db, ops)
		if err != nil {
			return err
		}
		added, err := Merge(ctx, s.w.backend, ops)
		if err != nil {
			return err
		}
		if verdict {
			added--
		}
		report.Merged += added
		if err := s.markApplied(ctx, db, before); err != nil {
			return err
		}
		if err := s.applier.InstallCheckpoint(ctx, data); err != nil {
			return err
		}
		used = through
		segs = after
		return nil
	}()
	if err != nil {
		// A checkpoint that cannot be read or installed costs a full replay,
		// never the pull.
		used = ""
	}
	report.Rebuilt = true
	var ops []Op
	for _, seg := range segs {
		ops = append(ops, seg.ops...)
	}
	if ferr := s.fetchBlobs(ctx, ops); ferr != nil {
		report.Error = ferr.Error()
		return used
	}
	ops, verdict, jerr := s.judged(ctx, db, ops)
	if jerr != nil {
		report.Error = jerr.Error()
		return used
	}
	added, merr := Merge(ctx, s.w.backend, ops)
	if merr != nil {
		report.Error = merr.Error()
		return used
	}
	if verdict {
		added--
	}
	report.Merged += added
	if err := s.markApplied(ctx, db, segs); err != nil {
		report.Error = err.Error()
		return used
	}
	if err := s.applier.Apply(ctx, true); err != nil {
		report.Error = err.Error()
	}
	return used
}

func (s *Sync) markApplied(ctx context.Context, db *storage.DB, segs []fetched) error {
	for _, seg := range segs {
		if _, err := db.ExecContext(ctx,
			`UPDATE workspace_sync_segments SET applied = 1 WHERE remote = ? AND name = ?`, s.rid, seg.name); err != nil {
			return fmt.Errorf("workspace: record sync state: %w", err)
		}
	}
	return nil
}

// fetchBlobs reads from the remote every blob the operations name that the
// workspace does not hold.
//
// The blobs the workspace lacks are read together (GetEach).
func (s *Sync) fetchBlobs(ctx context.Context, ops []Op) error {
	type need struct {
		ref string
		op  Op
	}
	byName := map[string]need{}
	var missing []string
	for _, op := range ops {
		for _, ref := range BlobRefs(op) {
			name := BlobObjectName(ref)
			if _, ok := byName[name]; ok {
				continue
			}
			byName[name] = need{ref: ref, op: op}
			if _, err := s.w.Blob(ctx, ref); err == nil {
				continue
			} else if !errors.Is(err, ErrNoBlob) {
				return err
			}
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	var current string
	err := GetEach(ctx, s.remote, missing, func(name string, data []byte) error {
		current = name
		return s.keepBlob(ctx, byName[name].ref, data)
	})
	if err != nil {
		if errors.Is(err, ErrNoObject) {
			// The first name the remote does not hold follows the ones read.
			current = firstMissing(missing, current)
		}
		n := byName[current]
		return fmt.Errorf("workspace: %s %s refers to blob %s: %w", n.op.Kind, ShortOpID(n.op.ID), n.ref, err)
	}
	return nil
}

// firstMissing returns the name after last in the sorted names, the first
// name a read that stopped there did not hand over; the first name when none
// was.
func firstMissing(names []string, last string) string {
	sorted := slices.Sorted(slices.Values(names))
	if last == "" {
		return sorted[0]
	}
	i, _ := slices.BinarySearch(sorted, last)
	if i+1 < len(sorted) {
		return sorted[i+1]
	}
	return last
}

// fetchBlob reads one blob from the remote, unless the workspace holds it.
func (s *Sync) fetchBlob(ctx context.Context, ref string) error {
	if _, err := s.w.Blob(ctx, ref); err == nil {
		return nil
	} else if !errors.Is(err, ErrNoBlob) {
		return err
	}
	data, err := s.remote.Get(ctx, BlobObjectName(ref))
	if err != nil {
		return err
	}
	return s.keepBlob(ctx, ref, data)
}

// keepBlob stores a blob read from the remote, refusing bytes that are not
// what its address names.
func (s *Sync) keepBlob(ctx context.Context, ref string, data []byte) error {
	if BlobAddress(data) != ref {
		return fmt.Errorf("workspace: blob %s on the remote does not hold the bytes its name stands for", ref)
	}
	_, err := s.w.PutBlob(ctx, data)
	return err
}

// Push writes the project's operations the remote does not hold as new
// segments under this workspace's writer id, with the blobs they name, and a
// checkpoint when the remote has gained CheckpointEvery operations since its
// newest one.
func (s *Sync) Push(ctx context.Context) (PushReport, error) {
	var report PushReport
	report.Remote = s.remote.Describe()
	db, err := s.w.sync()
	if err != nil {
		return report, err
	}
	writer, err := s.WriterID(ctx)
	if err != nil {
		return report, err
	}
	// Reading what the remote holds first means an interrupted push, whose
	// segment landed before this workspace recorded it, is not written twice.
	// A pull through this Sync just read it, so a push right after one, as in
	// `kapi context sync`, takes the names that pull listed.
	names, ferr := s.pulled, error(nil)
	s.pulled = nil
	if names == nil {
		names, ferr = s.fetch(ctx, db)
	}
	if ferr == nil {
		ferr = s.push(ctx, db, writer, &report)
	}
	if ferr == nil {
		ferr = s.maybeCheckpoint(ctx, db, append(names, report.written...), &report)
	}
	s.noteContact(ctx, db, ferr)
	report.SyncStatus, err = s.Status(ctx)
	if ferr != nil {
		return report, ferr
	}
	return report, err
}

func (s *Sync) push(ctx context.Context, db *storage.DB, writer string, report *PushReport) error {
	st, err := s.stage(ctx, db, writer)
	if err != nil || st == nil {
		return err
	}
	// Blobs go first, so a remote that writes object by object never shows a
	// segment whose blobs are not there yet.
	if err := s.remote.Put(ctx, st.Objects...); err != nil {
		return err
	}
	if err := st.confirm(ctx, db); err != nil {
		return err
	}
	report.written = append(report.written, st.segmentNames()...)
	report.Blobs += st.Blobs
	report.Pushed, report.PushedLogged, report.Segments = st.Pushed, st.PushedLogged, st.Segments
	return nil
}

// StagedPush is a push of a project's operations, computed and not yet
// written: the objects the remote does not hold, blobs first and then the
// segments. It serves a caller that writes them itself, such as a venue push
// that carries them in the transaction storing its content. Confirm records
// them as pushed once the caller has written them; a push that never landed
// is never confirmed, and the next push stages the same operations again.
type StagedPush struct {
	// Objects are what to write, in the order to write them.
	Objects []Object
	// Pushed counts the operations, PushedLogged the context operations among
	// them, Segments the segments and Blobs the blobs.
	Pushed, PushedLogged, Segments, Blobs int

	s    *Sync
	ops  []Op
	segs []Object
}

// StagePush computes the push of the project's operations the remote is not
// known to hold, writing nothing. It returns nil when there is nothing to
// push.
func (s *Sync) StagePush(ctx context.Context) (*StagedPush, error) {
	db, err := s.w.sync()
	if err != nil {
		return nil, err
	}
	writer, err := s.WriterID(ctx)
	if err != nil {
		return nil, err
	}
	return s.stage(ctx, db, writer)
}

// Confirm records a staged push as written to the remote.
func (p *StagedPush) Confirm(ctx context.Context) error {
	db, err := p.s.w.sync()
	if err != nil {
		return err
	}
	return p.confirm(ctx, db)
}

func (s *Sync) stage(ctx context.Context, db *storage.DB, writer string) (*StagedPush, error) {
	ops, err := s.opsToPush(ctx, db)
	if err != nil || len(ops) == 0 {
		return nil, err
	}
	// The remote's blobs are listed only for a push whose operations name one.
	onRemote := map[string]bool{}
	if slices.ContainsFunc(ops, func(op Op) bool { return len(BlobRefs(op)) > 0 }) {
		held, err := s.remote.List(ctx, RemoteBlobDir)
		if err != nil {
			return nil, err
		}
		for _, n := range held {
			onRemote[n] = true
		}
	}
	st := &StagedPush{s: s, ops: ops}
	for _, op := range ops {
		for _, ref := range BlobRefs(op) {
			name := BlobObjectName(ref)
			if onRemote[name] {
				continue
			}
			data, err := s.w.Blob(ctx, ref)
			if err != nil {
				return nil, fmt.Errorf("workspace: %s %s refers to blob %s: %w", op.Kind, ShortOpID(op.ID), ref, err)
			}
			st.Objects = append(st.Objects, Object{Name: name, Data: data})
			onRemote[name] = true
			st.Blobs++
		}
	}
	for chunk := range slices.Chunk(ops, SegmentOps) {
		data, err := EncodeSegment(chunk)
		if err != nil {
			return nil, err
		}
		st.segs = append(st.segs, Object{Name: SegmentName(writer, chunk[0].ID), Data: data})
	}
	st.Objects = append(st.Objects, st.segs...)
	st.Pushed, st.PushedLogged, st.Segments = len(ops), countLogged(ops), len(st.segs)
	return st, nil
}

// confirm records the staged operations as held by the remote and its
// segments as written and applied here.
func (p *StagedPush) confirm(ctx context.Context, db *storage.DB) error {
	s := p.s
	if err := s.noteKnown(ctx, db, p.ops); err != nil {
		return err
	}
	for _, seg := range p.segs {
		address, err := s.w.PutBlob(ctx, seg.Data)
		if err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO workspace_sync_segments (remote, name, pending, applied, blob, pushed)
VALUES (?, ?, 0, 1, ?, 1) ON CONFLICT(remote, name) DO UPDATE SET applied = 1, pending = 0, blob = excluded.blob, pushed = 1`, s.rid, seg.Name, address); err != nil {
			return fmt.Errorf("workspace: record %s: %w", seg.Name, err)
		}
	}
	return nil
}

// segmentNames lists the staged segments' names.
func (p *StagedPush) segmentNames() []string {
	names := make([]string, 0, len(p.segs))
	for _, seg := range p.segs {
		names = append(names, seg.Name)
	}
	return names
}

// maybeCheckpoint writes a checkpoint when the remote has gained enough
// operations since its newest one.
func (s *Sync) maybeCheckpoint(ctx context.Context, db *storage.DB, names []string, report *PushReport) error {
	every := s.opts.CheckpointEvery
	if every == 0 {
		every = CheckpointEvery
	}
	if every < 0 || s.applier == nil {
		return nil
	}
	// The remote's checkpoints only move forward, so the operations known
	// since the newest one this workspace saw are at least as many as since
	// the remote's newest. Fewer than every means no checkpoint is due, and
	// the checkpoints are not listed.
	if last, ok, err := s.lastCheckpoint(ctx, db); err != nil {
		return err
	} else if ok {
		n, err := s.knownSince(ctx, db, last)
		if err != nil || n < every {
			return err
		}
	}
	cps, err := s.remote.List(ctx, RemoteCheckpointsDir)
	if err != nil {
		return err
	}
	since := ""
	if len(cps) > 0 {
		since = CheckpointThrough(cps[len(cps)-1])
	}
	if err := s.keepCheckpoint(ctx, db, since); err != nil {
		return err
	}
	n, err := s.knownSince(ctx, db, since)
	if err != nil {
		return err
	}
	if n < every {
		return nil
	}
	applied, err := s.appliedSegments(ctx, db, names)
	if err != nil {
		return err
	}
	data, through, err := s.applier.Checkpoint(ctx, applied)
	if err != nil || through == "" || through <= since {
		return err
	}
	// The blobs the checkpoint names go first, so a remote never shows a
	// checkpoint whose parts are not there yet.
	_, _, blobs, err := s.applier.CheckpointMark(data)
	if err != nil {
		return err
	}
	var objs []Object
	if len(blobs) > 0 {
		held, err := s.remote.List(ctx, RemoteBlobDir)
		if err != nil {
			return err
		}
		for _, ref := range blobs {
			name := BlobObjectName(ref)
			if slices.Contains(held, name) {
				continue
			}
			part, err := s.w.Blob(ctx, ref)
			if err != nil {
				return fmt.Errorf("workspace: checkpoint %s refers to blob %s: %w", ShortOpID(through), ref, err)
			}
			objs = append(objs, Object{Name: name, Data: part})
		}
	}
	if len(objs) > 0 {
		if err := s.remote.Put(ctx, objs...); err != nil {
			return err
		}
	}
	if err := s.remote.Put(ctx, Object{Name: CheckpointName(through), Data: data}); err != nil &&
		!errors.Is(err, ErrObjectExists) {
		return err
	}
	if err := s.keepCheckpoint(ctx, db, through); err != nil {
		return err
	}
	report.Checkpoint = through
	return nil
}

// knownSince counts the operations the remote is known to hold after the
// operation id since.
func (s *Sync) knownSince(ctx context.Context, db *storage.DB, since string) (int, error) {
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_sync_known WHERE remote = ? AND id > ?`,
		s.rid, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("workspace: read sync state: %w", err)
	}
	return n, nil
}

// checkpointSeen is the newest checkpoint this workspace saw on the remote,
// kept under the listing key of the checkpoints directory, so forgetListed
// forgets it with the remote's other listing state.
type checkpointSeen struct {
	// Through is the operation id the checkpoint runs through, empty when the
	// remote held none.
	Through string `json:"through"`
	// At is when it was seen.
	At time.Time `json:"at"`
}

// lastCheckpoint reads the newest checkpoint this workspace saw on the
// remote. ok is false when it saw none, or saw it RelistEvery ago or longer,
// since a remote restored from a backup can hold an older one.
func (s *Sync) lastCheckpoint(ctx context.Context, db *storage.DB) (string, bool, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT value FROM workspace_sync_meta WHERE key = ?`, s.listedKey(RemoteCheckpointsDir)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("workspace: read sync state: %w", err)
	}
	every := s.opts.RelistEvery
	if every == 0 {
		every = RelistEvery
	}
	var seen checkpointSeen
	if json.Unmarshal([]byte(raw), &seen) != nil {
		return "", false, nil
	}
	if age := time.Since(seen.At); age < 0 || age >= every {
		return "", false, nil
	}
	return seen.Through, true, nil
}

// keepCheckpoint records through as the newest checkpoint seen on the remote.
func (s *Sync) keepCheckpoint(ctx context.Context, db *storage.DB, through string) error {
	raw, err := json.Marshal(checkpointSeen{Through: through, At: time.Now().UTC()})
	if err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO workspace_sync_meta (key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, s.listedKey(RemoteCheckpointsDir), string(raw)); err != nil {
		return fmt.Errorf("workspace: record sync state: %w", err)
	}
	return nil
}

// appliedSegments narrows segment names to the ones merged here.
func (s *Sync) appliedSegments(ctx context.Context, db *storage.DB, names []string) ([]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT name FROM workspace_sync_segments WHERE remote = ? AND applied = 1 ORDER BY name`, s.rid)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	listed := map[string]bool{}
	for _, n := range names {
		listed[n] = true
	}
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if listed[name] {
			out = append(out, name)
		}
	}
	return out, rows.Err()
}

// Forget discards what this workspace knows about the remote, its writer id
// there included.
func (s *Sync) Forget(ctx context.Context) error {
	db, err := s.w.sync()
	if err != nil {
		return err
	}
	for _, table := range syncTables {
		if _, err := db.ExecContext(ctx, `DELETE FROM `+table+` WHERE remote = ?`, s.rid); err != nil {
			return fmt.Errorf("workspace: forget sync state: %w", err)
		}
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM workspace_sync_meta WHERE key = ?`, writerMetaKey(s.rid)); err != nil {
		return fmt.Errorf("workspace: forget the writer id: %w", err)
	}
	return forgetListed(ctx, db, s.rid+" ")
}
