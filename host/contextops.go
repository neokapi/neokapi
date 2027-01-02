// Context operations: the history of how a project's context came to be, and
// the one API every surface drives it through.
//
// A project starts with no terms, no voice rules and an empty content memory.
// What it knows accumulates out of ordinary work, and each step is recorded:
// an observation, a correction someone made, what a person imported, and a
// person's decision about each. core/contextop owns the vocabulary and the
// append-only log; this file is what the CLI, the agent tools and the desktop
// call.
//
// Checks report a suggestion from the moment it is recorded, and it binds only
// once a person keeps it. Until then it reports and never fails.
//
// Keeping writes the rule where the existing subsystems already read it:
// through the same appliers `kapi apply` uses, into the project's terms store
// or content memory. The log is the history, not a second home for the rule.
//
// Every transition goes through core/contextop's policy. An agent may observe
// and record a correction, and withdraw its own suggestion in the session that
// recorded it; only a person keeps, edits, drops or widens a rule, or resets
// the context.
//
// A caller that states an actor kind is taken at its word: the MCP tools state
// the agent, and the desktop states the person. A request that states none came
// from a command line, where the environment answers
// (host/contextactor.go).
//
// Every request names its project the same way (contextOps): by the recipe
// path of a checkout, or by the workspace key a project is registered under. A
// project registered from another machine has its log, its terms and its
// content memory in this workspace and none of its files, and the key is how
// a surface reads and decides on it here.
package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// ContextOperation is one recorded change to a project's context, as a surface
// shows it.
type ContextOperation struct {
	contextop.Record
	// Landed names what a keep wrote and where, or what a contest took out of
	// force, empty for every other operation. It is the assetResult detail from
	// the applier that wrote it.
	Landed string `json:"landed,omitempty"`
	// Caught counts, for a check run, the failing findings the session's
	// previous run reported that this run no longer finds on the same file
	// (host/hookoutcomes.go). It is read from the log, never stored.
	Caught int `json:"caught,omitempty"`
	// AlsoAsked are the other forms of its words that the question about a new
	// suggestion asks a person about (WithAskedForms). They are no part of the
	// suggestion.
	AlsoAsked []profile.FormOffer `json:"also_asked,omitempty"`
}

// ContextOperationList is what `kapi context log` prints.
type ContextOperationList struct {
	// Project is the project the log was read for.
	Project string `json:"project,omitempty"`
	// Operations are the matching operations, newest first.
	Operations []ContextOperation `json:"operations"`

	// limit is how many operations the text form lists; zero lists every one.
	limit int
}

// WithTextLimit returns the list with the number of operations its text form
// lists (output.TextLimit); zero lists every one. The structured forms are
// unaffected.
func (l ContextOperationList) WithTextLimit(n int) ContextOperationList {
	l.limit = n
	return l
}

// ContextObserveRequest records something somebody found: a fact in prose,
// or, with Term, the form the project uses for a word and the forms it avoids.
type ContextObserveRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor optypes.Actor
	// Project is the recipe path of the project the observation is about.
	Project string
	// Text is the fact, in the actor's own words.
	Text string
	// Term is the form the project uses for a word. With it the observation
	// states a term rule: write Term, and avoid InsteadOf and the variants
	// contextop.AvoidedForms derives from it.
	Term string
	// InsteadOf are forms the project avoids for Term.
	InsteadOf []string
	// Evidence is where it was seen.
	Evidence []optypes.Evidence
	// Point narrows where the observation holds, axis by axis, within the
	// point its evidence resolves to (narrowScope).
	Point map[string]string
	// ValidFrom and ValidTo bound how long it holds: a bare date or an
	// RFC3339 instant each, valid_from inclusive and valid_to exclusive.
	ValidFrom string
	ValidTo   string
	// Import marks an observation that records context arriving from
	// elsewhere, such as a workspace's terminology on a pull. The record is
	// provenance (contextop.Record.Provenance): the log keeps it, and no
	// reader offers it as a rule to keep.
	Import *contextop.ImportSource
}

// ContextCorrectRequest records that someone changed wording at a location. A
// correction is evidence first; Suggest asks for the rule it implies to be
// recorded with it.
type ContextCorrectRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor optypes.Actor
	// Project is the recipe path of the project the correction is in.
	Project string
	// From is the wording that was there and To is what replaced it.
	From string
	To   string
	// Evidence is where the change was made.
	Evidence []optypes.Evidence
	// Suggest carries the correction into a suggested term rule, so the next
	// use of the old wording is reported. Without it the correction is recorded
	// as evidence and nothing else.
	Suggest bool
	// Advisory makes the suggested rule report without failing a check once a
	// person keeps it. Unset, an established rule fails.
	Advisory bool
	// Note is whatever the actor wants to say about it.
	Note string
	// Point narrows where the suggested rule holds, within the point its
	// evidence resolves to (narrowScope).
	Point map[string]string
	// ValidFrom and ValidTo bound how long the suggested rule holds.
	ValidFrom string
	ValidTo   string
}

// ContextLogRequest narrows a reading of a project's context history.
type ContextLogRequest struct {
	// Project is the recipe path, or the workspace key of a project with no
	// checkout on this machine. Empty resolves the project the way every other
	// command does.
	Project string
	// AllProjects reads every project in the workspace instead, for a surface
	// that shows the workspace's whole feed. Project is then left unread.
	AllProjects bool
	// Session narrows to one agent session.
	Session string
	// Status narrows to one status: suggested, established, contested,
	// withdrawn, dropped or reset.
	Status optypes.Status
	// Actor narrows to one actor, by name or by kind.
	Actor string
	// Since drops everything older.
	Since time.Time
	// Subjects narrows to the operations that carry a rule or a fact of their
	// own, leaving out the decisions about them.
	Subjects bool
	// Kinds narrows to particular operation kinds. Empty reads every kind.
	Kinds []contextop.Kind
	// Limit keeps the most recent N. Zero keeps them all.
	Limit int
	// ID narrows to one rule or fact and every operation that acted on it: its
	// history, as Explore's detail pane shows it. An id, or an unambiguous
	// start of one, naming a decision reaches the rule it was about.
	ID string
}

// ContextKeepRequest establishes suggestions: the ones IDs names, or everything
// one session suggested. One suggestion may be edited and widened as it is
// kept.
type ContextKeepRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor optypes.Actor
	// Project is the recipe path, or the workspace key of a project with no
	// checkout on this machine.
	Project string
	// ID names one operation to keep, and IDs several; both may be given.
	// Naming a decision about a rule reaches the rule.
	ID  string
	IDs []string
	// Revision is the revision of the change to a voice that the one id names,
	// as the person was shown it (rulesview.VoiceQuestion). Empty accepts the
	// change as it is now.
	Revision string
	// Session keeps everything one session suggested that nothing disagrees
	// with, in place of IDs. A change to a voice is left waiting: a person
	// accepts it with its fields in view.
	Session string
	// Replacement, when set, replaces what the rule says to write instead. It
	// edits one rule, so it takes one id.
	Replacement string
	// Forms are the answers about the other forms of the rules' words, by the id
	// of the suggestion. A rule with none is kept for its words alone.
	Forms map[string]rulesview.FormAnswer
	// OnlyWord keeps each rule for its words alone, and none of their other
	// forms is offered again.
	OnlyWord bool
	// Advisory, when set, replaces whether the rule only reports (true) or
	// fails a check (false).
	Advisory *bool
	// WidenTo widens the rule as it is kept: "workspace" puts it in force in
	// every project, and an axis name drops that axis from the rule's point so
	// it answers more widely.
	WidenTo string
	// ValidFrom and ValidTo set the rule's lifetime as it is kept: a bare
	// date or an RFC3339 instant each. The window is written onto the term the
	// rule lands as, so checks, retrieval and drafting stop reading it at the
	// same instant.
	ValidFrom string
	ValidTo   string
	// Note is whatever the person wants to say about the decision.
	Note string
}

// ContextKeepResult is what keeping did.
type ContextKeepResult struct {
	// Kept are the keep operations recorded, one per suggestion.
	Kept []ContextOperation `json:"kept"`
	// Skipped are the suggestions a session keep left alone, with the reason:
	// a contested suggestion waits for a person to choose.
	Skipped []ContextKeepSkip `json:"skipped,omitempty"`
}

// ContextKeepSkip is one suggestion a keep left alone.
type ContextKeepSkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// ContextDropRequest sets a suggestion aside. Only a person drops; the author
// of a suggestion withdraws it instead.
type ContextDropRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor   optypes.Actor
	Project string
	ID      string
	Note    string
}

// ContextWithdrawRequest takes back a suggestion its author recorded, in the
// session that recorded it.
type ContextWithdrawRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor   optypes.Actor
	Project string
	ID      string
	Note    string
}

// ContextWidenRequest moves an established rule to a broader point.
type ContextWidenRequest struct {
	// Actor is who is acting. An empty Kind is a command line, where the
	// environment answers (host/contextactor.go).
	Actor   optypes.Actor
	Project string
	ID      string
	// To is "workspace", or the name of a coordinate axis the rule should stop
	// being specific about.
	To   string
	Note string
}

// ContextSessionRequest asks what one session did.
type ContextSessionRequest struct {
	Project string
	Session string
}

// WidenToWorkspace is the scope that puts a rule in force in every project of
// the workspace.
const WidenToWorkspace = rulesview.WidenToWorkspace

// WidenToProject is the scope that puts a rule settled under one profile in
// force under every profile of its project.
const WidenToProject = "project"

// ContextWidenOptions are the widenings open to an established subject at
// scope (rulesview.WidenOptions).
func ContextWidenOptions(subject optypes.SubjectKind, scope contextop.Scope) []string {
	return rulesview.WidenOptions(subject, scope)
}

// ContextLogSessionSelf is the value ContextLogRequest.Session takes for the
// session this run records under. An agent that reached kapi from a shell
// learns its session from the environment rather than from a flag, so this is
// how it reads its own work back without being told the id.
const ContextLogSessionSelf = "this"

// actorFor resolves who a request belongs to and folds the resolution into the
// note the operation carries.
//
// A caller that states a kind is taken at its word, and states its own session
// where it has one: the MCP tools do both. An empty kind is a command line,
// where the environment answers and the session is noted here, so the desktop
// feed and `kapi context log --session` see one kind of agent session whichever
// surface recorded it.
func (s *contextOpsSession) actorFor(ctx context.Context, stated optypes.Actor, note string) (optypes.Actor, string, error) {
	if stated.Kind != "" {
		return stated, note, nil
	}
	resolved, err := s.app.commandActor()
	if err != nil {
		return optypes.Actor{}, "", err
	}
	s.noteAgentSession(ctx, resolved.Actor)
	return resolved.Actor, note, nil
}

// noteAgentSession records that an agent is at work in this project.
//
// Every failure is swallowed, for the reason NoteMCPSession gives: the note is
// something the workspace offers other surfaces, and an agent mid-task has
// nothing to do about a workspace that will not take one.
func (s *contextOpsSession) noteAgentSession(ctx context.Context, actor optypes.Actor) {
	if actor.Kind != optypes.ActorAgent || actor.Session == "" {
		return
	}
	ws, err := s.app.Workspace(ctx)
	if err != nil || ws == nil {
		return
	}
	now := time.Now().UTC()
	_ = ws.NoteAgentSession(ctx, workspace.AgentSession{
		ID:       actor.Session,
		Project:  s.key,
		Agent:    actor.Name,
		Started:  now,
		LastSeen: now,
	})
}

// teachRefusal answers a policy refusal with what to do instead.
//
// The reader is almost always an agent mid-task, and the useful next move is
// to put the suggestions in front of the person rather than to try the command
// again.
func teachRefusal(err error) error {
	if err == nil || !errors.Is(err, contextop.ErrRefused) {
		return err
	}
	return fmt.Errorf("%w\ndeciding belongs to the person working here: "+
		"ask them to run `kapi context review`, which walks through what is waiting", err)
}

// teachRefusalTo answers a refusal addressed to whoever was refused. An agent
// is told to put the decision in front of the person; a person is the one who
// decides, and is told how to set the operation aside themselves.
func teachRefusalTo(err error, actor optypes.Actor, id string) error {
	if err == nil || !errors.Is(err, contextop.ErrRefused) || actor.Kind != optypes.ActorPerson {
		return teachRefusal(err)
	}
	return fmt.Errorf("%w\nto set aside what someone else recorded, drop it: `kapi context review --drop %s`",
		err, contextop.ShortID(id))
}

// RecordContextObservation records something somebody found. A fact in
// prose implies no rule; an observation naming a term states a term rule that
// is reported from this moment and binds once a person keeps it.
func (a *App) RecordContextObservation(ctx context.Context, req ContextObserveRequest) (ContextOperation, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextOperation{}, err
	}
	defer s.refreshRulesFiles(ctx)
	if err := webEvidence(req.Evidence); err != nil {
		return ContextOperation{}, err
	}
	if req.Evidence, err = s.evidenceInProject(req.Evidence); err != nil {
		return ContextOperation{}, err
	}
	subject, err := observedSubject(req)
	if err != nil {
		return ContextOperation{}, err
	}
	if err := s.observedInFiles(ctx, subject, req.Evidence); err != nil {
		return ContextOperation{}, err
	}
	if subject.Term != nil {
		if err := s.entriesContradict(ctx, *subject.Term, req.Evidence, "observation"); err != nil {
			return ContextOperation{}, err
		}
	}
	actor, note, err := s.actorFor(ctx, req.Actor, "")
	if err != nil {
		return ContextOperation{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	// A word and its plural are recorded as one word with its plural, as the question states them.
	observed, _ := rulesview.AsAsked(contextop.Record{
		Actor:    actor,
		Kind:     contextop.KindObserve,
		Subject:  subject,
		Evidence: s.withBlocks(ctx, req.Evidence),
		Note:     note,
		Import:   req.Import,
	}, model.LocaleID(s.sourceLocale()))
	stamped := s.stamp(observed, req.Evidence)
	if stamped.Scope, err = s.submittedScope(stamped.Scope, req.Point, req.ValidFrom, req.ValidTo); err != nil {
		return ContextOperation{}, err
	}
	return s.appendObservation(ctx, stamped)
}

// appendObservation records an observation the session has stamped and
// settles what recording it changed. Every observation reaches the log here:
// a note from `kapi context note`, an agent's context_note, and what the
// suggestions pass files (SuggestFromFiles).
func (s *contextOpsSession) appendObservation(ctx context.Context, stamped contextop.Record) (ContextOperation, error) {
	before, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return ContextOperation{}, err
	}
	record, err := s.ledger.Append(ctx, stamped)
	if err != nil {
		return ContextOperation{}, teachRefusal(err)
	}
	return s.settled(ctx, record, before)
}

// webEvidence refuses evidence naming a URL that is not an http or https page.
// Every surface that shows evidence offers its URL as a link, and an agent
// records evidence, so a javascript: or data: URL must stop at the log.
func webEvidence(evidence []optypes.Evidence) error {
	for _, e := range evidence {
		if e.URL == "" {
			continue
		}
		u, err := url.Parse(e.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("evidence URL %q is not a web page: name an http or https address, or give the path of a file in the project", e.URL)
		}
	}
	return nil
}

// observedSubject reads what an observation states: a term rule when it names a
// term, and a note otherwise.
func observedSubject(req ContextObserveRequest) (optypes.Subject, error) {
	text := strings.TrimSpace(req.Text)
	term := strings.TrimSpace(req.Term)
	if term == "" {
		if len(req.InsteadOf) > 0 {
			return optypes.Subject{}, errors.New("the forms to avoid need the form the project uses: give it as the term")
		}
		if text == "" {
			return optypes.Subject{}, errors.New("an observation needs a text or a term")
		}
		return optypes.Subject{Kind: optypes.SubjectNote, Text: text}, nil
	}
	for _, form := range req.InsteadOf {
		if describesTerm(term, form) {
			return optypes.Subject{}, fmt.Errorf("%q contains the term %q with more words: give the form writers write in its place, "+
				"such as a split, hyphenated or differently spelled form, or describe what you saw in text", form, term)
		}
	}
	rule := contextop.ObservedRule(term, req.InsteadOf)
	if rule.Replacement == "" {
		// The term is the form the project uses. With nothing to avoid, the
		// rule would hold that form alone, which reads as a word to avoid and
		// would flag the project's own spelling of it. What the observation
		// says in text is recorded as a note instead.
		if text != "" {
			return optypes.Subject{Kind: optypes.SubjectNote, Text: text}, nil
		}
		return optypes.Subject{}, fmt.Errorf("%q is the form the project uses, and the forms to avoid are missing: "+
			"give the spellings writers get wrong in instead_of (--instead-of), such as a split, hyphenated "+
			"or differently cased form, or describe what you saw in text, which is recorded as a note", term)
	}
	return optypes.Subject{Kind: optypes.SubjectTerm, Term: &rule, Text: text}, nil
}

// describesTerm reports whether an avoided form is a description of the term
// rather than a form of it: the term with two or more words added, as
// "Harbor Help product name variant" is of "Harbor Help".
func describesTerm(term, form string) bool {
	t, f := strings.ToLower(strings.TrimSpace(term)), strings.ToLower(strings.TrimSpace(form))
	return t != "" && strings.Contains(f, t) && len(strings.Fields(f))-len(strings.Fields(t)) >= 2
}

// maxObservedFile bounds the size of a file whose bytes an observation's
// evidence is looked for in.
const maxObservedFile = 8 << 20

// observedInFiles refuses a term observation whose evidence names a file of
// the project in which neither the term nor a form it avoids can be seen:
// what the observation says was seen there is not there.
//
// A file holds a form when its bytes do, or when the text of its blocks does
// as a read shows it, so a term in a compressed format, spelled with a
// character reference or an escape, or split by an inline code counts. Case
// and runs of white space are ignored, so a term a writer wrapped across two
// lines counts too. A file no reader opens, or that lies outside the project,
// is passed over.
func (s *contextOpsSession) observedInFiles(ctx context.Context, subject optypes.Subject, evidence []optypes.Evidence) error {
	if subject.Kind != optypes.SubjectTerm || subject.Term == nil || s.root == "" {
		return nil
	}
	var forms []string
	for _, f := range append([]string{subject.Term.Replacement, subject.Term.Term}, subject.Term.Forms...) {
		if f = foldedText(f); f != "" {
			forms = append(forms, f)
		}
	}
	if len(forms) == 0 {
		return nil
	}
	for _, e := range evidence {
		if e.Path == "" || filepath.IsAbs(e.Path) {
			continue
		}
		path := filepath.Join(s.root, filepath.FromSlash(e.Path))
		rel, err := filepath.Rel(s.root, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		holds, err := fileHoldsAnyForm(s.root, path, forms)
		if err != nil {
			continue
		}
		if holds {
			continue
		}
		seen, read := s.blocksHoldForm(ctx, filepath.ToSlash(rel), forms)
		if !read || seen {
			continue
		}
		return fmt.Errorf("%s contains neither %q nor a form it avoids, so the observation was not seen there: "+
			"name the file you saw it in, or record what you know in text", e.Path, subject.Term.Replacement)
	}
	return nil
}

// fileHoldsAnyForm reports whether the file at path, read through root, holds
// one of forms. A file that is not a regular file beneath root, such as a
// link that leads out of the project, is an error. A file larger than
// maxObservedFile is not read and holds none.
func fileHoldsAnyForm(root, path string, forms []string) (bool, error) {
	f, err := rootpath.OpenRegular(root, path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > maxObservedFile {
		return false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxObservedFile))
	if err != nil {
		return false, nil
	}
	return holdsAnyForm(string(data), forms), nil
}

// blocksHoldForm reports whether the text of a block of the project's file at
// rel, an edition the file holds or a branch of a plural or select, holds one
// of forms, which are folded (foldedText). read is false when no reader opens
// the file.
func (s *contextOpsSession) blocksHoldForm(ctx context.Context, rel string, forms []string) (seen, read bool) {
	if !s.checkedOut() {
		return false, false
	}
	svc, err := s.app.ChangeService(ctx, ChangeServiceOptions{Project: s.recipe, Origin: "context"})
	if err != nil {
		return false, false
	}
	holds := func(text string) bool {
		// An inline code has no width in a find, and a writer may also have
		// put one between two words, as a line break.
		return holdsAnyForm(placeholderTokenRe.ReplaceAllString(text, ""), forms) ||
			holdsAnyForm(placeholderTokenRe.ReplaceAllString(text, " "), forms)
	}
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: rel, OwnEdition: true}, func(_ *model.Block, b change.BlockRead) error {
		texts := []string{b.Text}
		for _, ed := range b.Editions {
			texts = append(texts, ed.Text)
		}
		for _, st := range b.Structures {
			for _, branch := range st.Branches {
				texts = append(texts, branch)
			}
		}
		if slices.ContainsFunc(texts, holds) {
			seen = true
			return change.ErrStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, change.ErrStop) {
		return false, false
	}
	return seen, true
}

// placeholderTokenRe matches an inline code's token in placeholder text.
var placeholderTokenRe = regexp.MustCompile(`<x id="[^"]*"/>`)

// foldedText is text with its case folded and each run of white space a
// single space, for a comparison that ignores both.
func foldedText(text string) string {
	return strings.Join(strings.Fields(strings.ToLower(text)), " ")
}

// holdsAnyForm reports whether text, folded, holds one of forms, which are
// folded already.
func holdsAnyForm(text string, forms []string) bool {
	body := foldedText(text)
	return slices.ContainsFunc(forms, func(f string) bool { return strings.Contains(body, f) })
}

// withBlocks is evidence with the block of each quote that names its file and
// no block: the one block of the file that holds the quote. A quote that none
// holds, or several do, keeps no block. Call it once the evidence has been
// weighed, because entriesContradict weighs the blocks the caller named.
func (s *contextOpsSession) withBlocks(ctx context.Context, evidence []optypes.Evidence) []optypes.Evidence {
	out := slices.Clone(evidence)
	for i, e := range out {
		if e.Path == "" || e.Quote == "" || e.Unit != "" || !s.checkedOut() {
			continue
		}
		svc, err := s.app.ChangeService(ctx, ChangeServiceOptions{Project: s.recipe, Origin: "context"})
		if err != nil {
			return out
		}
		var holding []string
		_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: e.Path, OwnEdition: true}, func(b *model.Block, r change.BlockRead) error {
			if rulesview.Quotes(b.SourceText(), e.Quote) {
				holding = append(holding, r.Ref.Block)
			}
			if len(holding) > 1 {
				return change.ErrStop
			}
			return nil
		})
		if err == nil && len(holding) == 1 {
			out[i].Unit = holding[0]
		}
	}
	return out
}

// maxContradictionPages bounds how much of a file entriesContradict reads.
const maxContradictionPages = 10

// entriesContradict refuses a term rule recorded from one entry of a file
// when another entry of the same file holds the form the rule avoids: a rule
// for the whole file would report that entry, which the change left as it
// was. Book is "Bestill" on a button and "Bok" in a library, and a rule made
// at the button would call the library wrong. Only evidence that names a
// block is weighed, against the file's blocks and the editions it holds.
func (s *contextOpsSession) entriesContradict(ctx context.Context, rule profile.TermRule, evidence []optypes.Evidence, what string) error {
	re := rulesview.FormMatcher(append([]string{rule.Term}, rule.Forms...), rule.MatchesCase())
	if re == nil {
		return nil
	}
	for _, e := range evidence {
		if e.Path == "" || e.Unit == "" {
			continue
		}
		others := s.entriesHolding(ctx, e.Path, e.Unit, re)
		if len(others) == 0 {
			continue
		}
		const named = 3
		list := strings.Join(others[:min(len(others), named)], ", ")
		if len(others) > named {
			list += fmt.Sprintf(" and %d more", len(others)-named)
		}
		return fmt.Errorf("%s contains %q at %s as well as at %s, so a rule against it would report %s, which the change left as it was: "+
			"record the %s without the rule (it keeps the entry it was made at), and write in a note which entries the wording belongs to",
			e.Path, rule.Term, list, e.Unit, list, what)
	}
	return nil
}

// entriesHolding lists the blocks of the project's file at rel, other than
// except, whose text or an edition the file holds matches re. A file the
// project cannot read lists none, and a project with no checkout has none to
// read.
func (s *contextOpsSession) entriesHolding(ctx context.Context, rel, except string, re *regexp.Regexp) []string {
	if !s.checkedOut() {
		return nil
	}
	svc, err := s.app.ChangeService(ctx, ChangeServiceOptions{Project: s.recipe, Origin: "context"})
	if err != nil {
		return nil
	}
	var out []string
	req := change.ReadRequest{Doc: rel, Limit: change.MaxReadLimit, OwnEdition: true}
	for range maxContradictionPages {
		page, err := svc.Read(ctx, req)
		if err != nil {
			return out
		}
		for _, b := range page.Blocks {
			if b.Ref.Block == except {
				continue
			}
			hit := re.MatchString(b.Text)
			for _, ed := range b.Editions {
				hit = hit || re.MatchString(ed.Text)
			}
			if hit {
				out = append(out, b.Ref.Block)
			}
		}
		if page.Next == "" {
			return out
		}
		req.Cursor = page.Next
	}
	return out
}

// RecordContextCorrection records wording somebody changed, and, when asked,
// the suggested rule that change implies.
//
// A person's correction that reverses an established rule contests the rule,
// which is then reported instead of binding, so the person's own edit never fails
// their build. The rule is taken out of the store it was written to until a
// person keeps it again or sets the correction aside.
func (a *App) RecordContextCorrection(ctx context.Context, req ContextCorrectRequest) (ContextOperation, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextOperation{}, err
	}
	defer s.refreshRulesFiles(ctx)
	if req.From == "" || req.To == "" {
		return ContextOperation{}, errors.New("a correction needs the wording that was there and the wording that replaced it")
	}
	if err := webEvidence(req.Evidence); err != nil {
		return ContextOperation{}, err
	}
	if req.Evidence, err = s.evidenceInProject(req.Evidence); err != nil {
		return ContextOperation{}, err
	}
	actor, note, err := s.actorFor(ctx, req.Actor, req.Note)
	if err != nil {
		return ContextOperation{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	record := contextop.Record{
		Actor:      actor,
		Kind:       contextop.KindCorrect,
		Correction: &contextop.Correction{From: req.From, To: req.To},
		Evidence:   s.withBlocks(ctx, req.Evidence),
		Note:       note,
	}
	if req.Suggest {
		rule := &profile.TermRule{
			Term:        req.From,
			Replacement: req.To,
			Advisory:    req.Advisory,
			Note:        req.Note,
		}
		if err := s.entriesContradict(ctx, *rule, req.Evidence, "correction"); err != nil {
			return ContextOperation{}, err
		}
		record.Subject = optypes.Subject{Kind: optypes.SubjectTerm, Term: rule}
	}
	stamped := s.stamp(record, req.Evidence)
	if stamped.Scope, err = s.submittedScope(stamped.Scope, req.Point, req.ValidFrom, req.ValidTo); err != nil {
		return ContextOperation{}, err
	}
	before, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return ContextOperation{}, err
	}
	written, err := s.ledger.Append(ctx, stamped)
	if err != nil {
		return ContextOperation{}, teachRefusal(err)
	}
	return s.settled(ctx, written, before)
}

// ContextOperations reads a project's context history, newest first, or that of
// every project the workspace registers when the request asks for all of them.
func (a *App) ContextOperations(ctx context.Context, req ContextLogRequest) (ContextOperationList, error) {
	var (
		ledger *contextop.Ledger
		key    workspace.ProjectKey
		// held is set for a read of every project.
		held map[workspace.ProjectKey]bool
	)
	if req.AllProjects {
		ws, err := a.Workspace(ctx)
		if err != nil {
			return ContextOperationList{}, err
		}
		ledger = a.contextLedger(ctx, ws)
		if held, err = heldProjects(ctx, ws); err != nil {
			return ContextOperationList{}, err
		}
	} else {
		s, err := a.contextOps(ctx, req.Project)
		if err != nil {
			return ContextOperationList{}, err
		}
		ledger, key = s.ledger, s.key
	}
	session, err := a.logSession(req.Session)
	if err != nil {
		return ContextOperationList{}, err
	}
	filter := contextop.Filter{
		Project:  key,
		Session:  session,
		Status:   req.Status,
		Actor:    req.Actor,
		Since:    req.Since,
		Subjects: req.Subjects,
		Kinds:    req.Kinds,
		Limit:    req.Limit,
	}
	if req.ID != "" || held != nil {
		// The limit applies to the rule's own history, or to the projects the
		// workspace holds, not to the log they are read from.
		filter.Limit = 0
	}
	records, err := ledger.Records(ctx, filter)
	if err != nil {
		return ContextOperationList{}, err
	}
	if held != nil {
		records = recordsOfHeld(records, held)
		if req.ID == "" && req.Limit > 0 && len(records) > req.Limit {
			records = records[:req.Limit]
		}
	}
	if req.ID != "" {
		subject, serr := ledger.Subject(ctx, req.ID)
		if serr != nil {
			return ContextOperationList{}, serr
		}
		// The rule, every operation that names it, and a reset that starts
		// at it.
		kept := records[:0]
		for _, r := range records {
			if r.ID == subject.ID || r.Target == subject.ID || r.Before == subject.ID {
				kept = append(kept, r)
			}
		}
		records = kept
		if req.Limit > 0 && len(records) > req.Limit {
			records = records[:req.Limit]
		}
	}
	runs := records
	if req.narrows() {
		if runs, err = checkRunsOf(ctx, ledger, key, records); err != nil {
			return ContextOperationList{}, err
		}
	}
	caught := runsCaught(runs)
	out := ContextOperationList{Project: string(key), Operations: make([]ContextOperation, 0, len(records))}
	for _, r := range records {
		out.Operations = append(out.Operations, ContextOperation{Record: r, Caught: caught[r.ID]})
	}
	return out, nil
}

// heldProjects is the set of projects the workspace registers. The log can hold
// records of others: a folder an app opened that has no recipe yet
// (BindDraftProject), or a project that was removed.
func heldProjects(ctx context.Context, ws *workspace.Workspace) (map[workspace.ProjectKey]bool, error) {
	regs, err := ws.Projects(ctx)
	if err != nil {
		return nil, err
	}
	held := make(map[workspace.ProjectKey]bool, len(regs))
	for _, r := range regs {
		held[r.Key] = true
	}
	return held, nil
}

// recordsOfHeld leaves out the records of projects the workspace does not
// register, for a read of every project.
func recordsOfHeld(records []contextop.Record, held map[workspace.ProjectKey]bool) []contextop.Record {
	return slices.DeleteFunc(records, func(r contextop.Record) bool { return r.Project != "" && !held[r.Project] })
}

// narrows reports whether the request can leave out operations of the kinds it
// asks for.
func (r ContextLogRequest) narrows() bool {
	return r.ID != "" || r.Session != "" || r.Status != "" || r.Actor != "" || !r.Since.IsZero() || r.Limit > 0
}

// checkRunsOf reads the check runs that say what each run in records caught.
// A run is compared with the session's previous run, which a narrowed read may
// have left out, so the project's check runs are read whole when records holds
// one.
func checkRunsOf(ctx context.Context, ledger *contextop.Ledger, key workspace.ProjectKey, records []contextop.Record) ([]contextop.Record, error) {
	if !slices.ContainsFunc(records, func(r contextop.Record) bool { return r.Kind == contextop.KindCheck }) {
		return nil, nil
	}
	return ledger.Records(ctx, contextop.Filter{Project: key, Kinds: []contextop.Kind{contextop.KindCheck}})
}

// logSession reads the session a log request narrows to, answering
// ContextLogSessionSelf with the session this run records under.
func (a *App) logSession(session string) (string, error) {
	if session != ContextLogSessionSelf {
		return session, nil
	}
	resolved, err := a.commandActor()
	if err != nil {
		return "", err
	}
	if resolved.Actor.Session == "" {
		return "", fmt.Errorf(
			"%q is the session an agent run records under, and this one is a %s with no session: name a session id, or leave --session out",
			ContextLogSessionSelf, resolved.Actor.Kind)
	}
	return resolved.Actor.Session, nil
}

// KeepContextOperations establishes suggestions.
//
// It records a keep for each, with whatever edits and widening the person
// asked for, and then writes the rule where the subsystems read it: a term into
// the project's terms store, a content-memory pair into the content memory. A
// rule widened to the workspace goes into the workspace's own rule store
// instead, because no project owns it.
//
// A contested suggestion is kept only once a person has chosen: naming one
// explicitly is refused with the other side named, and a session keep leaves
// it for later and says so. A contested established rule is a person's own rule
// that a later correction reversed, and keeping it again is the choice.
func (a *App) KeepContextOperations(ctx context.Context, req ContextKeepRequest) (ContextKeepResult, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextKeepResult{}, err
	}
	defer s.refreshRulesFiles(ctx)
	if req.ID != "" {
		req.IDs = append([]string{req.ID}, req.IDs...)
	}
	if (len(req.IDs) == 0) == (req.Session == "") {
		return ContextKeepResult{}, errors.New("keep takes operations or a session: give one of the two")
	}
	if req.Replacement != "" && len(req.IDs) != 1 {
		return ContextKeepResult{}, errors.New("changing the rule as it is kept edits one rule: name one operation")
	}
	if _, _, err := ruleWindow(req.ValidFrom, req.ValidTo); err != nil {
		return ContextKeepResult{}, err
	}

	waiting, err := s.waiting(ctx)
	if err != nil {
		return ContextKeepResult{}, err
	}
	var out ContextKeepResult
	var targets []contextop.Record
	if req.Session != "" {
		held, herr := s.ledger.Records(ctx, contextop.Filter{Session: req.Session, Subjects: true})
		if herr != nil {
			return ContextKeepResult{}, herr
		}
		// Oldest first, so the keeps read in the order the session worked.
		for _, r := range slices.Backward(held) {
			switch {
			case r.Actor.Session != req.Session || r.Established || !r.Status.Advisory() || r.Provenance():
			case r.Status == optypes.StatusContested:
				out.Skipped = append(out.Skipped, ContextKeepSkip{ID: r.ID, Reason: contestedReason(r)})
			default:
				if voice, ok, verr := waiting.Accept(r); ok {
					reason := verr
					if voice != nil {
						reason = fmt.Errorf("it changes the voice %q, which is accepted on its own", voice.Name)
					}
					out.Skipped = append(out.Skipped, ContextKeepSkip{ID: r.ID, Reason: reason.Error()})
					continue
				}
				targets = append(targets, r)
			}
		}
	} else {
		for _, id := range req.IDs {
			target, terr := s.ledger.Subject(ctx, id)
			if terr != nil {
				return ContextKeepResult{}, terr
			}
			if err := keepable(target); err != nil {
				return ContextKeepResult{}, err
			}
			targets = append(targets, target)
		}
	}

	actor, note, err := s.actorFor(ctx, req.Actor, req.Note)
	if err != nil {
		return ContextKeepResult{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	kept := map[string]bool{}
	for _, target := range targets {
		// A suggestion said more than once is kept once, by its first record.
		if first := waiting.ID(target.ID); first != target.ID {
			if target, err = s.ledger.Subject(ctx, first); err != nil {
				return out, err
			}
		}
		if kept[target.ID] {
			continue
		}
		kept[target.ID] = true
		op, kerr := s.keep(ctx, actor, note, target, req, waiting)
		if kerr != nil {
			return out, kerr
		}
		out.Kept = append(out.Kept, op)
	}
	return out, nil
}

// KeepContextOperation keeps one suggestion and returns the keep it recorded,
// for a surface that decides one entry at a time.
func (a *App) KeepContextOperation(ctx context.Context, req ContextKeepRequest) (ContextOperation, error) {
	if req.Session != "" || len(req.IDs)+btoi(req.ID != "") != 1 {
		return ContextOperation{}, errors.New("keep one operation: name exactly one id")
	}
	res, err := a.KeepContextOperations(ctx, req)
	if err != nil {
		return ContextOperation{}, err
	}
	return res.Kept[0], nil
}

// btoi counts a condition as one.
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// keepable refuses a keep a person has not chosen yet, and one of a subject
// nothing answers for any more.
func keepable(r contextop.Record) error {
	switch {
	case r.Status == optypes.StatusContested && !r.Established && !r.ContestedByEvidence():
		return fmt.Errorf("operation %s cannot be kept yet: %s. Choose it with `kapi context review --choose %s`, which sets the other side aside",
			contextop.ShortID(r.ID), contestedReason(r), contextop.ShortID(r.ID))
	case !r.Status.Answers():
		return fmt.Errorf("operation %s is %s: record it again to keep it", contextop.ShortID(r.ID), r.Status)
	}
	return nil
}

// contestedReason names the other side of a disagreement.
func contestedReason(r contextop.Record) string {
	others := make([]string, len(r.ContestedBy))
	for i, id := range r.ContestedBy {
		others[i] = "#" + contextop.ShortID(id)
	}
	return "it is contested by " + strings.Join(others, ", ")
}

// keep records one keep and lands the rule it establishes, or the change to a
// voice it accepts. The records that say the same thing are settled with it.
func (s *contextOpsSession) keep(ctx context.Context, actor optypes.Actor, note string, target contextop.Record, req ContextKeepRequest, waiting rulesview.Waiting) (ContextOperation, error) {
	voice, editsVoice, err := waiting.Accept(target)
	if err == nil && editsVoice && req.Revision != "" {
		err = voice.Shown(req.Revision)
	}
	if err != nil {
		return ContextOperation{}, fmt.Errorf("operation %s cannot be kept: %w", contextop.ShortID(target.ID), err)
	}
	keep := contextop.Record{
		Actor:   actor,
		Kind:    contextop.KindKeep,
		Target:  target.ID,
		Project: target.Project,
		Note:    note,
		Scope:   target.Scope,
	}
	again := make([]contextop.Record, 0, len(waiting.Others(target.ID)))
	for _, id := range waiting.Others(target.ID) {
		same, err := s.ledger.Get(ctx, id)
		if err != nil {
			return ContextOperation{}, err
		}
		again = append(again, same)
	}
	if kept, changed := rulesview.AsKept(target, again, model.LocaleID(s.sourceLocale())); changed {
		keep.Subject, target.Subject = kept.Subject, kept.Subject
	}
	if edited, changed := rulesview.EditSubject(target.Subject, req.Replacement, req.Advisory); changed {
		keep.Subject = edited
		target.Subject = edited
	}
	forms := req.Forms[target.ID]
	if req.OnlyWord {
		if target.Established {
			return ContextOperation{}, fmt.Errorf("--only-word decides about a suggestion, and #%s is a rule already", contextop.ShortID(target.ID))
		}
		forms = rulesview.FormAnswer{Exact: true}
	}
	if answered, changed := rulesview.WithForms(target.Subject, model.LocaleID(s.sourceLocale()), forms); changed {
		keep.Subject = answered
		target.Subject = answered
	}
	if req.WidenTo != "" {
		widened, werr := widenScope(target, req.WidenTo)
		if werr != nil {
			return ContextOperation{}, werr
		}
		keep.Scope, target.Scope = widened, widened
	}
	if req.ValidFrom != "" || req.ValidTo != "" {
		windowed, werr := withWindow(keep.Scope, req.ValidFrom, req.ValidTo)
		if werr != nil {
			return ContextOperation{}, werr
		}
		keep.Scope, target.Scope = windowed, windowed
	}

	// The decision is recorded before it is carried out. A write that fails
	// after the log has it leaves a keep with nothing behind it, which a person
	// can see and repeat; a write that succeeded with no record of who asked
	// for it is the thing nobody can act on.
	written, err := s.ledger.Append(ctx, keep)
	if err != nil {
		return ContextOperation{}, teachRefusal(err)
	}
	if written.Demoted {
		// Admission kept the keep as a suggestion: its actor may not
		// establish the rule, so nothing lands until a person keeps it.
		return ContextOperation{Record: written}, nil
	}
	target.Status = optypes.StatusEstablished
	var landed string
	if editsVoice {
		landed, err = s.acceptVoice(ctx, target, voice)
	} else {
		landed, err = s.landAt(ctx, target, req.WidenTo != "")
	}
	if err != nil {
		return ContextOperation{}, err
	}
	if err := s.settleOthers(ctx, actor, target.ID, waiting.Others(target.ID)); err != nil {
		return ContextOperation{}, err
	}
	return ContextOperation{Record: written, Landed: landed}, nil
}

// settleOthers sets aside the records that say the same as a suggestion a
// person just answered, each naming the one that was.
func (s *contextOpsSession) settleOthers(ctx context.Context, actor optypes.Actor, answered string, others []string) error {
	for _, id := range others {
		if _, err := s.ledger.Append(ctx, contextop.Record{
			Actor: actor, Kind: contextop.KindDrop, Target: id, Project: s.key, Because: []string{answered},
		}); err != nil {
			return teachRefusal(err)
		}
	}
	return nil
}

// widenScope moves a scope outward. "workspace" puts the rule in force in every
// project; "project" in every profile and channel of this one; any other value
// names a coordinate axis the rule stops being specific about.
//
// The steps nest. Widening to the project drops the profile the evidence was
// seen under, and with it the product and channel axes the profile derives,
// so the rule holds at every point of the project. Widening to the workspace
// drops them too, and the project. An axis no profile derives, such as a
// brand the recipe declares, stays: a rule widened from one brand's project
// holds wherever that brand does.
func widenScope(target contextop.Record, to string) (contextop.Scope, error) {
	scope := target.Scope
	switch to {
	case WidenToWorkspace:
		if scope.Level == contextop.LevelWorkspace {
			return contextop.Scope{}, errors.New("this rule already applies across the workspace")
		}
		// The workspace's rule store holds term rules, and a note in prose
		// states none, so a note holds within its project at the widest.
		if target.Subject.Kind == optypes.SubjectNote {
			return contextop.Scope{}, fmt.Errorf("a note applies within its project: widen it with --widen-to %s or past one of its axes instead", WidenToProject)
		}
		// Every project applies a workspace rule in the language it is
		// written in.
		if language := target.Subject.Language(); language != "" {
			return contextop.Scope{}, fmt.Errorf("this rule is about a word in %s, and a workspace rule applies in the language each project is written in: widen it with --widen-to %s instead", language, WidenToProject)
		}
		scope.Level = contextop.LevelWorkspace
		scope.AllProfiles = false
		scope.Coordinates = withoutProfileAxes(scope.Coordinates)
		return scope, nil
	case WidenToProject:
		if scope.Level == contextop.LevelWorkspace {
			return contextop.Scope{}, errors.New("this rule applies across the workspace, which includes the project")
		}
		narrowed := withoutProfileAxes(scope.Coordinates)
		if scope.AllProfiles || (target.Basis.Profile == "" && len(narrowed) == len(scope.Coordinates)) {
			if len(narrowed) > 0 {
				return contextop.Scope{}, staysAtItsPoint(narrowed)
			}
			return contextop.Scope{}, errors.New("this rule already applies across the project: it was settled under no profile")
		}
		scope.AllProfiles = true
		scope.Coordinates = narrowed
		return scope, nil
	}
	if _, ok := scope.Coordinates[to]; !ok {
		return contextop.Scope{}, fmt.Errorf("this rule is at no %q, so there is nothing to widen past (its point is %s)", to, scope.Describe())
	}
	widened := make(map[string]string, len(scope.Coordinates))
	for axis, value := range scope.Coordinates {
		if axis != to {
			widened[axis] = value
		}
	}
	scope.Coordinates = widened
	return scope, nil
}

// staysAtItsPoint is the refusal to widen a rule to the project when it holds
// at a point that no profile derives, such as one brand. It names the point and
// the widening past each axis.
func staysAtItsPoint(coordinates map[string]string) error {
	var point, past []string
	for _, axis := range slices.Sorted(maps.Keys(coordinates)) {
		point = append(point, axis+" "+coordinates[axis])
		past = append(past, "--widen-to "+axis)
	}
	return fmt.Errorf("this rule applies only at %s, and --widen-to %s keeps that: widen it with %s instead",
		strings.Join(point, " and "), WidenToProject, strings.Join(past, " or "))
}

// withoutProfileAxes drops the axes a profile derives (product and channel)
// from a scope's coordinates, keeping the rest.
func withoutProfileAxes(coordinates map[string]string) map[string]string {
	out := make(map[string]string, len(coordinates))
	for axis, value := range coordinates {
		if axis != project.ProductAxis && axis != project.ChannelAxis {
			out[axis] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DropContextOperation sets a suggestion or a rule aside. It stops answering at
// once, and an established rule is taken back out of the stores keeping wrote
// it to. Changing your mind about a rule is this: a new decision, recorded
// beside the one it replaces. A suggestion said more than once is set aside
// with every record that says it.
func (a *App) DropContextOperation(ctx context.Context, req ContextDropRequest) (ContextOperation, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextOperation{}, err
	}
	defer s.refreshRulesFiles(ctx)
	target, err := s.ledger.Subject(ctx, req.ID)
	if err != nil {
		return ContextOperation{}, err
	}
	if !target.Status.Answers() {
		return ContextOperation{}, fmt.Errorf("operation %s is already %s", target.ID, target.Status)
	}
	waiting, err := s.waiting(ctx)
	if err != nil {
		return ContextOperation{}, err
	}
	said := waiting.Of(target.ID)
	if said != nil && said.ID != target.ID {
		if target, err = s.ledger.Subject(ctx, said.ID); err != nil {
			return ContextOperation{}, err
		}
	}
	// A voice-profile edit is undone by restoring the profile it replaced,
	// checked before anything is recorded so a refusal leaves the log alone.
	if _, err := s.restoreVoiceEdit(ctx, target, false); err != nil {
		return ContextOperation{}, err
	}
	actor, _, err := s.actorFor(ctx, req.Actor, "")
	if err != nil {
		return ContextOperation{}, err
	}
	// The writes the drop carries out are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	dropped, err := s.setAside(ctx, contextop.KindDrop, actor, target, req.Note)
	if err != nil {
		return dropped, err
	}
	if dropped.Demoted {
		// A drop its actor may not make is a suggestion: nothing is restored
		// or taken out.
		return dropped, nil
	}
	restored, err := s.restoreVoiceEdit(ctx, target, true)
	if err != nil {
		return dropped, err
	}
	if restored != "" {
		dropped.Landed = joinLanded(dropped.Landed, restored)
	}
	if said != nil {
		if err := s.settleOthers(ctx, actor, target.ID, said.Others); err != nil {
			return dropped, err
		}
		if said.Voice != nil {
			if err := s.dropVoiceWrites(ctx, said.Voice.Writes); err != nil {
				return dropped, err
			}
		}
	}
	if !target.Established {
		return dropped, nil
	}
	where, err := s.retract(ctx, target)
	if err != nil {
		return dropped, err
	}
	if where != "" {
		dropped.Landed = joinLanded(dropped.Landed, "taken back out of "+where)
	}
	return dropped, nil
}

// WithdrawContextOperation takes back a suggestion its author recorded. The
// policy determines who may: the author, in the session that recorded it.
func (a *App) WithdrawContextOperation(ctx context.Context, req ContextWithdrawRequest) (ContextOperation, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextOperation{}, err
	}
	defer s.refreshRulesFiles(ctx)
	target, err := s.ledger.Subject(ctx, req.ID)
	if err != nil {
		return ContextOperation{}, err
	}
	return s.setAside(ctx, contextop.KindWithdraw, req.Actor, target, req.Note)
}

// joinLanded adds one more thing an operation did to the line that says so.
func joinLanded(landed, more string) string {
	if landed == "" {
		return more
	}
	return landed + "; " + more
}

// setAside records a drop or a withdrawal and settles whatever the suggestion
// was contesting.
func (s *contextOpsSession) setAside(ctx context.Context, kind contextop.Kind, stated optypes.Actor, target contextop.Record, note string) (ContextOperation, error) {
	actor, note, err := s.actorFor(ctx, stated, note)
	if err != nil {
		return ContextOperation{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	before, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key, Subjects: true})
	if err != nil {
		return ContextOperation{}, err
	}
	written, err := s.ledger.Append(ctx, contextop.Record{
		Actor:   actor,
		Kind:    kind,
		Target:  target.ID,
		Project: target.Project,
		Note:    note,
	})
	if err != nil {
		return ContextOperation{}, teachRefusalTo(err, actor, target.ID)
	}
	return s.settled(ctx, written, before)
}

// WidenContextOperation moves an established rule to a broader point: out to
// the whole workspace, or past one axis of the point its evidence was seen at.
func (a *App) WidenContextOperation(ctx context.Context, req ContextWidenRequest) (ContextOperation, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return ContextOperation{}, err
	}
	defer s.refreshRulesFiles(ctx)
	target, err := s.ledger.Subject(ctx, req.ID)
	if err != nil {
		return ContextOperation{}, err
	}
	if target.Status != optypes.StatusEstablished {
		return ContextOperation{}, fmt.Errorf("operation %s is %s; keep it before widening it", target.ID, target.Status)
	}
	widened, err := widenScope(target, req.To)
	if err != nil {
		return ContextOperation{}, err
	}
	actor, note, err := s.actorFor(ctx, req.Actor, req.Note)
	if err != nil {
		return ContextOperation{}, err
	}
	// The writes this records are admitted as the same actor.
	ctx = contextop.WithActor(ctx, actor)
	written, err := s.ledger.Append(ctx, contextop.Record{
		Actor:   actor,
		Kind:    contextop.KindWiden,
		Target:  target.ID,
		Project: target.Project,
		Scope:   widened,
		Note:    note,
	})
	if err != nil {
		return ContextOperation{}, teachRefusal(err)
	}
	if written.Demoted {
		// A widening its actor may not make is a suggestion and moves nothing.
		return ContextOperation{Record: written}, nil
	}
	target.Scope = widened
	landed, err := s.landWidened(ctx, target)
	if err != nil {
		return ContextOperation{}, err
	}
	return ContextOperation{Record: written, Landed: landed}, nil
}

// ContextSessionSummary reports what one session did: how many operations of
// each kind it recorded, and what became of them.
func (a *App) ContextSessionSummary(ctx context.Context, req ContextSessionRequest) (contextop.SessionSummary, error) {
	s, err := a.contextOps(ctx, req.Project)
	if err != nil {
		return contextop.SessionSummary{}, err
	}
	return s.ledger.Session(ctx, req.Session)
}

// contextOpsSession is one project's context log, opened once for one call.
//
// A session opened by key for a project with no checkout on this machine has
// no recipe, root or loaded project: it reads and writes the project's stores
// in the workspace and nothing in its files.
type contextOpsSession struct {
	app    *App
	ledger *contextop.Ledger
	ws     *workspace.Workspace
	key    workspace.ProjectKey
	// proj is the loaded recipe, nil without a checkout.
	proj *project.KapiProject
	// recipe is the recipe path and root the directory holding it, both
	// empty without a checkout.
	recipe string
	root   string
	// changed says a rule was written to, or taken out of, a store in this
	// call, so the project's rules files are refreshed when it ends.
	changed bool
}

// checkedOut reports a session over a checkout on this machine.
func (s *contextOpsSession) checkedOut() bool { return s.recipe != "" }

// refreshRulesFiles refreshes the project's rules files when the call changed
// the rules in force (host/rulesfiles.go). A project with no checkout has no
// files to refresh, and nothing is written into the folder of a draft.
func (s *contextOpsSession) refreshRulesFiles(ctx context.Context) {
	if s.changed && s.checkedOut() && !project.IsDraft(s.recipe) {
		s.app.refreshRulesFilesQuietly(ctx, s.recipe)
	}
}

// contextOps opens a project's context log.
//
// project is the recipe path of a checkout, or the workspace key a project is
// registered under. An empty path resolves the project the way every other
// command does. A key opens the checkout the registry lists when a readable
// one is on this machine, and the project's stores in the workspace alone
// otherwise. That is enough to read its log and decide on it: a kept rule
// lands in the stores the workspace holds for the project.
//
// A value that names a file or a directory is a path. One that names nothing
// on disk and is registered is a key; one that names nothing and is not
// registered is reported the way a mistyped path always was.
func (a *App) contextOps(ctx context.Context, project string) (*contextOpsSession, error) {
	if key, ok, err := a.registeredContextProject(ctx, project); err != nil {
		return nil, err
	} else if ok {
		return a.contextOpsFor(ctx, key)
	}
	return a.contextOpsAt(ctx, project)
}

// registeredContextProject reports whether project names a workspace key
// rather than a path: nothing on disk has that name, and the registry holds
// it, or a draft is bound under it (BindDraftProject).
func (a *App) registeredContextProject(ctx context.Context, project string) (workspace.ProjectKey, bool, error) {
	if project == "" {
		return "", false, nil
	}
	if _, err := os.Stat(project); err == nil {
		return "", false, nil
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return "", false, err
	}
	key := workspace.ProjectKey(project)
	_, ok, err := ws.Lookup(ctx, key)
	if err != nil {
		return "", false, err
	}
	return key, ok || a.draftRecipePath(key) != "", nil
}

// contextOpsFor opens a registered project's context log by its key: through
// a checkout on this machine when the registry lists a readable one of this
// project, and over the workspace's stores alone otherwise. A draft's log opens
// through its folder.
func (a *App) contextOpsFor(ctx context.Context, key workspace.ProjectKey) (*contextOpsSession, error) {
	ws, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	reg, ok, err := ws.Lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		if recipe := a.draftRecipePath(key); recipe != "" {
			return a.contextOpsAt(ctx, recipe)
		}
		return nil, fmt.Errorf("this workspace has no project %q", key)
	}
	if recipe := registeredCheckout(reg); recipe != "" {
		return a.contextOpsAt(ctx, recipe)
	}
	return &contextOpsSession{
		app:    a,
		ledger: a.contextLedger(ctx, ws),
		ws:     ws,
		key:    key,
	}, nil
}

// registeredCheckout is the recipe of the first checkout a registration lists
// that is readable on this machine and still belongs to the project, empty
// when there is none. A checkout that was deleted, or whose directory now
// holds another project, stays in the registry until something opens the
// project again, so each one is checked rather than trusted.
func registeredCheckout(reg workspace.Registration) string {
	for _, dir := range reg.Checkouts {
		recipe := filepath.Join(dir, project.RecipeFileName)
		if identity, _ := recipeIdentity(recipe); identity == string(reg.Key) {
			return recipe
		}
	}
	return ""
}

// contextOpsAt opens a project's context log through its checkout. An empty
// recipe path resolves the project the way every other command does.
func (a *App) contextOpsAt(ctx context.Context, recipePath string) (*contextOpsSession, error) {
	cmd := NewEnvCommand(ctx, "context")
	cmd.Flags().String(projectFlagName, recipePath, "")
	resolved, err := ResolveProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	if resolved == "" {
		return nil, errors.New("no kapi project: context operations belong to a project")
	}

	ws, err := a.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	identity, _ := recipeIdentity(resolved)
	if identity == "" {
		return nil, fmt.Errorf("kapi.yaml at %s has neither an id nor a name, so its context cannot be stored", DisplayName(resolved))
	}
	proj, err := project.LoadWithOptions(resolved, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return nil, fmt.Errorf("load project for context operations: %w", err)
	}
	key := workspace.ProjectKey(identity)
	// The checkout an operation is recorded from is one this machine knows the
	// project at, so every later reader of the log can type the project's axes
	// from its recipe. A workspace opened for reading records nothing, and a
	// draft is registered once its recipe is on disk.
	if !ws.Describe().ReadOnly && !project.IsDraft(resolved) {
		_, _ = ws.Register(ctx, key, proj.Name, NormalizeCheckoutPath(filepath.Dir(resolved)))
	}
	return &contextOpsSession{
		app:    a,
		ledger: a.contextLedgerAt(ctx, ws, key, proj),
		ws:     ws,
		key:    key,
		proj:   proj,
		recipe: resolved,
		root:   filepath.Dir(resolved),
	}, nil
}

// stamp fills in what the session knows about an operation the caller did not:
// the project it belongs to, and the governance in force where its evidence was
// seen.
func (s *contextOpsSession) stamp(r contextop.Record, evidence []optypes.Evidence) contextop.Record {
	r.Project = s.key
	basis, scope := s.basisAt(evidence)
	if r.Basis == (contextop.Basis{}) {
		r.Basis = basis
	}
	if r.Scope.Level == "" && len(r.Scope.Coordinates) == 0 {
		r.Scope = scope
	}
	return r
}

// basisAt resolves what governs where the evidence was seen, and the point the
// rule is therefore scoped to. Evidence naming no path resolves the project's
// own default point, which is where a fact about the project as a whole sits.
// Without a checkout there is no recipe to resolve against, and the rule is
// scoped to the project as a whole.
func (s *contextOpsSession) basisAt(evidence []optypes.Evidence) (contextop.Basis, contextop.Scope) {
	if s.proj == nil {
		return contextop.Basis{}, contextop.Scope{Level: contextop.LevelProject}
	}
	point := project.GovernancePoint{At: s.app.GovernanceInstant()}
	for _, e := range evidence {
		if e.Path != "" {
			point.Path = e.Path
			break
		}
	}
	rc, err := s.proj.ResolveGovernanceFor(point)
	if err != nil || rc == nil {
		return contextop.Basis{}, contextop.Scope{Level: contextop.LevelProject}
	}
	coordinates := s.proj.CoordinatesAt(point, rc)
	return contextop.Basis{Profile: rc.Profile, Channel: rc.Channel},
		contextop.Scope{Level: contextop.LevelProject, Coordinates: coordinates}
}
