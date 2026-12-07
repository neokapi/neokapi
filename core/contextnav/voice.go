package contextnav

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
)

// A voice's page: the points it governs, its rules, the findings in the files
// it governs, the revisions the log recorded for it, and the open suggestions
// seen in its content.

// The kinds of item a voice's page lists that are not nodes to step to.
const (
	// KindRule is one rule of a voice profile.
	KindRule Kind = "rule"
	// KindOperation is one context operation.
	KindOperation Kind = "operation"
)

// VoiceReader reads a voice profile by id, and lists the profiles to find one
// by name.
type VoiceReader interface {
	GetProfile(ctx context.Context, id string) (*profile.VoiceProfile, error)
	ListProfiles(ctx context.Context, scope string) ([]*profile.VoiceProfile, error)
}

// findVoice reads the profile a binding names, by id or by name. A starter
// pack and a name the store does not hold answer nil.
func findVoice(ctx context.Context, r VoiceReader, name string) (*profile.VoiceProfile, error) {
	if strings.HasPrefix(name, "pack:") {
		return nil, nil
	}
	if p, err := r.GetProfile(ctx, name); err == nil && p != nil {
		return p, nil
	}
	all, err := r.ListProfiles(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, p := range all {
		if p != nil && (p.Name == name || profile.Slug(p.Name) == name) {
			return p, nil
		}
	}
	return nil, nil
}

func (n *nav) voice(ctx context.Context, name string, ans *NeighboursAnswer) error {
	ans.Subject = Item{Ref: Ref{Kind: KindVoice, ID: name}}
	n.voicePoints(name, ans)

	var vp *profile.VoiceProfile
	if n.src.Voices != nil {
		var err error
		if vp, err = findVoice(ctx, n.src.Voices, name); err != nil {
			return fmt.Errorf("contextnav: read voice %s: %w", name, err)
		}
	}
	if vp != nil && vp.Name != "" && vp.Name != name {
		ans.Subject.Ref.Label = vp.Name
	}
	if ok, off := n.wants("rules"); ok {
		shelf := Shelf{Relation: "rules", Kind: KindRule, Items: []Item{}}
		switch {
		case n.src.Voices == nil:
			shelf.Note = capitalize(n.src.venue()) + " does not read its voice profiles here."
		case vp == nil:
			shelf.Note = "The voice store holds no profile of this name; a starter pack's rules are read where it is bound."
		default:
			all := voiceRules(vp)
			shelf.Total, shelf.Offset, shelf.Items = len(all), off, page(all, off, n.limit)
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}

	// The files the voice governs, resolved per file as the voices lens
	// resolves them.
	governed := map[string]bool{}
	if cat := n.src.catalog(); cat != nil {
		rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
		if err != nil {
			return err
		}
		for _, r := range rows {
			if n.src.fileVoice(r.Collection, r.Document) == name {
				governed[r.Document] = true
				ans.Subject.Weight += r.Blocks
			}
		}
	}

	if ok, off := n.wants("findings"); ok {
		shelf := Shelf{Relation: "findings", Kind: KindDocument, Items: []Item{}}
		if n.src.FileChecks == nil {
			shelf.Note = capitalize(n.src.venue()) + " does not record a check per file."
		} else {
			checks, err := n.src.FileChecks.FileChecks(ctx)
			if err != nil {
				return fmt.Errorf("contextnav: read the check tallies: %w", err)
			}
			all := []Item{}
			for _, c := range checks {
				if !governed[c.Document] || c.Findings == 0 {
					continue
				}
				it := Item{Ref: Ref{Kind: KindDocument, ID: c.Document}, Document: c.Document, Collection: c.Collection, Weight: c.Findings}
				for _, r := range c.Rules {
					if r.Fails {
						it.Status = "fails"
						break
					}
				}
				all = append(all, it)
			}
			sortItems(all)
			shelf.Total, shelf.Offset, shelf.Items = len(all), off, page(all, off, n.limit)
			shelf.Note = "As the last check of each file found them."
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}

	wantRevisions, revOff := n.wants("revisions")
	wantSuggestions, sugOff := n.wants("suggestions")
	if !wantRevisions && !wantSuggestions {
		return nil
	}
	records, why, err := lensRecords(ctx, n.src)
	if err != nil {
		return err
	}
	ids := map[string]bool{name: true}
	if vp != nil {
		ids[vp.ID] = true
	}
	if wantRevisions {
		shelf := Shelf{Relation: "revisions", Kind: KindOperation, Items: []Item{}, Note: why}
		all := []Item{}
		for _, r := range records {
			if r.Voice == nil || !ids[r.Voice.Profile] {
				continue
			}
			all = append(all, operationItem(r, voiceChanges(r.Voice)))
		}
		shelf.Total, shelf.Offset, shelf.Items = len(all), revOff, page(all, revOff, n.limit)
		if why == "" {
			shelf.Note = "The newest revisions first, from the context operations."
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	if wantSuggestions {
		shelf := Shelf{Relation: "suggestions", Kind: KindOperation, Items: []Item{}, Note: why}
		all := []Item{}
		for _, r := range records {
			if r.Status != contextop.StatusSuggested {
				continue
			}
			for _, e := range r.Evidence {
				if governed[e.Path] {
					it := operationItem(r, r.Subject.Describe())
					it.Document = e.Path
					all = append(all, it)
					break
				}
			}
		}
		shelf.Total, shelf.Offset, shelf.Items = len(all), sugOff, page(all, sugOff, n.limit)
		if why == "" {
			shelf.Note = "Open suggestions seen in the content this voice governs, the newest first."
		}
		ans.Shelves = append(ans.Shelves, shelf)
	}
	return nil
}

// operationItem describes a context operation for a list.
func operationItem(r contextop.Record, text string) Item {
	at := r.At
	label := r.Short
	if label == "" {
		label = r.ID
	}
	it := Item{
		Ref:    Ref{Kind: KindOperation, ID: r.ID, Label: label},
		Text:   snippet(text),
		Kind:   string(r.Kind),
		Status: string(r.Status),
		Actor:  lensActor(r.Actor),
	}
	if !at.IsZero() {
		it.At = &at
	}
	return it
}

// voiceChanges summarises what a voice revision changed.
func voiceChanges(v *contextop.VoiceEdit) string {
	if v == nil {
		return ""
	}
	if len(v.Changes) == 0 {
		if v.Previous == "" {
			return "created the profile"
		}
		return "rewrote the profile"
	}
	parts := make([]string, 0, len(v.Changes))
	for _, c := range v.Changes {
		parts = append(parts, c.Field)
	}
	if v.Omitted > 0 {
		parts = append(parts, fmt.Sprintf("%d more", v.Omitted))
	}
	return "changed " + strings.Join(parts, ", ")
}

// voiceRules lists a voice profile's rules: its tone and style measures, its
// pattern rules and its constraints. Status says whether a match fails a
// check or only reports.
func voiceRules(vp *profile.VoiceProfile) []Item {
	out := []Item{}
	measure := func(id, label, value string) {
		if value == "" {
			return
		}
		out = append(out, Item{Ref: Ref{Kind: KindRule, ID: id, Label: label}, Text: value, Kind: "measure", Status: "reports"})
	}
	measure("tone.formality", "Formality", vp.Tone.Formality)
	measure("tone.emotion", "Emotion", vp.Tone.Emotion)
	measure("tone.humor", "Humor", vp.Tone.Humor)
	if len(vp.Tone.Personality) > 0 {
		measure("tone.personality", "Personality", strings.Join(vp.Tone.Personality, ", "))
	}
	measure("style.sentence_length", "Sentence length", vp.Style.SentenceLength)
	measure("style.person_pov", "Point of view", vp.Style.PersonPOV)
	measure("style.contractions", "Contractions", vp.Style.Contractions)
	if vp.Style.ActiveVoice {
		measure("style.active_voice", "Active voice", "preferred")
	}
	pattern := func(kind string, i int, p profile.Pattern) {
		status := "reports"
		if p.Failing() {
			status = "fails"
		}
		label := p.Description
		if label == "" {
			label = p.Regex
		}
		out = append(out, Item{
			Ref:  Ref{Kind: KindRule, ID: fmt.Sprintf("style.%s[%d]", kind, i), Label: label},
			Text: p.Regex, Kind: kind, Status: status,
		})
	}
	for i, p := range vp.Style.ProhibitedPatterns {
		pattern("prohibited_patterns", i, p)
	}
	for i, p := range vp.Style.RequiredPatterns {
		pattern("required_patterns", i, p)
	}
	for _, c := range vp.Constraints {
		out = append(out, Item{
			Ref:  Ref{Kind: KindRule, ID: "constraints[" + c.ID + "]", Label: c.Statement},
			Text: c.Regex, Kind: "constraint",
		})
	}
	// Failing rules first, then in the order the profile lists them.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Status == "fails" && out[j].Status != "fails" })
	return out
}
