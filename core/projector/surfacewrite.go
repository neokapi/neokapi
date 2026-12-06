package projector

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/neokapi/neokapi/core/surface"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/voice"
)

// KindSurface puts and removes surface profiles and the allowance per
// language: the context assets that give a slot its typical length on a
// surface and a translation its extra room (core/surface, core/constraint).
const KindSurface = "surface.write"

// surfaceStep is the surface.write part of a step.
type surfaceStep struct {
	PutSurfaces     []*surface.Profile `json:"put_surfaces,omitempty"`
	DeleteSurfaces  []string           `json:"delete_surfaces,omitempty"`
	PutAllowance    map[string]float64 `json:"put_allowance,omitempty"`
	DeleteAllowance []string           `json:"delete_allowance,omitempty"`
	// SurfacesAt is the operation's instant, which the rows record.
	SurfacesAt time.Time `json:"surfaces_at,omitzero"`
}

func (s surfaceStep) empty() bool {
	return len(s.PutSurfaces) == 0 && len(s.DeleteSurfaces) == 0 && len(s.PutAllowance) == 0 && len(s.DeleteAllowance) == 0
}

func (p *Projector) applySurface(ctx context.Context, s step) error {
	store := p.st.Voice
	if store == nil {
		return errNoSubsystem
	}
	at := s.SurfacesAt
	for _, sp := range s.PutSurfaces {
		if err := store.PutSurface(ctx, sp, at); err != nil {
			return err
		}
	}
	for _, id := range s.DeleteSurfaces {
		if err := store.DeleteSurface(ctx, id); err != nil {
			return err
		}
	}
	for lang, pct := range s.PutAllowance {
		if err := store.PutAllowance(ctx, lang, pct, at); err != nil {
			return err
		}
	}
	for _, lang := range s.DeleteAllowance {
		if err := store.DeleteAllowance(ctx, lang); err != nil {
			return err
		}
	}
	return nil
}

// Surfaces is the project's surface profiles and allowance as a writer sees
// them: reads answer from the projection, and every write is recorded in the
// log and applied by the projector. It is nil on a build whose store has no
// voice subsystem, which holds these tables.
type Surfaces struct {
	store *voice.SQLiteStore
	to    sink
}

// Surfaces returns the writer of the project's surface profiles and
// allowance.
func (p *Projector) Surfaces() *Surfaces {
	if p.st.Voice == nil {
		return nil
	}
	return &Surfaces{store: p.st.Voice, to: p}
}

// Surfaces is the batch's view of the surface profiles and allowance.
func (b *Batch) Surfaces() *Surfaces {
	if b.p.st.Voice == nil {
		return nil
	}
	return &Surfaces{store: b.p.st.Voice, to: b}
}

// List returns every surface profile, by id.
func (s *Surfaces) List(ctx context.Context) (map[string]*surface.Profile, error) {
	return s.store.ListSurfaces(ctx)
}

// Get returns one surface profile, or an error wrapping
// voice.ErrSurfaceNotFound.
func (s *Surfaces) Get(ctx context.Context, id string) (*surface.Profile, error) {
	return s.store.GetSurface(ctx, id)
}

// Allowance returns the allowance per language.
func (s *Surfaces) Allowance(ctx context.Context) (map[string]float64, error) {
	return s.store.Allowance(ctx)
}

// Put stores a surface profile under its id, replacing the one held there.
func (s *Surfaces) Put(ctx context.Context, p *surface.Profile) error {
	if p == nil || p.ID == "" {
		return errors.New("projector: a surface profile needs an id")
	}
	if err := p.Validate("surface " + p.ID); err != nil {
		return err
	}
	return s.to.put(ctx, KindSurface, step{PutSurfaces: []*surface.Profile{p.Clone()}})
}

// Delete removes a surface profile.
func (s *Surfaces) Delete(ctx context.Context, id string) error {
	return s.to.put(ctx, KindSurface, step{DeleteSurfaces: []string{id}})
}

// SetAllowance sets a language's allowance, in percent.
func (s *Surfaces) SetAllowance(ctx context.Context, lang string, percent float64) error {
	return s.to.put(ctx, KindSurface, step{PutAllowance: map[string]float64{lang: percent}})
}

// DeleteAllowance removes a language's allowance.
func (s *Surfaces) DeleteAllowance(ctx context.Context, lang string) error {
	return s.to.put(ctx, KindSurface, step{DeleteAllowance: []string{lang}})
}

// SurfacesAsOf folds the project's surface writes the log accepted at or
// before an instant into the surface profiles, by id, and the allowance per
// language the store held then, as the projector applies them. The zero
// instant folds the whole log.
//
// A venue that holds the log and no store of its own (a server) reads its
// surface profiles here and hands them to project.KapiProject.UseContextAssets.
func SurfacesAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (map[string]*surface.Profile, map[string]float64, error) {
	ops, err := projectOps(ctx, log, key, KindSurface, at)
	if err != nil {
		return nil, nil, err
	}
	profiles := map[string]*surface.Profile{}
	allowance := map[string]float64{}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, nil, err
		}
		for _, s := range steps {
			for _, p := range s.PutSurfaces {
				profiles[p.ID] = p.Clone()
			}
			for _, id := range s.DeleteSurfaces {
				delete(profiles, id)
			}
			maps.Copy(allowance, s.PutAllowance)
			for _, lang := range s.DeleteAllowance {
				delete(allowance, lang)
			}
		}
	}
	return profiles, allowance, nil
}
