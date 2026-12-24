package voice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// PostgresVoiceStore implements profile.Store using PostgreSQL.
type PostgresVoiceStore struct {
	db *storage.PgDB
	// tx is the transition this store was bound into, or nil for the pool. A
	// push writes voice profiles and content in one transaction, so the same
	// store has to be able to run either way. See storage.PgDB.Transition.
	tx storage.Runner
	// ws is the workspace this store reads and writes profiles of
	// (InWorkspace). A profile's id is its name slug, unique only within a
	// workspace, so every read or write that names a profile by id needs one.
	ws string
}

// ErrNoWorkspace is a read or write of a profile by id on a store that names
// no workspace (InWorkspace). Profile ids are name slugs, unique only within a
// workspace.
var ErrNoWorkspace = errors.New("voice: a profile id names a profile only within a workspace (InWorkspace)")

// ErrNoSlug is a profile name with no letter a to z or digit, which spells no
// id.
var ErrNoSlug = errors.New("voice: a profile name needs a letter a to z or a digit to spell its id")

// ErrProfileExists is a create, or a rename, to an id the workspace holds.
var ErrProfileExists = errors.New("voice: the workspace holds a profile with that id")

// InWorkspace returns this store reading and writing the profiles of one
// workspace. The receiver is left alone.
func (s *PostgresVoiceStore) InWorkspace(workspaceID string) *PostgresVoiceStore {
	scoped := *s
	scoped.ws = workspaceID
	return &scoped
}

// Workspace is the workspace this store is scoped to, empty for none.
func (s *PostgresVoiceStore) Workspace() string { return s.ws }

// workspace is the workspace an id-keyed statement filters by.
func (s *PostgresVoiceStore) workspace() (string, error) {
	if s.ws == "" {
		return "", ErrNoWorkspace
	}
	return s.ws, nil
}

// Bind returns this store with its statements directed at tx, for a caller that
// owns the transaction and is putting more than one store in it. The receiver
// is left alone: the pooled store stays usable beside the bound one.
func (s *PostgresVoiceStore) Bind(tx storage.Runner) *PostgresVoiceStore {
	bound := *s
	bound.tx = tx
	return &bound
}

// DB is the database this store was built on. Two stores built on one
// database can be bound into one of its transitions.
func (s *PostgresVoiceStore) DB() *storage.PgDB { return s.db }

// run is where this store's statements go.
func (s *PostgresVoiceStore) run() storage.Runner {
	if s.tx != nil {
		return s.tx
	}
	return s.db
}

// NewPostgresVoiceStore creates a new PostgreSQL-backed voice store.
func NewPostgresVoiceStore(db *storage.PgDB) (*PostgresVoiceStore, error) {
	if err := storage.MigratePostgresNS(db, "voice_schema_migrations", Migrations); err != nil {
		return nil, fmt.Errorf("brand migration: %w", err)
	}
	return &PostgresVoiceStore{db: db}, nil
}

// Close is a no-op; the caller owns the database connection.
func (s *PostgresVoiceStore) Close() error {
	return nil
}

// ---------------------------------------------------------------------------
// Profile CRUD
// ---------------------------------------------------------------------------

// profileColumns is the one column list every profile read selects, in the
// order scanProfile scans. Spelled once because a column added to the table and
// forgotten in one of the reads is invisible: the row still scans, the field
// just comes back zero, which is exactly how min_score reached the API, the
// wire and four UI surfaces while the store silently dropped it.
const profileColumns = `id, workspace_id, name, description, tone, style, examples,
	locales, channels, personas, autonomy, constraints, min_score, version, created_at, updated_at, created_by, updated_by`

func (s *PostgresVoiceStore) CreateProfile(ctx context.Context, profile *coreprofile.VoiceProfile) error {
	if s.ws != "" && profile.Scope == "" {
		profile.Scope = s.ws
	}
	if profile.Scope == "" || (s.ws != "" && profile.Scope != s.ws) {
		return fmt.Errorf("create voice profile %q: %w", profile.Name, ErrNoWorkspace)
	}
	slug := coreprofile.Slug(profile.Name)
	if slug == "" {
		return ErrNoSlug
	}
	if profile.ID != "" && profile.ID != slug {
		return fmt.Errorf("create voice profile %q: its id is its name slug %q, not %q", profile.Name, slug, profile.ID)
	}
	profile.ID = slug
	now := time.Now().UTC()
	profile.CreatedAt = now
	profile.UpdatedAt = now
	profile.Version = 1
	if profile.UpdatedBy == "" {
		profile.UpdatedBy = profile.CreatedBy
	}

	tone, err := json.Marshal(profile.Tone)
	if err != nil {
		return fmt.Errorf("marshal tone: %w", err)
	}
	style, err := json.Marshal(profile.Style)
	if err != nil {
		return fmt.Errorf("marshal style: %w", err)
	}
	examples, err := json.Marshal(profile.Examples)
	if err != nil {
		return fmt.Errorf("marshal examples: %w", err)
	}
	locales, err := json.Marshal(profile.Locales)
	if err != nil {
		return fmt.Errorf("marshal locales: %w", err)
	}
	channels, err := json.Marshal(profile.Channels)
	if err != nil {
		return fmt.Errorf("marshal channels: %w", err)
	}
	personas, err := json.Marshal(profile.Personas)
	if err != nil {
		return fmt.Errorf("marshal personas: %w", err)
	}
	autonomy, err := json.Marshal(profile.Autonomy)
	if err != nil {
		return fmt.Errorf("marshal autonomy: %w", err)
	}

	constraints, err := json.Marshal(profile.Constraints)
	if err != nil {
		return fmt.Errorf("marshal constraints: %w", err)
	}

	_, err = s.run().ExecContext(ctx,
		`INSERT INTO voice_profiles (`+profileColumns+`)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
		profile.ID, profile.Scope, profile.Name, profile.Description,
		string(tone), string(style), string(examples),
		string(locales), string(channels), string(personas), string(autonomy), string(constraints),
		profile.MinScore, profile.Version, now, now, profile.CreatedBy, profile.UpdatedBy)
	if isUniqueViolation(err) {
		return ErrProfileExists
	}
	if err != nil {
		return fmt.Errorf("insert voice profile: %w", err)
	}
	return nil
}

func (s *PostgresVoiceStore) GetProfile(ctx context.Context, profileID string) (*coreprofile.VoiceProfile, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	row := s.run().QueryRowContext(ctx,
		`SELECT `+profileColumns+`
		 FROM voice_profiles WHERE workspace_id = $1 AND id = $2`, ws, profileID)
	return scanProfile(row)
}

// ErrProfileNotFound is a voice profile id with no profile.
var ErrProfileNotFound = errors.New("voice profile not found")

// errUnversionedUpdate is what UpdateProfile answers: on the platform every
// update of a profile names the revision it was based on.
var errUnversionedUpdate = errors.New("voice: an update names the revision it was based on (UpdateProfileAt)")

// UpdateProfile refuses: a platform write of a voice profile names the
// revision it was based on, through UpdateProfileAt.
func (s *PostgresVoiceStore) UpdateProfile(context.Context, *coreprofile.VoiceProfile) error {
	return errUnversionedUpdate
}

// Revisions returns the revision of each profile ids names that exists.
func (s *PostgresVoiceStore) Revisions(ctx context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT id, revision FROM voice_profiles WHERE workspace_id = $1 AND id = ANY($2)`, ws, ids)
	if err != nil {
		return nil, fmt.Errorf("read voice profile revisions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, rev string
		if err := rows.Scan(&id, &rev); err != nil {
			return nil, fmt.Errorf("read voice profile revisions: %w", err)
		}
		out[id] = rev
	}
	return out, rows.Err()
}

// UpdateProfileAt writes profile when the stored profile is still at revision
// base, archives the version it replaces, and gives it the next version and a
// new revision. It holds the profile's row for the whole write, so two
// writers based on the same revision cannot both land and every replaced
// version is archived. A profile that has changed since is storage.ErrStale;
// one that is gone is ErrProfileNotFound.
func (s *PostgresVoiceStore) UpdateProfileAt(ctx context.Context, profile *coreprofile.VoiceProfile, base string) error {
	if s.tx != nil {
		return s.updateProfileAt(ctx, s.tx, profile, base)
	}
	return s.db.Transition(ctx, func(r storage.Runner) error {
		return s.updateProfileAt(ctx, r, profile, base)
	})
}

func (s *PostgresVoiceStore) updateProfileAt(ctx context.Context, r storage.Runner, profile *coreprofile.VoiceProfile, base string) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	slug := coreprofile.Slug(profile.Name)
	if slug == "" {
		return ErrNoSlug
	}
	// The row lock is the weakest an update takes (NO KEY UPDATE), so rows
	// that only reference the profile (a version, a tag, a rule decision) do
	// not hold it up. Only another update or delete of the profile does, and
	// that is waited for, up to a bound on this one statement
	// (storage.BoundedLock): the transaction makes every read on its own
	// connection, so waiting holds no second one, and the statements after it
	// wait as the transaction's own setting says. A writer whose wait ends
	// finds out whether its revision is still current.
	var current string
	err = storage.BoundedLock(ctx, r, func() error {
		return r.QueryRowContext(ctx,
			`SELECT revision FROM voice_profiles WHERE workspace_id = $1 AND id = $2 FOR NO KEY UPDATE`, ws, profile.ID).Scan(&current)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrProfileNotFound
	}
	if errors.Is(err, storage.ErrBusy) {
		return storage.ErrBusy
	}
	if err != nil {
		return fmt.Errorf("lock voice profile %s: %w", profile.ID, err)
	}
	if current != base {
		return storage.ErrStale
	}
	existing, err := scanProfile(r.QueryRowContext(ctx,
		`SELECT `+profileColumns+` FROM voice_profiles WHERE workspace_id = $1 AND id = $2`, ws, profile.ID))
	if err != nil {
		return fmt.Errorf("get existing profile for versioning: %w", err)
	}

	// Omitted constraints preserve rules when an older client submits an edit.
	if profile.Constraints == nil {
		profile.Constraints = existing.Constraints
	}
	snapshotJSON, err := json.Marshal(existing)
	if err != nil {
		return fmt.Errorf("snapshot voice profile: %w", err)
	}
	if _, err := r.ExecContext(ctx,
		`INSERT INTO voice_profile_versions (workspace_id, profile_id, version, snapshot, note, created_at)
		 VALUES ($1, $2, $3, $4, $5, NOW())`,
		ws, existing.ID, existing.Version, string(snapshotJSON),
		profile.VersionNote); err != nil {
		return fmt.Errorf("archive voice profile version %d: %w", existing.Version, err)
	}
	// A rename moves the profile to the id its new name spells, with its
	// versions, as a checkout's store keys it.
	if slug != existing.ID {
		if _, err := r.ExecContext(ctx,
			`UPDATE voice_profile_versions SET profile_id = $3 WHERE workspace_id = $1 AND profile_id = $2`,
			ws, existing.ID, slug); err != nil {
			return fmt.Errorf("move voice profile versions: %w", err)
		}
		if err := recordRename(ctx, r, ws, existing.ID, slug); err != nil {
			return err
		}
	}

	now := time.Now().UTC()
	profile.UpdatedAt = now
	profile.Version = existing.Version + 1
	tone, err := json.Marshal(profile.Tone)
	if err != nil {
		return fmt.Errorf("marshal tone: %w", err)
	}
	style, err := json.Marshal(profile.Style)
	if err != nil {
		return fmt.Errorf("marshal style: %w", err)
	}
	examples, err := json.Marshal(profile.Examples)
	if err != nil {
		return fmt.Errorf("marshal examples: %w", err)
	}
	locales, err := json.Marshal(profile.Locales)
	if err != nil {
		return fmt.Errorf("marshal locales: %w", err)
	}
	channels, err := json.Marshal(profile.Channels)
	if err != nil {
		return fmt.Errorf("marshal channels: %w", err)
	}
	personas, err := json.Marshal(profile.Personas)
	if err != nil {
		return fmt.Errorf("marshal personas: %w", err)
	}
	autonomy, err := json.Marshal(profile.Autonomy)
	if err != nil {
		return fmt.Errorf("marshal autonomy: %w", err)
	}

	constraints, err := json.Marshal(profile.Constraints)
	if err != nil {
		return fmt.Errorf("marshal constraints: %w", err)
	}

	res, err := r.ExecContext(ctx,
		`UPDATE voice_profiles
		 SET name=$1, description=$2, tone=$3, style=$4, examples=$5,
		     locales=$6, channels=$7, personas=$8, autonomy=$9, constraints=$10, min_score=$11,
		     version=$12, updated_at=$13, revision=$15, updated_by=$16, id=$18
		 WHERE workspace_id=$17 AND id=$14`,
		profile.Name, profile.Description,
		string(tone), string(style), string(examples),
		string(locales), string(channels), string(personas), string(autonomy), string(constraints),
		profile.MinScore, profile.Version, now, profile.ID, storage.NewRevision(), profile.UpdatedBy, ws, slug)
	if isUniqueViolation(err) {
		return ErrProfileExists
	}
	if err != nil {
		return fmt.Errorf("update voice profile: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update voice profile: %w", err)
	}
	if n == 0 {
		return ErrProfileNotFound
	}
	profile.ID = slug
	return nil
}

// RecordRename records that the profile under id from now stands under id
// to, for a write that renamed it outside UpdateProfileAt: a recorded write,
// whose rows the logs fold to.
func (s *PostgresVoiceStore) RecordRename(ctx context.Context, from, to string) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	return recordRename(ctx, s.run(), ws, from, to)
}

// recordRename records a rename from one id to another. The old id, and
// every id renamed to it before, now lead to the new one, so a writer holding
// any of them is told where the profile went.
func recordRename(ctx context.Context, r storage.Runner, ws, from, to string) error {
	if from == to {
		return nil
	}
	if _, err := r.ExecContext(ctx,
		`UPDATE voice_profile_renames SET new_id = $3, renamed_at = NOW() WHERE workspace_id = $1 AND new_id = $2`,
		ws, from, to); err != nil {
		return fmt.Errorf("follow earlier renames of voice profile %s: %w", from, err)
	}
	if _, err := r.ExecContext(ctx,
		`INSERT INTO voice_profile_renames (workspace_id, old_id, new_id) VALUES ($1, $2, $3)
		 ON CONFLICT (workspace_id, old_id) DO UPDATE SET new_id = EXCLUDED.new_id, renamed_at = NOW()`,
		ws, from, to); err != nil {
		return fmt.Errorf("record the rename of voice profile %s: %w", from, err)
	}
	return nil
}

// RenamedTo returns the id that the profile once standing under id now
// stands under, or "" when it stands under none. A profile renamed again is
// followed to its latest id, and one deleted since stands under none.
func (s *PostgresVoiceStore) RenamedTo(ctx context.Context, id string) (string, error) {
	ws, err := s.workspace()
	if err != nil {
		return "", err
	}
	var to string
	err = s.run().QueryRowContext(ctx,
		`SELECT r.new_id FROM voice_profile_renames r
		 JOIN voice_profiles p ON p.workspace_id = r.workspace_id AND p.id = r.new_id
		 WHERE r.workspace_id = $1 AND r.old_id = $2`, ws, id).Scan(&to)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read where voice profile %s went: %w", id, err)
	}
	return to, nil
}

// DeleteProfileAt removes the profile when it is still at revision base: one
// that changed since is storage.ErrStale, one that is gone ErrProfileNotFound.
func (s *PostgresVoiceStore) DeleteProfileAt(ctx context.Context, profileID, base string) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	res, err := s.run().ExecContext(ctx, `DELETE FROM voice_profiles WHERE workspace_id = $1 AND id = $2 AND revision = $3`, ws, profileID, base)
	if err != nil {
		return fmt.Errorf("delete voice profile: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete voice profile: %w", err)
	}
	if n > 0 {
		return nil
	}
	var one int
	err = s.run().QueryRowContext(ctx, `SELECT 1 FROM voice_profiles WHERE workspace_id = $1 AND id = $2`, ws, profileID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrProfileNotFound
	}
	if err != nil {
		return fmt.Errorf("read voice profile %s: %w", profileID, err)
	}
	return storage.ErrStale
}

func (s *PostgresVoiceStore) DeleteProfile(ctx context.Context, profileID string) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	res, err := s.run().ExecContext(ctx, `DELETE FROM voice_profiles WHERE workspace_id = $1 AND id = $2`, ws, profileID)
	if err != nil {
		return fmt.Errorf("delete voice profile: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("voice profile %s not found", profileID)
	}
	return nil
}

func (s *PostgresVoiceStore) ListProfiles(ctx context.Context, workspaceID string) ([]*coreprofile.VoiceProfile, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT `+profileColumns+`
		 FROM voice_profiles WHERE workspace_id = $1 ORDER BY name`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list brand profiles: %w", err)
	}
	defer rows.Close()

	var result []*coreprofile.VoiceProfile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

// ---------------------------------------------------------------------------
// Score storage
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) StoreScore(ctx context.Context, score *coreprofile.StoredScore) error {
	if score.ID == "" {
		score.ID = id.New()
	}
	if score.CheckedAt.IsZero() {
		score.CheckedAt = time.Now().UTC()
	}

	dims, err := json.Marshal(score.Dimensions)
	if err != nil {
		return fmt.Errorf("marshal dimensions: %w", err)
	}
	findings, err := json.Marshal(score.Findings)
	if err != nil {
		return fmt.Errorf("marshal findings: %w", err)
	}

	stream := score.Stream
	if stream == "" {
		stream = "main"
	}

	_, err = s.run().ExecContext(ctx,
		`INSERT INTO voice_scores (id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		score.ID, score.ProjectID, stream, score.BlockID, score.ProfileID,
		score.ProfileVersion, string(locale.Normalize(score.Locale)), score.Score, string(dims), string(findings), score.CheckedAt)
	if err != nil {
		return fmt.Errorf("insert voice score: %w", err)
	}
	return nil
}

// GetScores returns the persisted scores for a project, newest first. An empty
// locale means ALL locales, the project-wide read the score endpoints and the
// voice rollup use, and never "rows stored with an empty locale".
func (s *PostgresVoiceStore) GetScores(ctx context.Context, projectID string, loc model.LocaleID) ([]*coreprofile.StoredScore, error) {
	query := `SELECT id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at
		 FROM voice_scores WHERE project_id = $1 AND locale = $2
		 ORDER BY checked_at DESC`
	args := []any{projectID, string(locale.Normalize(loc))}
	if loc == "" {
		query = `SELECT id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at
		 FROM voice_scores WHERE project_id = $1
		 ORDER BY checked_at DESC`
		args = []any{projectID}
	}
	rows, err := s.run().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("get brand scores: %w", err)
	}
	defer rows.Close()

	var result []*coreprofile.StoredScore
	for rows.Next() {
		sc, err := scanScore(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, sc)
	}
	return result, rows.Err()
}

func (s *PostgresVoiceStore) GetScoreTrends(ctx context.Context, projectID string, days int) ([]*coreprofile.ScoreTrend, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT DATE(checked_at) AS d, AVG(score)::int, COUNT(*)
		 FROM voice_scores
		 WHERE project_id = $1 AND checked_at >= NOW() - MAKE_INTERVAL(days => $2)
		 GROUP BY d ORDER BY d`, projectID, days)
	if err != nil {
		return nil, fmt.Errorf("get score trends: %w", err)
	}
	defer rows.Close()

	var result []*coreprofile.ScoreTrend
	for rows.Next() {
		var t coreprofile.ScoreTrend
		if err := rows.Scan(&t.Date, &t.AvgScore, &t.Count); err != nil {
			return nil, fmt.Errorf("scan score trend: %w", err)
		}
		result = append(result, &t)
	}
	return result, rows.Err()
}

// ---------------------------------------------------------------------------
// Correction storage
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) StoreCorrection(ctx context.Context, correction *coreprofile.Correction) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if correction.ID == "" {
		correction.ID = id.New()
	}
	if correction.CorrectedAt.IsZero() {
		correction.CorrectedAt = time.Now().UTC()
	}

	_, err = s.run().ExecContext(ctx,
		`INSERT INTO voice_corrections (id, profile_id, block_id, dimension, original_text, corrected_text, finding_id, corrected_by, corrected_at, workspace_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		correction.ID, correction.ProfileID, correction.BlockID,
		string(correction.Dimension), correction.OriginalText, correction.CorrectedText,
		correction.FindingID, correction.CorrectedBy, correction.CorrectedAt, ws)
	if err != nil {
		return fmt.Errorf("insert brand correction: %w", err)
	}
	return nil
}

// WaitingRule is a word rule the corrections of a voice profile suggest and
// nobody has decided.
type WaitingRule struct {
	ProfileID   string
	Term        string
	Replacement string
	Dimension   coreprofile.Dimension
	Corrections int
	// Since is when the last of the corrections was made.
	Since time.Time
}

// ListWaitingRules returns the word rules that at least minCount corrections
// in the workspace suggest, each once, under the profile most of them were
// made against. A rule that profile kept or dropped is left out.
func (s *PostgresVoiceStore) ListWaitingRules(ctx context.Context, workspaceID string, minCount int) ([]WaitingRule, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT r.profile_id, r.term, r.replacement, r.dimension, r.n, r.since FROM (
		   SELECT mode() WITHIN GROUP (ORDER BY c.profile_id) AS profile_id,
		          c.original_text AS term, c.corrected_text AS replacement, c.dimension,
		          COUNT(*) AS n, MAX(c.corrected_at) AS since
		   FROM voice_corrections c
		   JOIN voice_profiles p ON p.workspace_id = c.workspace_id AND p.id = c.profile_id
		   WHERE c.workspace_id = $1
		   GROUP BY c.original_text, c.corrected_text, c.dimension
		   HAVING COUNT(*) >= $2
		 ) r
		 WHERE NOT EXISTS (
		   SELECT 1 FROM voice_rule_decisions d
		   WHERE d.workspace_id = $1 AND d.profile_id = r.profile_id
		     AND lower(btrim(d.term)) = lower(btrim(r.term)) AND d.status IN ($3, $4))
		 ORDER BY r.n DESC, r.term, r.replacement`,
		workspaceID, minCount, string(coreprofile.RuleDecisionPromoted), string(coreprofile.RuleDecisionRejected))
	if err != nil {
		return nil, fmt.Errorf("list waiting rules: %w", err)
	}
	defer rows.Close()
	var out []WaitingRule
	for rows.Next() {
		var r WaitingRule
		var dim string
		if err := rows.Scan(&r.ProfileID, &r.Term, &r.Replacement, &dim, &r.Corrections, &r.Since); err != nil {
			return nil, fmt.Errorf("scan waiting rule: %w", err)
		}
		r.Dimension = coreprofile.Dimension(dim)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresVoiceStore) GetSuggestedRules(ctx context.Context, workspaceID string, minCount int) ([]*coreprofile.SuggestedRule, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT c.original_text, c.corrected_text, COUNT(*) AS cnt, c.dimension,
		        string_agg(DISTINCT c.corrected_by, ',' ORDER BY c.corrected_by)
		 FROM voice_corrections c
		 JOIN voice_profiles p ON p.workspace_id = c.workspace_id AND p.id = c.profile_id
		 WHERE c.workspace_id = $1
		 GROUP BY c.original_text, c.corrected_text, c.dimension
		 HAVING COUNT(*) >= $2
		 ORDER BY cnt DESC`, workspaceID, minCount)
	if err != nil {
		return nil, fmt.Errorf("get suggested rules: %w", err)
	}
	defer rows.Close()

	var result []*coreprofile.SuggestedRule
	for rows.Next() {
		var r coreprofile.SuggestedRule
		var dim, by string
		if err := rows.Scan(&r.Term, &r.Replacement, &r.CorrectionCount, &dim, &by); err != nil {
			return nil, fmt.Errorf("scan suggested rule: %w", err)
		}
		r.Dimension = coreprofile.Dimension(dim)
		r.CorrectedBy = coreprofile.SplitMembers(by)
		result = append(result, &r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Back-fill the knowledge-graph concept each suggested term already denotes, so
	// the concept-backed suggestion story is visible in the candidate list (AD-021).
	// A correction aggregate carries no concept_id of its own; the link lives on
	// the rule decision, which keeps it across a later demote.
	if len(result) > 0 {
		byTerm, err := s.conceptIDsByTerm(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		for _, r := range result {
			if r.ConceptID == "" {
				if cid := byTerm[strings.ToLower(strings.TrimSpace(r.Term))]; cid != "" {
					r.ConceptID = cid
				}
			}
		}
	}
	return result, nil
}

// conceptIDsByTerm builds a lower-cased term → knowledge-graph concept ID map for
// a workspace from the durable rule decisions, so correction-derived
// suggestions can surface the concept a term already denotes, including after
// a promoted term is demoted.
func (s *PostgresVoiceStore) conceptIDsByTerm(ctx context.Context, workspaceID string) (map[string]string, error) {
	byTerm := map[string]string{}
	if err := s.collectDecisionConcepts(ctx, workspaceID, byTerm); err != nil {
		return nil, err
	}
	return byTerm, nil
}

// collectDecisionConcepts records each promoted term's concept from the durable
// rule-decision log into byTerm (keyed lower-cased).
func (s *PostgresVoiceStore) collectDecisionConcepts(ctx context.Context, workspaceID string, byTerm map[string]string) error {
	rows, err := s.run().QueryContext(ctx,
		`SELECT d.term, d.concept_id
		 FROM voice_rule_decisions d
		 WHERE d.workspace_id = $1 AND d.concept_id <> ''`, workspaceID)
	if err != nil {
		return fmt.Errorf("load rule-decision concepts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var term, conceptID string
		if err := rows.Scan(&term, &conceptID); err != nil {
			return fmt.Errorf("scan rule-decision concept: %w", err)
		}
		byTerm[strings.ToLower(strings.TrimSpace(term))] = conceptID
	}
	return rows.Err()
}

// ---------------------------------------------------------------------------
// Rule decisions (review/approve/reject/promote of candidate rules)
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) RecordRuleDecision(ctx context.Context, d *coreprofile.RuleDecision) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if d.DecidedAt.IsZero() {
		d.DecidedAt = time.Now().UTC()
	}
	_, err = s.run().ExecContext(ctx,
		`INSERT INTO voice_rule_decisions
		   (profile_id, term, replacement, dimension, status, correction_count, promoted_version, auto, concept_id, decided_by, decided_at, workspace_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 ON CONFLICT (workspace_id, profile_id, term) DO UPDATE SET
		   replacement = EXCLUDED.replacement,
		   dimension = EXCLUDED.dimension,
		   status = EXCLUDED.status,
		   correction_count = EXCLUDED.correction_count,
		   promoted_version = EXCLUDED.promoted_version,
		   auto = EXCLUDED.auto,
		   concept_id = EXCLUDED.concept_id,
		   decided_by = EXCLUDED.decided_by,
		   decided_at = EXCLUDED.decided_at`,
		d.ProfileID, d.Term, d.Replacement, string(d.Dimension), string(d.Status),
		d.CorrectionCount, d.PromotedVersion, d.Auto, d.ConceptID, d.DecidedBy, d.DecidedAt, ws)
	if err != nil {
		return fmt.Errorf("record rule decision: %w", err)
	}
	return nil
}

func (s *PostgresVoiceStore) GetRuleDecision(ctx context.Context, profileID, term string) (*coreprofile.RuleDecision, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	row := s.run().QueryRowContext(ctx,
		`SELECT profile_id, term, replacement, dimension, status, correction_count, promoted_version, auto, concept_id, decided_by, decided_at
		 FROM voice_rule_decisions WHERE workspace_id = $3 AND profile_id = $1 AND LOWER(term) = LOWER($2)`, profileID, term, ws)
	var d coreprofile.RuleDecision
	var dim, status string
	if err := row.Scan(&d.ProfileID, &d.Term, &d.Replacement, &dim, &status,
		&d.CorrectionCount, &d.PromotedVersion, &d.Auto, &d.ConceptID, &d.DecidedBy, &d.DecidedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("get rule decision: %w", err)
	}
	d.Dimension = coreprofile.Dimension(dim)
	d.Status = coreprofile.RuleDecisionStatus(status)
	return &d, nil
}

func (s *PostgresVoiceStore) ListRuleDecisions(ctx context.Context, profileID string) ([]*coreprofile.RuleDecision, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT profile_id, term, replacement, dimension, status, correction_count, promoted_version, auto, concept_id, decided_by, decided_at
		 FROM voice_rule_decisions WHERE workspace_id = $2 AND profile_id = $1 ORDER BY decided_at DESC`, profileID, ws)
	if err != nil {
		return nil, fmt.Errorf("list rule decisions: %w", err)
	}
	defer rows.Close()
	var out []*coreprofile.RuleDecision
	for rows.Next() {
		var d coreprofile.RuleDecision
		var dim, status string
		if err := rows.Scan(&d.ProfileID, &d.Term, &d.Replacement, &dim, &status,
			&d.CorrectionCount, &d.PromotedVersion, &d.Auto, &d.ConceptID, &d.DecidedBy, &d.DecidedAt); err != nil {
			return nil, fmt.Errorf("scan rule decision: %w", err)
		}
		d.Dimension = coreprofile.Dimension(dim)
		d.Status = coreprofile.RuleDecisionStatus(status)
		out = append(out, &d)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Profile versioning
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) ListProfileVersions(ctx context.Context, profileID string) ([]*coreprofile.ProfileVersion, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT profile_id, version, snapshot, note, created_at
		 FROM voice_profile_versions WHERE workspace_id = $2 AND profile_id = $1 ORDER BY version DESC`, profileID, ws)
	if err != nil {
		return nil, fmt.Errorf("list profile versions: %w", err)
	}
	defer rows.Close()

	var versions []*coreprofile.ProfileVersion
	for rows.Next() {
		var v coreprofile.ProfileVersion
		var snapshotJSON string
		if err := rows.Scan(&v.ProfileID, &v.Version, &snapshotJSON, &v.Note, &v.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan profile version: %w", err)
		}
		if err := json.Unmarshal([]byte(snapshotJSON), &v.Snapshot); err != nil {
			return nil, fmt.Errorf("profile %s v%d: unmarshal snapshot: %w", v.ProfileID, v.Version, err)
		}
		versions = append(versions, &v)
	}
	return versions, rows.Err()
}

func (s *PostgresVoiceStore) GetProfileVersion(ctx context.Context, profileID string, version int) (*coreprofile.ProfileVersion, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	var v coreprofile.ProfileVersion
	var snapshotJSON string
	err = s.run().QueryRowContext(ctx,
		`SELECT profile_id, version, snapshot, note, created_at
		 FROM voice_profile_versions WHERE workspace_id = $3 AND profile_id = $1 AND version = $2`, profileID, version, ws).
		Scan(&v.ProfileID, &v.Version, &snapshotJSON, &v.Note, &v.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("profile version not found: %s v%d", profileID, version)
	}
	if err != nil {
		return nil, fmt.Errorf("get profile version: %w", err)
	}
	if err := json.Unmarshal([]byte(snapshotJSON), &v.Snapshot); err != nil {
		return nil, fmt.Errorf("profile %s v%d: unmarshal snapshot: %w", v.ProfileID, v.Version, err)
	}
	return &v, nil
}

func (s *PostgresVoiceStore) GetProfileAtTag(ctx context.Context, profileID, tagName string) (*coreprofile.VoiceProfile, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	var version int
	err = s.run().QueryRowContext(ctx,
		`SELECT version FROM voice_profile_tags WHERE workspace_id = $3 AND profile_id = $1 AND name = $2`, profileID, tagName, ws).
		Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("profile tag not found: %s/%s", profileID, tagName)
	}
	if err != nil {
		return nil, fmt.Errorf("get profile tag: %w", err)
	}

	v, err := s.GetProfileVersion(ctx, profileID, version)
	if err != nil {
		return nil, err
	}
	return &v.Snapshot, nil
}

// ---------------------------------------------------------------------------
// Profile tags
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) CreateProfileTag(ctx context.Context, tag *coreprofile.ProfileTag) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if tag.CreatedAt.IsZero() {
		tag.CreatedAt = time.Now().UTC()
	}
	_, err = s.run().ExecContext(ctx,
		`INSERT INTO voice_profile_tags (workspace_id, profile_id, name, version, created_by, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		ws, tag.ProfileID, tag.Name, tag.Version, tag.CreatedBy, tag.CreatedAt)
	if err != nil {
		return fmt.Errorf("create profile tag: %w", err)
	}
	return nil
}

func (s *PostgresVoiceStore) ListProfileTags(ctx context.Context, profileID string) ([]*coreprofile.ProfileTag, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT profile_id, name, version, created_by, created_at
		 FROM voice_profile_tags WHERE workspace_id = $2 AND profile_id = $1 ORDER BY name`, profileID, ws)
	if err != nil {
		return nil, fmt.Errorf("list profile tags: %w", err)
	}
	defer rows.Close()

	var tags []*coreprofile.ProfileTag
	for rows.Next() {
		var t coreprofile.ProfileTag
		if err := rows.Scan(&t.ProfileID, &t.Name, &t.Version, &t.CreatedBy, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan profile tag: %w", err)
		}
		tags = append(tags, &t)
	}
	return tags, rows.Err()
}

func (s *PostgresVoiceStore) DeleteProfileTag(ctx context.Context, profileID, tagName string) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	res, err := s.run().ExecContext(ctx,
		`DELETE FROM voice_profile_tags WHERE workspace_id = $3 AND profile_id = $1 AND name = $2`, profileID, tagName, ws)
	if err != nil {
		return fmt.Errorf("delete profile tag: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("profile tag not found: %s/%s", profileID, tagName)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Scores by stream
// ---------------------------------------------------------------------------

func (s *PostgresVoiceStore) GetScoresByStream(ctx context.Context, projectID, stream string) ([]*coreprofile.StoredScore, error) {
	rows, err := s.run().QueryContext(ctx,
		`SELECT id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at
		 FROM voice_scores WHERE project_id = $1 AND stream = $2
		 ORDER BY checked_at DESC`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("query scores by stream: %w", err)
	}
	defer rows.Close()

	var result []*coreprofile.StoredScore
	for rows.Next() {
		sc, err := scanScore(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, sc)
	}
	return result, rows.Err()
}

// GetBlockScore implements coreprofile.BlockScoreReader. The locale is
// normalized to match how StoreScore writes it.
func (s *PostgresVoiceStore) GetBlockScore(ctx context.Context, projectID, stream, blockID string, loc model.LocaleID) (*coreprofile.StoredScore, error) {
	if stream == "" {
		stream = "main"
	}
	row := s.run().QueryRowContext(ctx,
		`SELECT id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at
		 FROM voice_scores
		 WHERE project_id = $1 AND stream = $2 AND block_id = $3 AND locale = $4
		 ORDER BY checked_at DESC LIMIT 1`,
		projectID, stream, blockID, string(locale.Normalize(loc)))
	sc, err := scanScore(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return sc, nil
}

// BlockScoresReader reads the newest score of several blocks at once, for a
// surface that shows a page of a document.
type BlockScoresReader interface {
	// GetBlockScores returns the newest score of each of blockIDs in a
	// locale. A block nothing has scored has none.
	GetBlockScores(ctx context.Context, projectID, stream string, blockIDs []string, loc model.LocaleID) ([]*coreprofile.StoredScore, error)
}

var _ BlockScoresReader = (*PostgresVoiceStore)(nil)

// GetBlockScores implements BlockScoresReader. The locale is normalized to
// match how StoreScore writes it.
func (s *PostgresVoiceStore) GetBlockScores(ctx context.Context, projectID, stream string, blockIDs []string, loc model.LocaleID) ([]*coreprofile.StoredScore, error) {
	if len(blockIDs) == 0 {
		return nil, nil
	}
	if stream == "" {
		stream = "main"
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT DISTINCT ON (block_id) id, project_id, stream, block_id, profile_id, profile_version, locale, score, dimensions, findings, checked_at
		 FROM voice_scores
		 WHERE project_id = $1 AND stream = $2 AND block_id = ANY($3) AND locale = $4
		 ORDER BY block_id, checked_at DESC`,
		projectID, stream, blockIDs, string(locale.Normalize(loc)))
	if err != nil {
		return nil, fmt.Errorf("query block scores: %w", err)
	}
	defer rows.Close()
	var out []*coreprofile.StoredScore
	for rows.Next() {
		sc, err := scanScore(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// Scan helpers
// ---------------------------------------------------------------------------

// scanner is an alias for storage.Scanner, satisfied by *sql.Row and *sql.Rows.
type scanner = storage.Scanner

func scanProfile(row scanner) (*coreprofile.VoiceProfile, error) {
	var p coreprofile.VoiceProfile
	var toneJSON, styleJSON, examplesJSON, localesJSON, channelsJSON, personasJSON, autonomyJSON, constraintsJSON string

	err := row.Scan(
		&p.ID, &p.Scope, &p.Name, &p.Description,
		&toneJSON, &styleJSON, &examplesJSON,
		&localesJSON, &channelsJSON, &personasJSON, &autonomyJSON, &constraintsJSON,
		&p.MinScore, &p.Version, &p.CreatedAt, &p.UpdatedAt, &p.CreatedBy, &p.UpdatedBy)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrProfileNotFound
		}
		return nil, fmt.Errorf("scan voice profile: %w", err)
	}

	if err := json.Unmarshal([]byte(toneJSON), &p.Tone); err != nil {
		return nil, fmt.Errorf("unmarshal tone: %w", err)
	}
	if err := json.Unmarshal([]byte(styleJSON), &p.Style); err != nil {
		return nil, fmt.Errorf("unmarshal style: %w", err)
	}
	if err := json.Unmarshal([]byte(examplesJSON), &p.Examples); err != nil {
		return nil, fmt.Errorf("unmarshal examples: %w", err)
	}
	if err := json.Unmarshal([]byte(localesJSON), &p.Locales); err != nil {
		p.Locales = map[model.LocaleID]coreprofile.LocaleOverride{}
	}
	if err := json.Unmarshal([]byte(channelsJSON), &p.Channels); err != nil {
		p.Channels = map[string]coreprofile.ChannelOverride{}
	}
	if err := json.Unmarshal([]byte(personasJSON), &p.Personas); err != nil {
		p.Personas = map[string]coreprofile.PersonaOverride{}
	}
	if err := json.Unmarshal([]byte(autonomyJSON), &p.Autonomy); err != nil {
		p.Autonomy = coreprofile.AutonomyConfig{}
	}

	if err := json.Unmarshal([]byte(constraintsJSON), &p.Constraints); err != nil {
		return nil, fmt.Errorf("unmarshal constraints: %w", err)
	}
	return &p, nil
}

func scanScore(row scanner) (*coreprofile.StoredScore, error) {
	var sc coreprofile.StoredScore
	var dimsJSON, findingsJSON string

	err := row.Scan(
		&sc.ID, &sc.ProjectID, &sc.Stream, &sc.BlockID, &sc.ProfileID,
		&sc.ProfileVersion, &sc.Locale, &sc.Score, &dimsJSON, &findingsJSON, &sc.CheckedAt)
	if err != nil {
		return nil, fmt.Errorf("scan brand score: %w", err)
	}

	if err := json.Unmarshal([]byte(dimsJSON), &sc.Dimensions); err != nil {
		return nil, fmt.Errorf("unmarshal dimensions: %w", err)
	}
	if err := json.Unmarshal([]byte(findingsJSON), &sc.Findings); err != nil {
		return nil, fmt.Errorf("unmarshal findings: %w", err)
	}

	return &sc, nil
}
