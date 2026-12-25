package projector

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/kmb"
	"github.com/neokapi/neokapi/voice"
)

// step is one write a store call made, in the form an operation carries it.
// Exactly one group of fields is set, and the operation's kind says which
// subsystem the step belongs to.
type step struct {
	Stream string `json:"stream,omitempty"`

	// terms.write
	PutConcepts     []termtypes.Concept         `json:"put_concepts,omitempty"`
	DeleteConcepts  []string                    `json:"delete_concepts,omitempty"`
	PutRelations    []termtypes.ConceptRelation `json:"put_relations,omitempty"`
	DeleteRelations []string                    `json:"delete_relations,omitempty"`
	// ConceptChanges says, by id, what the write changed in each concept it
	// puts, and RemovedConcepts are those it deletes, as its writer held them.
	ConceptChanges  map[string]recordChange `json:"concept_changes,omitempty"`
	RemovedConcepts []termtypes.Concept     `json:"removed_concepts,omitempty"`

	// memory.write. Bulk says the entries were written in one transaction,
	// with the search indexes rebuilt afterwards, which is how they are
	// applied again.
	PutEntries     []kmb.Entry         `json:"put_entries,omitempty"`
	Bulk           bool                `json:"bulk,omitempty"`
	DeleteEntries  []string            `json:"delete_entries,omitempty"`
	AddOrigins     []originAdd         `json:"add_origins,omitempty"`
	PutSessions    []kmb.ImportSession `json:"put_sessions,omitempty"`
	SessionCounts  map[string]int      `json:"session_counts,omitempty"`
	DeleteSessions []string            `json:"delete_sessions,omitempty"`

	// voice.write
	CreateProfiles []*coreprofile.VoiceProfile `json:"create_profiles,omitempty"`
	UpdateProfiles []*coreprofile.VoiceProfile `json:"update_profiles,omitempty"`
	DeleteProfiles []string                    `json:"delete_profiles,omitempty"`
	// VoiceChanges and RemovedProfiles are ConceptChanges and RemovedConcepts
	// for the profiles.
	VoiceChanges    map[string]recordChange     `json:"voice_changes,omitempty"`
	RemovedProfiles []*coreprofile.VoiceProfile `json:"removed_profiles,omitempty"`

	// rules.write
	WidenRules  []workspace.Rule `json:"widen_rules,omitempty"`
	NarrowRules []string         `json:"narrow_rules,omitempty"`

	// decision.record
	Entries []state.JournalEntry `json:"entries,omitempty"`

	// document.adopt
	Adoptions []state.Adoption `json:"adoptions,omitempty"`

	// surface.write
	surfaceStep

	// settings.write
	PutSettings    map[string]string `json:"put_settings,omitempty"`
	DeleteSettings []string          `json:"delete_settings,omitempty"`

	// governance.write
	Governance *Governance `json:"governance,omitempty"`

	// unread says that the step holds something nobody can read, which its
	// reader left out (readSteps, readable).
	unread bool
}

// unreadIn reports whether one of the steps holds something nobody can read.
func unreadIn(steps []step) bool {
	return slices.ContainsFunc(steps, func(s step) bool { return s.unread })
}

// dropMissing leaves out the entries of the profile lists that hold no profile.
func (s *step) dropMissing() {
	for _, list := range []*[]*coreprofile.VoiceProfile{&s.CreateProfiles, &s.UpdateProfiles, &s.RemovedProfiles} {
		if slices.Contains(*list, nil) {
			*list = slices.DeleteFunc(*list, func(p *coreprofile.VoiceProfile) bool { return p == nil })
			s.unread = true
		}
	}
}

// profiles are the voice profiles the step puts. Creating and updating both put
// one: a writer outside a checkout can't know which profiles it holds.
func (s step) profiles() []*coreprofile.VoiceProfile {
	return append(slices.Clip(s.CreateProfiles), s.UpdateProfiles...)
}

// stamp fills every timestamp the store would take from the clock with the
// operation's own instant, so applying the step again writes the same rows.
func (s *step) stamp(at time.Time) {
	for i := range s.PutConcepts {
		c := &s.PutConcepts[i]
		if c.CreatedAt.IsZero() {
			c.CreatedAt = at
		}
		if c.UpdatedAt.IsZero() {
			c.UpdatedAt = at
		}
	}
	for i := range s.PutRelations {
		if s.PutRelations[i].CreatedAt.IsZero() {
			s.PutRelations[i].CreatedAt = at
		}
	}
	stamp := at.UTC().Format(time.RFC3339Nano)
	for i := range s.PutEntries {
		e := &s.PutEntries[i]
		if e.Created == "" {
			e.Created = stamp
		}
		if e.Updated == "" {
			e.Updated = stamp
		}
		for j := range e.Origins {
			if e.Origins[j].AddedAt == "" {
				e.Origins[j].AddedAt = stamp
			}
		}
	}
	for i := range s.AddOrigins {
		if s.AddOrigins[i].Origin.AddedAt == "" {
			s.AddOrigins[i].Origin.AddedAt = stamp
		}
	}
	for i := range s.PutSessions {
		if s.PutSessions[i].ImportedAt == "" {
			s.PutSessions[i].ImportedAt = stamp
		}
	}
	for _, p := range s.UpdateProfiles {
		// An edit happens now, whatever time the profile it replaces carries.
		p.UpdatedAt = at
	}
	for _, p := range s.CreateProfiles {
		if p.CreatedAt.IsZero() {
			p.CreatedAt = at
		}
		if p.UpdatedAt.IsZero() {
			p.UpdatedAt = at
		}
		if p.Version == 0 {
			p.Version = 1
		}
	}
	for i := range s.WidenRules {
		if s.WidenRules[i].At.IsZero() {
			s.WidenRules[i].At = at
		}
	}
	for i := range s.Adoptions {
		if s.Adoptions[i].At.IsZero() {
			s.Adoptions[i].At = at
		}
	}
	if !s.surfaceStep.empty() && s.SurfacesAt.IsZero() {
		s.SurfacesAt = at
	}
}

// originAdd is one origin recorded on an entry the store already holds,
// with the properties that come with it.
type originAdd struct {
	EntryID    string            `json:"entry_id"`
	Origin     kmb.Origin        `json:"origin"`
	Properties map[string]string `json:"properties,omitempty"`
}

// origin reads the origin back as the store's own.
func (a originAdd) origin() memory.Origin {
	e := (&kmb.File{Entries: []kmb.Entry{{ID: a.EntryID, Origins: []kmb.Origin{a.Origin}}}}).ModelEntries()
	return e[0].Origins[0]
}

// entries reads the step's content-memory entries back as the store's own.
func (s step) entries() []memory.Entry {
	if len(s.PutEntries) == 0 {
		return nil
	}
	return (&kmb.File{Entries: s.PutEntries}).ModelEntries()
}

// sessions reads the step's import sessions back as the store's own.
func (s step) sessions() []memory.ImportSession {
	if len(s.PutSessions) == 0 {
		return nil
	}
	return (&kmb.File{ImportSessions: s.PutSessions}).ModelImportSessions()
}

// entryStep renders entries as the step that puts them.
func entryStep(entries []memory.Entry, stream string, bulk bool) step {
	return step{Stream: stream, PutEntries: kmb.FromModel(entries, nil).Entries, Bulk: bulk}
}

// sessionStep renders import sessions as the step that puts them.
func sessionStep(sessions []memory.ImportSession) step {
	return step{PutSessions: kmb.FromModel(nil, sessions).ImportSessions}
}

// applySteps writes one operation's steps into the store they belong to, in
// order, and stops at the first that fails: what a store call that failed
// wrote is what applying it again writes, so a rebuild meets the same state.
//
// A run of content-memory steps that only put entries one at a time, as a
// batch of single writes collects, is written in one transaction with the
// search indexes left behind (memory.SQLiteStore.ReplayWithStream). replayed
// reports it, and the caller rebuilds the indexes once.
func (p *Projector) applySteps(ctx context.Context, kind string, steps []step) (replayed bool, err error) {
	if kind == KindDecision {
		// Ledger entries are applied together, one transaction for the run.
		var entries []state.JournalEntry
		for _, s := range steps {
			entries = append(entries, s.Entries...)
		}
		return false, p.applyStep(ctx, KindDecision, step{Entries: entries})
	}
	for i := 0; i < len(steps); {
		if kind == KindMemory {
			if j, entries := replayRun(steps, i); len(entries) >= minReplay {
				if p.st.Memory == nil {
					return replayed, errNoSubsystem
				}
				if err := p.st.Memory.ReplayWithStream(ctx, entries, steps[i].Stream); err != nil {
					return replayed, err
				}
				replayed, i = true, j
				continue
			}
		}
		if err := p.applyStep(ctx, kind, steps[i]); err != nil {
			return replayed, err
		}
		i++
	}
	return replayed, nil
}

// minReplay is the number of single-entry puts in a row worth writing in one
// transaction and rebuilding the indexes after, rather than one at a time.
const minReplay = 32

// replayable reports a content-memory step that only puts entries the way a
// single write does.
func replayable(s step) bool {
	return !s.Bulk && len(s.PutEntries) > 0 && len(s.DeleteEntries) == 0 && len(s.AddOrigins) == 0 && len(s.PutSessions) == 0 &&
		len(s.SessionCounts) == 0 && len(s.DeleteSessions) == 0
}

// replayRun collects the entries of the replayable steps from i on that share
// its stream, and returns where the run ends.
func replayRun(steps []step, i int) (int, []memory.Entry) {
	var entries []memory.Entry
	j := i
	for j < len(steps) && replayable(steps[j]) && steps[j].Stream == steps[i].Stream {
		entries = append(entries, steps[j].entries()...)
		j++
	}
	return j, entries
}

// errNoSubsystem reports a write into a subsystem this build's store lacks.
var errNoSubsystem = projectdb.ErrNoStore

func (p *Projector) applyStep(ctx context.Context, kind string, s step) error {
	switch kind {
	case KindTerms:
		return p.applyTerms(ctx, s)
	case KindMemory:
		return p.applyMemory(ctx, s)
	case KindVoice:
		return p.applyVoice(ctx, s)
	case KindRules:
		return p.applyRules(ctx, s)
	case KindSurface:
		return p.applySurface(ctx, s)
	case KindDecision:
		if p.st.Raw == nil {
			return errNoSubsystem
		}
		return state.ApplyEntries(ctx, p.st.Raw, s.Entries)
	case KindAdopt:
		if p.st.Raw == nil {
			return errNoSubsystem
		}
		return state.ApplyAdoptions(ctx, p.st.Raw, s.Adoptions)
	case KindSettings:
		return p.applySettings(ctx, s)
	case KindGovernance:
		// A checkout's recipe is its governance; no store holds it.
		return nil
	}
	return fmt.Errorf("projector: %q is not an operation kind the projector applies", kind)
}

func (p *Projector) applyTerms(ctx context.Context, s step) error {
	tb := p.st.Terms
	if tb == nil {
		return errNoSubsystem
	}
	for _, c := range s.PutConcepts {
		held, err := p.heldConcept(ctx, c.ID)
		if err != nil {
			return err
		}
		if c, err = s.foldConcept(held, c); err != nil {
			return err
		}
		if err := tb.AddConceptWithStream(ctx, c, s.Stream); err != nil {
			return err
		}
	}
	for _, id := range s.DeleteConcepts {
		if err := tb.DeleteConcept(ctx, id); err != nil && !notFound(err) {
			return err
		}
	}
	for _, rel := range s.PutRelations {
		if err := tb.AddRelationWithStream(ctx, rel, s.Stream); err != nil {
			return err
		}
	}
	for _, id := range s.DeleteRelations {
		if err := tb.DeleteRelation(ctx, id); err != nil && !notFound(err) {
			return err
		}
	}
	return nil
}

// applyMemory writes a content-memory step. A bulk step skips the search
// indexes, which are rebuilt once afterwards: by the writer that asked for a
// bulk write, as before, and by a catch-up or a rebuild after it has applied
// every operation.
func (p *Projector) applyMemory(ctx context.Context, s step) error {
	tm := p.st.Memory
	if tm == nil {
		return errNoSubsystem
	}
	deletes := s.DeleteEntries
	if entries := s.entries(); len(entries) > 0 {
		switch {
		case s.Bulk:
			// A bulk step's deletes are an import moving entries to new ids,
			// written with the entries in one transaction.
			if err := tm.BulkAddReplacing(ctx, entries, s.Stream, deletes); err != nil {
				return err
			}
			deletes = nil
		default:
			for _, e := range entries {
				if err := tm.AddWithStream(ctx, e, s.Stream); err != nil {
					return err
				}
			}
		}
	}
	for _, id := range deletes {
		if err := tm.Delete(ctx, id); err != nil && !notFound(err) {
			return err
		}
	}
	// An origin is added to the entry as the store holds it when the step is
	// applied, so a write made between the reading and this step stands.
	for _, add := range s.AddOrigins {
		if _, err := tm.AddOrigin(ctx, add.EntryID, add.origin(), add.Properties); err != nil {
			return err
		}
	}
	for _, session := range s.sessions() {
		if _, held, err := tm.GetImportSession(ctx, session.ID); err != nil {
			return err
		} else if held {
			continue
		}
		if err := tm.CreateImportSession(ctx, session); err != nil {
			return err
		}
	}
	for id, n := range s.SessionCounts {
		if err := tm.UpdateImportSessionCount(ctx, id, n); err != nil && !notFound(err) {
			return err
		}
	}
	for _, id := range s.DeleteSessions {
		if err := tm.DeleteImportSession(ctx, id); err != nil && !notFound(err) {
			return err
		}
	}
	return nil
}

// applyVoice writes a voice-profile step. A profile the store lacks is created,
// one it holds is updated when what it says differs, archiving the version it
// replaces.
func (p *Projector) applyVoice(ctx context.Context, s step) error {
	store := p.st.Voice
	if store == nil {
		return errNoSubsystem
	}
	for _, prof := range s.profiles() {
		held, err := p.heldVoice(ctx, prof.ID)
		if err != nil {
			return err
		}
		merged, err := s.foldVoice(held, *prof)
		if err != nil {
			return err
		}
		if err := putProfile(ctx, store, held, merged); err != nil {
			return err
		}
	}
	for _, id := range s.DeleteProfiles {
		if err := store.DeleteProfile(ctx, id); err != nil && !notFound(err) {
			return err
		}
	}
	return nil
}

// putProfile creates prof in store, or updates held, the profile the store has
// under its id, when the two differ.
func putProfile(ctx context.Context, store *voice.SQLiteStore, held *coreprofile.VoiceProfile, prof coreprofile.VoiceProfile) error {
	switch {
	case held == nil:
		if prof.CreatedAt.IsZero() {
			prof.CreatedAt = prof.UpdatedAt
		}
		return store.CreateProfile(ctx, &prof)
	case sameProfile(held, &prof):
		return nil
	}
	return store.UpdateProfileAt(ctx, &prof, prof.UpdatedAt)
}

func (p *Projector) applyRules(ctx context.Context, s step) error {
	if p.log == nil {
		return errors.New("projector: a rule widens to a workspace, and this store has none")
	}
	for _, rule := range s.WidenRules {
		if err := p.log.WidenRule(ctx, rule); err != nil {
			return err
		}
	}
	for _, id := range s.NarrowRules {
		if err := p.log.NarrowRule(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// bulkMemory reports whether any of an operation's steps wrote content memory
// in bulk, which leaves the search indexes to be rebuilt.
func bulkMemory(kind string, steps []step) bool {
	if kind != KindMemory {
		return false
	}
	for _, s := range steps {
		if s.Bulk && len(s.PutEntries) > 0 {
			return true
		}
	}
	return false
}

// rebuildIndexes brings the content memory's search indexes up to date after
// bulk writes.
func (p *Projector) rebuildIndexes(ctx context.Context) error {
	tm := p.st.Memory
	if tm == nil {
		return nil
	}
	if err := tm.RebuildSearchIndex(ctx); err != nil {
		return err
	}
	return tm.RebuildFuzzyIndex(ctx)
}

// notFound reports a store's answer to removing something it does not hold.
// Applying a removal again, in a rebuild or after another process applied it
// first, meets that answer and has nothing left to do.
func notFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not found")
}
