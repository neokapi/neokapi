package host

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/yamledit"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Voice profiles, on the way into the store.
//
// A recipe binds a profile by the id the store holds it under. A layout keeps
// each profile at a path: `.kapi/voice.yaml` for the project's, and
// `.kapi/profiles/<name>/voice.yaml` for a profile's own. Reading a profile in
// records the tie between the path and the id (MetaVoiceBindings) in this
// machine's store, so a second read of the same file keeps the id the first one
// chose. The tie is import bookkeeping and never selects a voice: the store
// travels without it, so an import that reads a profile's own voice binds it in
// the recipe when the name alone would not find it (bindImportedProfileVoices).

// compileVoiceSource writes one voice profile into the project store's voice
// store and records where it is authored.
//
// The upsert is by id, so reading the same file twice leaves the store as it
// was. An id is what the profile declares, falling back to a slug of its name,
// and finally to the directory it sits in, so two unnamed profiles in different
// profile directories stay two profiles.
//
// Word rules are terms, so the rules the file carries (its `terms:` list, or a
// `vocabulary:` list written before word rules moved to terms, converted) land
// in the project's terms through tb, the same batch's terms writer. It returns
// how many it read that way.
func (a *App) compileVoiceSource(ctx context.Context, db *projectdb.DB, store coreprofile.Store, tb terms.Terminology, wroteLast conceptWriter, root string, src contextSource) (int, error) {
	if store == nil {
		return 0, projectdb.ErrNoStore
	}
	data, err := rootpath.ReadFile(root, src.path)
	if err != nil {
		return 0, fmt.Errorf("open voice profile: %w", err)
	}
	file, err := coreprofile.ParseVoiceFile(data)
	if err != nil {
		return 0, fmt.Errorf("load voice profile: %w", err)
	}
	prof := file.Profile

	bindings := loadVoiceBindings(ctx, db)
	prof.ID = voiceProfileID(prof, src.rel, bindings)
	prof.Scope = LocalScope
	if err := upsertVoiceProfile(ctx, store, prof); err != nil {
		return 0, err
	}
	bindings[src.rel] = prof.ID
	if err := saveVoiceBindings(ctx, db, bindings); err != nil {
		return 0, err
	}
	if err := a.landWordRules(ctx, tb, file.Terms, wroteLast); err != nil {
		return 0, fmt.Errorf("move the word rules of %s into terms: %w", src.rel, err)
	}
	return len(file.Terms), nil
}

// correctKeptNames corrects the names to keep that an earlier version of kapi
// stored as words to avoid when it read the voice file src, and returns how many
// it corrected. It reads nothing else from the file, whose bytes the project has
// read before, so an edit made in the store since stays.
func (a *App) correctKeptNames(ctx context.Context, writer *projector.Projector, root string, src contextSource) (int, error) {
	data, err := rootpath.ReadFile(root, src.path)
	if err != nil {
		return 0, fmt.Errorf("open voice profile: %w", err)
	}
	file, err := coreprofile.ParseVoiceFile(data)
	if err != nil {
		return 0, nil //nolint:nilerr // the file was read before; a change of its bytes reports what is wrong
	}
	if !slices.ContainsFunc(file.Terms, coreprofile.TermRule.KeepsName) {
		return 0, nil
	}
	writer = writer.With(projector.Origin{By: "import", Source: src.rel})
	tb := writer.Terms()
	if tb == nil {
		return 0, nil
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return 0, fmt.Errorf("read the project's terms: %w", err)
	}
	var names []coreprofile.TermRule
	for _, rule := range file.Terms {
		misread, err := storedAsForbidden(ctx, concepts, rule, a.wordRuleLocale(), writer.WroteLast)
		if err != nil {
			return 0, err
		}
		if misread {
			names = append(names, rule)
		}
	}
	return len(names), a.landWordRules(ctx, scopedTerms(tb, src.profile), names, writer.WroteLast)
}

// conceptWriter reports whether the last write of a concept is one of the import
// that asks (projector.Projector.WroteLast).
type conceptWriter func(ctx context.Context, conceptID string) (bool, error)

// storedAsForbidden reports whether rule lists a name to keep that the store has
// as a word to avoid because an earlier version of kapi read the rule so: the
// term is forbidden with no replacement, and an import of the same file is the
// last write of its concept. After any other write the concept is a decision of
// the project.
func storedAsForbidden(ctx context.Context, concepts []termtypes.Concept, rule coreprofile.TermRule, loc model.LocaleID, wroteLast conceptWriter) (bool, error) {
	if !rule.KeepsName() || wroteLast == nil {
		return false, nil
	}
	name := strings.TrimSpace(rule.Term)
	ci := terms.IndexOfTerm(concepts, name, loc)
	if ci < 0 {
		return false, nil
	}
	c := concepts[ci]
	t := c.Terms[terms.TermIndex(&c, name, loc)]
	if t.Status != model.TermForbidden || t.CompetitorTerm || c.DoNotTranslate || terms.Replacement(c, t) != "" {
		return false, nil
	}
	imported, err := wroteLast(ctx, c.ID)
	if err != nil {
		return false, fmt.Errorf("read the history of term %q: %w", name, err)
	}
	return imported, nil
}

// wordRuleLocale is the language a voice file's word rules are written in: the
// project's source language.
func (a *App) wordRuleLocale() model.LocaleID {
	return model.NormalizeLocale(cmp.Or(model.LocaleID(a.SourceLocale()), "en"))
}

// landWordRules writes word rules into a terms store, in the project's source
// language, each as the decision it makes (terms.RuleDecision). Writing the same
// rules again changes nothing.
func (a *App) landWordRules(ctx context.Context, tb terms.Terminology, rules []coreprofile.TermRule, wroteLast conceptWriter) error {
	if len(rules) == 0 {
		return nil
	}
	if tb == nil {
		return projectdb.ErrNoStore
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return fmt.Errorf("read the project's terms: %w", err)
	}
	locale := a.wordRuleLocale()
	touched := map[int]bool{}
	for _, rule := range rules {
		d, ok := terms.RuleDecision(rule, locale)
		if !ok {
			continue
		}
		// A term the store already holds keeps the standing the store gives
		// it: the store is the decided record, and a voice file only adds. The
		// exception is a name to keep that an earlier import stored as a word
		// to avoid.
		if ci := terms.IndexOfTerm(concepts, d.Text, locale); ci >= 0 {
			if ti := terms.TermIndex(&concepts[ci], d.Text, locale); concepts[ci].Terms[ti].Status != d.Status {
				misread, err := storedAsForbidden(ctx, concepts, rule, locale, wroteLast)
				if err != nil {
					return err
				}
				if !misread {
					continue
				}
			}
		}
		var target, left int
		var changed bool
		concepts, target, left, changed = upsertTerm(concepts, d)
		if changed {
			if rule.Note != "" && concepts[target].Definition == "" {
				concepts[target].Definition = rule.Note
			}
			touched[target] = true
		}
		if left >= 0 {
			touched[left] = true
		}
	}
	for i := range concepts {
		if !touched[i] {
			continue
		}
		if err := tb.AddConcept(ctx, concepts[i]); err != nil {
			return fmt.Errorf("write concept %s: %w", concepts[i].ID, err)
		}
	}
	return nil
}

// upsertVoiceProfile creates the profile or updates the one already carrying
// its id, and leaves the store alone when the two already say the same thing.
//
// The skip is what makes reading a profile twice idempotent. Updating a profile
// archives the version it replaces and increments its version number, so an
// update that changed nothing would still move the profile, and every read
// would make the next snapshot differ from the file it came from.
func upsertVoiceProfile(ctx context.Context, store coreprofile.Store, prof *coreprofile.VoiceProfile) error {
	existing, err := store.GetProfile(ctx, prof.ID)
	if err != nil {
		if cerr := store.CreateProfile(ctx, prof); cerr != nil {
			return fmt.Errorf("create voice profile %s: %w", prof.ID, cerr)
		}
		return nil
	}
	same, cmpErr := sameAuthoredVoice(existing, prof)
	if cmpErr != nil {
		return cmpErr
	}
	if same {
		return nil
	}
	if err := store.UpdateProfile(ctx, prof); err != nil {
		return fmt.Errorf("update voice profile %s: %w", prof.ID, err)
	}
	return nil
}

// sameAuthoredVoice reports whether two profiles say the same thing about how
// to write, comparing the serialization a snapshot would produce for each.
func sameAuthoredVoice(a, b *coreprofile.VoiceProfile) (bool, error) {
	left, err := yamledit.Marshal(nil, AuthoredVoiceProfile(a))
	if err != nil {
		return false, fmt.Errorf("compare voice profile: %w", err)
	}
	right, err := yamledit.Marshal(nil, AuthoredVoiceProfile(b))
	if err != nil {
		return false, fmt.Errorf("compare voice profile: %w", err)
	}
	return bytes.Equal(left, right), nil
}

// AuthoredVoiceProfile is a voice profile as a project authors it: what it says
// about how to write, without the bookkeeping the store keeps about the row.
//
// A snapshot and a bundle both carry this projection, because the alternative
// is a generated file whose bytes move whenever the store was written — the
// partition key of the store it came out of, the clock at the moment it was
// last touched, who touched it. None of that is context, and all of it would
// show up in a diff.
func AuthoredVoiceProfile(p *coreprofile.VoiceProfile) *coreprofile.VoiceProfile {
	return coreprofile.Authored(p)
}

// voiceProfileID settles the identity a profile compiled from rel is stored
// under. A profile that declares an id keeps it. One that does not takes a slug
// of its name, and where that slug already belongs to another file it takes the
// name of the directory the file sits in as well, so two profiles named the
// same way in two profile directories do not collapse into one.
func voiceProfileID(prof *coreprofile.VoiceProfile, rel string, bindings map[string]string) string {
	if prof.ID != "" {
		return prof.ID
	}
	id := slugify(prof.Name)
	if id == "" {
		id = voiceProfileScopeName(rel)
	}
	if claimedBy, taken := voiceIDOwner(bindings, id); taken && claimedBy != rel {
		if scope := voiceProfileScopeName(rel); scope != "" {
			id += "-" + scope
		}
	}
	return id
}

// voiceIDOwner reports the binding an id is already recorded for.
func voiceIDOwner(bindings map[string]string, id string) (string, bool) {
	for rel, got := range bindings {
		if got == id {
			return rel, true
		}
	}
	return "", false
}

// voiceProfileScopeName names the point a profile file belongs to: the profile
// directory holding it, or "default" for the one that sits flat in `.kapi/`.
func voiceProfileScopeName(rel string) string {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, p := range parts {
		if p == project.ProfilesDirName && i+1 < len(parts)-1 {
			return slugify(parts[i+1])
		}
	}
	return "default"
}

// loadVoiceBindings reads where each voice profile in the store is authored.
// Any uncertainty yields an empty map, which reads as "nothing recorded" and
// costs one re-record.
func loadVoiceBindings(ctx context.Context, db *projectdb.DB) map[string]string {
	v, ok, err := db.ContextMeta(ctx, MetaVoiceBindings)
	if err != nil || !ok {
		return map[string]string{}
	}
	var bindings map[string]string
	if json.Unmarshal([]byte(v), &bindings) != nil || bindings == nil {
		return map[string]string{}
	}
	return bindings
}

// saveVoiceBindings records where each voice profile in the store is authored.
func saveVoiceBindings(ctx context.Context, db *projectdb.DB, bindings map[string]string) error {
	data, err := json.Marshal(bindings)
	if err != nil {
		return fmt.Errorf("encode voice bindings: %w", err)
	}
	if err := db.PutContextMeta(ctx, MetaVoiceBindings, string(data)); err != nil && !errors.Is(err, projectdb.ErrNoStore) {
		return err
	}
	return nil
}
