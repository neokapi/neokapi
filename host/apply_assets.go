package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// applyAssetEntry lands one asset change (a term, content memory pair, or
// recipe field).
//
// A term and a pair are CONTEXT, and land in the project's stores in the
// user's workspace: the terms store and the content memory. A recipe field is
// CONFIGURATION, and lands in `kapi.yaml` in the checkout. Nothing here writes
// a context file.
//
// Applying is idempotent: a term or pair already there with the same value is
// a "skipped" no-op, safe to re-run in a check→fix loop.
//
// No AI provider or credential is touched. Every asset kind requires a kapi
// project; without one the result is a precise error so the caller exits on the
// gate code and the fix loop can act.
func (a *App) applyAssetEntry(ctx context.Context, cmd Command, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op}
	if err := ctx.Err(); err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}

	switch e.Kind {
	case kindTerm, kindMemory:
		_, root, err := a.resolveProjectRoot(cmd)
		if err != nil {
			return errResult(res, err.Error())
		}
		w, err := a.Projector(ctx, root)
		if err != nil {
			return errResult(res, err.Error())
		}
		return a.applyAssetEntryTo(ctx, w, e)
	case kindRecipe:
		return a.applyRecipeEntry(ctx, cmd, e)
	default:
		res.Status = "error"
		res.Detail = fmt.Sprintf("unsupported asset kind %q", e.Kind)
		return res
	}
}

// applyAssetEntryTo lands a term or a content-memory entry through the
// projector given, which is how a kept rule reaches a project's stores whether
// or not a checkout of the project is on this machine. A recipe entry edits a
// file, so it has no such path.
func (a *App) applyAssetEntryTo(ctx context.Context, w *projector.Projector, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op}
	if err := ctx.Err(); err != nil {
		return errResult(res, err.Error())
	}
	switch e.Kind {
	case kindTerm:
		return a.applyTermEntryTo(ctx, w, e)
	case kindMemory:
		return a.applyMemoryEntryTo(ctx, w, e)
	default:
		return errResult(res, fmt.Sprintf("asset kind %q lands in a checkout, not in a store", e.Kind))
	}
}

// changeActor is who a change-set is applied as, and the note each operation
// it records carries.
//
// The transport stamps it, never the change-set: `kapi apply` resolves the
// person or agent the environment names (commandActor), and apply_edits is
// always the calling agent in the server's session (mcpAgentActor). An entry
// has no field that could claim a person's rights for an agent.
type changeActor struct {
	Actor optypes.Actor
	Note  string
}

// applyRecordedAssetEntry lands an asset change and records it in the project's
// context history.
//
// An asset entry states a decision about the project's vocabulary, its content
// memory or its recipe, so it belongs in the same history as every other such
// decision: `kapi context log` shows what `kapi apply` did beside what an agent
// suggested and what a person kept. The operation is recorded as an edit, which
// is established the moment it lands, because a person applied it.
//
// Every surface that applies a change set comes through here.
//
// The context policy is put first, before anything is written. Writing a rule,
// a content memory pair or a recipe field directly is a person's decision. An
// agent's or a tool's term is recorded as the edit it would be, which
// admission keeps as a suggestion a person keeps in review; its content
// memory pair or recipe field is refused here rather than after the store has
// moved, and it records an observation or a correction instead.
func (a *App) applyRecordedAssetEntry(ctx context.Context, cmd Command, who changeActor, e changeEntry) assetResult {
	ctx = contextop.WithActor(ctx, who.Actor)
	if e.Kind == kindTerm && e.Locale == "" {
		// A term that names no language is in the language the project is
		// written in.
		if recipe, err := ResolveProjectPath(cmd); err == nil && recipe != "" {
			e.Locale = ResolveSourceLocale(a.SourceLang, recipeSourceLanguage(recipe))
		}
	}
	if e.Kind == kindTerm && who.Actor.Kind != optypes.ActorPerson {
		return a.suggestTermEntry(ctx, cmd, who, e)
	}
	if refusal, refused := actorRefusal(who, e); refused {
		return refusal
	}

	subject, records := assetSubject(e)
	res := a.applyAssetEntry(ctx, cmd, e)
	if !records || res.Status != "applied" {
		return res
	}
	if err := a.recordAppliedAsset(ctx, cmd, who, subject, e.Evidence); err != nil {
		// The decision is in the store; only its history is missing. Say so on
		// the result rather than failing a write that already happened.
		res.Detail = strings.TrimSpace(res.Detail + "; not recorded in the context history: " + err.Error())
	}
	return res
}

// suggestTermEntry records an agent's or a tool's term as the edit it would
// be, which admission keeps as a suggestion: the store is left alone until a
// person keeps it in review.
func (a *App) suggestTermEntry(ctx context.Context, cmd Command, who changeActor, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op, Target: assetTarget(e)}
	if e.Replaces != "" || e.DoNotTranslate != nil {
		return errResult(res, fmt.Sprintf("term %q: replaces and do_not_translate change a whole concept, so a person applies them. "+
			"Suggest the term without them, or say what you mean in a note", e.Term))
	}
	subject, _ := assetSubject(e)
	if err := a.recordAppliedAsset(ctx, cmd, who, subject, e.Evidence); err != nil {
		return errResult(res, err.Error())
	}
	res.Status = "applied"
	res.Detail = "recorded as a suggestion; a person keeps it in review"
	return res
}

// actorRefusal is the result an asset entry gets when its actor may not make
// it, and whether the actor is refused. Writing a content memory pair or a
// recipe field directly is a person's decision under the context policy, and
// neither has a suggestion form. A term has one: an agent's or a tool's term
// is recorded as a suggestion (suggestTermEntry), never refused.
func actorRefusal(who changeActor, e changeEntry) (assetResult, bool) {
	if e.Kind == kindTerm {
		return assetResult{}, false
	}
	res := assetResult{Kind: e.Kind, Op: e.Op, Target: assetTarget(e)}
	subject, _ := assetSubject(e)
	if err := contextop.PersonDecides(contextop.Transition{
		Actor:   who.Actor,
		Kind:    contextop.KindEdit,
		Subject: subject.Kind,
	}); err != nil {
		return errResult(res, err.Error()+"; "+agentAssetRoute(e.Kind)), true
	}
	return assetResult{}, false
}

// assetSubject reads an asset entry as the context subject it decides, and
// reports whether the entry decides one. A recipe field is configuration rather
// than context, so it records no operation here.
func assetSubject(e changeEntry) (optypes.Subject, bool) {
	switch e.Kind {
	case kindTerm:
		return termSubject(e), true
	case kindMemory:
		return optypes.Subject{Kind: optypes.SubjectMemory, Memory: &optypes.MemoryPair{
			Source:       e.Source,
			Target:       e.Target,
			SourceLocale: e.SourceLocale,
			TargetLocale: e.TargetLocale,
		}}, true
	}
	return optypes.Subject{}, false
}

// termSubject reads a term entry as the rule it states: a discouraged term and
// a competitor's name are words to avoid, with what to write instead, and any
// other term is a word to write. A deprecated term reports and never fails, so
// its rule is advisory. The entry's standing and language stay beside the rule
// (optypes.TermEntry).
func termSubject(e changeEntry) optypes.Subject {
	rule := &coreprofile.TermRule{Replacement: e.Term, Competitor: e.Competitor}
	entry := optypes.TermEntry{Locale: model.NormalizeLocale(model.LocaleID(e.Locale))}
	status := cmp.Or(model.TermStatus(e.Status), model.TermPreferred)
	if status.Discouraged() || e.Competitor {
		rule.Term, rule.Replacement = e.Term, e.Replacement
		rule.Advisory = e.Advisory || status == model.TermDeprecated
	}
	if status == model.TermDeprecated || (status == model.TermAdmitted && !e.Competitor) {
		entry.Status = status
	}
	subject := optypes.Subject{Kind: optypes.SubjectTerm, Term: rule}
	if entry != (optypes.TermEntry{}) {
		subject.Entry = &entry
	}
	return subject
}

// agentAssetRoute is what an actor refused an asset entry does instead.
func agentAssetRoute(kind changeKind) string {
	if kind == kindRecipe {
		return "ask a person to change kapi.yaml"
	}
	return "record the rule as a suggestion with context_note or `kapi context note` " +
		"(with from and to for wording you changed), and a person keeps it in review"
}

// assetTarget is what an asset entry names, for the line its result prints.
func assetTarget(e changeEntry) string {
	switch e.Kind {
	case kindMemory:
		return e.Source
	case kindRecipe:
		return e.Path
	}
	return e.Term
}

// recordAppliedAsset writes the operation an applied asset entry produced: one
// edit, established from the start, because the person who applied it wrote
// the rule directly.
func (a *App) recordAppliedAsset(ctx context.Context, cmd Command, who changeActor, subject optypes.Subject, evidence []optypes.Evidence) error {
	recipePath, err := ResolveProjectPath(cmd)
	if err != nil || recipePath == "" {
		return err
	}
	s, err := a.contextOps(ctx, recipePath)
	if err != nil {
		return err
	}
	if subject.Entry != nil && subject.Entry.Locale == model.NormalizeLocale(model.LocaleID(s.sourceLocale())) {
		entry := *subject.Entry
		entry.Locale = ""
		subject.Entry = &entry
		if entry == (optypes.TermEntry{}) {
			subject.Entry = nil
		}
	}
	_, err = s.ledger.Append(ctx, s.stamp(contextop.Record{
		Actor:    who.Actor,
		Kind:     contextop.KindEdit,
		Subject:  subject,
		Evidence: evidence,
		Note:     who.Note,
	}, evidence))
	return err
}

// resolveProjectRoot resolves the .kapi project recipe and its root directory.
// Every asset kind requires a project; a missing one is a precise error.
func (a *App) resolveProjectRoot(cmd Command) (recipePath, root string, err error) {
	recipePath, err = ResolveProjectPath(cmd)
	if err != nil {
		return "", "", err
	}
	if recipePath == "" {
		return "", "", errors.New("no kapi project")
	}
	return recipePath, filepath.Dir(recipePath), nil
}

// ---------------------------------------------------------------------------
// term → the project's terms store
// ---------------------------------------------------------------------------

// landedTerms, landedMemory and landedNote name where a change went, for the
// one line a surface prints beside the result. A note in prose states no rule,
// so keeping one writes no store: the operation log holds it, and every
// by-location answer where the note holds reads it from there.
const (
	landedTerms  = "the project's terms store"
	landedMemory = "the project's content memory"
	landedNote   = "the project's operation log, which every context answer where the note holds reads"
)

// applyTermEntryTo upserts a term into the terms store the projector writes.
func (a *App) applyTermEntryTo(ctx context.Context, w *projector.Projector, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op, Target: e.Term}

	if e.Op != "" && e.Op != "upsert" {
		return errResult(res, fmt.Sprintf("term: unsupported op %q (want \"upsert\")", e.Op))
	}
	if strings.TrimSpace(e.Term) == "" {
		return errResult(res, "term: empty term")
	}

	tb := w.With(applyOrigin(ctx)).Terms()
	if tb == nil {
		return errResult(res, fmt.Sprintf("term: %v", projectdb.ErrNoStore))
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return errResult(res, fmt.Sprintf("read the project's terms: %v", err))
	}

	locale := e.Locale
	if locale == "" {
		locale = "en"
	}
	status := model.TermStatus(e.Status)
	if status == "" {
		status = model.TermPreferred
	}

	decision := termDecision{
		Text:           e.Term,
		Locale:         model.LocaleID(locale),
		Status:         status,
		Replacement:    e.Replacement,
		Replaces:       e.Replaces,
		DoNotTranslate: e.DoNotTranslate,
		Advisory:       e.Advisory,
		Competitor:     e.Competitor,
	}
	if err := terms.CheckReplaces(concepts, decision); err != nil {
		return errResult(res, err.Error())
	}

	held := len(concepts)
	concepts, target, left, changed := upsertTerm(concepts, decision)
	// A rule widened to the project holds under every profile, so the concept
	// it joins stops being scoped to one.
	if e.AllProfiles && target < held && concepts[target].Profile() != "" {
		concepts[target].Unscope()
		changed = true
	}
	if e.Rescope && target < held && !sameScope(concepts[target], e.Profile, e.Coordinates) {
		concepts[target].ScopeToPoint(e.Profile, e.Coordinates)
		changed = true
	}
	// A rule kept with a lifetime writes it onto the term, so a check, the
	// retrieval answer and drafting all stop reading it at the same instant.
	if e.Validity != nil {
		if i := termIndex(&concepts[target], e.Term, model.LocaleID(locale)); i >= 0 && !sameValidity(concepts[target].Terms[i].Validity, e.Validity) {
			v := *e.Validity
			concepts[target].Terms[i].Validity = &v
			changed = true
		}
	}
	if !changed {
		res.Status = "skipped"
		res.Detail = "already present"
		return res
	}
	// A new concept for a rule seen at a profile's point holds there. A term
	// joining a concept the project already holds keeps that concept's scope.
	// A term that moved out of a concept keeps the point it held at.
	if target >= held && left < 0 {
		concepts[target].ScopeToPoint(e.Profile, e.Coordinates)
	}
	if left >= 0 {
		if err := tb.AddConcept(ctx, concepts[left]); err != nil {
			return errResult(res, fmt.Sprintf("write concept %s: %v", concepts[left].ID, err))
		}
	}
	if err := tb.AddConcept(ctx, concepts[target]); err != nil {
		return errResult(res, fmt.Sprintf("write concept %s: %v", concepts[target].ID, err))
	}

	res.Status = "applied"
	res.Detail = landedTerms
	return res
}

// sameValidity reports whether two term windows bound the same instants.
func sameValidity(a, b *graph.Validity) bool {
	if a == nil || b == nil {
		return a == b
	}
	same := func(x, y *time.Time) bool {
		if x == nil || y == nil {
			return x == y
		}
		return x.Equal(*y)
	}
	return same(a.ValidFrom, b.ValidFrom) && same(a.ValidTo, b.ValidTo) && maps.Equal(a.Tags, b.Tags)
}

// sameScope reports whether a concept is scoped to exactly this profile and
// these coordinates.
func sameScope(c termtypes.Concept, profile string, coordinates map[string]string) bool {
	return c.Profile() == profile && maps.Equal(c.Coordinates(), coordinates)
}

// termDecision is one term entry as apply reads it off the ledger
// (terms.Decision).
type termDecision = terms.Decision

// upsertTerm lands a term decision in the concept set (terms.UpsertDecision).
func upsertTerm(concepts []termtypes.Concept, d termDecision) ([]termtypes.Concept, int, int, bool) {
	return terms.UpsertDecision(concepts, d)
}

// indexOfTerm returns the index of the concept declaring text in locale, or -1.
func indexOfTerm(concepts []termtypes.Concept, text string, locale model.LocaleID) int {
	return terms.IndexOfTerm(concepts, text, locale)
}

// termIndex returns the index of the concept's term with this text in this
// locale, or -1.
func termIndex(c *termtypes.Concept, text string, locale model.LocaleID) int {
	return terms.TermIndex(c, text, locale)
}

// ---------------------------------------------------------------------------
// memory → the project's content memory
// ---------------------------------------------------------------------------

// applyMemoryEntryTo adds a source→target pair to the content memory the
// projector writes.
func (a *App) applyMemoryEntryTo(ctx context.Context, w *projector.Projector, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op, Target: e.Source}

	if e.Op != "" && e.Op != "add" {
		return errResult(res, fmt.Sprintf("memory: unsupported op %q (want \"add\")", e.Op))
	}
	if strings.TrimSpace(e.Source) == "" || strings.TrimSpace(e.Target) == "" {
		return errResult(res, "memory: source and target are both required")
	}

	srcLocale := e.SourceLocale
	if srcLocale == "" {
		srcLocale = "en"
	}
	if e.TargetLocale == "" {
		return errResult(res, "memory: target_locale is required")
	}

	// A correction is a person's wording, so the only status it may name is
	// the one it already has.
	if e.Status != "" && e.Status != string(model.TargetStatusEstablished) {
		return errResult(res, fmt.Sprintf("memory: status must be empty or %q", model.TargetStatusEstablished))
	}

	tm := w.With(applyOrigin(ctx)).Memory()
	if tm == nil {
		return errResult(res, fmt.Sprintf("memory: %v", projectdb.ErrNoStore))
	}

	src := model.NormalizeLocale(model.LocaleID(srcLocale))
	tgt := model.NormalizeLocale(model.LocaleID(e.TargetLocale))
	held, ok, err := tm.GetEntry(ctx, memoryEntryID(e.Source, src, tgt))
	if err != nil {
		return errResult(res, fmt.Sprintf("read the project's content memory: %v", err))
	}
	entry, changed := upsertMemoryPair(held, ok, e.Source, e.Target, src, tgt)
	if !changed {
		res.Status = "skipped"
		res.Detail = "already present"
		return res
	}
	if err := tm.Add(ctx, entry); err != nil {
		return errResult(res, fmt.Sprintf("write content-memory entry %s: %v", entry.ID, err))
	}
	a.RebuildMemorySearchIndexes(ctx, tm)

	res.Status = "applied"
	res.Detail = landedMemory
	return res
}

// upsertMemoryPair folds a source→target correction into the entry the content
// memory holds for it, keyed by a stable id so applying the same pair again is
// idempotent. held is the entry the store returned and ok whether it had one.
// It returns changed = true when the target text changed.
func upsertMemoryPair(held memory.Entry, ok bool, source, target string, srcLocale, tgtLocale model.LocaleID) (memory.Entry, bool) {
	srcLocale, tgtLocale = model.NormalizeLocale(srcLocale), model.NormalizeLocale(tgtLocale)
	id := memoryEntryID(source, srcLocale, tgtLocale)
	now := time.Now().UTC()

	if ok {
		if held.VariantText(tgtLocale) == target {
			return held, false
		}
		if held.Variants == nil {
			held.Variants = map[model.LocaleID][]model.Run{}
		}
		held.Variants[srcLocale] = []model.Run{{Text: &model.TextRun{Text: source}}}
		held.Variants[tgtLocale] = []model.Run{{Text: &model.TextRun{Text: target}}}
		held.UpdatedAt = now
		// The review history judged the wording this correction replaces.
		// The store keeps it under the entry and shows it only beside that
		// pair, so the write carries none of it to the new one.
		held.Decisions = nil
		return held, true
	}

	e := memory.Entry{
		ID:          id,
		HintSrcLang: srcLocale,
		Variants: map[model.LocaleID][]model.Run{
			srcLocale: {{Text: &model.TextRun{Text: source}}},
			tgtLocale: {{Text: &model.TextRun{Text: target}}},
		},
		Origins: []memory.Origin{{
			Source:  "apply",
			AddedAt: now,
			AddedBy: "kapi-apply",
		}},
		CreatedAt: now,
		UpdatedAt: now,
	}
	return e, true
}

// memoryEntryID derives a stable id for a source/locale-pair content-memory
// entry. Both locales are embedded in canonical form: the id is persisted, and
// two spellings of one locale pair must name one entry.
func memoryEntryID(source string, srcLocale, tgtLocale model.LocaleID) string {
	return fmt.Sprintf("apply:%s:%s:%s", model.NormalizeLocale(srcLocale), model.NormalizeLocale(tgtLocale), model.ComputeContentHash(source))
}

// ---------------------------------------------------------------------------
// voice → the voice profile the recipe binds, in the project's voice store
// ---------------------------------------------------------------------------

// boundVoiceProfileForWrite returns the voice profile an edit lands in: the one
// the recipe binds by name at the project's default point.
//
// A project that binds none gets a profile of its own, created in the store and
// bound in the recipe under `defaults.voice.profile`. A starter pack is
// read-only.
func (a *App) boundVoiceProfileForWrite(ctx context.Context, store coreprofile.Store, recipePath, root string) (*coreprofile.VoiceProfile, error) {
	proj, err := project.LoadWithOptions(recipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project: %w", err)
	}
	if bv := proj.Defaults.Voice; bv != nil {
		switch {
		case bv.Pack != "":
			return nil, fmt.Errorf("voice: defaults.voice binds the starter pack %q, which is read-only. Bind a profile of this project's own to edit it", bv.Pack)
		case bv.Profile != "":
			if p, gerr := lookupProfileIn(ctx, store, bv.Profile); gerr == nil {
				return p, nil
			}
			return createVoiceProfile(ctx, store, bv.Profile)
		}
	}

	name := filepath.Base(root)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "Voice"
	}
	profile, err := createVoiceProfile(ctx, store, name)
	if err != nil {
		return nil, err
	}
	if err := bindVoiceProfile(ctx, recipePath, "", profile.ID); err != nil {
		return nil, err
	}
	return profile, nil
}

// createVoiceProfile opens a voice profile of this name in the project's store.
func createVoiceProfile(ctx context.Context, store coreprofile.Store, name string) (*coreprofile.VoiceProfile, error) {
	id := slugify(name)
	if id == "" {
		id = "voice"
	}
	profile := &coreprofile.VoiceProfile{ID: id, Name: name, Scope: LocalScope}
	if err := store.CreateProfile(ctx, profile); err != nil {
		return nil, fmt.Errorf("create voice profile %s: %w", id, err)
	}
	return profile, nil
}

// ---------------------------------------------------------------------------
// recipe → edit the recipe YAML in place via project load/save
// ---------------------------------------------------------------------------

// applyRecipeEntry sets a dotted recipe field to a JSON-decoded value, then
// saves the .kapi recipe. Only an allowlisted set of fields can be set; an
// unknown path or a value that does not decode into the field's type is an
// error, so a malformed change cannot silently corrupt the recipe.
func (a *App) applyRecipeEntry(ctx context.Context, cmd Command, e changeEntry) assetResult {
	res := assetResult{Kind: e.Kind, Op: e.Op, Target: e.Path}

	if e.Op != "" && e.Op != "set" {
		return errResult(res, fmt.Sprintf("kapi.yaml: unsupported op %q (want \"set\")", e.Op))
	}
	if e.Path == "" {
		return errResult(res, "kapi.yaml: empty path")
	}

	recipePath, _, err := a.resolveProjectRoot(cmd)
	if err != nil {
		return errResult(res, err.Error())
	}
	proj, err := project.LoadWithOptions(recipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return errResult(res, fmt.Sprintf("load project: %v", err))
	}

	changed, err := project.SetField(proj, e.Path, e.Value)
	if err != nil {
		return errResult(res, err.Error())
	}
	if !changed {
		res.Status = "skipped"
		res.Detail = "already set"
		return res
	}
	if err := project.SaveContext(ctx, recipePath, proj); err != nil {
		return errResult(res, fmt.Sprintf("save project: %v", err))
	}

	res.Status = "applied"
	return res
}

// ---------------------------------------------------------------------------
// shared helpers
// ---------------------------------------------------------------------------

// errResult stamps an error status + detail onto a result.
func errResult(res assetResult, detail string) assetResult {
	res.Status = "error"
	res.Detail = detail
	return res
}

// resolveUnder resolves a recipe-relative path against the project root,
// leaving absolute paths untouched.
func resolveUnder(root, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(root, p)
}
