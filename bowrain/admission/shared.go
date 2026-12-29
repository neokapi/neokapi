package admission

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A term that applies in several projects, and every voice, is in the log of
// each of them. A save in Bowrain writes all of those logs. A push writes the
// log of its own project, so admission brings what it changed to the others
// (bring), and each checkout receives it with its next pull.
//
// Before it takes a push in, admission asks what kapi asked before it sent it:
// whether somebody else changed one of the same fields (bothChanged). Another
// member can have saved in between.

// BothChangedError says which terms and voices a push and another member both
// changed. Error names none of them, since a term's text belongs in no log.
type BothChangedError struct{ Open []projector.OpenChoice }

func (e *BothChangedError) Error() string {
	return "it changes a term or a voice that somebody changed since this checkout last pulled; pull, then choose a version"
}

// Message is the answer to the member who pushed. A kapi that doesn't say what
// it changed can't ask that member either, so it is told to update.
func (e *BothChangedError) Message() string {
	kinds := map[string]string{projector.KindTerms: "term", projector.KindVoice: "voice"}
	var names []string
	unsaid := false
	for _, c := range e.Open {
		names = append(names, fmt.Sprintf("the %s %q", kinds[c.Log], c.Name))
		unsaid = unsaid || slices.ContainsFunc(c.Fields, func(f projector.ChoiceField) bool { return f.Unsaid })
	}
	what := strings.Join(names[:min(len(names), namedConflicts)], ", ")
	if more := len(names) - namedConflicts; more > 0 {
		what += fmt.Sprintf(" and %d more", more)
	}
	if unsaid {
		return "This kapi is too old to change " + what + ". Update kapi, then push again."
	}
	return "Nothing was sent. You and another member both changed " + what + ". Run kapi pull to see both versions and choose one, then push again."
}

// namedConflicts is how many terms and voices a message names.
const namedConflicts = 3

// bothChanged refuses a push that changes a field somebody else changed too,
// neither having seen what the other wrote (projector.OpenChoices).
func (l *logTx) bothChanged(ctx context.Context, adm contextop.Admission) error {
	ops := l.storeWrites(adm)
	if len(ops) == 0 {
		return nil
	}
	logs, err := readLogs(ctx, l.tx, []Project{l.project})
	if err != nil {
		return err
	}
	mine := make(map[string]bool, len(ops))
	for _, op := range ops {
		mine[op.ID] = true
	}
	own := logs[0].admitted(batchBlobs{l}).with(ops)
	open, err := projector.OpenChoices(ctx, GatedReader(own.Blobs, l.project.ID, own.Entries), l.project.Key, func(op workspace.Op) bool { return mine[op.ID] })
	if err != nil || len(open) == 0 {
		return err
	}
	return &contextop.AdmitError{Reason: contextop.RefusedBothChanged, Kind: open[0].Log, Err: &BothChangedError{Open: open}}
}

// storeWrites are the writes of terms and voices that a push puts in force, and
// those that carry out an answer. Any other write of the server's is recorded in
// every log it belongs in.
func (l *logTx) storeWrites(adm contextop.Admission) []workspace.Op {
	var out []workspace.Op
	for _, op := range l.batch.Ops {
		if (l.batch.Pushed || l.batch.carried[op.ID]) && sharedWrite(op.Kind) &&
			(slices.Contains(adm.Admitted, op.ID) || slices.Contains(adm.Reinstated, op.ID)) {
			out = append(out, op)
		}
	}
	return out
}

// Shared is the terms and the voices of a workspace as the log of each of its
// projects holds them.
type Shared struct {
	projects []sharedIn
	terms    WorkspaceTerms
	// Latest is the newest operation id the logs hold.
	Latest string
}

// sharedIn is Shared for one project.
type sharedIn struct {
	project  Project
	entries  map[string]Entry
	concepts map[string]termtypes.Concept
	// suggestions are the open suggestions of the log.
	suggestions []workspace.Op
	terms       *projector.TermsFold
	voices      *projector.VoiceFold
}

// beforeWrites is what the logs hold before the writes of terms and voices of a
// push or an answer are stored: nil for one that has none, and in a workspace
// with no other log to bring them to.
func (l *logTx) beforeWrites(ctx context.Context, writes []workspace.Op) (*Shared, error) {
	if len(writes) == 0 {
		return nil, nil
	}
	listed, err := l.tx.WorkspaceProjects(ctx, l.project.ID)
	if err != nil || len(boundProjects(listed)) < 2 {
		return nil, err
	}
	return ReadShared(ctx, l.tx, l.project.ID)
}

// ReadShared reads Shared for the workspace projectID belongs to. A caller that
// writes from it holds the workspace's lock (ContextTx.LockWorkspace) first.
func ReadShared(ctx context.Context, tx platstore.ContextTx, projectID string) (*Shared, error) {
	listed, err := tx.WorkspaceProjects(ctx, projectID)
	if err != nil {
		return nil, err
	}
	logs, err := readLogs(ctx, tx, boundProjects(listed))
	if err != nil {
		return nil, err
	}
	out := &Shared{}
	folds := make([]ProjectTerms, 0, len(logs))
	for _, read := range logs {
		for _, e := range read.entries {
			out.Latest = max(out.Latest, e.Op.ID)
		}
		l := read.admitted(tx)
		reader := GatedReader(tx, l.Project.ID, l.Entries)
		in := sharedIn{project: l.Project, entries: make(map[string]Entry, len(l.Entries)), concepts: map[string]termtypes.Concept{}, suggestions: l.Suggestions}
		if in.terms, err = projector.FoldTerms(ctx, reader, l.Project.Key, time.Time{}, nil); err != nil {
			return nil, err
		}
		if in.voices, err = projector.FoldVoice(ctx, reader, l.Project.Key, time.Time{}); err != nil {
			return nil, err
		}
		WarnUnread(ctx, l.Project.ID, append(slices.Clip(in.terms.Unread), in.voices.Unread...))
		for _, e := range l.Entries {
			in.entries[e.Op.ID] = e
		}
		for _, c := range in.terms.Concepts {
			in.concepts[c.ID] = c
		}
		out.projects = append(out.projects, in)
		folds = append(folds, TermsOf(l.Project.ID, in.terms, l.Entries))
	}
	out.terms = MergeTerms(folds)
	return out, nil
}

func (s *Shared) in(projectID string) *sharedIn {
	if at := slices.IndexFunc(s.projects, func(p sharedIn) bool { return p.project.ID == projectID }); at >= 0 {
		return &s.projects[at]
	}
	return nil
}

// Concepts are the concepts a project's log has in force, by id.
func (s *Shared) Concepts(projectID string) map[string]termtypes.Concept {
	if in := s.in(projectID); in != nil {
		return in.concepts
	}
	return map[string]termtypes.Concept{}
}

// Suggestions are the open suggestions of a project's log.
func (s *Shared) Suggestions(projectID string) []workspace.Op {
	if in := s.in(projectID); in != nil {
		return in.suggestions
	}
	return nil
}

// Voices are the voice profiles a project's log has in force, by id.
func (s *Shared) Voices(projectID string) map[string]*coreprofile.VoiceProfile {
	if in := s.in(projectID); in != nil {
		return in.voices.Profiles
	}
	return map[string]*coreprofile.VoiceProfile{}
}

// NextID is an id for an operation recorded at at, newer than every operation
// of the logs. A log is read in the order of its ids, and a checkout whose clock
// runs ahead can have written one that is newer than the time.
func (s *Shared) NextID(at time.Time) string { return workspace.NewOpID(at, s.Latest) }

// concept is the version of a concept that stands in the workspace.
func (s *Shared) concept(id string) *WorkspaceConcept {
	at, held := slices.BinarySearchFunc(s.terms.Concepts, id, func(c WorkspaceConcept, id string) int { return strings.Compare(c.Concept.ID, id) })
	if !held {
		return nil
	}
	return &s.terms.Concepts[at]
}

// WrittenBy is the operation that wrote the version of a concept that stands in
// the workspace, empty where none does.
func (s *Shared) WrittenBy(id string) string {
	if c := s.concept(id); c != nil {
		return c.Op
	}
	return ""
}

// voice is the version of a voice that stands in the workspace, nil where the
// last write removed it, or nobody made one.
func (s *Shared) voice(id string) *coreprofile.VoiceProfile {
	var out *coreprofile.VoiceProfile
	var last Entry
	for _, in := range s.projects {
		prof := in.voices.Profiles[id]
		op := in.voices.Removed[id]
		if prof != nil {
			history := in.voices.History[id]
			op = history[len(history)-1].Op
		}
		e, ok := in.entries[op]
		if ok && cmp.Or(cmp.Compare(e.AcceptedAt, last.AcceptedAt), cmp.Compare(e.Accepted, last.Accepted)) >= 0 {
			out, last = prof, e
		}
	}
	return out
}

// sharedWrite reports a kind of operation that writes a term or a voice, which
// the logs of several projects can hold.
func sharedWrite(kind string) bool { return kind == projector.KindTerms || kind == projector.KindVoice }

// bring makes what p's push changed in one project's log, or what p's approval
// put in force there, in every other log that holds the same term or voice.
// before is what the logs held until then.
// Each log records it as a write of p's with the changes that log still lacks,
// so all of them come to one record, and a log that has it records nothing.
//
// What a term is related to and where it applies stay each log's own. So does a
// term or a voice that the push makes under an id another project has already:
// neither changes the other, and the version accepted last is the workspace's.
func bring(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, pushed []workspace.Op, before *Shared, how brought) error {
	if len(pushed) == 0 || before == nil || before.in(project.ID) == nil {
		return nil
	}
	if err := bringAnswers(ctx, tx, p, project, pushed); err != nil {
		return err
	}
	after, err := ReadShared(ctx, tx, project.ID)
	if err != nil {
		return err
	}
	at := time.Now().UTC()
	origin := projector.Origin{By: Writer, Cause: pushed[len(pushed)-1].ID}
	written, err := writtenBy(ctx, GatedReader(tx, project.ID, nil), pushed)
	if err != nil {
		return err
	}
	puts, err := changedConcepts(before, after, project.ID, written, how.whole)
	if err != nil {
		return err
	}
	voices, removed, err := changedVoices(before, after, project.ID, written, how.whole)
	if err != nil {
		return err
	}
	var parts []Part
	for _, in := range after.projects {
		id := after.NextID(at)
		var ops []workspace.Op
		var alone []string
		record := func(op workspace.Op) {
			op.ID = id
			id = workspace.NewOpID(at, id)
			ops = append(ops, op)
		}
		write := func(change projector.TermsChange) (writes bool, err error) {
			if change, err = change.Over(in.concepts); err != nil || change.Empty() {
				return false, err
			}
			op, err := projector.TermsWrite(in.project.Key, at, origin, change)
			if err != nil {
				return false, err
			}
			record(op)
			return true, nil
		}
		for _, stream := range slices.Sorted(maps.Keys(puts)) {
			// What the owner decided alone is an operation of its own.
			theirs, other := projector.TermsChange{Stream: stream}, projector.TermsChange{Stream: stream}
			for _, put := range puts[stream] {
				held, ok := in.concepts[put.concept.ID]
				if !ok {
					continue
				}
				c, into := PlacedAs(put.concept, held), &other
				if how.alone {
					only, err := onlyChanges(held, c, put.changes)
					if err != nil {
						return err
					}
					if only {
						into = &theirs
					}
				}
				into.PutConcepts = append(into.PutConcepts, c)
			}
			if writes, err := write(theirs); err != nil {
				return err
			} else if writes {
				alone = append(alone, ops[len(ops)-1].ID)
			}
			if _, err := write(other); err != nil {
				return err
			}
		}
		gone := slices.DeleteFunc(slices.Clone(removed), func(id string) bool { return in.voices.Profiles[id] == nil })
		op, writes, err := projector.VoiceWriteOver(in.project.Key, at, origin, in.voices.Profiles, voices, gone)
		if err != nil {
			return err
		}
		if writes {
			record(op)
		}
		if len(ops) > 0 {
			parts = append(parts, Part{Project: in.project, Batch: Batch{Ops: ops, brings: true, byPush: how.byPush, Alone: alone}})
		}
	}
	_, err = AdmitAnswer(ctx, tx, p, parts)
	return err
}

// brought says how a change of one log comes to the others (bring).
type brought struct {
	// whole brings each term and voice as the project's log has it now, where that
	// is the workspace's version: the writes that carry out a rule were made over
	// the workspace's version, and what an approval puts in force becomes it, as
	// its reviewer was shown. A push was made over what its checkout had, so only
	// what it changed is brought.
	whole bool
	// byPush says that the change came with a push, which admission judged by
	// itself.
	byPush bool
	// alone says that the owner of the workspace decided all of it alone
	// (Batch.Alone).
	alone bool
}

// onlyChanges reports whether a concept that a log has as held becomes now by
// changes and nothing else. Two logs can hold a concept in two versions, and a
// write of the one that stands brings a log what the others say of it besides.
func onlyChanges(held, now termtypes.Concept, changes []venue.FieldChange) (bool, error) {
	changed, err := venue.ReplayConcept(held, changes)
	return err == nil && terms.SameConcept(PlacedAs(changed, held), PlacedAs(now, held)), err
}

// PlacedAs is c applying where held does.
func PlacedAs(c, held termtypes.Concept) termtypes.Concept {
	c.ProjectID = held.ProjectID
	c.Properties = maps.Clone(c.Properties)
	delete(c.Properties, platstore.ProjectsProperty)
	if at, ok := held.Properties[platstore.ProjectsProperty]; ok {
		if c.Properties == nil {
			c.Properties = map[string]string{}
		}
		c.Properties[platstore.ProjectsProperty] = at
	}
	return c
}

// recordIDs name concepts and voices.
type recordIDs struct{ concepts, voices map[string]bool }

// writtenBy names what writes of terms and voices put or remove. The other
// operations of a push can change a term too, such as a reset, which takes one
// log back. Admission judged that for the log it is in, so it stays there.
func writtenBy(ctx context.Context, log projector.LogReader, ops []workspace.Op) (recordIDs, error) {
	out := recordIDs{concepts: map[string]bool{}, voices: map[string]bool{}}
	for _, op := range ops {
		switch op.Kind {
		case projector.KindTerms:
			change, err := projector.TermsChangeOf(ctx, log, op)
			if err != nil {
				return out, err
			}
			for _, c := range change.PutConcepts {
				out.concepts[c.ID] = true
			}
		case projector.KindVoice:
			change, err := projector.VoiceChangeOf(ctx, log, op)
			if err != nil {
				return out, err
			}
			for _, prof := range change.Put {
				out.voices[prof.ID] = true
			}
			for _, id := range change.Remove {
				out.voices[id] = true
			}
		}
	}
	return out, nil
}

// changedConcept is a concept as the workspace has it with changes made in it.
type changedConcept struct {
	concept termtypes.Concept
	changes []venue.FieldChange
}

// changedConcepts are the concepts among written that one project's log changed
// between two readings, as the workspace has them with those changes, by the
// stream they were put on. whole is bring's.
func changedConcepts(before, after *Shared, projectID string, written recordIDs, whole bool) (map[string][]changedConcept, error) {
	was, is := before.in(projectID), after.in(projectID)
	out := map[string][]changedConcept{}
	for _, now := range is.terms.Concepts {
		had, held := was.concepts[now.ID]
		if !held || !written.concepts[now.ID] {
			continue
		}
		changes, err := venue.ConceptChanges(had, now)
		if err != nil {
			return nil, err
		}
		if len(changes) == 0 {
			continue
		}
		c := now
		if whole {
			if stands := after.concept(now.ID).Concept; !sameJSON(PlacedAs(stands, now), now) {
				continue
			}
		} else {
			if c, err = venue.ReplayConcept(before.concept(now.ID).Concept, changes); err != nil {
				return nil, err
			}
			c.UpdatedAt = now.UpdatedAt
		}
		stream := is.terms.Streams[now.ID]
		out[stream] = append(out[stream], changedConcept{c, changes})
	}
	return out, nil
}

// changedVoices is changedConcepts for the voices, with the ids of those it
// removed.
func changedVoices(before, after *Shared, projectID string, written recordIDs, whole bool) (put []*coreprofile.VoiceProfile, removed []string, err error) {
	was, is := before.in(projectID).voices, after.in(projectID).voices
	for _, id := range slices.Sorted(maps.Keys(is.Profiles)) {
		if !written.voices[id] {
			continue
		}
		now, had, stands := is.Profiles[id], was.Profiles[id], before.voice(id)
		if whole {
			if sameJSON(after.voice(id), now) && !sameJSON(had, now) {
				put = append(put, now)
			}
			continue
		}
		if had == nil {
			if stands == nil {
				put = append(put, now)
			}
			continue
		}
		changes, err := venue.VoiceChanges(*had, *now)
		if err != nil {
			return nil, nil, err
		}
		if len(changes) == 0 || stands == nil {
			continue
		}
		prof, err := venue.ReplayVoice(*stands, changes)
		if err != nil {
			return nil, nil, err
		}
		prof.UpdatedAt, prof.UpdatedBy, prof.VersionNote = now.UpdatedAt, now.UpdatedBy, now.VersionNote
		put = append(put, &prof)
	}
	for _, id := range slices.Sorted(maps.Keys(was.Profiles)) {
		if is.Profiles[id] == nil && written.voices[id] && (!whole || after.voice(id) == nil) {
			removed = append(removed, id)
		}
	}
	return put, removed, nil
}

// bringAnswers records each keep and drop of a suggestion among pushed in every
// other log that holds the same suggestion open. An answer settles a suggestion
// in the log it is recorded in.
func bringAnswers(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, pushed []workspace.Op) error {
	if !slices.ContainsFunc(pushed, func(op workspace.Op) bool { _, answers := resolves(op); return answers }) {
		return nil
	}
	r, err := ReadWorkspace(ctx, tx, project)
	if err != nil {
		return err
	}
	own := r.read[r.at(project.ID)].entries
	answers := map[string]*Part{}
	var parts []*Part
	last := ""
	for _, op := range pushed {
		cause, answered := resolves(op)
		at := slices.IndexFunc(own, func(e Entry) bool { return e.Op.ID == cause })
		if !answered || at < 0 {
			continue
		}
		var copies []Copy
		for _, l := range r.logs {
			if i := slices.IndexFunc(l.Suggestions, func(o workspace.Op) bool { return sameWrite(o, own[at].Op) }); i >= 0 && l.Project.ID != project.ID {
				copies = append(copies, Copy{Project: l.Project, Op: l.Suggestions[i]})
			}
		}
		origin, err := projector.OriginOf(op)
		if err != nil {
			return err
		}
		each, err := r.Answers(ctx, copies, origin.By)
		if err != nil {
			return err
		}
		for _, part := range each {
			answer := part.Batch.Ops[0]
			if answer.ID <= last {
				answer.ID = workspace.NewOpID(answer.At, last)
			}
			last = answer.ID
			into := answers[part.Project.ID]
			if into == nil {
				into = &Part{Project: part.Project, Batch: Batch{brings: true}}
				answers[part.Project.ID] = into
				parts = append(parts, into)
			}
			into.Batch.Ops = append(into.Batch.Ops, answer)
		}
	}
	out := make([]Part, len(parts))
	for i, part := range parts {
		out[i] = *part
	}
	_, err = AdmitAnswer(ctx, tx, p, out)
	return err
}

// AdmitOver admits one answer that build makes of what the logs of projectID's
// workspace hold, under the workspace's lock (AdmitAnswer).
func AdmitOver(ctx context.Context, tx platstore.ContextTx, p principal.Principal, projectID string, build func(*Shared) ([]Part, error)) ([]contextop.Judged, error) {
	if err := tx.LockWorkspace(ctx, projectID); err != nil {
		return nil, err
	}
	logs, err := ReadShared(ctx, tx, projectID)
	if err != nil {
		return nil, err
	}
	parts, err := build(logs)
	if err != nil {
		return nil, err
	}
	return AdmitAnswer(ctx, tx, p, parts)
}
