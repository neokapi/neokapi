package projector

import (
	"context"
	"encoding/json"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// HeldChange says what a held-back write did to a term or a voice.
type HeldChange string

const (
	HeldAdded   HeldChange = "added"
	HeldChanged HeldChange = "changed"
	HeldRemoved HeldChange = "removed"
)

// HeldWrite is what this log wrote to one wording or voice and a venue keeps
// for a person to approve.
type HeldWrite struct {
	// Log is KindTerms for a wording and KindVoice for a voice.
	Log string
	// ID is the concept's or the profile's.
	ID string
	// Name is the wording the write is about, or the profile's name.
	Name   string
	Change HeldChange
}

// HeldWrites reads what the operations held names wrote to the terms and the
// voices of project key, one entry for each wording and voice, in the order
// they were first written. It reads operations through local position through.
// A wording that was added and removed again within them is left out: nothing
// about it waits.
func HeldWrites(ctx context.Context, log LogReader, key workspace.ProjectKey, held map[string]bool, through int64) ([]HeldWrite, error) {
	if len(held) == 0 {
		return nil, nil
	}
	var out []HeldWrite
	for _, kind := range []string{KindTerms, KindVoice} {
		ops, err := log.Select(ctx, workspace.OpQuery{Project: key, KindPrefix: kind})
		if err != nil {
			return nil, err
		}
		at := map[[2]string]int{}
		var found []HeldWrite
		note := func(w HeldWrite) {
			subject := [2]string{w.ID, w.Name}
			i, ok := at[subject]
			if !ok {
				at[subject] = len(found)
				found = append(found, w)
				return
			}
			was := found[i].Change
			switch {
			case was == HeldAdded && w.Change != HeldRemoved:
				w.Change = HeldAdded
			case was == HeldAdded:
				w.Change = ""
			case w.Change != HeldRemoved:
				w.Change = HeldChanged
			}
			found[i] = w
		}
		for _, op := range ops {
			if !held[op.ID] || op.Seq > through {
				continue
			}
			steps, _, err := decodeSteps(ctx, log, op)
			if Unreadable(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, s := range steps {
				s.eachHeldWrite(note)
			}
		}
		for _, w := range found {
			if w.Change != "" {
				out = append(out, w)
			}
		}
	}
	return out, nil
}

// eachHeldWrite calls note with each wording and voice the step writes.
func (s step) eachHeldWrite(note func(HeldWrite)) {
	word := func(id, text string, change HeldChange) {
		note(HeldWrite{Log: KindTerms, ID: id, Name: text, Change: change})
	}
	for _, c := range s.PutConcepts {
		change := changeIn(s.ConceptChanges, c.ID)
		if change != nil && change.New {
			for _, text := range ruledWordings(c) {
				word(c.ID, text, HeldAdded)
			}
			continue
		}
		wordings := changedWordings(change)
		for _, w := range wordings {
			word(c.ID, w.Name, w.Change)
		}
		if len(wordings) == 0 {
			word(c.ID, conceptKind.name(c), HeldChanged)
		}
	}
	removed := map[string]termtypes.Concept{}
	for _, c := range s.RemovedConcepts {
		removed[c.ID] = c
	}
	for _, id := range s.DeleteConcepts {
		c, ok := removed[id]
		if !ok {
			c = termtypes.Concept{ID: id}
		}
		for _, text := range ruledWordings(c) {
			word(id, text, HeldRemoved)
		}
	}
	voice := func(p coreprofile.VoiceProfile, change HeldChange) {
		note(HeldWrite{Log: KindVoice, ID: p.ID, Name: voiceKind.name(p), Change: change})
	}
	for _, p := range s.CreateProfiles {
		voice(*p, HeldAdded)
	}
	for _, p := range s.UpdateProfiles {
		change := HeldChanged
		if c := changeIn(s.VoiceChanges, p.ID); c != nil && c.New {
			change = HeldAdded
		}
		voice(*p, change)
	}
	gone := map[string]*coreprofile.VoiceProfile{}
	for _, p := range s.RemovedProfiles {
		gone[p.ID] = p
	}
	for _, id := range s.DeleteProfiles {
		if p := gone[id]; p != nil {
			voice(*p, HeldRemoved)
		} else {
			voice(coreprofile.VoiceProfile{ID: id}, HeldRemoved)
		}
	}
}

// ruledWordings are the wordings a concept warns about, which a rule is known
// by, or the term in use when it warns about none.
func ruledWordings(c termtypes.Concept) []string {
	var out []string
	for _, t := range c.Terms {
		if t.Status.Discouraged() || t.CompetitorTerm {
			out = append(out, t.Text)
		}
	}
	if len(out) == 0 {
		return []string{conceptKind.name(c)}
	}
	return out
}

// changedWordings are the wordings that a write to a concept added, changed or
// took out. It has none for a write that changed something else in it.
func changedWordings(change *recordChange) []HeldWrite {
	if change == nil {
		return nil
	}
	var out []HeldWrite
	for _, f := range change.Fields {
		if f.Field != string(venue.ConceptTerms) {
			continue
		}
		entry, what := f.Now, HeldChanged
		switch {
		case len(f.Was) == 0:
			what = HeldAdded
		case len(f.Now) == 0:
			entry, what = f.Was, HeldRemoved
		}
		var t venue.TermInfo
		if json.Unmarshal(entry, &t) == nil && t.Text != "" {
			out = append(out, HeldWrite{Name: t.Text, Change: what})
		}
	}
	return out
}
