package voice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/surface"
)

// The surface profiles and the allowance per language are context assets the
// store keeps beside the voice profiles. Like a voice profile, each is written
// only by the projector, which applies a surface.write operation from the
// project's log (core/projector).

// ErrSurfaceNotFound reports a surface profile the store does not hold.
var ErrSurfaceNotFound = errors.New("surface profile not found")

// PutSurface stores p under its ID, replacing the profile held there.
func (s *SQLiteStore) PutSurface(ctx context.Context, p *surface.Profile, at time.Time) error {
	if p == nil || p.ID == "" {
		return errors.New("put surface: a surface profile needs an id")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("put surface %s: %w", p.ID, err)
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO surface_profiles (id, body, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at`,
		p.ID, string(body), at.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("put surface %s: %w", p.ID, err)
	}
	return nil
}

// GetSurface reads one surface profile. It returns ErrSurfaceNotFound when
// the store holds none under id.
func (s *SQLiteStore) GetSurface(ctx context.Context, id string) (*surface.Profile, error) {
	var body string
	err := s.db.QueryRowContext(ctx, `SELECT body FROM surface_profiles WHERE id = ?`, id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrSurfaceNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("get surface %s: %w", id, err)
	}
	var p surface.Profile
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		return nil, fmt.Errorf("decode surface %s: %w", id, err)
	}
	p.ID = id
	return &p, nil
}

// ListSurfaces returns every surface profile the store holds, by id.
func (s *SQLiteStore) ListSurfaces(ctx context.Context) (map[string]*surface.Profile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, body FROM surface_profiles ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list surfaces: %w", err)
	}
	defer rows.Close()
	out := map[string]*surface.Profile{}
	for rows.Next() {
		var id, body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, fmt.Errorf("list surfaces: %w", err)
		}
		var p surface.Profile
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			return nil, fmt.Errorf("decode surface %s: %w", id, err)
		}
		p.ID = id
		out[id] = &p
	}
	return out, rows.Err()
}

// DeleteSurface removes a surface profile. Removing one the store does not
// hold is not an error.
func (s *SQLiteStore) DeleteSurface(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM surface_profiles WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete surface %s: %w", id, err)
	}
	return nil
}

// PutAllowance sets how much longer, in percent, a translation into a
// language may run. lang is a language tag or "*".
func (s *SQLiteStore) PutAllowance(ctx context.Context, lang string, percent float64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO language_allowance (language, percent, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(language) DO UPDATE SET percent = excluded.percent, updated_at = excluded.updated_at`,
		lang, percent, at.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("put allowance %s: %w", lang, err)
	}
	return nil
}

// DeleteAllowance removes a language's allowance. Removing one the store does
// not hold is not an error.
func (s *SQLiteStore) DeleteAllowance(ctx context.Context, lang string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM language_allowance WHERE language = ?`, lang); err != nil {
		return fmt.Errorf("delete allowance %s: %w", lang, err)
	}
	return nil
}

// Allowance returns the allowance per language the store holds.
func (s *SQLiteStore) Allowance(ctx context.Context) (map[string]float64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT language, percent FROM language_allowance ORDER BY language`)
	if err != nil {
		return nil, fmt.Errorf("list allowance: %w", err)
	}
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var lang string
		var p float64
		if err := rows.Scan(&lang, &p); err != nil {
			return nil, fmt.Errorf("list allowance: %w", err)
		}
		out[lang] = p
	}
	return out, rows.Err()
}
