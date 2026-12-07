package voice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/neokapi/neokapi/bowrain/storage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A workspace's voice profiles are a read model of the logs of its projects
// once every project of the workspace is bound (bowrain/voicelog). A write is
// recorded as an operation, and Replace then brings the rows to what the logs
// fold to: it is the one writer of voice_profiles and voice_profile_versions
// for such a workspace.

// ProjectedProfile is one profile as the logs fold it: the profile as held,
// its earlier revisions, and the revision token that names what it was folded
// from.
type ProjectedProfile struct {
	Profile *coreprofile.VoiceProfile
	// History holds the profile's earlier revisions, oldest first, each
	// numbered by its Version.
	History  []*coreprofile.VoiceProfile
	Revision string
}

// ErrUnrecorded refuses a Replace that would delete a profile no log ever
// recorded: the logs give no account of it, so folding them cannot be the
// reason it goes.
var ErrUnrecorded = errors.New("voice: the logs never recorded the profiles this would delete")

// Replace brings the workspace's voice profile rows and their versions to p:
// a profile whose revision differs is written again with its versions, and
// one p does not hold is deleted with its versions. It runs on the store's
// transaction, which the caller holds the workspace's lock on (Lock).
//
// recorded names every profile id the logs give an account of: a write the
// review gate admitted put or removed it. Replace refuses with ErrUnrecorded,
// and changes nothing, when it would delete a row recorded does not name.
func (s *PostgresVoiceStore) Replace(ctx context.Context, p []ProjectedProfile, recorded map[string]bool) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if s.tx == nil {
		return s.db.Transition(ctx, func(r storage.Runner) error {
			return s.Bind(r).Replace(ctx, p, recorded)
		})
	}
	r := s.tx
	held := map[string]string{}
	rows, err := r.QueryContext(ctx, `SELECT id, revision FROM voice_profiles WHERE workspace_id = $1`, ws)
	if err != nil {
		return fmt.Errorf("read the voice profiles held: %w", err)
	}
	for rows.Next() {
		var id, rev string
		if err := rows.Scan(&id, &rev); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read the voice profiles held: %w", err)
		}
		held[id] = rev
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	want := map[string]bool{}
	for _, pp := range p {
		want[pp.Profile.ID] = true
	}
	var gone, unrecorded []string
	for id := range held {
		if !want[id] {
			gone = append(gone, id)
			if !recorded[id] {
				unrecorded = append(unrecorded, id)
			}
		}
	}
	if len(unrecorded) > 0 {
		slices.Sort(unrecorded)
		return fmt.Errorf("%w: %s", ErrUnrecorded, strings.Join(unrecorded, ", "))
	}
	// Removals first: a rename removes one id and puts another under the same
	// name, which the name's unique key would otherwise refuse.
	if len(gone) > 0 {
		if _, err := r.ExecContext(ctx, `DELETE FROM voice_profiles WHERE workspace_id = $1 AND id = ANY($2)`, ws, gone); err != nil {
			return fmt.Errorf("delete voice profiles: %w", err)
		}
		if _, err := r.ExecContext(ctx, `DELETE FROM voice_profile_versions WHERE workspace_id = $1 AND profile_id = ANY($2)`, ws, gone); err != nil {
			return fmt.Errorf("delete voice profile versions: %w", err)
		}
	}
	for _, pp := range p {
		if rev, ok := held[pp.Profile.ID]; ok && rev == pp.Revision {
			continue
		}
		if err := putProjectedRow(ctx, r, ws, pp); err != nil {
			return err
		}
	}
	return nil
}

// putProjectedRow writes one projected profile's row and its versions.
func putProjectedRow(ctx context.Context, r storage.Runner, ws string, pp ProjectedProfile) error {
	prof := pp.Profile
	cols, err := profileJSON(prof)
	if err != nil {
		return err
	}
	if _, err := r.ExecContext(ctx, `
		INSERT INTO voice_profiles (id, workspace_id, name, description, tone, style, examples,
			locales, channels, personas, autonomy, constraints, min_score, version, created_at, updated_at,
			created_by, updated_by, revision)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (workspace_id, id) DO UPDATE SET
			name = EXCLUDED.name, description = EXCLUDED.description, tone = EXCLUDED.tone,
			style = EXCLUDED.style, examples = EXCLUDED.examples, locales = EXCLUDED.locales,
			channels = EXCLUDED.channels, personas = EXCLUDED.personas, autonomy = EXCLUDED.autonomy,
			constraints = EXCLUDED.constraints, min_score = EXCLUDED.min_score, version = EXCLUDED.version,
			created_at = EXCLUDED.created_at, updated_at = EXCLUDED.updated_at,
			created_by = EXCLUDED.created_by, updated_by = EXCLUDED.updated_by, revision = EXCLUDED.revision`,
		prof.ID, ws, prof.Name, prof.Description, cols[0], cols[1], cols[2], cols[3], cols[4], cols[5], cols[6], cols[7],
		prof.MinScore, prof.Version, prof.CreatedAt, prof.UpdatedAt, prof.CreatedBy, prof.UpdatedBy, pp.Revision); err != nil {
		if isUniqueViolation(err) {
			return fmt.Errorf("write voice profile %s: %w", prof.ID, ErrProfileExists)
		}
		return fmt.Errorf("write voice profile %s: %w", prof.ID, err)
	}
	if _, err := r.ExecContext(ctx, `DELETE FROM voice_profile_versions WHERE workspace_id = $1 AND profile_id = $2`, ws, prof.ID); err != nil {
		return fmt.Errorf("replace voice profile versions: %w", err)
	}
	for _, v := range pp.History {
		snapshot, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("snapshot voice profile %s v%d: %w", prof.ID, v.Version, err)
		}
		if _, err := r.ExecContext(ctx,
			`INSERT INTO voice_profile_versions (workspace_id, profile_id, version, snapshot, note, created_at)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			ws, prof.ID, v.Version, string(snapshot), v.VersionNote, v.UpdatedAt); err != nil {
			return fmt.Errorf("write voice profile %s v%d: %w", prof.ID, v.Version, err)
		}
	}
	return nil
}

// profileJSON is a profile's JSON columns, in profileColumns order.
func profileJSON(p *coreprofile.VoiceProfile) ([8]string, error) {
	var out [8]string
	for i, v := range []any{p.Tone, p.Style, p.Examples, p.Locales, p.Channels, p.Personas, p.Autonomy, p.Constraints} {
		data, err := json.Marshal(v)
		if err != nil {
			return out, fmt.Errorf("marshal voice profile %s: %w", p.ID, err)
		}
		out[i] = string(data)
	}
	return out, nil
}

// Lock takes the workspace's voice lock on the store's transaction, so each
// recorded write folds the logs as the one before it left them.
func (s *PostgresVoiceStore) Lock(ctx context.Context) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if s.tx == nil {
		return errors.New("voice: the workspace lock is held on a transaction (Bind)")
	}
	if _, err := s.tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('voice_projection:' || $1))`, ws); err != nil {
		return fmt.Errorf("lock the workspace's voice profiles: %w", err)
	}
	return nil
}

// Runner is where this store's statements go: its transaction, or the pool.
func (s *PostgresVoiceStore) Runner() storage.Runner { return s.run() }

// LegacyWorkspaces lists the workspaces voice_profiles_legacy holds profiles
// of: the profiles a server kept under server ids before profile ids were
// name slugs (migration 10), which no seed has yet moved.
func (s *PostgresVoiceStore) LegacyWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := s.run().QueryContext(ctx, `SELECT DISTINCT workspace_id FROM voice_profiles_legacy ORDER BY workspace_id`)
	if err != nil {
		return nil, fmt.Errorf("read the legacy voice profiles: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var ws string
		if err := rows.Scan(&ws); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

// LegacyProfiles returns the workspace's profiles in voice_profiles_legacy,
// oldest first, under the server ids they were kept under.
func (s *PostgresVoiceStore) LegacyProfiles(ctx context.Context) ([]*coreprofile.VoiceProfile, error) {
	ws, err := s.workspace()
	if err != nil {
		return nil, err
	}
	rows, err := s.run().QueryContext(ctx,
		`SELECT `+profileColumns+` FROM voice_profiles_legacy WHERE workspace_id = $1 ORDER BY created_at, id`, ws)
	if err != nil {
		return nil, fmt.Errorf("read the legacy voice profiles: %w", err)
	}
	defer rows.Close()
	var out []*coreprofile.VoiceProfile
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DropLegacy deletes the workspace's profiles from voice_profiles_legacy,
// once a seed has moved them.
func (s *PostgresVoiceStore) DropLegacy(ctx context.Context) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if _, err := s.run().ExecContext(ctx, `DELETE FROM voice_profiles_legacy WHERE workspace_id = $1`, ws); err != nil {
		return fmt.Errorf("delete the legacy voice profiles: %w", err)
	}
	return nil
}

// PutDirect writes a profile's row as it stands, for a workspace whose rows
// are not yet what the logs fold to: a seeded profile, under its slug id.
func (s *PostgresVoiceStore) PutDirect(ctx context.Context, prof *coreprofile.VoiceProfile) error {
	ws, err := s.workspace()
	if err != nil {
		return err
	}
	if prof.UpdatedAt.IsZero() {
		prof.UpdatedAt = time.Now().UTC()
	}
	if prof.CreatedAt.IsZero() {
		prof.CreatedAt = prof.UpdatedAt
	}
	return putProjectedRow(ctx, s.run(), ws, ProjectedProfile{Profile: prof, Revision: storage.NewRevision()})
}

// isUniqueViolation reports whether err is a unique key violation (SQLSTATE
// 23505).
func isUniqueViolation(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "23505"
}

// ScopedTo is InWorkspace as a coreprofile.Store, for a reader that holds the
// store by its interface (bowrain/core/voicescope, In).
func (s *PostgresVoiceStore) ScopedTo(workspaceID string) coreprofile.Store {
	return s.InWorkspace(workspaceID)
}

// In returns store reading and writing the profiles of one workspace, when it
// keys profiles by workspace (ScopedTo), and store as it is otherwise.
func In(store coreprofile.Store, workspaceID string) coreprofile.Store {
	if scoped, ok := store.(interface {
		ScopedTo(string) coreprofile.Store
	}); ok {
		return scoped.ScopedTo(workspaceID)
	}
	return store
}
