package projector

import (
	"context"
	"fmt"
	"time"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// VoiceFold is a project's voice profiles as its log folds them, with the
// revisions each one took. A venue that keeps its voice store as a read model
// of the log (the server) writes its rows and their versions from it.
type VoiceFold struct {
	// Profiles are the profiles the voice store holds, by id.
	Profiles map[string]*coreprofile.VoiceProfile
	// History holds each held profile's revisions, oldest first. The last is
	// the profile as held. A profile removed and put again starts over.
	History map[string][]VoiceRevision
	// Removed names, per profile id the log removed and holds no longer, the
	// operation that removed it.
	Removed map[string]string
	// Unread is TermsFold.Unread for the voices.
	Unread []string
}

// VoiceRevision is one revision of a profile and the operation that wrote it.
type VoiceRevision struct {
	Profile *coreprofile.VoiceProfile
	Op      string
	At      time.Time
}

// FoldVoice folds the project's voice writes the log accepted at or before an
// instant (the whole log for the zero instant), as the projector applies them.
// A put the store holds word for word records no revision. An update that
// omits the constraints keeps the held ones. A delete removes the profile.
// Each revision's Version counts the revisions the profile took, as the store
// numbers them.
func FoldVoice(ctx context.Context, log LogReader, key workspace.ProjectKey, at time.Time) (*VoiceFold, error) {
	ops, err := projectOps(ctx, log, key, KindVoice, at)
	if err != nil {
		return nil, err
	}
	out := &VoiceFold{
		Profiles: map[string]*coreprofile.VoiceProfile{},
		History:  map[string][]VoiceRevision{},
		Removed:  map[string]string{},
	}
	for _, op := range ops {
		steps, _, err := decodeSteps(ctx, log, op)
		if Unreadable(err) {
			out.Unread = append(out.Unread, op.ID)
			continue
		}
		if err != nil {
			return nil, err
		}
		if unreadIn(steps) {
			out.Unread = append(out.Unread, op.ID)
		}
		for _, s := range steps {
			for _, prof := range s.profiles() {
				prev := out.Profiles[prof.ID]
				next, err := s.foldVoice(prev, *prof)
				if err != nil {
					return nil, fmt.Errorf("projector: read %s %s: %w", op.Kind, workspace.ShortOpID(op.ID), err)
				}
				if prev != nil && sameProfile(prev, &next) {
					continue
				}
				next.Version = 1
				if prev != nil {
					next.Version = prev.Version + 1
				}
				out.Profiles[prof.ID] = &next
				out.History[prof.ID] = append(out.History[prof.ID], VoiceRevision{Profile: &next, Op: op.ID, At: op.At})
				delete(out.Removed, prof.ID)
			}
			for _, id := range s.DeleteProfiles {
				if _, ok := out.Profiles[id]; !ok {
					continue
				}
				delete(out.Profiles, id)
				delete(out.History, id)
				out.Removed[id] = op.ID
			}
		}
	}
	return out, nil
}

// VoiceSuggestion is a voice write that waits for a person: the operation that
// recorded it, when, and what it puts and removes.
type VoiceSuggestion struct {
	ID string
	At time.Time
	VoiceChange
}

// WaitingVoice returns the project's voice writes a hosted venue's review gate
// refused (workspace.OpGateVerdict) and nobody has kept or dropped, in log
// order.
func WaitingVoice(ctx context.Context, log LogReader, key workspace.ProjectKey) ([]VoiceSuggestion, error) {
	kept, demoted, err := projectOpsDemoted(ctx, log, key, KindVoice, time.Time{})
	if err != nil || len(demoted) == 0 {
		return nil, err
	}
	settled := map[string]bool{}
	for _, op := range kept {
		origin, err := OriginOf(op)
		if Unreadable(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if cause, ok := resolution(origin); ok {
			settled[cause] = true
		}
	}
	var out []VoiceSuggestion
	for _, op := range demoted {
		if settled[op.ID] {
			continue
		}
		waiting, ok, err := VoiceSuggestionOf(ctx, log, op)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, waiting)
		}
	}
	return out, nil
}

// VoiceSuggestionOf reads a voice.write operation that waits for a person. ok
// is false for a keep or a drop of another write that waits itself, which
// suggests an answer and no change to a voice, and for an operation nobody can
// read.
func VoiceSuggestionOf(ctx context.Context, log LogReader, op workspace.Op) (s VoiceSuggestion, ok bool, err error) {
	defer func() {
		if Unreadable(err) {
			err = nil
		}
	}()
	origin, err := OriginOf(op)
	if err != nil {
		return VoiceSuggestion{}, false, err
	}
	if _, resolves := resolution(origin); resolves {
		return VoiceSuggestion{}, false, nil
	}
	change, err := VoiceChangeOf(ctx, log, op)
	if err != nil {
		return VoiceSuggestion{}, false, err
	}
	return VoiceSuggestion{ID: op.ID, At: op.At, VoiceChange: change}, true, nil
}

// DropSuggestedVoice records that a person set a waiting voice write aside
// (DropSuggestion). It writes nothing to the voice store.
func (p *Projector) DropSuggestedVoice(ctx context.Context, id string) error {
	if p.log == nil {
		return nil
	}
	op, err := DropSuggestion(workspace.Op{ID: id, Project: p.key, Kind: KindVoice}, time.Now())
	if err != nil {
		return err
	}
	p.lock.Lock()
	defer p.lock.Unlock()
	if _, err := p.log.Record(ctx, op); err != nil {
		return err
	}
	return p.catchUpLocked(ctx, nil)
}

// VoiceChange is what one voice.write puts and removes.
type VoiceChange struct {
	Put    []*coreprofile.VoiceProfile `json:"put,omitempty"`
	Remove []string                    `json:"remove,omitempty"`
}

// VoiceChangeOf reads what a voice.write operation puts and removes, for a
// reader showing a suggestion before anyone keeps it.
func VoiceChangeOf(ctx context.Context, log LogReader, op workspace.Op) (VoiceChange, error) {
	steps, _, err := decodeSteps(ctx, log, op)
	if err != nil {
		return VoiceChange{}, err
	}
	var out VoiceChange
	for _, s := range steps {
		out.Put = append(out.Put, s.profiles()...)
		out.Remove = append(out.Remove, s.DeleteProfiles...)
	}
	return out, nil
}
