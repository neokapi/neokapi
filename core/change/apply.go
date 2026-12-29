package change

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// ActorKind says what kind of sender a change has.
type ActorKind string

const (
	// ActorPerson is someone using kapi, Kapi Desktop or a Bowrain editor.
	ActorPerson ActorKind = "person"
	// ActorAgent is an AI working through kapi's agent surfaces.
	ActorAgent ActorKind = "agent"
	// ActorTool is a tool running in a flow.
	ActorTool ActorKind = "tool"
)

// Actor is who sends a change. The transport sets it; a change set never
// names its own sender.
type Actor struct {
	Kind    ActorKind `json:"kind"`
	Name    string    `json:"name,omitempty"`
	Session string    `json:"session,omitempty"`
	// AgentHost is the agent host whose shell a person declared themselves in
	// (KAPI_ACTOR=person), such as "claude-code". Empty for anyone else. It
	// is recorded beside the note and never inside it (SplitNote).
	AgentHost string `json:"agent_host,omitempty"`
}

// Disposition says what a guard violation does to the operation that would
// cause it.
type Disposition string

const (
	// Enforce refuses the operation with a guard error. It is the default.
	Enforce Disposition = "enforce"
	// Report lands the operation and lists the violation among its findings.
	Report Disposition = "report"
)

// BlockEnv is what ApplyBlock needs besides a block and its operations.
type BlockEnv struct {
	// Actor is who sends the operations.
	Actor Actor
	// Authority names the authoritative edition. The zero policy is the
	// edition the block was read in.
	Authority model.AuthorityPolicy
	// RequireBasis refuses a write to a derived edition whose basis is not the
	// authoritative edition's revision when the operations began.
	RequireBasis bool
	// SourceLocale is the language the document is written in
	// (DocInfo.SourceLocale), one of the keys a reader takes the basis under.
	SourceLocale model.LocaleID
	// Preview computes every result and changes nothing.
	Preview bool
	// Guards is what an inline-code guard violation does, and with it a code
	// the reference does not hold and an overlay span that ends inside a
	// plural or select. A tool in a flow applies with Report: its drafts meet
	// the ship gates later, as its governance findings do.
	Guards Disposition
	// Vocabulary resolves a code's editing constraints when the code carries
	// none of its own. Nil is model.DefaultVocabulary.
	Vocabulary *model.VocabularyRegistry
	// Format is what the writer of the block's format can write beyond what
	// its reader read: the attributes set_attribute may change and the
	// vocabulary types mark, and a new code in a runs payload, may create.
	// The zero value declares nothing, and those operations are refused as
	// unsupported.
	Format Capabilities
	// Keeps answers, for an edition of the block, with what the format of
	// the file that holds it keeps of a block's content (Place.Keeps), or
	// nil. set_content and replace_text are unchanged when the content they
	// give the edition, as that format keeps it, is the content the edition
	// has. A nil Keeps compares content whole.
	Keeps func(k model.EditionKey) format.ContentKeeper
	// Now is the clock that stamps a person's or an agent's edit. Nil is
	// time.Now.
	Now func() time.Time
	// Indexes are the places the operations have in their change set, which
	// a refusal naming another operation names it by. Nil numbers them by
	// their place in ops.
	Indexes []int
	// Chained reads every position an operation names in the edition as the
	// operations before it left it, for an in-process caller that builds each
	// operation on the result of the one before it: a transform's passes,
	// where the second of two substitutions names text the first wrote. A
	// change set never sets it; its positions name the edition its sender
	// read.
	Chained bool
}

// ApplyBlock applies content operations to one block in memory and returns
// one result per operation, in order.
//
// The operations apply in order, each seeing the result of those before it.
// Every precondition and every position an operation names refer to the block
// as it stood when ApplyBlock was called (compose.go). The operations are
// all-or-nothing: when one is refused, the block is left as it was, and every
// other operation is not_applied with BlockedBy naming the first refusal.
//
// ApplyBlock applies set_content, replace_text, remove_edition, annotate,
// unannotate and the in-process provenance operation. set_attribute, mark and
// a new code apply where env.Format declares them. insert_block, delete_block
// and native need the document and are refused as unsupported; decide and the
// asset operations belong to the change service and are refused as invalid.
// The caller routes an operation's document and block; ApplyBlock reads only
// the edition.
func ApplyBlock(b *model.Block, ops []Op, env BlockEnv) []OpResult {
	results := make([]OpResult, len(ops))
	w := newWorkset(b, env)

	refused := -1
	refuse := func(i int, err *Error) {
		results[i].Status = OpRefused
		results[i].Error = err
		if refused < 0 || i < refused {
			refused = i
		}
	}
	for i, op := range ops {
		results[i] = OpResult{I: i, Op: op.Kind}
		if op.Kind != KindTerm && op.Kind != KindMemory && op.Kind != KindRecipe && op.Kind != KindInsertBlock && op.Kind != KindNative {
			at := op.At
			results[i].At = &at
		}
		if err := w.admit(op); err != nil {
			refuse(i, err)
			continue
		}
		if err, cur := w.precondition(op); err != nil {
			refuse(i, err)
			results[i].Current = cur
		}
	}

	if refused < 0 {
		for i, op := range ops {
			w.at = i
			if err := w.apply(op, &results[i]); err != nil {
				refuse(i, err)
				break
			}
		}
	}

	if refused >= 0 {
		for i := range results {
			if results[i].Status == OpRefused {
				results[i].unwritten()
				continue
			}
			results[i] = OpResult{I: i, Op: results[i].Op, At: results[i].At, Status: OpNotApplied, BlockedBy: &refused}
		}
		return results
	}
	w.formattingFindings(results)
	if env.Preview {
		for i := range results {
			if results[i].Status == OpApplied {
				results[i].Status = OpPreviewed
			}
		}
		return results
	}
	w.commit()
	return results
}

// admit refuses an operation ApplyBlock does not apply, or one whose shape is
// wrong.
func (w *workset) admit(op Op) *Error {
	spec, ok := specOf(op.Kind)
	if !ok {
		return errorf(CodeInvalid, "unknown operation %q", op.Kind)
	}
	if op.Body == nil || op.Body.opKind() != op.Kind {
		return errorf(CodeInvalid, "%s operation has a %T body", op.Kind, op.Body)
	}
	switch op.Kind {
	case KindInsertBlock, KindDeleteBlock, KindNative:
		return &Error{Code: CodeUnsupported, Capability: string(op.Kind),
			Message: fmt.Sprintf("%s needs a capability the format declares; no format declares it for a block in memory", op.Kind)}
	case KindSetAttribute:
		if len(w.env.Format.Declared.WritableAttrs) == 0 {
			return &Error{Code: CodeUnsupported, Capability: string(op.Kind),
				Message: w.env.Format.formatName() + " writes no attribute of an inline code"}
		}
	case KindMark:
		if body, ok := op.Body.(*Mark); ok && !w.env.Format.Declared.CanSynthesize(body.Type) {
			msg := w.env.Format.formatName() + " writes no new inline code"
			if types := w.env.Format.Declared.Synthesizes; len(types) > 0 {
				msg = fmt.Sprintf("%s cannot write a new %s code; it writes %s", w.env.Format.formatName(), body.Type, strings.Join(types, ", "))
			}
			return &Error{Code: CodeUnsupported, Capability: string(op.Kind), Field: "type", Message: msg}
		}
	case KindDecide, KindTerm, KindMemory, KindRecipe:
		return errorf(CodeInvalid, "%s is applied by the change service, not to a block", op.Kind)
	case KindProvenance:
		if w.env.Actor.Kind != ActorTool {
			return errorf(CodeNotPermitted, "only a tool in a flow records provenance")
		}
	}
	if err := validateBody(op, ""); err != nil {
		return err
	}
	if spec.ifMatch == ifMatchRequired && op.IfMatch == "" {
		return &Error{Code: CodeInvalid, Field: "if_match",
			Message: `if_match is required: send the revision you read, "absent" to create, or "*" for a blind write, which only a person may send`}
	}
	if op.IfMatch != "" {
		if err := checkIfMatch(spec.ifMatch, op.IfMatch, ""); err != nil {
			err.Field = "if_match"
			return err
		}
	}
	if op.Basis != "" && !spec.basis {
		return &Error{Code: CodeInvalid, Field: "basis", Message: fmt.Sprintf("%s takes no basis; only set_content and decide take one", op.Kind)}
	}
	if op.Basis != "" && !validRevision(op.Basis) {
		return &Error{Code: CodeInvalid, Field: "basis", Message: fmt.Sprintf("%q is not a revision", op.Basis)}
	}
	return nil
}

// precondition checks an operation's IfMatch and, under RequireBasis, its
// Basis against the block as it stood at the start.
func (w *workset) precondition(op Op) (*Error, *Current) {
	if op.Kind == KindProvenance || op.Kind == KindUnannotate {
		return nil, nil
	}
	st := w.state(op.At.Edition)
	switch op.IfMatch {
	case "", AnyRevision:
	case model.AbsentRevision:
		if op.Kind != KindSetContent {
			return &Error{Code: CodeInvalid, Field: "if_match", Message: fmt.Sprintf("%s changes an edition that exists; absent is for one that does not", op.Kind)}, nil
		}
		if st.startPresent {
			return &Error{Code: CodeStale, Field: "if_match",
				Message: fmt.Sprintf("edition %s exists at %s", w.label(st), st.startRevision())}, st.startCurrent()
		}
	default:
		if rev := st.startRevision(); rev != op.IfMatch {
			return &Error{Code: CodeStale, Field: "if_match", Message: staleMessage(w.label(st), op.IfMatch, rev)}, st.startCurrent()
		}
	}
	if op.Kind != KindSetContent {
		return nil, nil
	}
	if w.role(st) == RoleAuthoritative {
		if op.Basis != "" {
			return &Error{Code: CodeInvalid, Field: "basis",
				Message: "basis is the authoritative edition a derived edition was made from; the authoritative edition has none"}, nil
		}
		return nil, nil
	}
	if !w.env.RequireBasis {
		return nil, nil
	}
	if op.Basis == "" {
		return &Error{Code: CodeInvalid, Field: "basis", Message: "require_basis needs the basis of every derived-edition write"}, nil
	}
	if auth := w.state(w.auth); !holdsBasis(w.b, w.auth, w.env.SourceLocale, op.Basis) {
		return &Error{Code: CodeStale, Field: "basis",
			Message: fmt.Sprintf("the authoritative edition %s is at %s, not %s", w.label(auth), auth.startRevision(), op.Basis)}, auth.startCurrent()
	}
	return nil, nil
}

// holdsBasis reports whether basis is a revision of b's authoritative edition,
// auth, as it stands. The readers of one document file its own edition under
// different keys, and a revision covers its key, so a revision of the same
// content under any of them holds (model.Block.SourceRevisions). source is the
// language the document is written in.
func holdsBasis(b *model.Block, auth model.EditionKey, source model.LocaleID, basis string) bool {
	return model.EditionRevision(b, auth) == basis ||
		b.IsSourceEdition(auth) && slices.Contains(b.SourceRevisions(source), basis)
}

// staleMessage is the refusal of an if_match that no longer holds: the
// edition moved after its sender read it, and the text it holds now carries
// another writer's change, which a resend keeps.
func staleMessage(label, read, now string) string {
	if now == model.AbsentRevision {
		return fmt.Sprintf("edition %s was removed after you read it at %s", label, read)
	}
	return fmt.Sprintf("edition %s changed after you read it at %s; it is now %s. Its current text contains a change you have not seen: keep it, and resend against %s",
		label, read, now, now)
}

// apply applies one admitted operation to the workset.
func (w *workset) apply(op Op, res *OpResult) *Error {
	if err := w.utf8Text(op); err != nil {
		return err
	}
	switch body := op.Body.(type) {
	case *SetContent:
		return w.setContent(op, body, res)
	case *ReplaceText:
		return w.replaceText(op, body, res)
	case *SetAttribute:
		return w.setAttribute(op, body, res)
	case *Mark:
		return w.mark(op, body, res)
	case *RemoveEdition:
		return w.removeEdition(op, res)
	case *Annotate:
		return w.annotate(op, body, res)
	case *Unannotate:
		return w.unannotate(op, body, res)
	case *Provenance:
		return w.provenance(op, body, res)
	}
	return errorf(CodeInvalid, "%s is not applied to a block", op.Kind)
}

// rebuildsText reports whether an operation of kind rebuilds the text of the
// edition it names around the positions it resolves: replace_text and mark.
func rebuildsText(kind Kind) bool {
	return kind == KindReplaceText || kind == KindMark
}

// utf8Text refuses an operation that would write U+FFFD over bytes of an
// edition that are not UTF-8. A reader hands such bytes on as they are when a
// file is in another encoding, and kapi reads every file as UTF-8, so a read
// shows U+FFFD in their place. replace_text and mark rebuild the text around
// their edit, which writes U+FFFD over every such byte. A set_content
// carrying U+FFFD sends the read's character back. A set_content that states
// every character replaces the bytes. An operation that leaves the text
// alone, or edits another edition or block, keeps them.
func (w *workset) utf8Text(op Op) *Error {
	var why string
	switch {
	case rebuildsText(op.Kind):
		why = fmt.Sprintf("%s would write U+FFFD over them; send the whole text with set_content, every character stated", op.Kind)
	case op.Kind == KindSetContent:
		body, _ := op.Body.(*SetContent)
		if body == nil || !carriesReplacement(body.Content) {
			return nil
		}
		why = "the U+FFFD in this set_content would replace them; send the text with every character stated"
	default:
		return nil
	}
	st := w.state(op.At.Edition)
	if !st.present || runsUTF8(st.ed.Runs) {
		return nil
	}
	return &Error{Code: CodeUnsupported, Capability: "encoding",
		Message: fmt.Sprintf("edition %s contains bytes that are not UTF-8, which a read shows as U+FFFD, because the file is in another encoding "+
			"and kapi reads it as UTF-8: %s, or convert the file to UTF-8", w.label(st), why)}
}

// carriesReplacement reports whether content holds U+FFFD, the character a
// read shows for a byte that is not UTF-8.
func carriesReplacement(c Content) bool {
	free := func(s string) bool { return !strings.ContainsRune(s, utf8.RuneError) }
	if c.Text != nil {
		return !free(*c.Text)
	}
	return !everyText(c.Runs, free)
}

// runsUTF8 reports whether the text of runs is UTF-8.
func runsUTF8(runs []model.Run) bool { return everyText(runs, utf8.ValidString) }

// everyText reports whether ok holds for the text of every text run of runs,
// plural forms and select cases included.
func everyText(runs []model.Run, ok func(string) bool) bool {
	for _, r := range runs {
		if r.Text != nil && !ok(r.Text.Text) {
			return false
		}
		all := true
		forEachBranch(r, func(branch []model.Run) {
			all = all && everyText(branch, ok)
		})
		if !all {
			return false
		}
	}
	return true
}

// edState is one edition of the block as the operations see it.
type edState struct {
	key model.EditionKey
	// slot is the key the edition's overlays name: the zero key for the
	// edition the block was read in.
	slot model.EditionKey

	startPresent bool
	startRuns    []model.Run
	startRev     string

	present  bool
	ed       model.Edition
	overlays []model.Overlay

	content         bool
	removed         bool
	overlaysChanged bool

	// rebuilt says an operation changed the edition's runs, so a position
	// that names the edition as it stood at the start is moved to where it
	// lies now through changes, the text each operation changed, in order.
	rebuilt bool
	changes []seqChange
	// dropped are the codes the operations left out, in order.
	dropped []droppedCode
	// startIndex indexes the sequences of the edition as it stood at the
	// start, by path, for the positions that name them.
	startIndex map[string]*seqIndex
}

func (st *edState) startRevision() string {
	if st.startRev == "" {
		if !st.startPresent {
			st.startRev = model.AbsentRevision
		} else {
			st.startRev = model.RunsRevision(st.key, st.startRuns)
		}
	}
	return st.startRev
}

func (st *edState) startCurrent() *Current {
	if !st.startPresent {
		return &Current{Rev: model.AbsentRevision}
	}
	return currentOf(st.startRevision(), st.startRuns)
}

func (st *edState) revision() string {
	if !st.present {
		return model.AbsentRevision
	}
	return model.RunsRevision(st.key, st.ed.Runs)
}

// workset holds the editions the operations touch, so nothing reaches the
// block until every operation has applied.
type workset struct {
	b    *model.Block
	env  BlockEnv
	auth model.EditionKey
	// states are the editions touched so far, in the order first touched. A
	// block has few editions, so a list is searched rather than a map built.
	states []*edState
	// at is the place in ops of the operation being applied.
	at int
}

func newWorkset(b *model.Block, env BlockEnv) *workset {
	return &workset{b: b, env: env, auth: b.EditionKeyOf(b.Authoritative(env.Authority))}
}

// state returns the working state of the edition k reaches.
func (w *workset) state(k model.EditionKey) *edState {
	key := w.b.EditionKeyOf(k)
	for _, st := range w.states {
		if st.key == key {
			return st
		}
	}
	ed, ok := w.b.Edition(k)
	st := &edState{key: key, startPresent: ok, startRuns: ed.Runs, present: ok, ed: ed}
	if !w.b.IsSourceEdition(k) {
		st.slot = key
	}
	for _, o := range w.b.Overlays {
		if overlayOn(o, st.slot) {
			o.Spans = slices.Clone(o.Spans)
			st.overlays = append(st.overlays, o)
		}
	}
	w.states = append(w.states, st)
	return st
}

func (w *workset) role(st *edState) Role {
	if st.key == w.auth {
		return RoleAuthoritative
	}
	return RoleDerived
}

// label names an edition in a message.
func (w *workset) label(st *edState) string {
	if t := keyText(st.key); t != "" {
		return t
	}
	return "(the document's own)"
}

func overlayOn(o model.Overlay, slot model.EditionKey) bool {
	return o.Edition.Canonical() == slot.Canonical()
}

// commit writes every changed edition and its overlays to the block.
func (w *workset) commit() {
	for _, st := range w.states {
		switch {
		case st.removed:
			w.b.RemoveEdition(st.key)
		case st.content:
			w.b.SetEdition(st.key, st.ed)
		}
		if st.overlaysChanged {
			replaceOverlays(w.b, st.slot, st.overlays)
		}
	}
}

// replaceOverlays puts overlays in place of the block's overlays on one
// edition, where the first of them stood.
func replaceOverlays(b *model.Block, slot model.EditionKey, overlays []model.Overlay) {
	out := make([]model.Overlay, 0, len(b.Overlays)+len(overlays))
	placed := false
	for _, o := range b.Overlays {
		if !overlayOn(o, slot) {
			out = append(out, o)
			continue
		}
		if !placed {
			out = append(out, overlays...)
			placed = true
		}
	}
	if !placed {
		out = append(out, overlays...)
	}
	b.Overlays = out
}

// now is the clock that stamps an edit.
func (w *workset) now() time.Time {
	if w.env.Now != nil {
		return w.env.Now()
	}
	return time.Now().UTC()
}

// rewrite moves an edition to new runs: its overlays follow, its status and
// origin take the consequences of the edit, and the result records the
// revisions and what the edit invalidated.
func (w *workset) rewrite(st *edState, newRuns []model.Run, rebase OverlayRebase, res *OpResult) *Error {
	old := st.ed.Runs
	if len(st.overlays) > 0 {
		switch {
		case rebase.Drop:
			st.overlays = nil
		default:
			edits := rebase.Edits
			if edits == nil {
				edits = model.DiffEdits(old, newRuns)
			}
			tmp := &model.Block{Overlays: st.overlays}
			model.RemapOverlays(tmp, st.slot, old, newRuns, edits)
			st.overlays = tmp.Overlays
		}
		for _, o := range st.overlays {
			for _, s := range o.Spans {
				if !s.Range.Resolves(newRuns) {
					return guardf(SubcodeBadPosition, "the %s overlay on edition %s would point outside the new content", o.Type, w.label(st))
				}
			}
		}
		st.overlaysChanged = true
	}
	role := w.role(st)
	c := Consequences(w.env.Actor, role, st.ed, !st.present, w.now())
	// The derivation stays what it was: an edit to a derived edition leaves
	// it made from the basis it was made from, and set_content, which records
	// a basis, records it afresh.
	st.ed = model.Edition{Runs: newRuns, Status: c.Status, Origin: c.Origin, Score: st.ed.Score, Derived: st.ed.Derived}
	st.present, st.content, st.removed, st.rebuilt = true, true, false, true
	res.Before = st.startRevision()
	res.After = st.revision()
	res.Status = OpApplied
	if role == RoleAuthoritative {
		res.Invalidates = w.invalidated()
	}
	return nil
}

// invalidated lists the derived editions a change to the authoritative
// edition leaves on an older basis.
func (w *workset) invalidated() []Invalidation {
	var out []Invalidation
	for _, k := range w.b.EditionKeys() {
		st := w.state(k)
		if st.key == w.auth || !st.present {
			continue
		}
		out = append(out, Invalidation{Edition: keyText(st.key), Reason: ReasonBasisMoved})
	}
	for _, st := range w.states {
		if st.key == w.auth || !st.present || st.startPresent {
			continue
		}
		out = append(out, Invalidation{Edition: keyText(st.key), Reason: ReasonBasisMoved})
	}
	return out
}

// keptAsHeld reports whether next, as the format of the file that holds the
// edition keeps it, is the content cur the edition has (BlockEnv.Keeps). The
// file then says all of next it can say, and writing next would change
// nothing a read gives back.
func (w *workset) keptAsHeld(st *edState, cur, next []model.Run) bool {
	if w.env.Keeps == nil {
		return false
	}
	keeper := w.env.Keeps(st.key)
	return keeper != nil && sameContent(cur, keeper.KeptRuns(w.b, next))
}

// setContent applies set_content.
func (w *workset) setContent(op Op, body *SetContent, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	role := w.role(st)
	cur := st.ed.Runs
	path, perr := w.currentPath(st, body.Path, "path")
	if perr != nil {
		return perr
	}
	if len(path) > 0 && !st.present {
		return &Error{Code: CodeNotFound, Field: "path", Message: fmt.Sprintf("edition %s does not exist; create it whole, then edit a branch", w.label(st))}
	}
	if !st.present && op.IfMatch != model.AbsentRevision && op.IfMatch != AnyRevision {
		return &Error{Code: CodeNotFound, Message: fmt.Sprintf("edition %s does not exist", w.label(st))}
	}

	// The reference code set: the content being replaced, or, for a new
	// edition, the authoritative edition's. A derived edition may also take
	// back a code the authoritative edition holds.
	var ref []model.Run
	switch {
	case len(path) > 0:
		seq, ok := model.ResolveRunPath(cur, path)
		if !ok {
			branch, ok := newBranchReference(cur, path)
			if !ok {
				return &Error{Code: CodeNotFound, Field: "path", Message: fmt.Sprintf("path %s reaches no plural form or select case of edition %s", pathText(path), w.label(st))}
			}
			seq = branch
		}
		ref = seq
	case st.present:
		ref = cur
	default:
		ref = w.state(w.auth).ed.Runs
	}
	var restorable []model.Run
	if role == RoleDerived {
		restorable = w.state(w.auth).ed.Runs
	}

	var seq []model.Run
	var findings []Finding
	var err *Error
	if body.Text != nil {
		if model.HasStructuredRuns(ref) {
			return guardf(SubcodeStructureLost, "edition %s contains a plural or select; replace one branch with path, or the whole structure with runs", w.label(st))
		}
		parsed := model.ParseRunsEditText(*body.Text, ref)
		seq, findings, err = resolveTextCodes(parsed, ref, restorable, w.env.Guards == Report)
	} else {
		seq, findings, err = reconcileRuns(body.Runs, ref, restorable, w.env.Guards == Report, w.synthEnv())
	}
	if err != nil {
		return err
	}
	res.Findings = append(res.Findings, findings...)
	if err = w.checkCodes(string(st.key.Locale), ref, seq, restorable, res); err != nil {
		return err
	}

	newRuns := seq
	if len(path) > 0 {
		var ok bool
		if newRuns, ok = replaceAtPath(cur, path, seq); !ok {
			return &Error{Code: CodeNotFound, Field: "path", Message: fmt.Sprintf("path %s reaches no plural form or select case", pathText(path))}
		}
	}
	if role == RoleDerived {
		res.Basis = op.Basis
		if res.Basis == "" {
			// The derived edition is made against the authoritative edition as
			// the operations before this one left it.
			auth := w.state(w.auth)
			res.Basis = auth.startRevision()
			if auth.content {
				res.Basis = auth.revision()
			}
		}
	}
	if st.present && (sameRuns(cur, newRuns) || w.keptAsHeld(st, cur, newRuns)) {
		rev := st.revision()
		res.Before, res.After, res.Status = st.startRevision(), rev, OpUnchanged
		return nil
	}
	if err := w.rewrite(st, newRuns, body.Overlays, res); err != nil {
		return err
	}
	if role == RoleDerived {
		// The edition records what it was made from, so a reader of the block
		// grades its standing from the content (model.Block.DerivationStanding).
		st.ed.Derived = &model.Derivation{From: w.auth, Rev: res.Basis}
	} else {
		// A derived edition set whole is made from the authoritative edition,
		// and the checks of a translation compare its codes with that one.
		w.noteDropped(st, cur, newRuns)
	}
	w.noteChange(st, path, cur, true, nil)
	return nil
}

// replaceText applies replace_text.
func (w *workset) replaceText(op Op, body *ReplaceText, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	if !st.present {
		return &Error{Code: CodeNotFound, Message: fmt.Sprintf("edition %s does not exist", w.label(st))}
	}
	cur := st.ed.Runs

	groups := map[string][]pathEdit{}
	paths := map[string]model.RunPath{}
	index := map[string]*seqIndex{}
	res.Resolved = make([]Resolved, len(body.Edits))
	for i, e := range body.Edits {
		field := "edits/" + strconv.Itoa(i)
		// An edit with no path of its own is in the branch the operation's
		// path names.
		sel, pathField := e.Selection, field+"/path"
		if len(sel.Path) == 0 && len(body.Path) > 0 {
			sel.Path, pathField = body.Path, "path"
		}
		path, perr := w.currentPath(st, sel.Path, pathField)
		if perr != nil {
			return perr
		}
		key := pathText(path)
		ix, ok := index[key]
		if !ok {
			seq, found := model.ResolveRunPath(cur, path)
			if !found {
				return &Error{Code: CodeNotFound, Field: pathField, Message: fmt.Sprintf("path %s reaches no plural form or select case", pathText(sel.Path))}
			}
			ix = indexSequence(seq)
			index[key] = ix
		}
		var start, end int
		var span *findSpan
		var err *Error
		if w.moved(st) && sel.Find == nil {
			// A position names the edition as the change set found it.
			start, end, err = w.movedSelection(st, sel, field)
		} else {
			start, end, span, err = ix.resolveSpan(sel, path, field)
		}
		if err != nil {
			return err
		}
		res.Resolved[i] = resolvedSpan(path, ix.posAt(start), ix.posAt(end))
		if span != nil {
			s, e := ix.spanPositions(span)
			res.Resolved[i] = resolvedSpan(path, s, e)
		}
		paths[key] = path
		text := e.Text
		if span == nil {
			// Text alone is written as a read shows it, a literal tag
			// escaped. A replacement that names codes is read whole as
			// placeholder text (spanReplacement).
			text = model.UnescapeLiteralTags(text)
		}
		groups[key] = append(groups[key], pathEdit{i: i, start: start, end: end, text: text, span: span})
	}

	// Edit the deepest sequences first: an edit at one level can renumber the
	// runs a deeper path walks through.
	keys := sortedKeys(groups)
	slices.SortStableFunc(keys, func(a, b string) int { return len(paths[b]) - len(paths[a]) })
	next := cur
	var flatEdits []model.RunEdit
	// The new flattened width of each top-level plural or select a branch
	// edit changed, by its index in cur.
	touched := map[int]int{}
	// What the operation changes in each sequence, for the positions later
	// operations name.
	changed := map[string][]seqEdit{}
	for _, key := range keys {
		edits := groups[key]
		slices.SortStableFunc(edits, func(a, b pathEdit) int { return a.start - b.start })
		if err := editsOverlap(edits); err != nil {
			return err
		}
		path := paths[key]
		seq, _ := model.ResolveRunPath(next, path)
		edited, findings, err := applyPathEdits(seq, edits, cur, w.env.Guards == Report)
		if err != nil {
			return err
		}
		res.Findings = append(res.Findings, findings...)
		if slices.ContainsFunc(edits, func(e pathEdit) bool { return e.span != nil }) {
			// A find that named codes replaced runs, codes included: the
			// sequence keeps its codes' constraints (section 2.4, rule 2),
			// which a check of the whole edition cannot see in one branch.
			if err := w.checkCodes(string(st.key.Locale), seq, edited, nil, res); err != nil {
				return err
			}
		}
		for _, e := range edits {
			if e.done.start < e.done.end || e.done.newLen > 0 {
				changed[key] = append(changed[key], e.done)
			}
		}
		if len(path) == 0 {
			ix := index[key]
			var textEdits []model.TextEdit
			for _, e := range edits {
				if e.span == nil {
					textEdits = append(textEdits, model.TextEdit{Start: e.start, End: e.end, Replacement: e.text})
					continue
				}
				flatEdits = append(flatEdits, model.RunEdit{Start: ix.flatAt(e.start, true), End: ix.flatAt(e.end, false), NewLen: e.done.newLen})
			}
			flatEdits = append(flatEdits, model.TextRunEdits(cur, textEdits)...)
			next = edited
			continue
		}
		var ok bool
		if next, ok = replaceAtPath(next, path, edited); !ok {
			return &Error{Code: CodeNotFound, Field: "edits", Message: fmt.Sprintf("path %s reaches no plural form or select case", key)}
		}
		// Branches are edited before the top level, so the structure is still
		// at the index the path names.
		t := path[0].Index
		touched[t] = utf8.RuneCountInString(model.RunsText(next[t : t+1]))
	}
	// An edit in a branch changes the flattened text over the whole structure
	// it is in, which the top-level edits leave whole.
	if len(touched) > 0 {
		ix := index[pathText(nil)]
		if ix == nil {
			ix = indexSequence(cur)
		}
		for t, width := range touched {
			flatEdits = append(flatEdits, model.RunEdit{Start: ix.flat[t], End: ix.flat[t+1], NewLen: width})
		}
	}
	if err := w.checkCodes(string(st.key.Locale), cur, next, nil, res); err != nil {
		return err
	}
	if sameRuns(cur, next) || w.keptAsHeld(st, cur, next) {
		res.Before, res.After, res.Status = st.startRevision(), st.revision(), OpUnchanged
		return nil
	}
	slices.SortStableFunc(flatEdits, func(a, b model.RunEdit) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return a.End - b.End
	})
	if flatEdits == nil {
		flatEdits = []model.RunEdit{}
	}
	if err := w.rewrite(st, next, OverlayRebase{Edits: flatEdits}, res); err != nil {
		return err
	}
	w.noteDropped(st, cur, next)
	for _, key := range keys {
		w.noteChange(st, paths[key], cur, false, changed[key])
	}
	return nil
}

// pathEdit is one edit of a replace_text in the sequence its path reaches:
// offsets into the sequence's own text, the replacement, and, for a find that
// named inline codes, the span of runs it matched.
type pathEdit struct {
	i          int
	start, end int
	text       string
	span       *findSpan
	// done is what applying the edit changed in the text.
	done seqEdit
}

// editsOverlap refuses two edits of one sequence, sorted by start, that
// overlap: their text, or, for two finds that named codes, the runs they
// matched.
func editsOverlap(edits []pathEdit) *Error {
	for j := 1; j < len(edits); j++ {
		a, b := edits[j-1], edits[j]
		overlap := b.start < a.end
		if !overlap && a.span != nil && b.span != nil && b.start == a.end {
			overlap = b.span.from < a.span.to
		}
		if overlap {
			return &Error{Code: CodeGuard, Subcode: SubcodeOverlap, Field: "edits/" + strconv.Itoa(b.i),
				Message: fmt.Sprintf("edit %d overlaps edit %d", b.i, a.i)}
		}
	}
	return nil
}

// applyPathEdits applies the edits of one sequence, sorted by start, and sets
// what each changed. An edit of text alone replaces the words it changes and
// keeps every code as model.ApplyTextEdits places it. An edit whose find named
// codes replaces the runs it matched with its replacement read as placeholder
// text. Those edits are made first, right to left, so the runs left of each are
// as the find saw them. The edits of text alone then apply at their moved
// offsets.
func applyPathEdits(seq []model.Run, edits []pathEdit, edition []model.Run, report bool) ([]model.Run, []Finding, *Error) {
	var findings []Finding
	text := []rune(model.SequenceText(seq))
	shift := make([]int, len(edits))
	for j := len(edits) - 1; j >= 0; j-- {
		e := &edits[j]
		if e.span == nil {
			n := model.NarrowTextEdit(text, model.TextEdit{Start: e.start, End: e.end, Replacement: e.text})
			e.done = seqEdit{start: n.Start, end: n.End, newLen: utf8.RuneCountInString(n.Replacement)}
			continue
		}
		ix := indexSequence(seq)
		repl, found, err := resolveTextCodes(spanReplacement(ix, e.span, e.text, edition), edition, nil, report)
		if err == nil && !report {
			err = halvesPassedOver(ix, e.span, repl)
		}
		if err != nil {
			err.Field = "edits/" + strconv.Itoa(e.i) + "/text"
			return nil, nil, err
		}
		findings = append(findings, found...)
		e.done = seqEdit{start: e.start, end: e.end, newLen: utf8.RuneCountInString(model.SequenceText(repl))}
		seq = spliceSpan(ix, e.span.from, e.span.to, repl)
		for k := j + 1; k < len(edits); k++ {
			shift[k] += e.done.newLen - (e.end - e.start)
		}
	}
	var textEdits []model.TextEdit
	for j, e := range edits {
		if e.span == nil {
			textEdits = append(textEdits, model.TextEdit{Start: e.start + shift[j], End: e.end + shift[j], Replacement: e.text})
		}
	}
	return model.ApplyTextEdits(seq, textEdits), findings, nil
}

// removeEdition applies remove_edition.
func (w *workset) removeEdition(op Op, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	if w.role(st) == RoleAuthoritative || w.b.IsSourceEdition(st.key) {
		return &Error{Code: CodeInvalid, Field: "at/edition", Message: fmt.Sprintf("edition %s is the one the document is written in; it cannot be removed", w.label(st))}
	}
	if !st.present {
		if op.IfMatch == AnyRevision {
			res.Before, res.After, res.Status = model.AbsentRevision, model.AbsentRevision, OpUnchanged
			return nil
		}
		return &Error{Code: CodeNotFound, Message: fmt.Sprintf("edition %s does not exist", w.label(st))}
	}
	res.Before = st.startRevision()
	st.present, st.removed, st.content = false, true, false
	st.ed = model.Edition{}
	if len(st.overlays) > 0 {
		st.overlays = nil
		st.overlaysChanged = true
	}
	res.After = model.AbsentRevision
	res.Status = OpApplied
	return nil
}

// annotate applies annotate.
func (w *workset) annotate(op Op, body *Annotate, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	if !st.present {
		return &Error{Code: CodeNotFound, Message: fmt.Sprintf("edition %s does not exist", w.label(st))}
	}
	if body.Spans != nil || body.Replace {
		return w.writeSpans(st, body, res)
	}
	anchor := model.BlockAnchor()
	if body.Anchor != nil {
		anchor = *body.Anchor
	}
	if !anchor.Resolves(st.ed.Runs) {
		msg := "the anchor does not resolve in edition " + w.label(st)
		if w.env.Guards == Report && endsInsideStructure(anchor, st.ed.Runs) {
			res.Before = st.revision()
			res.After = res.Before
			res.Status = OpUnchanged
			res.Findings = append(res.Findings, Finding{Rule: "guard." + string(SubcodeBadPosition), Message: msg + "; the annotation is not written"})
			return nil
		}
		return &Error{Code: CodeGuard, Subcode: SubcodeBadPosition, Field: "anchor", Message: msg}
	}
	var value model.Payload
	if len(body.Value) > 0 {
		value = annotationValue(body.Type, body.Value)
	}
	res.Before = st.revision()
	res.After = res.Before

	typ := model.OverlayType(body.Type)
	oi := -1
	for i, o := range st.overlays {
		if o.Type == typ && o.Layer == model.LayerPrimary {
			oi = i
			break
		}
	}
	if oi < 0 {
		st.overlays = append(st.overlays, model.Overlay{Type: typ, Edition: st.slot})
		oi = len(st.overlays) - 1
	}
	o := &st.overlays[oi]
	id := body.ID
	if id == "" {
		id = mintID(body.Type, o.Spans)
	}
	span := model.Span{ID: id, Range: anchor, Value: value}
	res.ID = id
	for i, s := range o.Spans {
		if s.ID != id {
			continue
		}
		if reflect.DeepEqual(s.Range, span.Range) && samePayload(s.Value, span.Value) {
			res.Status = OpUnchanged
			return nil
		}
		o.Spans[i] = span
		st.overlaysChanged = true
		res.Status = OpApplied
		return nil
	}
	o.Spans = append(o.Spans, span)
	st.overlaysChanged = true
	res.Status = OpApplied
	return nil
}

// writeSpans writes the whole spans of an in-process annotate to the
// edition's overlay of the type and layer.
//
// A span must resolve in the edition. A detector that anchors over the
// flattened text (model.RunsText, which reads a plural or select through its
// other branch) can place an end inside that structure, where no run position
// reaches. Under Report such a span is left out and named among the findings,
// and the spans that resolve are written; a segmentation layer, which the
// bilingual writers read as the edition's whole segment list, is written whole
// or not at all. Any other span that does not resolve, and every one under
// Enforce, refuses the operation.
func (w *workset) writeSpans(st *edState, body *Annotate, res *OpResult) *Error {
	spans := body.Spans
	var skipped []model.Span
	for i, s := range body.Spans {
		if s.Range.Resolves(st.ed.Runs) {
			continue
		}
		if w.env.Guards != Report || !endsInsideStructure(s.Range, st.ed.Runs) {
			return &Error{Code: CodeGuard, Subcode: SubcodeBadPosition, Field: "spans/" + strconv.Itoa(i),
				Message: fmt.Sprintf("the %s span %q does not resolve in edition %s", body.Type, s.ID, w.label(st))}
		}
		skipped = append(skipped, s)
	}
	res.Before = st.revision()
	res.After = res.Before
	if len(skipped) > 0 {
		if model.OverlayType(body.Type) == model.OverlaySegmentation {
			res.Status = OpUnchanged
			res.Findings = append(res.Findings, Finding{Rule: "guard." + string(SubcodeBadPosition),
				Message: fmt.Sprintf("the segmentation span %q does not resolve in edition %s; a segmentation layer is written whole, so none of its %d spans is written", skipped[0].ID, w.label(st), len(body.Spans))})
			return nil
		}
		spans = make([]model.Span, 0, len(body.Spans)-len(skipped))
		for _, s := range body.Spans {
			if s.Range.Resolves(st.ed.Runs) {
				spans = append(spans, s)
			}
		}
		for _, s := range skipped {
			res.Findings = append(res.Findings, Finding{Rule: "guard." + string(SubcodeBadPosition),
				Message: fmt.Sprintf("the %s span %q does not resolve in edition %s and is not written", body.Type, s.ID, w.label(st))})
		}
		if len(spans) == 0 && !body.Replace {
			res.Status = OpUnchanged
			return nil
		}
	}
	res.Status = OpApplied
	typ := model.OverlayType(body.Type)
	oi := slices.IndexFunc(st.overlays, func(o model.Overlay) bool { return o.Type == typ && o.Layer == body.Layer })
	switch {
	case body.Replace && len(spans) == 0:
		if oi < 0 {
			res.Status = OpUnchanged
			return nil
		}
		st.overlays = slices.Delete(st.overlays, oi, oi+1)
	case oi < 0:
		st.overlays = append(st.overlays, model.Overlay{Type: typ, Edition: st.slot, Layer: body.Layer, Spans: slices.Clone(spans)})
	case body.Replace:
		st.overlays[oi].Spans = slices.Clone(spans)
	default:
		st.overlays[oi].Spans = append(st.overlays[oi].Spans, spans...)
	}
	st.overlaysChanged = true
	return nil
}

// unannotate applies unannotate.
func (w *workset) unannotate(op Op, body *Unannotate, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	typ := model.OverlayType(body.Type)
	if body.All {
		res.Before = st.revision()
		res.After = res.Before
		kept := slices.DeleteFunc(slices.Clone(st.overlays), func(o model.Overlay) bool { return o.Type == typ })
		if len(kept) == len(st.overlays) {
			res.Status = OpUnchanged
			return nil
		}
		st.overlays = kept
		st.overlaysChanged = true
		res.Status = OpApplied
		return nil
	}
	for oi := range st.overlays {
		o := &st.overlays[oi]
		if o.Type != typ {
			continue
		}
		for i, s := range o.Spans {
			if s.ID != body.ID {
				continue
			}
			o.Spans = slices.Delete(o.Spans, i, i+1)
			if len(o.Spans) == 0 {
				st.overlays = slices.Delete(st.overlays, oi, oi+1)
			}
			st.overlaysChanged = true
			res.Before = st.revision()
			res.After = res.Before
			res.Status = OpApplied
			return nil
		}
	}
	return &Error{Code: CodeNotFound, Field: "id", Message: fmt.Sprintf("edition %s has no %s annotation %q", w.label(st), body.Type, body.ID)}
}

// provenance applies the in-process provenance operation. It records how a
// tool produced a derived edition, on the target ladder, so it never reaches
// the edition the block was read in.
func (w *workset) provenance(op Op, body *Provenance, res *OpResult) *Error {
	st := w.state(op.At.Edition)
	if st.slot.IsZero() {
		return &Error{Code: CodeInvalid, Field: "at/edition",
			Message: fmt.Sprintf("provenance records how a tool produced a derived edition; edition %s is the one the block was read in", w.label(st))}
	}
	rev := st.revision()
	res.Before, res.After = rev, rev
	if !st.present {
		res.Status = OpUnchanged
		return nil
	}
	next := st.ed
	next.Status, next.Origin = body.Status, body.Origin
	if body.Score != nil {
		next.Score = *body.Score
	}
	if next.Status == st.ed.Status && next.Origin == st.ed.Origin && next.Score == st.ed.Score {
		res.Status = OpUnchanged
		return nil
	}
	st.ed = next
	st.content = true
	res.Status = OpApplied
	return nil
}

// mintID returns the first id of the form <type>-<n> no span uses.
func mintID(typ string, spans []model.Span) string {
	used := make(map[string]bool, len(spans))
	for _, s := range spans {
		used[s.ID] = true
	}
	for n := 1; ; n++ {
		id := typ + "-" + strconv.Itoa(n)
		if !used[id] {
			return id
		}
	}
}

// annotationValue decodes an annotation payload into its registered type when
// that loses nothing, and keeps it verbatim otherwise.
func annotationValue(typ string, raw json.RawMessage) model.Payload {
	p := model.DecodePayload(typ, raw)
	if back, err := json.Marshal(p); err == nil && sameJSON(back, raw) {
		return p
	}
	return &model.RawAnnotation{Kind: typ, Body: append(json.RawMessage(nil), raw...)}
}

func samePayload(a, b model.Payload) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && a.TypeName() == b.TypeName() && sameJSON(ja, jb)
}

func sameJSON(a, b []byte) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(va, vb)
}

// sameRuns reports whether two run sequences are the same content.
func sameRuns(a, b []model.Run) bool {
	return bytes.Equal(model.CanonicalRunsJSON(a), model.CanonicalRunsJSON(b))
}

// sameContent reports whether two run sequences say the same as a file holds
// it: the same text and the same codes with the same types and attributes.
// Each code's native form, its labels and the do-not-translate marks on text
// do not count, since a writer takes them from the file or does not write
// them. How the text between two codes is split into runs does not count
// either: no file records it. Where a do-not-translate span starts and ends
// does count; SameFileContent leaves that out too.
func sameContent(a, b []model.Run) bool {
	return bytes.Equal(model.CanonicalRunsJSON(contentOnly(a)), model.CanonicalRunsJSON(contentOnly(b)))
}

// SameFileContent reports whether two run sequences hold the same content
// once written to a file, for the check that a change reached the file.
// Beside what sameContent leaves out, it ignores where a do-not-translate
// span starts and ends. A reader marks a span such as an inline code in prose
// as its own run, and a writer writes the same characters whether it is marked
// or not. So a translation pulled as one run reads back from its file as
// several.
func SameFileContent(a, b []model.Run) bool {
	return sameContent(withoutNoTranslate(a), withoutNoTranslate(b))
}

// withoutNoTranslate is a copy of runs with the do-not-translate mark of
// every text run cleared, branches included.
func withoutNoTranslate(runs []model.Run) []model.Run {
	out := make([]model.Run, len(runs))
	for i, r := range runs {
		switch {
		case r.Text != nil:
			t := *r.Text
			t.NoTranslate = false
			r.Text = &t
		case r.Plural != nil:
			p := *r.Plural
			p.Forms = make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for k, f := range r.Plural.Forms {
				p.Forms[k] = withoutNoTranslate(f)
			}
			r.Plural = &p
		case r.Select != nil:
			c := *r.Select
			c.Cases = make(map[string][]model.Run, len(r.Select.Cases))
			for k, cr := range r.Select.Cases {
				c.Cases[k] = withoutNoTranslate(cr)
			}
			r.Select = &c
		}
		out[i] = r
	}
	return out
}

// contentOnly is runs with every code's native form and labels and every
// text's do-not-translate mark left out, branches included. Adjacent text runs
// that agree on every field but their text are joined into one: unredact puts
// each withheld value back as a text run of its own beside the text around
// it, and a reader of the file produces one run.
func contentOnly(runs []model.Run) []model.Run {
	out := make([]model.Run, 0, len(runs))
	var prev *model.TextRun // the run before r, when it is text
	for _, r := range runs {
		cur := r.Text
		switch {
		case r.Text != nil:
			if n := len(out); n > 0 && prev != nil && sameTextFields(*prev, *r.Text) {
				out[n-1].Text.Text += r.Text.Text
				prev = cur
				continue
			}
			t := *r.Text
			t.NoTranslate = false
			out = append(out, model.Run{Text: &t})
		case r.Ph != nil:
			p := *r.Ph
			p.Data, p.Disp, p.Equiv = "", "", ""
			out = append(out, model.Run{Ph: &p})
		case r.PcOpen != nil:
			p := *r.PcOpen
			p.Data, p.Disp, p.Equiv = "", "", ""
			out = append(out, model.Run{PcOpen: &p})
		case r.PcClose != nil:
			p := *r.PcClose
			p.Data, p.Equiv = "", ""
			out = append(out, model.Run{PcClose: &p})
		case r.Plural != nil:
			p := *r.Plural
			p.Forms = make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for k, f := range r.Plural.Forms {
				p.Forms[k] = contentOnly(f)
			}
			out = append(out, model.Run{Plural: &p})
		case r.Select != nil:
			s := *r.Select
			s.Cases = make(map[string][]model.Run, len(r.Select.Cases))
			for k, c := range r.Select.Cases {
				s.Cases[k] = contentOnly(c)
			}
			out = append(out, model.Run{Select: &s})
		default:
			out = append(out, r)
		}
		prev = cur
	}
	return out
}

// sameTextFields reports whether two text runs agree on every field but
// their text.
func sameTextFields(a, b model.TextRun) bool {
	a.Text, b.Text = "", ""
	return a == b
}

// pathText renders a run path as JSON, for messages and grouping.
func pathText(p model.RunPath) string {
	if len(p) == 0 {
		return "[]"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return fmt.Sprint([]model.RunPathStep(p))
	}
	return string(b)
}
