package projector

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// VoiceWrite returns the voice.write operation of project key that puts each
// profile of put into the project's voice store and removes the profiles
// remove names, as recorded at at. A profile is stored under its ID, which a
// checkout spells from its name (coreprofile.Slug).
//
// It is for a writer outside the project's checkouts, which records the
// operation in the log a checkout merges. Such a writer cannot know which
// profiles a checkout holds, so a put creates a profile the checkout lacks and
// updates the one it holds, and removing a profile the checkout lacks is not
// an error. The operation has no ID; the writer names it when recording it.
func VoiceWrite(key workspace.ProjectKey, at time.Time, origin Origin, put []*coreprofile.VoiceProfile, remove []string) (workspace.Op, error) {
	return voiceWrite(key, at, origin, put, remove, nil)
}

// VoiceWriteOver is VoiceWrite for a writer that read the project's log: held
// are the profiles it has. The operation says which fields each put changes
// there, and that a profile the log lacks is new. A put that changes nothing
// there is left out, and ok is false where that leaves nothing to write.
func VoiceWriteOver(key workspace.ProjectKey, at time.Time, origin Origin, held map[string]*coreprofile.VoiceProfile, put []*coreprofile.VoiceProfile, remove []string) (op workspace.Op, ok bool, err error) {
	var changed []*coreprofile.VoiceProfile
	for _, prof := range put {
		if prof == nil || held[prof.ID] == nil {
			changed = append(changed, prof)
			continue
		}
		change, err := voiceKind.changeOf(held[prof.ID], *prof)
		if err != nil {
			return workspace.Op{}, false, err
		}
		if len(change.Fields) > 0 {
			changed = append(changed, prof)
		}
	}
	if len(changed) == 0 && len(remove) == 0 {
		return workspace.Op{}, false, nil
	}
	if held == nil {
		held = map[string]*coreprofile.VoiceProfile{}
	}
	op, err = voiceWrite(key, at, origin, changed, remove, held)
	return op, err == nil, err
}

func voiceWrite(key workspace.ProjectKey, at time.Time, origin Origin, put []*coreprofile.VoiceProfile, remove []string, held map[string]*coreprofile.VoiceProfile) (workspace.Op, error) {
	if len(put) == 0 && len(remove) == 0 {
		return workspace.Op{}, errors.New("projector: a voice write puts or removes a profile")
	}
	s := step{DeleteProfiles: remove}
	for _, prof := range put {
		if prof == nil || prof.ID == "" {
			return workspace.Op{}, errors.New("projector: a voice write puts a profile with an id")
		}
		copied := *prof
		s.CreateProfiles = append(s.CreateProfiles, &copied)
	}
	if held != nil {
		if err := s.noteOver(nil, held); err != nil {
			return workspace.Op{}, err
		}
	}
	at = at.UTC()
	s.stamp(at)
	body, err := json.Marshal(payload{Origin: origin, Steps: []step{s}})
	if err != nil {
		return workspace.Op{}, fmt.Errorf("projector: encode %s: %w", KindVoice, err)
	}
	return workspace.Op{Project: key, Kind: KindVoice, Payload: body, At: at}, nil
}
