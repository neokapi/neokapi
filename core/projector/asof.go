package projector

import (
	"context"
	"slices"
	"time"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// Reading a projection as of an instant: the operations the log accepted by
// then, folded the way a rebuild applies them. Nothing here writes; the
// readers serve the decision context (C-04), which reconstructs what governed
// a decision when it was made.

// LogReader is what reading a projection as of an instant needs of the log:
// its operations and the blobs they name. A workspace satisfies it.
type LogReader interface {
	Select(ctx context.Context, q workspace.OpQuery) ([]workspace.Op, error)
	Blob(ctx context.Context, digest string) ([]byte, error)
}

// projectOps returns one project's operations of one kind as a rebuild
// replays them, in log order, through an instant (all of them for the zero
// instant). A reset accepted by the instant sets aside what it set aside then;
// one accepted later had not happened yet. Operations from before the
// project's latest removal from the workspace built a context the removal
// deleted, and are left out. An operation a hosted venue's verdict demotes
// (workspace.OpGateVerdict) applies nothing, whenever the verdict came.
func projectOps(ctx context.Context, log LogReader, key workspace.ProjectKey, kind string, at time.Time) ([]workspace.Op, error) {
	kept, _, err := projectOpsDemoted(ctx, log, key, kind, at)
	return kept, err
}

// projectOpsDemoted is projectOps, with the operations of the kind a verdict
// demoted beside them, in log order, for a fold that lists them as
// suggestions.
func projectOpsDemoted(ctx context.Context, log LogReader, key workspace.ProjectKey, kind string, at time.Time) (kept, demoted []workspace.Op, err error) {
	var ops []workspace.Op
	for _, prefix := range []string{kind, workspace.OpContextReset, workspace.OpForgetProject} {
		got, err := log.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: prefix})
		if err != nil {
			return nil, nil, err
		}
		for _, op := range got {
			if at.IsZero() || !op.At.After(at) {
				ops = append(ops, op)
			}
		}
	}
	verdicts, err := log.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: workspace.OpGateVerdict})
	if err != nil {
		return nil, nil, err
	}
	refused := workspace.Demoted(verdicts)
	forgot := lastForget(ops)
	aside := workspace.SetAside(workspace.WithoutDemoted(ops, refused))
	workspace.SortOps(ops)
	for _, op := range ops {
		if op.Kind != kind || op.Seq <= forgot || aside[op.ID] {
			continue
		}
		if refused[op.ID] {
			demoted = append(demoted, op)
			continue
		}
		kept = append(kept, op)
	}
	return kept, demoted, nil
}

// ConceptsAsOf folds the terms writes the log accepted at or before an instant
// into the concepts the project's terms store held at that instant: in log
// order, a put replacing the concept it names and keeping its first creation
// time, a delete removing it.
//
// The concepts come back sorted by id, the order the terms store lists them
// in, with the shadow namespace left out as the store's listing leaves it out.
func ConceptsAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) ([]terms.Concept, error) {
	fold, err := FoldTerms(ctx, log, key, at, nil)
	if err != nil {
		return nil, err
	}
	out := make([]terms.Concept, 0, len(fold.Concepts))
	for _, c := range fold.Concepts {
		if !terms.IsShadowID(c.ID) {
			out = append(out, c)
		}
	}
	return out, nil
}

// VoiceAt is a voice profile's standing at an instant, as the log records it.
type VoiceAt struct {
	// Held reports that the store held the profile at the instant.
	Held bool
	// Later counts the revisions the store recorded for the profile after
	// the instant: the edits that changed it, as the projector applies them.
	Later int
}

// VoicesAsOf folds the project's voice writes and reports, per profile id,
// whether the store held it at an instant and how many revisions it took
// after. A profile's current revision less Later is the revision in force at
// the instant, which the store keeps as an archived version. The writes are
// applied as the projector applies them (putProfile): a put the store already
// holds word for word records no revision.
func VoicesAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (map[string]VoiceAt, error) {
	ops, err := projectOps(ctx, log, key, KindVoice, time.Time{})
	if err != nil {
		return nil, err
	}
	held := map[string]*coreprofile.VoiceProfile{}
	out := map[string]VoiceAt{}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, err
		}
		after := op.At.After(at)
		for _, s := range steps {
			for _, prof := range append(slices.Clip(s.CreateProfiles), s.UpdateProfiles...) {
				prev, ok := held[prof.ID]
				st := out[prof.ID]
				switch {
				case !ok:
					st.Held = st.Held || !after
				case !sameProfile(prev, prof):
					if after {
						st.Later++
					}
				}
				out[prof.ID] = st
				// An update that omits the constraints keeps the held ones,
				// as the store keeps them.
				next := *prof
				if ok && next.Constraints == nil {
					next.Constraints = prev.Constraints
				}
				held[prof.ID] = &next
			}
			for _, id := range s.DeleteProfiles {
				delete(held, id)
				if !after {
					out[id] = VoiceAt{}
				}
			}
		}
	}
	return out, nil
}

// VoiceProfilesAsOf folds the project's voice writes the log accepted at or
// before an instant into the profiles the voice store held then, by id, as the
// projector applies them (putProfile). A put the store holds word for word
// records no revision, an update that omits the constraints keeps the held
// ones, and a delete removes the profile. Each profile's Version counts the
// revisions it took, as the store numbers them. The zero instant folds the
// whole log.
//
// A venue that holds the log and no voice store of its own reads its voice
// profiles here, so it reads what every machine holding the same operations
// holds.
func VoiceProfilesAsOf(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (map[string]*coreprofile.VoiceProfile, error) {
	ops, err := projectOps(ctx, log, key, KindVoice, at)
	if err != nil {
		return nil, err
	}
	held := map[string]*coreprofile.VoiceProfile{}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if err != nil {
			return nil, err
		}
		for _, s := range steps {
			for _, prof := range append(slices.Clip(s.CreateProfiles), s.UpdateProfiles...) {
				prev, ok := held[prof.ID]
				if ok && sameProfile(prev, prof) {
					continue
				}
				next := *prof
				next.Version = 1
				if ok {
					next.Version = prev.Version + 1
					if next.Constraints == nil {
						next.Constraints = prev.Constraints
					}
				}
				held[prof.ID] = &next
			}
			for _, id := range s.DeleteProfiles {
				delete(held, id)
			}
		}
	}
	return held, nil
}
