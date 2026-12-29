package projector

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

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
	// InForce says that the project's log already puts in force what the write
	// says, as after somebody else's write of the same was approved. Nothing
	// about it waits then.
	InForce bool
	// Ops are the operations that wrote it.
	Ops []string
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
		var wrote []step
		note := func(w HeldWrite) {
			subject := [2]string{w.ID, w.Name}
			i, ok := at[subject]
			if !ok {
				at[subject] = len(found)
				found = append(found, w)
				return
			}
			was := found[i].Change
			w.Ops = append(found[i].Ops, w.Ops...)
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
				s.eachHeldWrite(func(w HeldWrite) {
					w.Ops = []string{op.ID}
					note(w)
				})
			}
			wrote = append(wrote, steps...)
		}
		if len(found) == 0 {
			continue
		}
		inForce := termsInForce
		if kind == KindVoice {
			inForce = voicesInForce
		}
		stands, err := inForce(ctx, log, key, wrote)
		if err != nil {
			return nil, err
		}
		for _, w := range found {
			if w.Change != "" {
				w.InForce = stands(w)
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

// termsInForce returns what reports whether the terms in force in project key
// say the same of a held write's wording with the writes wrote made in them.
func termsInForce(ctx context.Context, log LogReader, key workspace.ProjectKey, wrote []step) (func(HeldWrite) bool, error) {
	fold, err := FoldTerms(ctx, log, key, time.Time{}, nil)
	if err != nil {
		return nil, err
	}
	now := map[string]termtypes.Concept{}
	for _, c := range fold.Concepts {
		now[c.ID] = c
	}
	with := maps.Clone(now)
	for _, s := range wrote {
		for _, c := range s.PutConcepts {
			var held *termtypes.Concept
			if at, ok := with[c.ID]; ok {
				held = &at
			}
			if with[c.ID], err = s.foldConcept(held, c); err != nil {
				return nil, err
			}
		}
		for _, id := range s.DeleteConcepts {
			delete(with, id)
		}
	}
	return func(w HeldWrite) bool {
		is, held := now[w.ID]
		then, holds := with[w.ID]
		if !held || !holds {
			return held == holds
		}
		change, err := conceptKind.changeOf(&is, then)
		if err != nil {
			return false
		}
		for _, f := range change.Fields {
			if f.Field != string(venue.ConceptTerms) {
				return false
			}
		}
		return !slices.ContainsFunc(changedWordings(&change), func(c HeldWrite) bool { return c.Name == w.Name })
	}, nil
}

// voicesInForce is termsInForce for the voices.
func voicesInForce(ctx context.Context, log LogReader, key workspace.ProjectKey, wrote []step) (func(HeldWrite) bool, error) {
	fold, err := FoldVoice(ctx, log, key, time.Time{})
	if err != nil {
		return nil, err
	}
	with := maps.Clone(fold.Profiles)
	for _, s := range wrote {
		for _, p := range s.profiles() {
			next, err := s.foldVoice(with[p.ID], *p)
			if err != nil {
				return nil, err
			}
			with[p.ID] = &next
		}
		for _, id := range s.DeleteProfiles {
			delete(with, id)
		}
	}
	return func(w HeldWrite) bool {
		is, then := fold.Profiles[w.ID], with[w.ID]
		if is == nil || then == nil {
			return is == then
		}
		return sameProfile(is, then)
	}, nil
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
