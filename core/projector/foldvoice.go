package projector

import (
	"context"
	"slices"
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
		if err != nil {
			return nil, err
		}
		for _, s := range steps {
			for _, prof := range append(slices.Clip(s.CreateProfiles), s.UpdateProfiles...) {
				prev, ok := out.Profiles[prof.ID]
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
		out.Put = append(out.Put, s.CreateProfiles...)
		out.Put = append(out.Put, s.UpdateProfiles...)
		out.Remove = append(out.Remove, s.DeleteProfiles...)
	}
	return out, nil
}
