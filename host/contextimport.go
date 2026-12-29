package host

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/output"
)

// Reading a `.kapi/` layout into a project's store.
//
// `kapi store import` is the only reader of a context file in a checkout: the
// terms bundle, the content-memory bundles, the voice profiles and the
// decision record. A person runs it after kapi lists what it would read.
//
// The layout is the project's own or one the caller names; the recipe names
// none of the files. Voice profiles read into a recipe with no default voice
// bind the one read, in kapi.yaml. A profile's own voice is bound under
// `profiles.<name>.voice` when the name alone would not select it.

// ContextImportRequest names the layout to read.
type ContextImportRequest struct {
	// Dir is the `.kapi/` directory to read, or a project root holding one.
	// Empty means the project's own.
	Dir string
	// Force compiles every source, including one whose bytes have not moved
	// since the last compile.
	Force bool
	// Shown is the plan a person confirmed. When set, the import reads only
	// the sources it listed, at the bytes they had then, and refuses one
	// that changed in between.
	Shown *ContextImportPlan
}

// ContextImport reports what an import read.
type ContextImport struct {
	// Dir is the layout that was read, as the caller named it.
	Dir string `json:"dir"`
	// Concepts, Entries and VoiceProfiles count what the sources carried.
	Concepts      int `json:"concepts,omitempty"`
	Entries       int `json:"entries,omitempty"`
	VoiceProfiles int `json:"voice_profiles,omitempty"`
	// VoiceTerms counts the word rules the voice files carried, which the
	// import moved into the terms store: word rules are terms.
	VoiceTerms int `json:"voice_terms,omitempty"`
	// CorrectedNames counts the names to keep, in voice files the project has
	// read before, that an earlier version of kapi stored as words to avoid.
	CorrectedNames int `json:"corrected_names,omitempty"`
	// Decisions counts the rows read from a layout's decision record that the
	// project has now.
	Decisions int `json:"decisions,omitempty"`
	// DecisionsLeftOut counts the rows of that record the import left out: the
	// project decided on those texts again, or withdrew the decision.
	DecisionsLeftOut int `json:"decisions_left_out,omitempty"`
	// UnlistedForms counts the English terms of the project with regular forms
	// that they do not list, after an import that read terms.
	UnlistedForms int `json:"unlisted_forms,omitempty"`
	// Unchanged counts the sources already in the store at their current
	// bytes, which is what a second run of the same import reports.
	Unchanged int `json:"unchanged,omitempty"`
	// Unrecorded reports a project whose recipe carries neither an id nor a
	// name. Its context has nowhere to be logged, so the import read the files
	// and left no history behind.
	Unrecorded bool `json:"unrecorded,omitempty"`
	// Voice reports what the import did about the recipe's voice binding. nil
	// when the recipe already binds a voice at the default point, or the
	// layout carries none.
	Voice *ImportedVoiceBinding `json:"voice,omitempty"`
	// ProfileVoices reports the profiles whose own voice the import bound in
	// the recipe, because the profile's name alone would not select it.
	ProfileVoices []ImportedProfileVoice `json:"profile_voices,omitempty"`
}

// changed reports whether the import changed the project's context or its
// recipe: it read a source, or bound a voice.
func (r ContextImport) changed() bool {
	return r.Concepts+r.Entries+r.VoiceProfiles+r.VoiceTerms+r.CorrectedNames+r.Decisions > 0 ||
		(r.Voice != nil && r.Voice.Bound != nil) || len(r.ProfileVoices) > 0
}

// ImportedProfileVoice is one `profiles.<name>.voice` binding an import wrote.
type ImportedProfileVoice struct {
	// Recipe is the recipe file the binding is written in, as a reader names it.
	Recipe string `json:"recipe"`
	// Profile is the recipe profile the voice was bound for.
	Profile string `json:"profile"`
	// Bound is the stored voice profile the binding names.
	Bound VoiceProfileRef `json:"bound"`
}

// ImportedVoiceBinding is the voice binding an import settled, or the choice
// it left to the person.
type ImportedVoiceBinding struct {
	// Recipe is the recipe file the binding is written in, as a reader names it.
	Recipe string `json:"recipe"`
	// Bound is the profile the import bound under `defaults.voice`, empty when
	// it bound none.
	Bound *VoiceProfileRef `json:"bound,omitempty"`
	// Candidates are the profiles the layout carries when there is more than
	// one to choose from and the import bound none of them.
	Candidates []VoiceProfileRef `json:"candidates,omitempty"`
	// FileBinding is the path a recipe's `defaults.voice` names in a form that
	// names a file, which the import leaves for the person to replace.
	FileBinding string `json:"file_binding,omitempty"`
}

// VoiceProfileRef names a voice profile in the project's store.
type VoiceProfileRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// label renders the profile as a person reads it: its name, else its id.
func (r VoiceProfileRef) label() string {
	if r.Name != "" {
		return r.Name
	}
	return r.ID
}

// Read reports whether the import put anything into the store.
func (r ContextImport) Read() bool {
	return r.Concepts > 0 || r.Entries > 0 || r.VoiceProfiles > 0 || r.Decisions > 0 || r.DecisionsLeftOut > 0
}

// FormatText renders the import for a reader.
func (r ContextImport) FormatText(w io.Writer) error {
	if !r.Read() {
		var err error
		if r.Unchanged > 0 {
			_, err = fmt.Fprintf(w, "Nothing to read: %s already in the store at these bytes.\n",
				pluralUnit(r.Unchanged, "source", "sources"))
		} else {
			_, err = fmt.Fprintf(w, "Nothing to read: %s contains no context.\n", r.Dir)
		}
		if err != nil {
			return err
		}
		if err := r.formatCorrectedNames(w); err != nil {
			return err
		}
		return r.formatProfileVoices(w)
	}
	if _, err := fmt.Fprintf(w, "Read %s into the project store:\n", r.Dir); err != nil {
		return err
	}
	for _, line := range []struct {
		n    int
		one  string
		many string
	}{
		{r.Concepts, "concept", "concepts"},
		{r.Entries, "content-memory entry", "content-memory entries"},
		{r.VoiceProfiles, "voice profile", "voice profiles"},
		{r.VoiceTerms, "word rule from the voice files, moved into terms", "word rules from the voice files, moved into terms"},
		{r.Decisions, "recorded decision", "recorded decisions"},
	} {
		if line.n == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "  %s\n", pluralUnit(line.n, line.one, line.many)); err != nil {
			return err
		}
	}
	if r.Unchanged > 0 {
		if _, err := fmt.Fprintf(w, "  %s already at these bytes\n",
			pluralUnit(r.Unchanged, "source", "sources")); err != nil {
			return err
		}
	}
	if err := r.formatCorrectedNames(w); err != nil {
		return err
	}
	if r.DecisionsLeftOut > 0 {
		if _, err := fmt.Fprintf(w, "  %s left out, because this project has decided again since or withdrawn the decision\n",
			pluralUnit(r.DecisionsLeftOut, "older decision", "older decisions")); err != nil {
			return err
		}
	}
	if r.Unrecorded {
		if _, err := fmt.Fprintf(w, "Give kapi.yaml a `name:` for this to appear in `kapi context log`.\n"); err != nil {
			return err
		}
	}
	if err := r.Voice.formatText(w); err != nil {
		return err
	}
	if err := r.formatProfileVoices(w); err != nil {
		return err
	}
	if line := output.UnlistedFormsLine(r.UnlistedForms); line != "" {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

// formatCorrectedNames renders the names the import corrected.
func (r ContextImport) formatCorrectedNames(w io.Writer) error {
	if r.CorrectedNames == 0 {
		return nil
	}
	_, err := fmt.Fprintf(w, "  %s with do_not_translate corrected: an earlier version of kapi stored them as words to avoid\n",
		pluralUnit(r.CorrectedNames, "name", "names"))
	return err
}

// formatProfileVoices renders the profile voice bindings the import wrote.
func (r ContextImport) formatProfileVoices(w io.Writer) error {
	for _, pv := range r.ProfileVoices {
		if _, err := fmt.Fprintf(w, "Bound voice %s for profile %s in %s (profiles.%s.voice.profile: %s).\n",
			pv.Bound.label(), pv.Profile, pv.Recipe, pv.Profile, pv.Bound.ID); err != nil {
			return err
		}
	}
	return nil
}

// formatText renders what the import did about the voice binding.
func (v *ImportedVoiceBinding) formatText(w io.Writer) error {
	switch {
	case v == nil:
		return nil
	case v.Bound != nil:
		_, err := fmt.Fprintf(w, "Bound voice %s in %s (defaults.voice.profile: %s).\n",
			v.Bound.label(), v.Recipe, v.Bound.ID)
		return err
	case v.FileBinding != "":
		_, err := fmt.Fprintf(w, "%s binds defaults.voice to the file %s, and kapi.yaml binds a voice by name. "+
			"Replace that binding with the profile's id from `kapi voice profiles`:\n  voice:\n    profile: <id>\n",
			v.Recipe, v.FileBinding)
		return err
	case len(v.Candidates) > 0:
		names := make([]string, len(v.Candidates))
		for i, c := range v.Candidates {
			names[i] = c.ID
			if c.Name != "" && c.Name != c.ID {
				names[i] += " (" + c.Name + ")"
			}
		}
		_, err := fmt.Fprintf(w, "%s binds no voice, and this import read %d: %s. "+
			"Bind the one that governs by adding it under defaults: in %s:\n  voice:\n    profile: %s\n",
			v.Recipe, len(v.Candidates), strings.Join(names, ", "), v.Recipe, v.Candidates[0].ID)
		return err
	}
	return nil
}

// pluralUnit renders a count with the right noun.
func pluralUnit(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// ImportProjectContext reads a `.kapi/` layout into the project's store, and
// records in the project's context history what it read.
//
// Running it twice changes nothing: every importer upserts by the identity the
// file carries, so the second pass finds the store already holding what the
// file says. Identities are preserved throughout: a concept keeps its id, an
// entry keeps its id and its origins, a voice profile keeps the id it is stored
// under, and a decision keeps the unit it is about. A source whose bytes have
// not moved since this checkout last read it is skipped outright, and so is a
// file holding the bytes the project's store last took in from that path
// through another checkout. `--force` reads it again.
//
// projectPath is the recipe or the project root; both resolve the way `-p`
// does.
func (a *App) ImportProjectContext(ctx context.Context, projectPath string, req ContextImportRequest) (_ ContextImport, err error) {
	var res ContextImport

	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return res, err
	}
	// The recipe is not loaded: an import reads files the recipe never names,
	// and a recipe that fails to load for a binding it carries is exactly the
	// one whose context a person is bringing in to fix it.
	from, _, err := resolveContextLayout(layout, req.Dir)
	if err != nil {
		return res, err
	}
	res.Dir = reportedPath(layout.Root, from.StateDir)
	// What was read in is what the rules files state from now on. An import
	// that read nothing leaves them as they are.
	defer func() {
		if err == nil && res.changed() {
			a.refreshRulesFilesQuietly(ctx, layout.RecipePath)
			a.refreshContextGraphQuietly(ctx, layout)
		}
	}()
	// Word rules a voice file carries land in terms in the project's source
	// language, which the recipe declares.
	defer a.scopeSourceLang()()
	a.ResolveSourceLang(recipeSourceLanguage(layout.RecipePath))

	db, err := a.ProjectDB(ctx, layout.Root)
	if err != nil {
		return res, err
	}

	writer, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return res, err
	}

	sources, err := committedContextSources(from)
	if err != nil {
		return res, err
	}

	scribe, err := a.importScribe(ctx, layout.RecipePath)
	if err != nil {
		return res, err
	}
	res.Unrecorded = !scribe.records()
	checkout := normalizedCheckout(layout.Root)
	identity, _ := recipeIdentity(layout.RecipePath)
	projectKey := workspace.ProjectKey(identity)
	stamps, err := a.loadImportStamps(ctx, projectKey, checkout)
	if err != nil {
		return res, err
	}
	last, err := a.lastProjectImports(ctx, layout.Root, projectKey)
	if err != nil {
		return res, err
	}
	stamped := false
	attributed, err := scribe.attributed(ctx, projectKey)
	if err != nil {
		return res, err
	}

	for _, src := range sources {
		if !storeHolds(db, src.kind) {
			// A store with no subsystem of this kind bound has nothing to read
			// into.
			res.Unchanged++
			continue
		}
		digest, derr := fileDigest(from.Root, src.path)
		if derr != nil {
			return res, derr
		}
		key := importStampKey(projectKey, checkout, src.rel)
		if !req.Force && (stamps[key] == digest || last[src.rel] == digest) {
			// What these bytes put is in the store already. A file read
			// before imports carried their authorship gets it now, once.
			if err := scribe.attribute(ctx, from.Root, src, digest, attributed); err != nil {
				return res, err
			}
			if src.kind == sourceKindVoice {
				n, err := a.correctKeptNames(ctx, writer, from.Root, src)
				if err != nil {
					return res, err
				}
				res.CorrectedNames += n
			}
		}
		if !req.Force && stamps[key] == digest {
			res.Unchanged++
			continue
		}
		if !req.Force && last[src.rel] == digest {
			// Another checkout has read these bytes into the store. Reading
			// them again would put what the file says back over an edit made
			// in the store since, so this checkout takes the stamp and reads
			// nothing.
			res.Unchanged++
			stamps[key], stamped = digest, true
			continue
		}
		if err := req.Shown.expectShown(src.rel, digest); err != nil {
			return res, err
		}
		// The import operation's id is drawn before the file is read, so
		// the store writes that read it in name the import as their cause
		// (projector.Origin.Cause). A reader then tells which import
		// brought an item in from the log, never from timing.
		cause := scribe.drawID()
		n, rerr := a.readContextSource(ctx, db, writer, from.Root, src, cause)
		if rerr != nil {
			return res, rerr
		}
		switch src.kind {
		case sourceKindTerms:
			res.Concepts += n
		case sourceKindMemory:
			res.Entries += n
		case sourceKindVoice:
			res.VoiceProfiles++
			res.VoiceTerms += n
		}
		stamps[key], stamped = digest, true
		if err := scribe.read(ctx, from.Root, src, n, digest, cause); err != nil {
			return res, err
		}
	}
	if res.Entries > 0 {
		if tm := writer.Memory(); tm != nil {
			a.RebuildMemorySearchIndexes(ctx, tm)
		}
	}

	if res.Concepts+res.VoiceTerms > 0 {
		if store := writer.Terms(); store != nil {
			if res.UnlistedForms, err = CountUnlistedForms(ctx, store); err != nil {
				return res, err
			}
		}
	}

	voice, err := a.bindImportedVoice(ctx, db, layout, from, sources)
	if err != nil {
		return res, err
	}
	res.Voice = voice

	profileVoices, err := a.bindImportedProfileVoices(ctx, db, layout, sources)
	if err != nil {
		return res, err
	}
	res.ProfileVoices = profileVoices

	// The decision record is a directory of shards, stamped as one source by
	// a digest over every shard, the way a single file is stamped by its bytes.
	// A record at bytes this checkout has read is skipped and counted with the
	// files, so a second run of the same import reads nothing and says so.
	recordDir := from.Export().UnitStateDir()
	if committedRecordExists(from.Root, recordDir) {
		recordRel := relSlash(from.Root, recordDir)
		digest, derr := state.CommittedDigest(recordDir)
		if derr != nil {
			return res, derr
		}
		key := importStampKey(projectKey, checkout, recordRel)
		if !req.Force && stamps[key] == digest {
			res.Unchanged++
		} else {
			if err := req.Shown.expectShown(recordRel, digest); err != nil {
				return res, err
			}
			n, left, rerr := importDecisionRecord(ctx, db.Work(), recordDir)
			if rerr != nil {
				return res, rerr
			}
			res.Decisions, res.DecisionsLeftOut = n, left
			// Reading the record writes the project's own record out again,
			// so the stamp is taken after the read: the bytes on disk now are
			// the bytes the next run finds.
			if digest, derr = state.CommittedDigest(recordDir); derr != nil {
				return res, derr
			}
			stamps[key], stamped = digest, true
			if n > 0 {
				if err := scribe.readRecord(ctx, recordRel, n, digest); err != nil {
					return res, err
				}
			}
		}
	}
	if stamped {
		if err := a.saveImportStamps(ctx, stamps); err != nil {
			return res, err
		}
	}
	return res, nil
}

// committedRecordExists reports whether dir holds at least one decision shard.
// A project with no record has nothing to stamp, and is not counted as a
// source already read. dir is listed through root, so a record directory that
// is a link out of the layout holds nothing.
func committedRecordExists(root, dir string) bool {
	entries, err := readDirIn(root, dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), state.CommittedExt) {
			return true
		}
	}
	return false
}

// bindImportedVoice binds the voice an import brought when the recipe binds none
// at the default point, and reports what it did.
//
// The profile it binds is the layout's own: the `voice.yaml` at the top of the
// layout, which is the project's by convention. A layout with none there and
// exactly one voice profile anywhere binds that one. With several and none at
// the top, nothing is bound and the candidates are reported, because which of
// them governs the whole project is the person's decision.
//
// A recipe that already binds a voice at the default point is left alone,
// including one whose binding names a file: that binding is reported for the
// person to replace.
func (a *App) bindImportedVoice(ctx context.Context, db *projectdb.DB, layout, from project.Layout, sources []contextSource) (*ImportedVoiceBinding, error) {
	var voices []contextSource
	for _, src := range sources {
		if src.kind == sourceKindVoice {
			voices = append(voices, src)
		}
	}
	store := db.Voice()
	if len(voices) == 0 || store == nil {
		return nil, nil
	}
	recipeName := reportedPath(layout.Root, layout.RecipePath)
	declared, err := project.DeclaredDefaultVoice(layout.RecipePath)
	if err != nil {
		return nil, err
	}
	if declared != nil {
		if file := declared.NamedFile(); file != "" {
			return &ImportedVoiceBinding{Recipe: recipeName, FileBinding: file}, nil
		}
		return nil, nil
	}

	bindings := loadVoiceBindings(ctx, db)
	ref := func(src contextSource) (VoiceProfileRef, bool) {
		id := bindings[src.rel]
		if id == "" {
			return VoiceProfileRef{}, false
		}
		r := VoiceProfileRef{ID: id}
		if p, gerr := store.GetProfile(ctx, id); gerr == nil {
			r.Name = p.Name
		}
		return r, true
	}

	top := filepath.Join(from.StateDir, VoiceConventionalName)
	var candidates []VoiceProfileRef
	seen := map[string]bool{}
	var chosen *VoiceProfileRef
	for _, src := range voices {
		r, ok := ref(src)
		if !ok || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		candidates = append(candidates, r)
		if src.path == top {
			chosen = &r
		}
	}
	if chosen == nil && len(candidates) == 1 {
		chosen = &candidates[0]
	}
	if chosen == nil {
		if len(candidates) == 0 {
			return nil, nil
		}
		return &ImportedVoiceBinding{Recipe: recipeName, Candidates: candidates}, nil
	}
	if err := project.BindVoice(ctx, layout.RecipePath, "", chosen.ID); err != nil {
		return nil, fmt.Errorf("bind voice %s in %s: %w", chosen.ID, recipeName, err)
	}
	return &ImportedVoiceBinding{Recipe: recipeName, Bound: chosen}, nil
}

// bindImportedProfileVoices binds, under `profiles.<name>.voice`, each voice an
// import read from `.kapi/profiles/<name>/voice.yaml` that the profile's name
// alone would not select, and reports what it bound.
//
// A profile that binds no voice is governed by the stored profile named after
// it (profileVoiceByName). A file whose profile is stored under another id (a
// declared `id:`, or a slug of its `name:`) is selected only by a binding, and
// the recipe is where a binding travels to every other checkout.
//
// A profile the recipe does not declare, or one that binds a voice of its own,
// is left alone, and so is a recipe that does not load: the default binding
// reports what is wrong with it.
func (a *App) bindImportedProfileVoices(ctx context.Context, db *projectdb.DB, layout project.Layout, sources []contextSource) ([]ImportedProfileVoice, error) {
	store := projector.VoiceView(db)
	if store == nil {
		return nil, nil
	}
	proj, err := project.LoadWithOptions(layout.RecipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, nil
	}
	recipeName := reportedPath(layout.Root, layout.RecipePath)
	bindings := loadVoiceBindings(ctx, db)
	var out []ImportedProfileVoice
	for _, src := range sources {
		if src.kind != sourceKindVoice || src.profile == "" {
			continue
		}
		pr, declared := proj.Profiles[src.profile]
		if !declared || pr.Voice != nil {
			continue
		}
		id := bindings[src.rel]
		if id == "" {
			continue
		}
		if p, gerr := lookupProfileIn(ctx, store, src.profile); gerr == nil && p.ID == id {
			continue
		}
		if err := project.BindVoice(ctx, layout.RecipePath, src.profile, id); err != nil {
			return out, fmt.Errorf("bind voice %s for profile %s in %s: %w", id, src.profile, recipeName, err)
		}
		ref := VoiceProfileRef{ID: id}
		if p, gerr := store.GetProfile(ctx, id); gerr == nil {
			ref.Name = p.Name
		}
		out = append(out, ImportedProfileVoice{Recipe: recipeName, Profile: src.profile, Bound: ref})
	}
	return out, nil
}

// resolveContextLayout turns the directory a caller named into the layout to
// read, and reports whether it is the project's own.
//
// The name may be the `.kapi/` directory itself or the project root holding
// one, because both are what a person has in hand: the path they would `ls`,
// and the path git gave them.
func resolveContextLayout(own project.Layout, dir string) (project.Layout, bool, error) {
	if dir == "" {
		return own, true, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return project.Layout{}, false, fmt.Errorf("resolve %s: %w", dir, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return project.Layout{}, false, fmt.Errorf("read %s: %w", dir, err)
	}
	if !info.IsDir() {
		return project.Layout{}, false, fmt.Errorf("%s is not a directory: a context import reads a %s layout", dir, project.StateDirName)
	}
	if nested := filepath.Join(abs, project.StateDirName); filepath.Base(abs) != project.StateDirName {
		if ni, nerr := os.Stat(nested); nerr == nil && ni.IsDir() {
			abs = nested
		}
	}
	layout := project.Layout{Root: filepath.Dir(abs), StateDir: abs}
	layout.RecipePath = filepath.Join(layout.Root, project.RecipeFileName)
	return layout, abs == own.StateDir, nil
}

// reportedPath renders a path the way a reader recognises it: relative to the
// project when it sits inside, absolute otherwise. A home directory never
// reaches a report of the project's own layout this way.
func reportedPath(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || filepath.IsAbs(rel) ||
		(len(rel) > 2 && rel[:3] == ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// importDecisionRecord reads a directory of committed decision shards into a
// project's ledger and writes the project's own record out again. It returns
// how many of the decisions the project has now, and how many it left out because
// a later one or a withdrawal has taken their place. A line that decides nothing
// is in neither count.
//
// Recording is addressed by content, so a row the ledger already holds costs
// nothing and a second import reads the same layout to the same store. A row
// takes the place of an earlier decision and never of a later one
// (state.WorkStore.ReadIn). The project's own shards are read first, so a record
// that moved under the handle cannot take the rows out again on the way through.
//
// A handle that has no checkout (core/state.OpenLedger, which a whole-workspace
// restore opens) reads and writes no committed record, so for it the pass is
// the ledger writes alone.
func importDecisionRecord(ctx context.Context, st *state.WorkStore, dir string) (recorded, left int, err error) {
	units, err := state.ReadCommitted(dir)
	if err != nil {
		return 0, 0, err
	}
	if len(units) == 0 {
		return 0, 0, nil
	}
	if st == nil {
		return 0, 0, projectdb.ErrNoStore
	}
	if err := st.Import(ctx); err != nil {
		return 0, 0, err
	}
	// A line an earlier release wrote for what a pass produced decides nothing.
	units = slices.DeleteFunc(units, func(u state.UnitState) bool { return !u.Decides() })
	if left, err = st.ReadIn(ctx, units); err != nil {
		return 0, 0, err
	}
	if err := st.PersistRecords(ctx); err != nil {
		return 0, 0, err
	}
	return len(units) - left, left, nil
}
