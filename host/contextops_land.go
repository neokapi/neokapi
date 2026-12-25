package host

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
)

// land writes an established rule where the subsystems that read context
// already look.
//
// A project-scoped rule goes through the same appliers `kapi apply` uses: into
// the project's terms store or the project's content memory. A term rule with
// several forms to avoid lands each form, and a form that differs from the
// form to use only in case stays out of the store, which folds case. Every
// reader downstream, from a check to the governing fingerprint, sees it
// without being taught anything new. The log is the history, and the store is
// where the rule lives.
//
// A rule widened to the workspace has no project to live in, so it goes into
// the workspace's rule store instead, and the project copy is taken back out:
// one rule, one home.
func (s *contextOpsSession) land(ctx context.Context, r contextop.Record) (string, error) {
	return s.landAt(ctx, r, false)
}

// landWidened writes a rule a person just widened. Its concept was scoped to
// the narrower point the rule held at, so the concept moves with it.
func (s *contextOpsSession) landWidened(ctx context.Context, r contextop.Record) (string, error) {
	return s.landAt(ctx, r, true)
}

// landAt writes an established rule, moving the concept it joins to the
// rule's scope when rescope is set.
func (s *contextOpsSession) landAt(ctx context.Context, r contextop.Record, rescope bool) (string, error) {
	ctx = carryingOut(ctx, r.ID, true)
	s.changed = true
	if r.Scope.Level == contextop.LevelWorkspace {
		if _, err := s.retractFromProject(ctx, r); err != nil {
			return "", err
		}
		w, err := s.writer(ctx, r)
		if err != nil {
			return "", err
		}
		if err := contextop.Widen(ctx, w.Rules(), r); err != nil {
			return "", err
		}
		return "the whole workspace", nil
	}
	w, err := s.projector(ctx)
	if err != nil {
		return "", err
	}
	landed := ""
	for _, entry := range s.assetEntries(r) {
		entry.Rescope = rescope
		res := s.app.applyAssetEntryTo(ctx, w, entry)
		if res.Status == "error" {
			return "", fmt.Errorf("keep %s: %s", contextop.ShortID(r.ID), res.Detail)
		}
		if res.Detail != "" && res.Status == "applied" {
			landed = res.Detail
		}
	}
	if landed == "" {
		switch r.Subject.Kind {
		case optypes.SubjectMemory:
			landed = landedMemory
		case optypes.SubjectNote:
			landed = landedNote
		default:
			landed = landedTerms
		}
	}
	return landed, nil
}

// settled returns an operation as the log now folds it, after settling what
// recording it changed: a correction that contests an established rule takes
// the rule out of force, and setting that correction aside puts it back.
func (s *contextOpsSession) settled(ctx context.Context, written contextop.Record, before []contextop.Record) (ContextOperation, error) {
	moved, err := s.reconcile(ctx, before)
	if err != nil {
		return ContextOperation{}, err
	}
	out := ContextOperation{Record: written, Landed: strings.Join(moved, "; ")}
	if now, gerr := s.ledger.Get(ctx, written.ID); gerr == nil {
		out.Status, out.ContestedBy, out.Established = now.Status, now.ContestedBy, now.Established
	}
	return out, nil
}

// reconcile brings the stores in line with the rules whose standing moved
// since before was read. An established rule a correction now contests is
// taken out of the store it was written to, so it is reported instead of failing
// a check; a contested rule that is established again is written back.
func (s *contextOpsSession) reconcile(ctx context.Context, before []contextop.Record) ([]string, error) {
	after, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return nil, err
	}
	was := make(map[string]contextop.Record, len(before))
	for _, r := range before {
		was[r.ID] = r
	}
	var moved []string
	for _, r := range after {
		prior, held := was[r.ID]
		if !held || !r.Established || !prior.Established {
			continue
		}
		binding := r.Status == optypes.StatusEstablished
		wasBinding := prior.Status == optypes.StatusEstablished
		switch {
		case wasBinding && !binding:
			r.Status = optypes.StatusEstablished
			where, rerr := s.retract(ctx, r)
			if rerr != nil {
				return nil, rerr
			}
			if where != "" {
				moved = append(moved, fmt.Sprintf("#%s is contested and taken out of %s", contextop.ShortID(r.ID), where))
			}
		case !wasBinding && binding:
			where, lerr := s.land(ctx, r)
			if lerr != nil {
				return nil, lerr
			}
			moved = append(moved, fmt.Sprintf("#%s is established again in %s", contextop.ShortID(r.ID), where))
		}
	}
	settled, err := s.settle(ctx)
	if err != nil {
		return nil, err
	}
	return append(moved, settled...), nil
}

// settle records an establishment for every suggestion the log now supports
// establishing, and lands each rule where a keep would. It names what it
// established, for the line a surface prints.
func (s *contextOpsSession) settle(ctx context.Context) ([]string, error) {
	established, err := s.ledger.Settle(ctx, contextop.Filter{Project: s.key})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range established {
		if r.Status != optypes.StatusEstablished {
			continue
		}
		where, lerr := s.land(ctx, r)
		if lerr != nil {
			return nil, lerr
		}
		out = append(out, fmt.Sprintf("#%s is established on its evidence in %s", contextop.ShortID(r.ID), where))
	}
	return out, nil
}

// projector is the one writer of the project's stores: the checkout's, or,
// for a project with no checkout on this machine, the one bound to its
// context store in the workspace.
func (s *contextOpsSession) projector(ctx context.Context) (*projector.Projector, error) {
	if s.checkedOut() {
		return s.app.Projector(ctx, s.root)
	}
	return s.app.ProjectorFor(ctx, s.key)
}

// writer is the project's projector, stamping what it writes with the
// operation that caused it.
func (s *contextOpsSession) writer(ctx context.Context, r contextop.Record) (*projector.Projector, error) {
	w, err := s.projector(ctx)
	if err != nil {
		return nil, err
	}
	return w.With(projector.Origin{By: string(r.Kind), Cause: r.ID}), nil
}

// retract takes a rule back out of wherever keeping put it. A suggestion
// nobody kept put nothing anywhere, so retracting it is a no-op: the rule
// stops being reported the moment the log says so.
func (s *contextOpsSession) retract(ctx context.Context, r contextop.Record) (string, error) {
	if r.Status != optypes.StatusEstablished {
		return "", nil
	}
	ctx = carryingOut(ctx, r.ID, false)
	s.changed = true
	w, err := s.writer(ctx, r)
	if err != nil {
		return "", err
	}
	if err := contextop.Narrow(ctx, w.Rules(), r.Project, r.ID); err != nil {
		return "", err
	}
	if r.Scope.Level == contextop.LevelWorkspace {
		return "the whole workspace", nil
	}
	return s.retractFromProject(ctx, r)
}

// retractFromProject removes a rule from the store a keep wrote it to.
func (s *contextOpsSession) retractFromProject(ctx context.Context, r contextop.Record) (string, error) {
	switch {
	case r.Subject.Kind == optypes.SubjectTerm && r.Subject.Term != nil:
		where := ""
		for _, form := range landedForms(*r.Subject.Term) {
			out, err := s.retractTerm(ctx, form, r.Subject)
			if err != nil {
				return "", err
			}
			if out != "" {
				where = out
			}
		}
		return where, nil
	case r.Subject.Kind == optypes.SubjectMemory && r.Subject.Memory != nil:
		return s.retractMemoryPair(ctx, *r.Subject.Memory)
	}
	return "", nil
}

// assetEntries renders an established rule as the change-set entries `kapi
// apply` takes, so keeping and applying reach the store by one path: one entry
// per form a term rule avoids, or the word to write when the rule avoids
// nothing.
func (s *contextOpsSession) assetEntries(r contextop.Record) []changeEntry {
	// A rule holds at the point its evidence was seen: a profile's point when
	// a profile governed there, at the coordinates of the file it was seen in.
	// Widening past it is a person's act.
	profile, coordinates := landingScope(r)
	switch {
	case r.Subject.Kind == optypes.SubjectTerm && r.Subject.Term != nil:
		rule := *r.Subject.Term
		status, replacement := r.Subject.TermStatus(), rule.Replacement
		if len(rule.AllForms()) == 0 {
			replacement = ""
		}
		forms := landedForms(rule)
		out := make([]changeEntry, 0, len(forms))
		for _, form := range forms {
			out = append(out, changeEntry{
				Kind:        kindTerm,
				Op:          "upsert",
				Term:        form,
				Replacement: replacement,
				Locale:      s.termLocale(r.Subject),
				Status:      string(status),
				Advisory:    rule.Advisory && status != model.TermDeprecated,
				Competitor:  rule.Competitor,
				Profile:     profile,
				AllProfiles: r.Scope.AllProfiles,
				Coordinates: coordinates,
				Validity:    scopeValidity(r.Scope),
			})
		}
		return out
	case r.Subject.Kind == optypes.SubjectMemory && r.Subject.Memory != nil:
		pair := *r.Subject.Memory
		return []changeEntry{{
			Kind:         kindMemory,
			Op:           "add",
			Source:       pair.Source,
			Target:       pair.Target,
			SourceLocale: pair.SourceLocale,
			TargetLocale: pair.TargetLocale,
		}}
	}
	return nil
}

// landingScope is the profile and the coordinates an established rule's
// concept is scoped to in the project's terms store.
//
// A rule kept where it was seen holds at that profile and those coordinates.
// Widening past an axis drops it from the coordinates, and widening past the
// product axis, which is the profile's own, drops the profile too. A rule a
// person widened to the project or the workspace holds across the project.
func landingScope(r contextop.Record) (string, map[string]string) {
	if r.Scope.Level == contextop.LevelWorkspace || r.Scope.AllProfiles {
		return "", nil
	}
	profile := r.Basis.Profile
	if _, ok := r.Scope.Coordinates[project.ProductAxis]; !ok {
		profile = ""
	}
	return profile, r.Scope.Coordinates
}

// scopeValidity is a rule's lifetime window as the terms store holds it, nil
// for a rule that bounds none.
func scopeValidity(s contextop.Scope) *graph.Validity {
	if !s.Windowed() {
		return nil
	}
	return &graph.Validity{ValidFrom: s.ValidFrom, ValidTo: s.ValidTo}
}

// landedForms lists the words a kept term rule writes to the terms store: the
// forms it avoids that the store can hold (contextop.SplitForms), or the word
// to write when it avoids none. A form that differs from the form to use only
// in case stays in the rule and out of the store, and the check enforces it
// from the operation log.
func landedForms(rule coreprofile.TermRule) []string {
	if len(rule.AllForms()) == 0 {
		return []string{rule.Replacement}
	}
	stored, _ := contextop.SplitForms(rule)
	return stored
}

// termLocale is the language a term subject's words are in: the one its entry
// names, else the one the project is written in.
func (s *contextOpsSession) termLocale(subject optypes.Subject) string {
	return cmp.Or(string(subject.Language()), s.sourceLocale())
}

// sourceLocale is the language an established term is recorded in: the project's
// own, which is the language its source content is written in.
func (s *contextOpsSession) sourceLocale() string {
	if s.proj != nil {
		return ResolveSourceLocale(s.app.SourceLang, s.proj.Defaults.SourceLanguage)
	}
	return s.app.SourceLocale()
}

// retractTerm removes a term rule's word from the project's terms store. A
// rule that names no language is looked for in the project's language, and then
// in the one kapi reads a project in that declares none: a rule kept before the
// project's language was used stands there.
//
// The term goes and the concept stands, because a term kept into a concept
// that already existed must leave that concept's other terms where they are. A
// concept the term was alone in goes with it.
func (s *contextOpsSession) retractTerm(ctx context.Context, term string, subject optypes.Subject) (string, error) {
	w, err := s.projector(ctx)
	if err != nil {
		return "", err
	}
	store := w.With(projector.Origin{By: "retract"}).Terms()
	if store == nil {
		return "", nil
	}
	concepts, err := store.Concepts(ctx)
	if err != nil {
		return "", fmt.Errorf("read the project's terms: %w", err)
	}
	locale := model.NormalizeLocale(model.LocaleID(s.termLocale(subject)))
	ci := indexOfTerm(concepts, term, locale)
	if ci < 0 && subject.Language() == "" {
		locale = model.NormalizeLocale(model.LocaleID(s.app.SourceLocale()))
		ci = indexOfTerm(concepts, term, locale)
	}
	if ci < 0 {
		return "", nil
	}
	concept := concepts[ci]
	ti := termIndex(&concept, term, locale)
	concept.Terms = append(concept.Terms[:ti], concept.Terms[ti+1:]...)
	if len(concept.Terms) == 0 {
		// A concept the store never held is what a retraction of a rule someone
		// removed by hand meets.
		if err := store.DeleteConcept(ctx, concept.ID); err != nil && !strings.Contains(err.Error(), "concept not found") {
			return "", fmt.Errorf("retract term %q: %w", term, err)
		}
		return landedTerms, nil
	}
	if err := store.AddConcept(ctx, concept); err != nil {
		return "", fmt.Errorf("retract term %q: %w", term, err)
	}
	return landedTerms, nil
}

// retractMemoryPair removes a pair from the project's content memory.
func (s *contextOpsSession) retractMemoryPair(ctx context.Context, pair optypes.MemoryPair) (string, error) {
	w, err := s.projector(ctx)
	if err != nil {
		return "", err
	}
	store := w.With(projector.Origin{By: "retract"}).Memory()
	if store == nil {
		return "", nil
	}
	srcLocale := model.NormalizeLocale(model.LocaleID(pair.SourceLocale))
	if srcLocale == "" {
		srcLocale = model.NormalizeLocale(model.LocaleID(s.sourceLocale()))
	}
	id := memoryEntryID(pair.Source, srcLocale, model.LocaleID(pair.TargetLocale))
	if _, held, err := store.GetEntry(ctx, id); err != nil {
		return "", fmt.Errorf("read the project's content memory: %w", err)
	} else if !held {
		return "", nil
	}
	if err := store.Delete(ctx, id); err != nil {
		return "", fmt.Errorf("retract content-memory pair: %w", err)
	}
	return landedMemory, nil
}
