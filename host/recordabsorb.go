package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/change"
	coreedit "github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/firstseen"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/state"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/memory"
)

// AD-009 rebuilds the content memory from "the committed translations plus an
// optional read-only seed". A pair a venue approved after the seed was written
// lives only in the per-locale target artifact in git, so the seeds alone would
// let a cold-store convergence overwrite that artifact with less.
//
// After the seeds compile, each committed target is paired with its source
// through the collection's own binding (reader and format config). The pairs
// are written in one bulk transaction with one index rebuild, as on the merge
// path. Absorption is digest-keyed like the seeds: an unchanged target costs
// two reads and no writes.

// MetaRecordDigests is the store-metadata key holding the digest each committed
// target artifact carried when its pairs were last absorbed, a JSON object of
// project-relative slash path to digest.
const MetaRecordDigests = "context.recordDigests"

// MetaRecordScheme is the store-metadata key holding the identity the
// absorber's own entries were last written under. A store written under an
// older one is re-learned rather than migrated: everything the absorber taught
// the corpus is, by construction, reproducible from the committed translations
// it read, that IS what this file does, so re-reading them costs one pass and
// carries no risk of a half-converted row.
const MetaRecordScheme = "context.recordScheme"

// recordSchemeCurrent names the identity in force: an entry per (source,
// approval point).
const recordSchemeCurrent = "point"

// recordOriginSource marks a content-memory origin whose pair was read back out
// of a committed target artifact, as opposed to a seed bundle (whose origins the
// bundle carries) or an approval promoted by `kapi apply` (Source "apply").
const recordOriginSource = "record"

// RecordAbsorbResult reports what one record-absorbing pass did.
type RecordAbsorbResult struct {
	// Documents and Pairs count the committed target artifacts read and the
	// source→target pairs they carried.
	Documents int `json:"documents,omitempty"`
	Pairs     int `json:"pairs,omitempty"`
	// Learned counts the new content-memory entries written; Reconciled counts
	// the entries already in the store whose target disagreed with the committed
	// record and was corrected to it. Both count entries, not pairs: a source
	// answered in several locales is one entry carrying a variant each.
	Learned    int `json:"learned,omitempty"`
	Reconciled int `json:"reconciled,omitempty"`
	// Refused counts pairs whose target does not carry its source's
	// placeholders, in either spelling, an inline code the reader lifted out
	// of the text, or an interpolation token left in it. Such a pair can only
	// produce a translation with a hole in it, so it is not absorbed.
	Refused int `json:"refused,omitempty"`
	// Contested counts source texts the record answers more than one way, and
	// ContestedSources names them: each answer, and the point it was approved
	// at. A count alone says a disagreement exists and leaves nobody able to
	// look at it; the resolver's choices are only auditable if the choices are
	// on the page.
	Contested        int               `json:"contested,omitempty"`
	ContestedSources []ContestedSource `json:"contested_sources,omitempty"`
	// Superseded counts pairs the project's own record says do not go together:
	// the committed target translates source wording that has since been
	// rewritten, so it is not a translation of the sentence now beside it. Such
	// a pair is absorbed against the source it actually translates when that
	// wording is still recoverable, and otherwise not at all, never against the
	// source now sitting beside it.
	Superseded int `json:"superseded,omitempty"`
	// Rejected counts translations a reviewer rejected for their unit, which
	// are not learned as that unit's answer: the content memory would only
	// hand the rejected wording back as the unit's next draft. A pair the
	// memory holds from other origins stays usable for other units.
	Rejected int `json:"rejected,omitempty"`
	// Guessed counts translations paired with their source by place alone, in a
	// document that holds another number of texts than its translated file
	// (Overlaid.Guessed). Nothing says that they go together, so they are not
	// learned.
	Guessed int `json:"guessed,omitempty"`
	// Skipped counts target artifacts already absorbed at their current digest.
	Skipped int `json:"skipped,omitempty"`
	// Unreadable counts target artifacts whose format could not be read back
	// (a compiled catalog), which carry no pairs to absorb.
	Unreadable int `json:"unreadable,omitempty"`
}

// Absorbed reports whether the pass wrote anything into the store.
func (r RecordAbsorbResult) Absorbed() bool { return r.Learned > 0 || r.Reconciled > 0 }

// AbsorbProjectRecord reads the committed translations of the project at
// projectPath into its content memory. projectPath is the recipe or the
// project root; both resolve the way `-p` does.
func (a *App) AbsorbProjectRecord(ctx context.Context, projectPath string) (RecordAbsorbResult, error) {
	proj, err := project.LoadWithOptions(projectPath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return RecordAbsorbResult{}, fmt.Errorf("load project: %w", err)
	}
	return a.absorbProjectRecord(ctx, proj, projectPath)
}

// absorbProjectRecord reads the project's own committed translations into its
// content memory. It is what a converge run does on the way in, with the
// project already loaded.
func (a *App) absorbProjectRecord(ctx context.Context, proj *project.KapiProject, projectPath string) (RecordAbsorbResult, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return RecordAbsorbResult{}, err
	}
	db, err := a.ProjectDB(ctx, layout.Root)
	if err != nil {
		return RecordAbsorbResult{}, err
	}
	return a.absorbCommittedRecord(ctx, db, proj, projectPath, layout)
}

// formatRecordLine renders what the committed translations taught the store, or
// "" when they taught it nothing.
func formatRecordLine(r RecordAbsorbResult) string {
	// A pass that wrote nothing but declined a pairing the record contradicts
	// still has something to say: that decline is why the unit beside it is
	// about to be re-drafted, or waits for a person, rather than confirmed.
	if !r.Absorbed() && r.Superseded == 0 && r.Guessed == 0 {
		return ""
	}
	line := fmt.Sprintf("absorbed: %d pair(s) from %d committed target document(s): %d added, %d reconciled",
		r.Pairs, r.Documents, r.Learned, r.Reconciled)
	if r.Contested > 0 {
		line += fmt.Sprintf("; %d source string(s) with more than one approved translation", r.Contested)
	}
	if r.Refused > 0 {
		line += fmt.Sprintf("; %d pair(s) left out for dropped inline codes", r.Refused)
	}
	if r.Superseded > 0 {
		line += fmt.Sprintf("; %d pair(s) whose source was rewritten since the translation was written", r.Superseded)
	}
	if r.Guessed > 0 {
		line += fmt.Sprintf("; %d translation(s) not added, because their files contain more or fewer blocks than the sources "+
			"and no record shows which belong together", r.Guessed)
	}
	return line + formatContestedSources(r.ContestedSources)
}

// formatContestedSources names the sources the record answers more than one
// way: each answer, where it was approved, and which of them governs there.
//
// Both candidates are approved translations, so no gate tells them apart on
// quality. Where each was approved settles them. A person needs that place in
// front of them to accept the settlement or to change one of the decisions.
func formatContestedSources(sources []ContestedSource) string {
	if len(sources) == 0 {
		return ""
	}
	ordered := slices.Clone(sources)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Source != ordered[j].Source {
			return ordered[i].Source < ordered[j].Source
		}
		return ordered[i].Locale < ordered[j].Locale
	})
	var b strings.Builder
	for _, c := range ordered {
		fmt.Fprintf(&b, "\n  contested: %q in %s", c.Source, c.Locale)
		for _, a := range c.Answers {
			at := a.Point
			if at == "" {
				at = "the project's default point"
			}
			mark := " "
			if a.Governs {
				mark = "*"
			}
			fmt.Fprintf(&b, "\n    %s %q approved at %s", mark, a.Target, at)
		}
	}
	return b.String()
}

// recordUnit is one (source document, committed target document, locale) the
// record absorber pairs.
type recordUnit struct {
	// root is the project root the unit's files are read through.
	root                  string
	sourcePath, sourceRel string
	// scope is the document the source file IS: its durable key, or its path
	// where the project holds none. sourceRel is its ADDRESS, which the block
	// store places a block by. The two are the same string until a file is
	// renamed, which is why both are held.
	scope                 string
	targetPath, targetRel string
	format                string
	config                map[string]any
	locale                model.LocaleID
	// point is where the source document sits in the project's context space,
	// the product, the channel and the collection that claim it. It is the
	// approval point of every pair this unit carries: a committed translation
	// was reviewed where its document lives, and that is what qualifies it
	// against a different answer approved somewhere else.
	point string
}

// recordAnswer is one answer the record gives for a source: the target wording,
// and the context point it was approved at.
type recordAnswer struct {
	runs  []model.Run
	text  string // the normalized target text, the answer's identity
	point string
	order int // first occurrence in the recipe's stable content order
}

// recordPair collects every answer the committed record gives for one source
// content key, in one locale.
type recordPair struct {
	order        int
	sourceLocale model.LocaleID
	locale       model.LocaleID
	sourceRuns   []model.Run
	// unit is the block this pairing was read off, so the entry it writes joins
	// that block's version chain rather than standing alone as a source string
	// somebody once approved. It is the text's key in its file, which another
	// text can have too: a reader checks the pair against the record
	// (textVersions.worded).
	unit string
	// answers is keyed by (point, target text): one point can answer a source
	// twice, two keys of one catalog holding the same English and different
	// Norwegian, and two points can give the same answer.
	answers map[[2]string]*recordAnswer
	// texts are the texts of the record this source stands for, one for each
	// answer and each set of codes. They have the same words and can hold other
	// links (runsBeside).
	texts  []recordText
	origin memory.Origin
}

// recordText is one text of the record beside its translation.
type recordText struct {
	source, target []model.Run
	// codes is what the codes of source hold (edit.CodesKey), and answer the
	// normalized wording of target.
	codes, answer string
}

// addText keeps the first text that gives an answer beside a set of codes.
func (p *recordPair) addText(source, target []model.Run, answer string) {
	t := recordText{source: source, target: target, codes: coreedit.CodesKey(source), answer: answer}
	if !slices.ContainsFunc(p.texts, func(o recordText) bool { return o.codes == t.codes && o.answer == t.answer }) {
		p.texts = append(p.texts, t)
	}
}

// runsBeside returns answer as the translation of source, which has the words
// of the pair and codes of its own. Where the record holds a text with these
// codes, the translation is that text's (own), a link a person changed for the
// language included. Otherwise it is the translation of another text with the
// codes of source. ok is false when the answer's codes do not fit source.
func (p *recordPair) runsBeside(source []model.Run, answer string) (runs []model.Run, own, ok bool) {
	codes := coreedit.CodesKey(source)
	for _, own := range []bool{true, false} {
		for _, t := range p.texts {
			if t.answer != answer || (t.codes == codes) != own {
				continue
			}
			if runs, _, ok := coreedit.WithCodesOf(source, t.source, t.target, p.locale); ok {
				return runs, own, true
			}
		}
	}
	return nil, false, false
}

// sourceOf is the first text that gives answer, which an entry made for the
// answer holds as its source.
func (p *recordPair) sourceOf(answer string) []model.Run {
	for _, t := range p.texts {
		if t.answer == answer {
			return t.source
		}
	}
	return p.sourceRuns
}

// set writes answer into e, as the translation of the source e holds. So the
// two halves of an entry have the same links, except where a person changed
// one for the language. It reports false, and leaves e alone, when the codes
// of the answer do not fit that source.
func (p *recordPair) set(e *memory.Entry, answer string, now time.Time) bool {
	runs, _, ok := p.runsBeside(p.sourceIn(e), answer)
	if !ok {
		return false
	}
	e.Variants[p.locale] = runs
	e.Origins = withRecordOrigin(e.Origins, p.origin, now)
	e.UpdatedAt = now
	return true
}

// holds reports whether e gives answer, with the codes it has in the text of
// the record that e stands for, if there is one.
func (p *recordPair) holds(e *memory.Entry, answer string) bool {
	if memory.NormalizeText(e.VariantText(p.locale)) != answer {
		return false
	}
	runs, own, ok := p.runsBeside(p.sourceIn(e), answer)
	return !ok || !own || coreedit.CodesKey(runs) == coreedit.CodesKey(e.Variant(p.locale))
}

// sourceIn is the text of e in the language the record is translated from.
func (p *recordPair) sourceIn(e *memory.Entry) []model.Run {
	if runs, ok := e.Variants[p.sourceLocale]; ok {
		return runs
	}
	return e.Variant(p.sourceLocale)
}

// answerKey is the identity of one answer: the point that approved it and the
// wording it approved.
func answerKey(point, text string) [2]string { return [2]string{point, text} }

// contested reports whether the record gives this source more than one answer.
// Two points giving the SAME wording are not a disagreement, the pick does not
// matter, and splitting them would put a copy of one answer in the store per
// collection that carries the string.
func (p *recordPair) contested() bool {
	var first *recordAnswer
	for _, a := range p.answers {
		if first == nil {
			first = a
			continue
		}
		if a.text != first.text {
			return true
		}
	}
	return false
}

// ordered returns the pair's answers in the recipe's stable content order, so
// every choice made over them is a function of the record and not of map
// iteration.
func (p *recordPair) ordered() []*recordAnswer {
	out := make([]*recordAnswer, 0, len(p.answers))
	for _, a := range p.answers {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}

// points returns the distinct context points the record answered this source
// at, in the order they were first seen, one entry per point is what lets a
// contested source keep every approval instead of collapsing to one.
func (p *recordPair) points() []string {
	var out []string
	seen := map[string]bool{}
	for _, a := range p.ordered() {
		if seen[a.point] {
			continue
		}
		seen[a.point] = true
		out = append(out, a.point)
	}
	return out
}

// resolve returns the answer that governs at the given point: the approval
// nearest it on the containment ladder, ties broken by the answer's own text
// (memory.NearerAnswer). Nil only for a pair with no answers at all.
func (p *recordPair) resolve(at string) *recordAnswer {
	var best *recordAnswer
	for _, a := range p.ordered() {
		if best == nil || memory.NearerAnswer(a.point, a.text, best.point, best.text, at) {
			best = a
		}
	}
	return best
}

// listContested renders the pair as the contested source a reader audits: every
// answer, where it was approved, and which one governs there.
func (p *recordPair) listContested() ContestedSource {
	c := ContestedSource{Source: model.FlattenRuns(p.sourceRuns), Locale: p.locale}
	for _, a := range p.ordered() {
		c.Answers = append(c.Answers, ContestedAnswer{
			Target:  model.FlattenRuns(a.runs),
			Point:   displayPoint(a.point),
			Governs: p.resolve(a.point) == a,
		})
	}
	sort.Slice(c.Answers, func(i, j int) bool {
		if c.Answers[i].Point != c.Answers[j].Point {
			return c.Answers[i].Point < c.Answers[j].Point
		}
		return c.Answers[i].Target < c.Answers[j].Target
	})
	return c
}

// ContestedSource is one source string the committed record answers more than
// one way, with every answer and the point that approved it.
type ContestedSource struct {
	Source  string            `json:"source"`
	Locale  model.LocaleID    `json:"locale"`
	Answers []ContestedAnswer `json:"answers"`
}

// ContestedAnswer is one of those answers.
type ContestedAnswer struct {
	Target string `json:"target"`
	// Point is where the answer was approved, as the recipe writes it
	// (`profile/channel/collection`). Empty at the project's default point.
	Point string `json:"point,omitempty"`
	// Governs reports that this answer is the one the resolver hands back at
	// its own point, false for an answer another approval outranks even there,
	// which is what a genuine tie at one point looks like.
	Governs bool `json:"governs,omitempty"`
}

// displayPoint renders a context point the way a recipe writes the binding it
// came from: `profile/channel/collection`, with the rungs nothing declared
// dropped. The stored form is separator-delimited so a rung may hold any name;
// this is the form a reader sees.
func displayPoint(point string) string {
	var rungs []string
	for i := range memory.PointRungs {
		if r := memory.PointRung(point, i); r != "" {
			rungs = append(rungs, r)
		}
	}
	return strings.Join(rungs, "/")
}

// absorbCommittedRecord reads the committed translations (readCommittedRecord)
// and writes what they teach into the project content memory.
func (a *App) absorbCommittedRecord(ctx context.Context, db *projectdb.DB, proj *project.KapiProject, projectPath string, layout project.Layout) (RecordAbsorbResult, error) {
	writer, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return RecordAbsorbResult{}, err
	}
	writer = writer.With(projector.Origin{By: "absorb"})
	tm := writer.Memory()
	if tm == nil || a.FormatReg == nil {
		// No content memory bound, or no format registry to read the documents
		// with, the same posture the seed phase takes: nothing to project
		// into, and no stamp recorded, so the record absorbs the first time a
		// store is there.
		return RecordAbsorbResult{}, nil
	}
	// The decisions the project holds, so a pair the record's own basis
	// contradicts is not written into the memory as if it were a translation of
	// the source beside it.
	reviewed, err := a.loadReviewedCorrections(ctx, proj, layout.Root)
	if err != nil {
		return RecordAbsorbResult{}, err
	}
	observer := &editObserver{hist: a.changeHistory(layout.Root, layout.RecipePath), rec: a.changeRecorder(ctx, layout.Root)}
	read, err := a.readCommittedRecord(ctx, db, tm, reviewed, proj, projectPath, layout.Root, observer)
	if err != nil || read.digests == nil {
		return read.result, err
	}
	// The digest stamp of a file says that nothing in it is left to read, so an
	// edit that is not on record stops the run.
	for _, edits := range read.edits {
		if err := edits.record(ctx); err != nil {
			return read.result, fmt.Errorf("record the edits of %s: %w", edits.doc.Doc, err)
		}
	}
	if store := read.first.store; store != nil {
		if err := store.Put(ctx, read.first.files); err != nil {
			return read.result, err
		}
	}
	if len(read.entries) > 0 {
		if err := tm.BulkAddWithStream(ctx, read.entries, ""); err != nil {
			return read.result, fmt.Errorf("record %d content-memory entr%s from the committed translations: %w",
				len(read.entries), map[bool]string{true: "y", false: "ies"}[len(read.entries) == 1], err)
		}
		a.RebuildMemorySearchIndexes(ctx, tm)
	}
	if err := read.relearn.finish(ctx, db, writer, read.dropped); err != nil {
		return read.result, err
	}
	return read.result, saveRecordDigests(ctx, db, read.digests)
}

// recordMemory is what a reading of the committed translations asks of the
// content memory they are read into.
type recordMemory interface {
	FullScoreEntries(ctx context.Context, runs []model.Run, sourceLocale model.LocaleID) ([]memory.Entry, error)
	Entries(ctx context.Context) ([]memory.Entry, error)
	Candidates() memory.CandidateSource
}

// recordReading is what the committed translations teach a content memory, not
// yet written into it. A run writes it (absorbCommittedRecord), and a plan
// looks up in the memory as the write would leave it (recordReading.after), so
// the two give one answer for each text.
type recordReading struct {
	result RecordAbsorbResult
	// entries are written into the content memory, and dropped are the ids of
	// the entries the write takes out.
	entries []memory.Entry
	dropped []string
	// digests is the stamp of each artifact read, nil for a project with none.
	digests map[string]string
	relearn recordRelearn
	// edits are what the reading found changed outside kapi in each file.
	edits []*observedRead
	// first has the first records of the translations that nothing else is on record
	// for.
	first *firstReader
}

// after is the content memory tm as writing the reading leaves it. tm is nil
// for a project that has none yet.
func (r recordReading) after(tm recordMemory) *memory.Preview {
	if tm == nil || r.relearn.empty {
		return memory.NewPreview(nil, r.entries, r.dropped)
	}
	return memory.NewPreview(tm.Candidates, r.entries, r.dropped)
}

// readCommittedRecord reads every committed target artifact the recipe binds,
// pairs it with its source through the collection's own format binding, and
// resolves what the pairs teach the content memory tm. It writes nothing. A
// plan of a project with no store passes a nil db, and a nil tm where no
// content memory exists either.
//
// A run passes the observer that records the edits made outside kapi. Such an
// edit goes on record with the source that is beside it now, before a run can
// replace either of them. A plan records nothing and passes nil.
//
// The digest stamp decides more than cost here: it decides who spoke last. An
// artifact whose bytes have not moved since it was absorbed has already had its
// say, and the store may have moved on since, a recompiled seed, a
// venue pull, an approval. Re-asserting the unchanged artifact over that later
// state would be the very erasure this reads the record to prevent. So a fresh
// clone (no stamps at all) absorbs everything and the record supersedes the
// seeds compiled moments earlier, while a later run only ever applies the
// artifacts that actually changed.
func (a *App) readCommittedRecord(ctx context.Context, db *projectdb.DB, tm recordMemory, reviewed reviewedIndex, proj *project.KapiProject, projectPath, root string, observer *editObserver) (recordReading, error) {
	var read recordReading
	res := &read.result
	pctx := project.NewProjectContext(proj, projectPath)
	sourceLocale := pctx.SourceLocale
	if sourceLocale == "" {
		sourceLocale = model.LocaleID("en")
	}
	units, err := recordUnits(ctx, a, proj, pctx, root)
	if err != nil {
		return read, err
	}
	if len(units) == 0 {
		return read, nil
	}

	var earlier blockstore.Store
	if db != nil {
		earlier = a.projectBlocksAutocommit(db)
	}
	prior := newPriorSourceIndex(ctx, earlier, sourceLocale)
	if read.first, err = newFirstReader(ctx, db); err != nil {
		return read, err
	}
	if read.relearn, err = beginRecordRelearn(ctx, db, tm); err != nil {
		return read, err
	}
	if read.relearn.empty {
		// The content memory of a first run answers nothing, so it is asked
		// nothing: a query for each translation costs more than the reading.
		tm = nil
	}
	// What the corpus already answers, so a rewritten unit's committed target can
	// be recognized as the loop's own last output for the wording that is gone.
	corpus := &memoryAnswers{ctx: ctx, tm: tm, source: sourceLocale, cache: map[string][]memory.Entry{}}

	// A re-learn reads every committed target, whatever its stamp says.
	stamps := map[string]string{}
	if !read.relearn.owed {
		stamps = loadRecordDigests(ctx, db)
	}
	next := make(map[string]string, len(units))
	read.digests = next
	pairs := map[[2]string]*recordPair{}
	order := 0

	for _, u := range units {
		digest, ok, derr := recordDigest(u)
		if derr != nil {
			return read, derr
		}
		if !ok {
			continue // no committed target for this locale yet
		}
		next[u.targetRel] = digest
		absorbed := stamps[u.targetRel] == digest
		if absorbed {
			res.Skipped++
			if !read.first.owes(u, digest) {
				continue
			}
		}
		blocks, over, uerr := a.pairedRecordBlocks(ctx, u, sourceLocale)
		if uerr != nil && !errors.Is(uerr, errTargetUnreadable) && errors.Is(uerr, registry.ErrUnknownFormat) {
			// No reader for the source's format is installed, so neither file was
			// opened. The pair records no stamp and is absorbed on a machine that
			// can read it. The run and the plan name the collection.
			delete(next, u.targetRel)
			continue
		}
		if uerr != nil {
			if errors.Is(uerr, errTargetUnreadable) {
				// A target that cannot be parsed back (a compiled catalog)
				// carries no pairs. Stamp it anyway: re-reading it every run
				// would re-fail every run.
				if !absorbed {
					res.Unreadable++
				}
				continue
			}
			return read, uerr
		}
		recorded := reviewed.document(u.scope, blocks, string(u.locale))
		recorded.guessed = over.Guessed
		if err := read.first.read(u, digest, recorded, prior, corpus); err != nil {
			return read, err
		}
		if absorbed {
			// The content memory has what the file says. Only its first records were
			// missing.
			continue
		}
		res.Documents++
		if observer != nil {
			if edits := a.observedEdits(ctx, observer, u, blocks); edits != nil {
				read.edits = append(read.edits, edits)
			}
		}
		for _, b := range blocks {
			if over.Guessed[b] {
				// Learned, the pair would answer for its source wherever that text
				// appears, at full score, and nothing says that it is one.
				res.Guessed++
				continue
			}
			e, basis, applies := recorded.grade(b)
			blesses := e.blessesTarget(recorded.reading(b))
			if applies && e.status == model.TargetStatusDraft && blesses {
				res.Rejected++
				continue
			}
			if !approvesTarget(e, applies) && recorded.copiesOriginal(b) {
				// The file has the original of the block in the place of a
				// translation, or the one the block had before (firstseen.go).
				continue
			}
			srcRuns, tgtRuns, keep := recordRuns(b, u.locale, approvesTarget(e, applies))
			if !keep {
				continue
			}
			// The project record shows that the target belongs to an earlier source.
			// Learning it against the current source would create an incorrect exact
			// match and allow later runs to recycle the stale target.
			//
			// Recover the earlier source from the block store before re-extraction and
			// retain that valid pair for future reuse. If the earlier source is no longer
			// available, skip the pair rather than record an incorrect association.
			//
			// Any of the following conditions establishes that the pair is superseded.
			blessed, superseded, serr := supersededSource(b, u, e, basis, blesses, srcRuns, tgtRuns, prior, corpus)
			if serr != nil {
				return read, serr
			}
			if superseded {
				res.Superseded++
				if blessed == nil {
					continue
				}
				srcRuns = blessed
			}
			if !model.DiffRunCodes(srcRuns, tgtRuns).Balanced() ||
				!coretools.PlaceholdersCarried(model.RunsText(srcRuns), model.RunsText(tgtRuns)) {
				// The three-layer protection holds here too: one side of an
				// asymmetric pair has already lost a placeholder, and recycle
				// would refuse to fill from it anyway.
				//
				// Both placeholder spellings are checked. JSX extraction lifts
				// `{count}` into an inline code, which DiffRunCodes reads; a
				// plain JSON or gettext catalog leaves it in the text, which
				// only the text comparison sees. Checking only one would let a
				// pair whose source gained a placeholder absorb at full score,
				// and recycle would refill the stale translation every run.
				res.Refused++
				continue
			}
			res.Pairs++
			key := recordKey(u.locale, srcRuns)
			p, ok := pairs[key]
			if !ok {
				order++
				p = &recordPair{
					order:        order,
					sourceLocale: sourceLocale,
					locale:       u.locale,
					sourceRuns:   srcRuns,
					unit:         blockKey(b),
					answers:      map[[2]string]*recordAnswer{},
					origin: memory.Origin{
						Source:    recordOriginSource,
						Key:       u.targetRel,
						Reference: u.sourceRel,
						AddedBy:   "kapi-up",
						// What governed the answer. It travels with the answer
						// because reuse is only safe under the rules the answer
						// was approved under.
						ContextFingerprint: governingFingerprintOf(b, u.locale, recorded),
						TargetKind:         targetKindOf(b, u.locale, recorded),
						ItemPath:           u.sourceRel,
						Locale:             model.NormalizeLocale(u.locale),
						// No Unit: the record is of the pair in the file, and
						// several texts of the file can hold it.
					},
				}
				pairs[key] = p
			}
			text := memory.NormalizeText(model.FlattenRuns(tgtRuns))
			p.addText(srcRuns, tgtRuns, text)
			if _, ok := p.answers[answerKey(u.point, text)]; !ok {
				order++
				p.answers[answerKey(u.point, text)] = &recordAnswer{
					runs: tgtRuns, text: text, point: u.point, order: order,
				}
			}
		}
	}

	asserted := map[string]bool{}
	if read.entries, err = resolveRecordPairs(ctx, tm, pairs, sourceLocale, asserted, res); err != nil {
		return read, err
	}
	read.dropped = read.relearn.unasserted(asserted)
	return read, nil
}

// observedEdits shows the translations of u to the observer. It returns nil for a
// document with nothing on record.
func (a *App) observedEdits(ctx context.Context, observer *editObserver, u recordUnit, blocks []*model.Block) *observedRead {
	edition := model.EditionKey{Locale: u.locale}
	edits := observer.read(ctx, change.DocInfo{Doc: u.sourceRel, Format: u.format}, localeEdition(string(u.locale)))
	if edits == nil {
		return nil
	}
	for _, b := range blocks {
		if b.Translatable {
			edits.Saw(b, []model.EditionKey{edition})
		}
	}
	return edits
}

// stampCommittedRecord records every target artifact's current digest as
// absorbed, for a run that just wrote them itself.
//
// Without it a convergence launders its own output back in: the targets it
// materializes are, to the next run, artifacts it has never seen, so they read
// as a statement from git and are absorbed over whatever the store recorded in
// the meantime, a seed edit pulled since, an approval. What the loop wrote is
// by definition already in the store; only a target that changed OUTSIDE the
// loop carries anything new.
//
// Best-effort: the stamp is an optimization of correctness, not its carrier, and
// a store that cannot record it re-absorbs its own output next run.
func (a *App) stampCommittedRecord(ctx context.Context, proj *project.KapiProject, projectPath string, unread *UnreadSet) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return
	}
	db, err := a.ProjectDB(ctx, layout.Root)
	if err != nil || db.Memory() == nil {
		return
	}
	units, err := recordUnits(ctx, a, proj, project.NewProjectContext(proj, projectPath), layout.Root)
	if err != nil {
		return
	}
	stamps, wrote := loadRecordDigests(ctx, db), map[firstseen.Key]string{}
	for _, u := range units {
		// A collection the run set aside wrote nothing, and its committed
		// translations are still to be absorbed where a reader for them exists.
		if unread.holds(u.sourceRel) {
			continue
		}
		digest, ok, derr := recordDigest(u)
		if derr != nil || !ok {
			continue
		}
		stamps[u.targetRel] = digest
		wrote[u.key()] = digest
	}
	_ = saveRecordDigests(ctx, db, stamps)
	_ = db.FirstSeen().Stamp(ctx, wrote)
}

// resolveRecordPairs resolves each source's winning target against the entries
// already in the store that answer the same source differently, and returns the
// entries to write. The caller writes them in one transaction.
//
// asserted collects the entry ids this pass says the current identity mints, so
// a re-learn can sweep the absorber's rows it did not reach. An entry the store
// already holds with the same identity and the same wording is asserted and
// left alone: writing it again would move only the instants it records about
// its own history, and those may have arrived with an import.
func resolveRecordPairs(ctx context.Context, tm recordMemory, pairs map[[2]string]*recordPair, sourceLocale model.LocaleID, asserted map[string]bool, res *RecordAbsorbResult) ([]memory.Entry, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	keys := make([][2]string, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return pairs[keys[i]].order < pairs[keys[j]].order })

	now := time.Now().UTC()
	var write []memory.Entry
	// One staged copy per entry id. An entry can be reached by two locales' pairs
	// the same source string, a target in each, and each read returns the
	// store's PRE-RUN state. Appending both would write two copies whose locale
	// sets disagree, and since a write replaces variants per locale, the second
	// would put the first locale back the way it was. Correcting one staged copy
	// keeps both.
	staged := map[string]int{}
	//
	// stage puts an answer of p into the staged copy of e, and reports whether it
	// staged the first one. ok is false when the codes of the answer do not fit
	// the source e holds, and then nothing is staged.
	stage := func(e memory.Entry, p *recordPair, answer string) (fresh, ok bool) {
		if i, held := staged[e.ID]; held {
			return false, p.set(&write[i], answer, now)
		}
		if !p.set(&e, answer, now) {
			return false, false
		}
		staged[e.ID] = len(write)
		write = append(write, e)
		return true, true
	}
	// learn stages an entry the absorber owns.
	learn := func(e memory.Entry, p *recordPair, answer string) {
		switch fresh, ok := stage(e, p, answer); {
		case !ok:
			res.Refused++
		case fresh:
			res.Learned++
		}
	}

	for _, k := range keys {
		p := pairs[k]
		existing, err := fullScoreEntries(ctx, tm, p.sourceRuns, sourceLocale)
		if err != nil {
			return nil, fmt.Errorf("read content-memory entries for a committed pair: %w", err)
		}
		byID := make(map[string]memory.Entry, len(existing))
		for _, e := range existing {
			byID[e.ID] = e
		}

		// The ordinary case: the record answers this source one way, wherever it
		// asked. One entry, bound to no point, exactly as before, an answer
		// every point agrees on is not a decision about a place, and giving it
		// one would put a copy of it in the store per collection that carries
		// the string.
		if !p.contested() {
			win := p.resolve("")
			held := false
			for _, e := range existing {
				// An entry with no variant in this locale is not a candidate the
				// lookup can return, so it is not part of the disagreement and is
				// left alone.
				if !e.HasLocale(p.locale) {
					continue
				}
				if p.holds(&e, win.text) {
					asserted[e.ID] = true
					held = true
					continue
				}
				// Full score, same source, different target: the committed
				// record is the later, reviewed answer, so the entry is
				// corrected to it rather than left to compete. Left competing,
				// the ambiguity rule (AD-009) would demote both and a full-score
				// fill policy would take neither, the disagreement would cost
				// the translation instead of resolving it.
				fresh, ok := stage(e, p, win.text)
				if !ok {
					continue
				}
				if fresh {
					res.Reconciled++
				}
				asserted[e.ID] = true
				held = true
			}
			if held {
				continue
			}
			// The id keys on the source alone, so a second locale for the same
			// source folds into the entry the first one staged rather than
			// opening a rival.
			id := recordEntryID(recordSourceKey(p.sourceRuns), "")
			asserted[id] = true
			if e, ok := byID[id]; ok {
				// The store already holds the entry under this id, carrying the
				// source and no answer in this locale: an import supplied it, or
				// a seed did. It is corrected rather than replaced, so its
				// origins and the instants it records about its own history stay
				// as they arrived.
				learn(e, p, win.text)
				continue
			}
			learn(memory.Entry{
				ID:          id,
				HintSrcLang: sourceLocale,
				Variants:    map[model.LocaleID][]model.Run{sourceLocale: p.sourceRuns},
				Unit:        p.unit,
				CreatedAt:   now,
				UpdatedAt:   now,
			}, p, win.text)
			continue
		}

		// The record answers this source more than one way. Every answer is a
		// translation a reader approved, so none of them can be discarded and no
		// gate can tell them apart on quality; what tells them apart is where
		// each was approved. So each point keeps an entry of its own, and the
		// fill resolves between them by asking from where it is, instead of the
		// whole project being handed whichever spelling the corpus repeats most.
		res.Contested++
		res.ContestedSources = append(res.ContestedSources, p.listContested())

		written := map[string]bool{}
		for _, point := range p.points() {
			answer := p.resolve(point)
			id := recordEntryID(recordSourceKey(p.sourceRuns), point)
			written[id] = true
			asserted[id] = true
			if e, ok := byID[id]; ok {
				if p.holds(&e, answer.text) && recordEntryHolds(e, point, p.locale, answer.text, p.origin) {
					// The store already says exactly this.
					continue
				}
				// The store already holds this point's entry: correct it in
				// place, so the other locales it carries survive the write.
				same := memory.NormalizeText(e.VariantText(p.locale)) == answer.text
				e.Point = point
				switch fresh, ok := stage(e, p, answer.text); {
				case !ok:
					res.Refused++
				case fresh && !same:
					res.Reconciled++
				}
				continue
			}
			learn(memory.Entry{
				ID:          id,
				HintSrcLang: sourceLocale,
				Variants:    map[model.LocaleID][]model.Run{sourceLocale: p.sourceOf(answer.text)},
				Point:       point,
				Unit:        p.unit,
				CreatedAt:   now,
				UpdatedAt:   now,
			}, p, answer.text)
		}

		// Every other entry the store answers this source with (a seed, an
		// import, an approval promoted by `kapi apply`) is corrected to the
		// answer that governs at ITS point. A project-wide winner would let an
		// entry bound to no location carry one collection's wording into every
		// reader that finds it first.
		for _, e := range existing {
			if written[e.ID] || !e.HasLocale(p.locale) {
				continue
			}
			answer := p.resolve(e.Point)
			if p.holds(&e, answer.text) {
				continue
			}
			if fresh, _ := stage(e, p, answer.text); fresh {
				res.Reconciled++
			}
		}
	}
	return write, nil
}

// fullScoreEntries is the entries tm answers runs with at full score, none
// where the project has no content memory yet.
func fullScoreEntries(ctx context.Context, tm recordMemory, runs []model.Run, sourceLocale model.LocaleID) ([]memory.Entry, error) {
	if tm == nil {
		return nil, nil
	}
	return tm.FullScoreEntries(ctx, runs, sourceLocale)
}

// supersededSource decides whether a committed pair translates the source now
// beside it, and recovers the wording it does translate when it does not.
//
// blessed is the source to absorb the target against; superseded with a nil
// blessed means the pairing is contradicted and the wording it belongs to cannot
// be recovered, so nothing is written for it at all.
//
// The two signals are not alternatives to each other, they answer for different
// units. A decision's basis is per locale and only the decided locale has one; a
// source rewrite is a fact about the source, and every locale of the unit is
// mispaired by it. Reading the record with only the first left the undecided
// locales silently serving the translation of a deleted sentence, which the loop
// then confirmed as caught up.
func supersededSource(
	b *model.Block, u recordUnit, e reviewedEntry, basis basisVerdict, blesses bool,
	srcRuns, tgtRuns []model.Run, prior *priorSourceIndex, corpus *memoryAnswers,
) (blessed []model.Run, superseded bool, err error) {
	// The record's basis names source wording that is gone, while its
	// translation is still on disk. The block whose revision (or, for an older
	// record, hash) IS the basis gives that wording exactly; the memory pairs
	// the translation with it (edit.Classify). Decisions and loop-recorded
	// bases are handled alike. On a fresh clone the wording is unrecoverable,
	// so no pair is written and the loop re-drafts. Once the target has also
	// changed, the pair is absorbed as a fresh pairing.
	if basis == basisStale && blesses {
		runs, _ := prior.runsFor(e.basis, e.contentHash, b)
		return runs, true, nil
	}

	// No usable decision. The block store still holds the source this unit had
	// at the last pass, which the committed target was produced against; a
	// unit whose source has moved since is mispaired in every locale.
	//
	// The same scope applies: the target is stale only when the corpus answers
	// the prior wording with exactly this target. A target rewritten alongside
	// its source is absorbed as a fresh pairing.
	runs, ok := prior.runsForUnit(u.sourceRel, b.ID)
	if !ok || model.RunsText(runs) == model.RunsText(srcRuns) {
		return nil, false, nil
	}
	held, err := corpus.answers(runs, u.locale, tgtRuns)
	if err != nil || !held {
		return nil, false, err
	}
	return runs, true, nil
}

// priorSourceIndex answers "what wording is this translation of?" from the
// project block store, three ways: by the basis a decision recorded, its
// revision (model.EditionRevision of the edition the block was read in) or,
// for a decision recorded before revisions, its hash (state.SourceHash of a
// block's source text), and by the unit the block store keys the source under.
//
// The store alone carries that wording: a decision keeps only the basis, and
// an undecided unit keeps nothing. The absorber runs BEFORE the pass
// re-extracts the working tree, so the store still describes the project as
// it was when the committed targets were last produced.
//
// The scan runs once per run, on the first question. Only a document the
// digest stamp did not skip asks one, and the absorber has already read that
// document through its format readers, which costs more than the scan.
type priorSourceIndex struct {
	ctx    context.Context
	store  blockstore.Store
	source model.LocaleID
	loaded bool
	// sources is every stored source the scan read, which byRev indexes under
	// each key a revision has been asked for under (indexed).
	sources [][]model.Run
	indexed map[model.EditionKey]bool
	byRev   map[string][]model.Run
	byHash  map[string][]model.Run
	byUnit  map[[2]string][]model.Run
}

// newPriorSourceIndex indexes the sources the store holds. source is the
// language they are written in, the key a project read files a source under.
func newPriorSourceIndex(ctx context.Context, store blockstore.Store, source model.LocaleID) *priorSourceIndex {
	return &priorSourceIndex{ctx: ctx, store: store, source: source}
}

// runsFor returns the source runs at the basis a record names for b: by its
// revision where it names one, and by its hash where it was recorded before
// revisions. A revision covers the key it was taken under, and the readers of
// one document file its source under different keys
// (model.Block.SourceRevisions). A revision is therefore looked up under each:
// the project's source language, no language, and the language b's reader
// declared. A revision found under none of them names content the store no
// longer holds. Its text hash could recover another source with the same words
// and other inline codes, so ok is false. ok is also false when the store
// cannot supply the runs (nothing extracted yet, a build with no block store,
// or a store already re-read past the edit).
func (p *priorSourceIndex) runsFor(rev, hash string, b *model.Block) ([]model.Run, bool) {
	if rev == "" && hash == "" {
		return nil, false
	}
	p.load()
	if rev == "" {
		runs, ok := p.byHash[hash]
		return runs, ok
	}
	keys := []model.EditionKey{model.Variant(p.source), {}}
	if b != nil {
		keys = append(keys, model.Variant(b.SourceLocale))
		if declared := b.Properties[model.PropReadSourceLocale]; declared != "" {
			keys = append(keys, model.Variant(model.LocaleID(declared)))
		}
	}
	for _, k := range keys {
		p.indexUnder(k)
	}
	runs, ok := p.byRev[rev]
	return runs, ok
}

// indexUnder indexes every stored source by its revision under k, once per key.
func (p *priorSourceIndex) indexUnder(k model.EditionKey) {
	k = k.Canonical()
	if p.indexed[k] {
		return
	}
	p.indexed[k] = true
	for _, runs := range p.sources {
		if r := model.RunsRevision(k, runs); p.byRev[r] == nil {
			p.byRev[r] = runs
		}
	}
}

// runsForUnit returns the source runs the store holds for one unit of one source
// document, the wording that unit had when the working tree was last read.
func (p *priorSourceIndex) runsForUnit(sourceRel, id string) ([]model.Run, bool) {
	if sourceRel == "" || id == "" {
		return nil, false
	}
	p.load()
	runs, ok := p.byUnit[priorUnitKey(sourceRel, id)]
	return runs, ok
}

// priorUnitKey is the identity the block store places a block by: the source
// document it was extracted from and its in-file id. It is what
// project.BlockStoreHash keys a stored block on, minus the source text, which
// is exactly the part a rewrite moves.
func priorUnitKey(sourceRel, id string) [2]string { return [2]string{sourceRel, id} }

func (p *priorSourceIndex) load() {
	if p.loaded {
		return
	}
	p.loaded = true
	p.sources, p.byHash, p.byUnit = p.scan()
	p.byRev, p.indexed = map[string][]model.Run{}, map[model.EditionKey]bool{}
}

// scan reads every translatable block the store holds and indexes its source
// runs by hash and by unit, keeping each for the revision index. Autocommit,
// not the session-transactional store: this is a read beside the run's own
// writes, and holding the write permit for the length of a full scan would
// stall them. Any failure yields empty indexes, the caller then absorbs no
// differently than it did before the store existed, rather than acting on half
// a scan.
func (p *priorSourceIndex) scan() (sources [][]model.Run, byHash map[string][]model.Run, byUnit map[[2]string][]model.Run) {
	byHash, byUnit = map[string][]model.Run{}, map[[2]string][]model.Run{}
	store := p.store
	if store == nil {
		return nil, byHash, byUnit
	}
	sess, err := store.Begin(p.ctx)
	if err != nil {
		return nil, byHash, byUnit
	}
	defer sess.Close()
	translatable := true
	for b, berr := range sess.Blocks(blockstore.BlockFilter{Translatable: &translatable}) {
		if berr != nil {
			return nil, map[string][]model.Run{}, map[[2]string][]model.Run{}
		}
		// model.RunsText, the same projection model.Block.SourceText makes, so a
		// stored block hashes to the number a decision recorded for it.
		source := b.SourceRuns()
		text := model.RunsText(source)
		if text == "" {
			continue
		}
		h := state.SourceHash(text)
		if _, seen := byHash[h]; !seen {
			byHash[h] = source
		}
		sources = append(sources, source)
		byUnit[priorUnitKey(b.Properties.File, b.ID)] = source
	}
	return sources, byHash, byUnit
}

// memoryAnswers asks the content memory the question `recycle` asks: for this
// source, in this locale, does the corpus already give exactly this translation?
//
// It reads the store's PRE-RUN state, which is the point, an absorbing pass
// stages its writes and flushes them at the end, so what this sees is what the
// previous run left, not what this one is about to assert.
//
// Cached per source: a rewritten unit is asked about once per locale, and the
// full-score query is the same one for all of them.
type memoryAnswers struct {
	ctx    context.Context
	tm     recordMemory
	source model.LocaleID
	cache  map[string][]memory.Entry
}

// answers reports whether the corpus gives the given target for the given source
// in the locale.
func (m *memoryAnswers) answers(src []model.Run, locale model.LocaleID, tgt []model.Run) (bool, error) {
	key := recordSourceKey(src)
	entries, ok := m.cache[key]
	if !ok {
		var err error
		entries, err = fullScoreEntries(m.ctx, m.tm, src, m.source)
		if err != nil {
			return false, fmt.Errorf("read content-memory entries for a rewritten block: %w", err)
		}
		m.cache[key] = entries
	}
	want := memory.NormalizeText(model.FlattenRuns(tgt))
	for _, e := range entries {
		if e.HasLocale(locale) && memory.NormalizeText(e.VariantText(locale)) == want {
			return true, nil
		}
	}
	return false, nil
}

// withRecordOrigin adds the record origin to an entry's origins, replacing the
// one this artifact left last time for the same language so a re-absorbed entry
// does not accumulate a row per run. One that names no language was written
// before origins did, and the first language read from its artifact takes its
// place.
func withRecordOrigin(origins []memory.Origin, origin memory.Origin, now time.Time) []memory.Origin {
	origin.AddedAt = now
	for i, o := range origins {
		if o.Records(origin) || (o.Locale == "" && o.Source == origin.Source && o.Key == origin.Key) {
			origins[i] = origin
			return origins
		}
	}
	return append(origins, origin)
}

// recordRuns projects a paired block onto the source and target runs the memory
// stores, reporting keep=false for a block that carries no pair worth absorbing.
// approved says the project's committed record holds an approval for this unit
// in this locale, with both halves of what it blessed still on disk.
//
// A target identical to its source is a pair only when a person approved it.
// Unapproved, the identity is usually an untranslated catalog leaf. Absorbing
// it would compete at full score with real translations, and since the flow
// skips what recycle matched, it would freeze the leaf untranslated.
//
// Approved, the identity is a person's decision that the wording is right, as
// it is for proper nouns, product names and short labels. Keeping the pair
// stops each pass from re-drafting the unit and overwriting its approval.
func recordRuns(b *model.Block, locale model.LocaleID, approved bool) (src, tgt []model.Run, keep bool) {
	if !b.Translatable {
		return nil, nil, false
	}
	src = b.SourceRuns()
	tgt = b.TargetRuns(locale)
	if len(src) == 0 || len(tgt) == 0 {
		return nil, nil, false
	}
	srcText, tgtText := model.FlattenRuns(src), model.FlattenRuns(tgt)
	if srcText == "" || tgtText == "" {
		return nil, nil, false
	}
	if srcText == tgtText && !approved {
		return nil, nil, false
	}
	return src, tgt, true
}

// pairedRecordBlocks reads the source and the committed target through the same
// configured reader and overlays the target onto the source, so a pair is what
// the collection's own binding says it is. Reading the target with the source's
// format and config is the point: the target is the source document's shape in
// another language, and a reader configured differently would pair different
// blocks.
func (a *App) pairedRecordBlocks(ctx context.Context, u recordUnit, sourceLocale model.LocaleID) ([]*model.Block, Overlaid, error) {
	held := u.locale
	if !samePath(u.sourcePath, u.targetPath) {
		held = "" // the source file holds none of its translations
	}
	sourceBlocks, err := a.recordSource(ctx, u, sourceLocale, held)
	if err != nil {
		return nil, Overlaid{}, err
	}
	over, err := a.pairRecordTarget(ctx, u, sourceLocale, sourceBlocks)
	if err != nil {
		return nil, Overlaid{}, err
	}
	return sourceBlocks, over, nil
}

// recordSource reads the source of u, with the translations into held where the
// file holds them itself.
func (a *App) recordSource(ctx context.Context, u recordUnit, sourceLocale, held model.LocaleID) ([]*model.Block, error) {
	blocks, _, err := project.ReadSourceBlocks(ctx, a.FormatReg, u.root, u.format, u.sourcePath, sourceLocale, held, u.config)
	if err != nil {
		return nil, fmt.Errorf("read source %s: %w", u.sourceRel, err)
	}
	fileUnderSource(blocks, sourceLocale)
	return blocks, nil
}

// pairRecordTarget puts the translations of u's target onto its source blocks.
func (a *App) pairRecordTarget(ctx context.Context, u recordUnit, sourceLocale model.LocaleID, sourceBlocks []*model.Block) (Overlaid, error) {
	targetBlocks, _, err := project.ReadSourceBlocks(ctx, a.FormatReg, u.root, u.format, u.targetPath, sourceLocale, u.locale, u.config)
	if err != nil {
		return Overlaid{}, fmt.Errorf("%w: %s: %w", errTargetUnreadable, u.targetRel, err)
	}
	return a.overlayRecorded(ctx, TranslatedFile{
		Root: u.root, Source: u.sourcePath, Path: u.targetPath, Format: u.format, Locale: u.locale,
	}, sourceLocale, sourceBlocks, targetBlocks), nil
}

// recordUnits enumerates the (source, target, locale) triples whose target the
// recipe names, the same resolution `kapi up` writes through, so the absorber
// reads back exactly where the loop writes.
func recordUnits(ctx context.Context, a *App, proj *project.KapiProject, pctx *project.ProjectContext, root string) ([]recordUnit, error) {
	resolved, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, fmt.Errorf("resolve content: %w", err)
	}
	var units []recordUnit
	points := map[[2]string]string{}
	docs := a.documentIndexOrEmpty(ctx, root)
	for _, rf := range resolved {
		if rf.Item == nil || rf.Item.Target == "" {
			continue
		}
		cfg := mergedFormatConfig(proj, rf.Format, rf.Item)
		point, perr := a.approvalPoint(proj, points, rf)
		if perr != nil {
			return nil, perr
		}
		languages := a.targetLanguagesOf(proj, root, rf)
		for _, loc := range rf.Item.ResolvedTargetLanguages(nil, proj.Defaults) {
			targetPath := expandTargetTemplate(rf.Item.Path, rf.Item.Base, rf.Item.Target, rf.Relative, string(loc), root, proj.Defaults.LocaleFormat)
			if targetPath == "" {
				continue // a name the template cannot hold safely has no target
			}
			if blockedTargetPath(targetPath) != nil {
				continue // an obstructed destination holds no translation
			}
			if languages.refuse(targetPath, loc) != nil {
				continue // the file holds another language
			}
			units = append(units, recordUnit{
				root:       root,
				sourcePath: rf.Path,
				sourceRel:  relSlash(root, rf.Path),
				scope:      docs.Scope(root, rf.Path),
				targetPath: targetPath,
				targetRel:  relSlash(root, targetPath),
				format:     rf.Format,
				config:     cfg,
				locale:     loc,
				point:      point,
			})
		}
	}
	sort.Slice(units, func(i, j int) bool {
		if units[i].sourceRel != units[j].sourceRel {
			return units[i].sourceRel < units[j].sourceRel
		}
		return units[i].locale < units[j].locale
	})
	return units, nil
}

// approvalPoint resolves the context point a resolved source file sits at, as
// the content memory stores it: the product profile and channel the recipe
// governs the file through, and the collection that claims it.
//
// It resolves through project.ResolveGovernanceFor, the same seam a run, a
// check and a push resolve through, so the point an answer is stored under and
// the point a fill asks from are one resolution rather than two that have to
// agree. Cached per collection+item channel, because a collection of a thousand
// files resolves to one point.
func (a *App) approvalPoint(proj *project.KapiProject, cache map[[2]string]string, rf project.ResolvedFile) (string, error) {
	channel := [2]string{rf.Collection}
	if rf.Item != nil && rf.Item.Channel != "" {
		channel[1] = rf.Item.Channel
	}
	if p, ok := cache[channel]; ok {
		return p, nil
	}
	gov, err := proj.ResolveGovernanceFor(a.GovernancePointFor(rf.Collection, rf.Relative))
	if err != nil {
		return "", fmt.Errorf("resolve the point of %s: %w", rf.Relative, err)
	}
	p := memory.NewPoint(gov.Profile, gov.Channel, rf.Collection)
	cache[channel] = p
	return p, nil
}

// recordDigest is the content identity one (source, target) pair is keyed by.
// Both sides matter: a source edit changes which blocks pair with which, and a
// target edit changes the answers. ok=false means there is no committed target
// yet, which is ordinary pending work rather than an error. Both files are
// read through the project root, so a file that is a link out of the project
// is an error, never read.
func recordDigest(u recordUnit) (string, bool, error) {
	targetBytes, err := rootpath.ReadFile(u.root, u.targetPath)
	if err != nil {
		if _, escaped := errors.AsType[*rootpath.EscapeError](err); !escaped && errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read committed target %s: %w", u.targetRel, err)
	}
	sourceBytes, err := rootpath.ReadFile(u.root, u.sourcePath)
	if err != nil {
		return "", false, fmt.Errorf("read source %s: %w", u.sourceRel, err)
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(string(sourceBytes), string(targetBytes))))
	return hex.EncodeToString(sum[:]), true, nil
}

// recordSourceKey identifies a source by the keys the memory matches on, so two
// occurrences of the same string in the same shape are one pair with two votes
// rather than two competing entries.
func recordSourceKey(runs []model.Run) string {
	return partjoin.NUL(memory.NormalizeText(model.RunsStructuralText(runs)), memory.NormalizeText(model.FlattenRuns(runs)))
}

// recordKey scopes a source to one locale: the votes are per locale, because the
// answers are.
func recordKey(locale model.LocaleID, runs []model.Run) [2]string {
	return [2]string{string(locale), recordSourceKey(runs)}
}

// recordEntryPrefix marks an id the record absorber minted, and nothing else
// does, which is what lets a pass tell what it taught the corpus from what the
// corpus was taught elsewhere.
const recordEntryPrefix = "record:"

// recordEntryID is the deterministic id a record-derived entry carries, so a
// re-absorbed pair updates its own row instead of adding a rival.
//
// It keys on the source AND the point that approved the answer. The source
// alone would be right if a project answered each string once, and it is why a
// second reviewed answer could only ever displace the first: two collections
// reviewed apart wrote to one row and the last write won. The point is what
// gives each approval a row of its own; the locale is not part of it, because
// an entry is multilingual and every locale's answer at one point belongs in
// the same one.
func recordEntryID(sourceKey, point string) string {
	key := sourceKey
	if point != "" {
		key = partjoin.AppendNUL(sourceKey, point)
	}
	sum := sha256.Sum256([]byte(key))
	return recordEntryPrefix + hex.EncodeToString(sum[:])[:24]
}

// recordRelearn is a pass that has to re-establish the absorber's own entries
// under the identity in force, because the store was last written under an
// older one.
//
// It drops only ids the absorber mints. Seeds, imports and approvals are
// corrected through the usual path.
//
// The drop runs AFTER the pass. A row the current identity still mints is
// re-asserted unchanged, so an entry a context bundle carried keeps the
// instants it arrived with; only rows the pass did not reach are swept. An
// entry keyed on its source alone would otherwise remain as a rival answer
// bound to no location, competing at full score with the governing approvals
// for every reader that cannot name its point.
type recordRelearn struct {
	// owed is false for a store already under the current identity, which is
	// every pass after the first.
	owed bool
	// empty says that the content memory held no entry at all.
	empty bool
	// stale is the absorber's entry ids as the store held them before the pass.
	stale map[string]bool
}

// beginRecordRelearn reads what the absorber taught a store written under an
// older identity. The pass then reads every committed target rather than
// skipping the ones whose bytes have not moved. A nil db is a project with no
// store, which holds no identity yet.
func beginRecordRelearn(ctx context.Context, db *projectdb.DB, tm recordMemory) (recordRelearn, error) {
	if db != nil {
		if scheme, _, err := db.Meta(ctx, MetaRecordScheme); err == nil && scheme == recordSchemeCurrent {
			return recordRelearn{}, nil
		}
	}
	r := recordRelearn{owed: true, stale: map[string]bool{}}
	if tm == nil {
		return r, nil
	}
	entries, err := tm.Entries(ctx)
	if err != nil {
		return recordRelearn{}, fmt.Errorf("read the content memory to re-learn the committed record: %w", err)
	}
	r.empty = len(entries) == 0
	for _, e := range entries {
		if strings.HasPrefix(e.ID, recordEntryPrefix) {
			r.stale[e.ID] = true
		}
	}
	return r, nil
}

// unasserted is the absorber's rows the pass did not assert, in order.
func (r recordRelearn) unasserted(asserted map[string]bool) []string {
	var ids []string
	for id := range r.stale {
		if !asserted[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// finish drops the rows ids names, and records that the store is keyed under
// the identity in force.
func (r recordRelearn) finish(ctx context.Context, db *projectdb.DB, writer *projector.Projector, ids []string) error {
	if !r.owed {
		return nil
	}
	batch := writer.Batch()
	for _, id := range ids {
		if derr := batch.Memory().Delete(ctx, id); derr != nil {
			return fmt.Errorf("forget content-memory entry %s: %w", id, derr)
		}
	}
	if err := batch.Commit(ctx); err != nil {
		return fmt.Errorf("forget %d content-memory entries: %w", len(ids), err)
	}
	if perr := db.PutMeta(ctx, MetaRecordScheme, recordSchemeCurrent); perr != nil &&
		!errors.Is(perr, projectdb.ErrNoStore) {
		return perr
	}
	return nil
}

// recordEntryHolds reports that a stored entry already says what the pass would
// write for one locale: the same point, the same wording, and the same record
// origin apart from the instant it was added.
//
// An entry that holds it is left alone. The only difference a write would make
// is to the three instants an entry records about its own history, and those
// belong to whoever taught the corpus first. A snapshot and a bundle carry
// them, so a pass that stamped them with its own clock would make two snapshots
// of an unchanged project differ.
func recordEntryHolds(e memory.Entry, point string, locale model.LocaleID, text string, origin memory.Origin) bool {
	if e.Point != point || !e.HasLocale(locale) {
		return false
	}
	if memory.NormalizeText(e.VariantText(locale)) != text {
		return false
	}
	for _, o := range e.Origins {
		if !o.Records(origin) {
			continue
		}
		o.AddedAt = origin.AddedAt
		return o == origin
	}
	return false
}

// loadRecordDigests reads the per-artifact absorb stamps. Any uncertainty
// yields an empty map, so every artifact reads as needing an absorb, the safe
// direction, since absorbing again is idempotent while skipping leaves the store
// behind git.
func loadRecordDigests(ctx context.Context, db *projectdb.DB) map[string]string {
	v, ok, err := db.Meta(ctx, MetaRecordDigests)
	if err != nil || !ok {
		return map[string]string{}
	}
	var stamps map[string]string
	if json.Unmarshal([]byte(v), &stamps) != nil || stamps == nil {
		return map[string]string{}
	}
	return stamps
}

// saveRecordDigests records the per-artifact absorb stamps. The map is rebuilt
// from the artifacts this pass saw, so a target removed from the recipe stops
// being remembered.
func saveRecordDigests(ctx context.Context, db *projectdb.DB, stamps map[string]string) error {
	data, err := json.Marshal(stamps)
	if err != nil {
		return fmt.Errorf("encode record digests: %w", err)
	}
	if err := db.PutMeta(ctx, MetaRecordDigests, string(data)); err != nil && !errors.Is(err, projectdb.ErrNoStore) {
		return err
	}
	return nil
}

// targetKindOf is how the translation a block holds for locale was made: its
// own origin when it carries one, else the origin the flow's write that left
// it recorded in the block history. Empty when neither says, as for wording a
// person wrote in a file.
func targetKindOf(b *model.Block, locale model.LocaleID, recorded *reviewedDocument) string {
	if kind := b.TargetOriginKind(locale); kind != "" {
		return kind
	}
	if b == nil {
		return ""
	}
	return recorded.producerKind(b)
}

// governingFingerprintOf reads the governing context a block's committed target
// stands under. The target's own stamp answers first: a bilingual format keeps
// the producer's Origin beside the words. Most delivered formats keep no such
// slot, so the project's record answers next: the context the decider approved
// the unit under, or the producer's stamp the loop recorded. The record is read
// only while it describes the translation on disk.
//
// Empty when neither carries a statement: the answer was produced under no
// governing context, or before anything recorded one.
func governingFingerprintOf(b *model.Block, locale model.LocaleID, recorded *reviewedDocument) string {
	if b == nil {
		return ""
	}
	if t, ok := b.TargetEdition(locale); ok && t.Origin.ContextFingerprint != "" {
		return t.Origin.ContextFingerprint
	}
	return recorded.governingFingerprint(b)
}
