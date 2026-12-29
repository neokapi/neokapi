package change_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/change/changetest"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/safeio"
)

// memHome is a home that keeps documents in memory: each document a list of
// blocks with their editions, and a head that every commit moves. It holds a
// bilingual document, so every edition lives in the document.
type memHome struct {
	mu   sync.Mutex
	docs map[string]*memDoc
	// openErr, when set, is what opening any document returns.
	openErr error
	// beforeSettle, when set, is called once a document is staged and
	// before its commit lock is taken.
	beforeSettle func(doc string)
	// failCommit, when set, is the document whose commit fails.
	failCommit string
	// kv makes every document a monolingual key-value catalog whose home
	// adds and removes blocks (structure_test.go); restructure, when set,
	// replaces how the home writes structural edits; writes, when set, are
	// the only structural operations the home writes.
	kv          bool
	restructure func(blocks []*model.Block, e change.StructuralEdit) ([]*model.Block, *change.Error)
	writes      []change.Kind
	// keeps, when set, is what the home's format keeps of a block's content,
	// which every place answers with (kept_test.go).
	keeps format.ContentKeeper
	// drops makes the home a writer that takes no change: a stage leaves the
	// document's bytes as they were.
	drops bool
}

type memDoc struct {
	// commit is the document's commit lock.
	commit sync.Mutex
	head   int
	blocks []memBlock
}

type memBlock struct {
	key          string
	translatable bool
	editions     map[model.EditionKey][]model.Run
	// derived holds what an edition records it was made from, for a home
	// that carries derivations.
	derived map[model.EditionKey]model.Derivation
}

func newMemHome(docs map[string][]memBlock) *memHome {
	h := &memHome{docs: map[string]*memDoc{}}
	for name, bs := range docs {
		h.docs[name] = &memDoc{blocks: bs}
	}
	return h
}

func textBlock(key, en string, targets ...string) memBlock {
	b := memBlock{key: key, translatable: true, editions: map[model.EditionKey][]model.Run{{}: {model.TextR(en)}}}
	for i := 0; i+1 < len(targets); i += 2 {
		b.editions[model.EditionKey{Locale: model.LocaleID(targets[i])}] = []model.Run{model.TextR(targets[i+1])}
	}
	return b
}

// build makes the model blocks a session reads: fresh ones, so nothing a
// stage does reaches the home before it commits.
func (d *memDoc) build() []*model.Block {
	out := make([]*model.Block, 0, len(d.blocks))
	for i, mb := range d.blocks {
		b := model.NewRunsBlock(fmt.Sprintf("tu%d", i+1), slices.Clone(mb.editions[model.EditionKey{}]))
		b.Name = mb.key
		b.SourceLocale = "en"
		b.Translatable = mb.translatable
		for k, runs := range mb.editions {
			if k.IsZero() {
				continue
			}
			b.SetTargetEdition(k, model.Edition{Runs: slices.Clone(runs)})
		}
		for k, d := range mb.derived {
			b.SetDerivation(k, &d)
		}
		out = append(out, b)
	}
	return out
}

func capture(blocks []*model.Block) []memBlock {
	out := make([]memBlock, 0, len(blocks))
	for _, b := range blocks {
		mb := memBlock{key: b.Name, translatable: b.Translatable, editions: map[model.EditionKey][]model.Run{}}
		for _, k := range b.EditionKeys() {
			ed, _ := b.Edition(k)
			if b.IsSourceEdition(k) {
				k = model.EditionKey{}
			}
			mb.editions[k] = ed.Runs
		}
		out = append(out, mb)
	}
	return out
}

func (h *memHome) Name() string { return "memory" }

func (h *memHome) Open(_ context.Context, doc string) (change.Session, error) {
	if h.openErr != nil {
		return nil, h.openErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.docs[doc]; !ok {
		return nil, &change.Error{Code: change.CodeNotFound, Message: "no document " + doc}
	}
	return &memSession{h: h, doc: doc}, nil
}

func (h *memHome) snapshot(doc string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	d := h.docs[doc]
	var b strings.Builder
	fmt.Fprintf(&b, "head %d\n", d.head)
	for _, mb := range d.blocks {
		keys := make([]string, 0, len(mb.editions))
		for k := range mb.editions {
			t, _ := k.MarshalText()
			keys = append(keys, string(t))
		}
		slices.Sort(keys)
		for _, k := range keys {
			ek, _ := model.ParseEditionKey(k)
			fmt.Fprintf(&b, "%s@%s=%s\n", mb.key, k, model.RunsEditText(mb.editions[ek]))
		}
	}
	return b.String()
}

type memSession struct {
	h   *memHome
	doc string
}

func (s *memSession) Info() change.DocInfo {
	if s.h.kv {
		// The writer declares both structural operations; the session says
		// which of them the home writes (Structural).
		return change.DocInfo{Doc: s.doc, Format: "memory-kv", SourceLocale: "en", Editions: change.EditionsPerFile,
			Capabilities: change.Capabilities{Format: "memory-kv", Declared: format.EditCapabilities{Structural: []string{"delete_block", "insert_block"}}}}
	}
	return change.DocInfo{Doc: s.doc, Format: "memory", SourceLocale: "en", Editions: change.EditionsInFile}
}

func (s *memSession) Place(k model.EditionKey) change.Place {
	if s.h.kv && !k.IsZero() && k.Locale != "en" {
		// A key-value catalog holds its own language only.
		return change.Place{Kind: change.PlaceNone}
	}
	return change.Place{Kind: change.PlaceInDocument, Keeps: s.h.keeps}
}

// Structural is what the home writes: insert_block and delete_block in a
// key-value catalog.
func (s *memSession) Structural() []change.Kind {
	if !s.h.kv {
		return nil
	}
	if s.h.writes != nil {
		return s.h.writes
	}
	return []change.Kind{change.KindInsertBlock, change.KindDeleteBlock}
}

func (s *memSession) headOf() int {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.h.docs[s.doc].head
}

func (s *memSession) current() ([]*model.Block, int) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	d := s.h.docs[s.doc]
	return d.build(), d.head
}

func (s *memSession) Read(_ context.Context, _ change.Want, fn func(*model.Block) error) (string, error) {
	blocks, head := s.current()
	for _, b := range blocks {
		if err := fn(b); err != nil {
			if errors.Is(err, change.ErrStop) {
				break
			}
			return "", err
		}
	}
	return fmt.Sprintf("head:%d", head), nil
}

func (s *memSession) Stage(_ context.Context, want change.Want, e change.Editor) (change.Staged, error) {
	st := &memStaged{s: s, e: e, want: want}
	if err := st.run(); err != nil {
		return nil, err
	}
	return st, nil
}

func (s *memSession) Close() error { return nil }

type memStaged struct {
	s       *memSession
	e       change.Editor
	want    change.Want
	head    int
	blocks  []*model.Block
	changed bool
	locked  bool
	written bool
}

func (st *memStaged) run() error {
	st.blocks, st.head = st.s.current()
	st.changed = false
	if st.want.Structural {
		if err := st.restructure(); err != nil {
			return err
		}
	}
	st.e.Begin()
	for _, b := range st.blocks {
		keys, err := st.e.Edit(b)
		if err != nil {
			return err
		}
		st.changed = st.changed || len(keys) > 0
	}
	return st.e.End()
}

// restructure reads the blocks for the editor's structural operations and
// writes the edits it returns: a removed block leaves the list, an added one
// joins it beside its anchor, or last.
func (st *memStaged) restructure() error {
	r, ok := st.e.(change.Restructurer)
	if !ok {
		return errors.New("the editor adds and removes no blocks")
	}
	r.StartStructure()
	for _, b := range st.blocks {
		r.Locate(b)
	}
	edits, err := r.Structure()
	if err != nil {
		return err
	}
	for _, e := range edits {
		write := st.s.h.restructure
		if write == nil {
			write = memRestructure
		}
		blocks, rerr := write(st.blocks, e)
		if rerr != nil {
			r.Refuse(e, rerr)
			return change.ErrRefused
		}
		st.blocks = blocks
	}
	st.changed = true
	return nil
}

// memRestructure writes one structural edit into a list of blocks.
func memRestructure(blocks []*model.Block, e change.StructuralEdit) ([]*model.Block, *change.Error) {
	at := func(key string) int {
		return slices.IndexFunc(blocks, func(b *model.Block) bool { return b.Name == key })
	}
	switch e.Kind {
	case change.KindDeleteBlock:
		i := at(e.Key)
		if i < 0 {
			return nil, &change.Error{Code: change.CodeUnsupported, Message: "no block " + e.Key}
		}
		return slices.Delete(blocks, i, i+1), nil
	case change.KindInsertBlock:
		nb := model.NewRunsBlock("new-"+e.Key, slices.Clone(e.Editions[model.EditionKey{}]))
		nb.Name, nb.SourceLocale, nb.Translatable = e.Key, "en", true
		pos := len(blocks)
		if e.Anchor != "" {
			pos = at(e.Anchor)
			if pos < 0 {
				return nil, &change.Error{Code: change.CodeUnsupported, Message: "no block " + e.Anchor}
			}
			if !e.Before {
				pos++
			}
		}
		return slices.Insert(blocks, pos, nb), nil
	}
	return blocks, nil
}

func (st *memStaged) Files() []change.StagedFile {
	before := fmt.Sprintf("head:%d", st.head)
	after := before
	if st.changed && !st.s.h.drops {
		after = fmt.Sprintf("head:%d", st.head+1)
	}
	return []change.StagedFile{{File: st.s.doc, Before: before, After: after, Written: st.written}}
}

func (st *memStaged) Diff() string        { return "" }
func (st *memStaged) LockKeys() []string  { return []string{st.s.doc} }
func (st *memStaged) doc() *memDoc        { return st.s.h.docs[st.s.doc] }
func (st *memStaged) headNow() (head int) { return st.s.headOf() }

func (st *memStaged) Lock(_ context.Context, key string) error {
	if st.locked {
		return nil
	}
	if key != st.s.doc {
		return fmt.Errorf("no lock %s", key)
	}
	if hook := st.s.h.beforeSettle; hook != nil {
		hook(st.s.doc)
	}
	st.doc().commit.Lock()
	st.locked = true
	return nil
}

func (st *memStaged) Settle(ctx context.Context) error {
	if err := st.Lock(ctx, st.s.doc); err != nil {
		return err
	}
	if st.headNow() == st.head {
		return nil
	}
	return st.run()
}

func (st *memStaged) Commit(context.Context) error {
	if !st.changed {
		return nil
	}
	if st.s.h.failCommit == st.s.doc {
		return errors.New("disk full")
	}
	st.s.h.mu.Lock()
	defer st.s.h.mu.Unlock()
	d := st.doc()
	d.blocks = capture(st.blocks)
	d.head++
	st.written = true
	return nil
}

func (st *memStaged) Release() error {
	if st.locked {
		st.locked = false
		st.doc().commit.Unlock()
	}
	return nil
}

// memFormats knows the in-memory format.
type memFormats struct{}

func (memFormats) Facts(name string) (change.FormatFacts, bool) {
	switch name {
	case "memory":
		return change.FormatFacts{Name: "memory", Editable: true, Interchange: true}, true
	case "memory-kv":
		return change.FormatFacts{Name: "memory-kv", Editable: true, Edit: format.EditCapabilities{Structural: []string{"delete_block", "insert_block"}}}, true
	}
	return change.FormatFacts{}, false
}

var (
	svcPerson = change.Actor{Kind: change.ActorPerson, Name: "ada"}
	svcAgent  = change.Actor{Kind: change.ActorAgent, Name: "claude", Session: "s1"}
)

func newMemService(h *memHome, opts ...change.Option) *change.Service {
	return change.NewService(memFormats{}, change.OneHome(h), opts...)
}

func readBlock(t *testing.T, svc *change.Service, doc, key string) change.BlockRead {
	t.Helper()
	page, err := svc.Read(context.Background(), change.ReadRequest{Doc: doc, Blocks: []string{key}})
	require.NoError(t, err)
	require.Len(t, page.Blocks, 1)
	return page.Blocks[0]
}

func edit(at change.Ref, ifMatch, text string) change.Op {
	return change.Op{Kind: change.KindSetContent, At: at, IfMatch: ifMatch, Body: &change.SetContent{Text: &text}}
}

func atEdition(r change.Ref, edition string) change.Ref {
	k, err := model.ParseEditionKey(edition)
	if err != nil {
		panic(err)
	}
	r.Edition = k
	return r
}

func TestService_Conformance(t *testing.T) {
	changetest.Run(t, func(t *testing.T) changetest.Env {
		h := newMemHome(map[string][]memBlock{
			"a": {textBlock("one", "First"), textBlock("two", "Second")},
			"b": {textBlock("three", "Third")},
		})
		return changetest.Env{
			Service:         newMemService(h),
			DocA:            "a",
			DocB:            "b",
			Snapshot:        func(t *testing.T, doc string) []byte { return []byte(h.snapshot(doc)) },
			SetBeforeSettle: func(fn func(string)) { h.beforeSettle = fn },
		}
	})
}

// denyAgents refuses every operation an agent sends.
type denyAgents struct{}

func (denyAgents) Permit(actor change.Actor, _ *change.Set, op change.Op) *change.Error {
	if actor.Kind == change.ActorAgent && op.Kind == change.KindTerm {
		return &change.Error{Code: change.CodeNotPermitted, Message: "an agent observes a term; a person keeps it"}
	}
	return nil
}

func TestService_PolicyRefusesBeforeAnythingIsRead(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First")}})
	svc := newMemService(h, change.WithPolicy(denyAgents{}))
	b := readBlock(t, svc, "a", "one")
	before := h.snapshot("a")
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(b.Ref, b.Rev, "Edited"),
		{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "handbook"}},
	}}, svcAgent)
	require.NoError(t, err)
	assert.Equal(t, change.SetRefused, res.Status)
	assert.Equal(t, change.CodeNotPermitted, res.Ops[1].Error.Code)
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, before, h.snapshot("a"))
}

// wordCheck fails every edition that holds a word.
type wordCheck struct {
	word   string
	seen   [][]change.EditionChange
	report bool
	// previewing records, per call, whether the call's context was a
	// preview's.
	previewing []bool
	// senders records, per call, who sent the change set.
	senders []change.Actor
}

func (c *wordCheck) Check(ctx context.Context, changes []change.EditionChange) ([]change.CheckOutcome, string, error) {
	c.seen = append(c.seen, changes)
	c.previewing = append(c.previewing, change.Previewing(ctx))
	if sender, ok := change.Sender(ctx); ok {
		c.senders = append(c.senders, sender)
	}
	out := make([]change.CheckOutcome, len(changes))
	find := func(runs []model.Run) []change.Finding {
		if strings.Contains(model.RunsText(runs), c.word) {
			return []change.Finding{{Rule: "terms.vocabulary", Message: "avoid " + c.word, Fails: !c.report}}
		}
		return nil
	}
	for i, ch := range changes {
		out[i] = change.CheckOutcome{Before: find(ch.Before), After: find(ch.After)}
	}
	return out, "gov_1", nil
}

func TestService_CommitCheck(t *testing.T) {
	newHome := func() *memHome {
		return newMemHome(map[string][]memBlock{"a": {textBlock("one", "Please utilize the form"), textBlock("two", "Clean text")}})
	}

	t.Run("an introduced failing finding refuses the change set under enforce", func(t *testing.T) {
		h := newHome()
		check := &wordCheck{word: "utilize"}
		svc := newMemService(h, change.WithCommitCheck(check))
		b := readBlock(t, svc, "a", "two")
		before := h.snapshot("a")
		res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{edit(b.Ref, b.Rev, "Now utilize it")}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status)
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeGateFailed, res.Ops[0].Error.Code)
		assert.Contains(t, res.Ops[0].Error.Message, "introduces 1 failing finding in")
		assert.Empty(t, res.Ops[0].Findings, "the findings are the document's")
		assert.Empty(t, res.Ops[0].After, "a refused operation reports no revision it did not write")
		require.Len(t, res.Docs, 1, "the refused change set lists the document it read")
		assert.False(t, res.Docs[0].Written)
		assert.Nil(t, res.Docs[0].After)
		require.Len(t, res.Docs[0].Findings, 1)
		assert.Equal(t, "terms.vocabulary", res.Docs[0].Findings[0].Rule)
		require.NotNil(t, res.Docs[0].Findings[0].At)
		assert.Equal(t, "two", res.Docs[0].Findings[0].At.Block)
		assert.Equal(t, before, h.snapshot("a"), "nothing is written")
		require.Len(t, check.seen, 1)
		require.Len(t, check.seen[0], 1)
		assert.Equal(t, "Clean text", model.RunsText(check.seen[0][0].Before))
		assert.Equal(t, "Now utilize it", model.RunsText(check.seen[0][0].After))
	})

	t.Run("a preview's check is told it is a preview", func(t *testing.T) {
		h := newHome()
		check := &wordCheck{word: "utilize"}
		svc := newMemService(h, change.WithCommitCheck(check))
		b := readBlock(t, svc, "a", "two")
		for _, mode := range []change.Mode{change.ModePreview, change.ModeApply} {
			res, err := svc.Apply(context.Background(), change.Set{Mode: mode, Ops: []change.Op{edit(b.Ref, b.Rev, "Now use it")}}, svcPerson)
			require.NoError(t, err)
			require.NotEqual(t, change.SetRefused, res.Status, "%+v", res.Ops)
		}
		assert.Equal(t, []bool{true, false}, check.previewing, "a preview's hooks read the stores that exist and create none")
	})

	t.Run("the check gets the sender of the change set", func(t *testing.T) {
		check := &wordCheck{word: "utilize"}
		svc := newMemService(newHome(), change.WithCommitCheck(check))
		for _, sender := range []change.Actor{svcPerson, svcAgent} {
			b := readBlock(t, svc, "a", "two")
			res, err := svc.Apply(context.Background(), change.Set{Mode: change.ModePreview, Ops: []change.Op{edit(b.Ref, b.Rev, "Now use it")}}, sender)
			require.NoError(t, err)
			require.Equal(t, change.SetPreviewed, res.Status, "%+v", res.Ops)
		}
		assert.Equal(t, []change.Actor{svcPerson, svcAgent}, check.senders)
		_, ok := change.Sender(context.Background())
		assert.False(t, ok)
	})

	t.Run("a violation the edition already had is not held against the edit", func(t *testing.T) {
		h := newHome()
		svc := newMemService(h, change.WithCommitCheck(&wordCheck{word: "utilize"}))
		b := readBlock(t, svc, "a", "one")
		res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{edit(b.Ref, b.Rev, "Please utilize this form")}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	})

	t.Run("a removed edition reaches the check with nothing after it", func(t *testing.T) {
		h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "Please utilize the form", "nb", "Vennligst bruk skjemaet")}})
		check := &wordCheck{word: "utilize"}
		svc := newMemService(h, change.WithCommitCheck(check))
		b := readBlock(t, svc, "a", "one")
		nb := b.Editions["nb"]
		res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
			{Kind: change.KindRemoveEdition, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Body: &change.RemoveEdition{}},
		}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
		require.Len(t, check.seen, 1)
		require.Len(t, check.seen[0], 1)
		removed := check.seen[0][0]
		assert.Equal(t, change.RoleDerived, removed.Role)
		assert.Equal(t, nb.Rev, removed.BeforeRev)
		assert.Equal(t, model.AbsentRevision, removed.AfterRev, "a removed edition is absent after the change")
		assert.Nil(t, removed.After)
		assert.Equal(t, "Vennligst bruk skjemaet", model.RunsText(removed.Before))
	})

	t.Run("a person's report gate lands the edit and records the override", func(t *testing.T) {
		h := newHome()
		rec := &memRecorder{}
		svc := newMemService(h, change.WithCommitCheck(&wordCheck{word: "utilize"}), change.WithRecorder(rec))
		b := readBlock(t, svc, "a", "two")
		res, err := svc.Apply(context.Background(), change.Set{Gate: change.GateReport, Ops: []change.Op{edit(b.Ref, b.Rev, "Now utilize it")}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
		require.Len(t, res.Docs, 1)
		require.Len(t, res.Docs[0].Findings, 1)
		require.Len(t, rec.records, 1)
		assert.Len(t, rec.records[0].Overridden, 1)
		assert.Equal(t, "gov_1", rec.records[0].Fingerprint)
	})
}

// memRecorder keeps what it is handed.
type memRecorder struct {
	records []change.Record
}

func (r *memRecorder) Record(_ context.Context, rec change.Record) (string, error) {
	r.records = append(r.records, rec)
	return fmt.Sprintf("op_%d", len(r.records)), nil
}

// A sender in the process builds operations without the decoder; the service
// checks each body as Decode does, so an outcome the contract does not name
// is refused rather than read as some other decision.
func TestService_RefusesABodyTheDecoderWouldRefuse(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	svc := newMemService(h)
	b := readBlock(t, svc, "a", "one")
	nb := b.Editions["nb"]
	before := h.snapshot("a")
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(b.Ref, b.Rev, "Edited"),
		{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Body: &change.Decide{Outcome: "approve"}},
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetRefused, res.Status)
	require.NotNil(t, res.Ops[1].Error)
	assert.Equal(t, change.CodeInvalid, res.Ops[1].Error.Code)
	assert.Equal(t, "/ops/1/outcome", res.Ops[1].Error.Pointer)
	assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
	assert.Equal(t, before, h.snapshot("a"))
}

// A change set with no operation applies and changes nothing: no document is
// written and nothing is recorded, in either mode, as a run that changes
// nothing prints it.
func TestService_AnEmptyChangeSetAppliesAndWritesNothing(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First")}})
	rec := &memRecorder{}
	svc := newMemService(h, change.WithRecorder(rec))
	before := h.snapshot("a")
	for _, tc := range []struct {
		mode change.Mode
		want change.SetStatus
	}{{change.ModeApply, change.SetApplied}, {change.ModePreview, change.SetPreviewed}} {
		set, err := change.Decode(strings.NewReader(`{"mode":"` + string(tc.mode) + `","ops":[]}`))
		require.NoError(t, err)
		res, err := svc.Apply(context.Background(), set, svcPerson)
		require.NoError(t, err)
		assert.Equal(t, tc.want, res.Status)
		assert.Empty(t, res.Ops)
		assert.Empty(t, res.Docs)
		assert.Nil(t, res.Record)
		assert.Nil(t, res.Error)
	}
	assert.Empty(t, rec.records, "nothing is recorded")
	assert.Equal(t, before, h.snapshot("a"))
}

func TestService_RecordsWhatLanded(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	rec := &memRecorder{}
	svc := newMemService(h, change.WithRecorder(rec), change.WithOrigin("desktop"))
	b := readBlock(t, svc, "a", "one")
	nb := b.Editions["nb"]

	res, err := svc.Apply(context.Background(), change.Set{Mode: change.ModePreview, Ops: []change.Op{edit(b.Ref, b.Rev, "Initial")}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetPreviewed, res.Status)
	assert.Empty(t, rec.records, "a preview records nothing")

	set := change.Set{Note: "fix the wording", Ops: []change.Op{
		edit(b.Ref, b.Rev, "Initial"),
		edit(atEdition(b.Ref, "nb"), nb.Rev, "Innledende"),
	}}
	res, err = svc.Apply(context.Background(), set, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	require.NotNil(t, res.Record)
	assert.Equal(t, "op_1", *res.Record)
	require.Len(t, rec.records, 1)
	r := rec.records[0]
	assert.Equal(t, "desktop", r.Origin)
	assert.Equal(t, svcPerson, r.Actor)
	require.NotNil(t, r.Set)
	assert.Equal(t, "fix the wording", r.Set.Note)
	require.Len(t, r.Transitions, 2)
	assert.Equal(t, change.RoleAuthoritative, r.Transitions[0].Role)
	assert.Equal(t, b.Rev, r.Transitions[0].BeforeRev)
	assert.Equal(t, res.Ops[0].After, r.Transitions[0].AfterRev)
	assert.Equal(t, model.ComputeContentHash("Initial"), r.Transitions[0].ContentHash)
	assert.Equal(t, change.RoleDerived, r.Transitions[1].Role)
	assert.Equal(t, "nb", r.Transitions[1].Ref.EditionText())
	assert.Equal(t, res.Ops[0].After, r.Transitions[1].Basis, "the derived edition records the authoritative revision it was made against")
	assert.Equal(t, []change.Invalidation{{Edition: "nb", Reason: change.ReasonBasisMoved}}, res.Ops[0].Invalidates)
	for i, tr := range r.Transitions {
		assert.Equal(t, []change.Kind{set.Ops[i].Kind}, tr.Ops, "each transition names the operation that changed its edition")
	}

	_, err = svc.Apply(context.Background(), set, svcPerson)
	require.NoError(t, err)
	assert.Len(t, rec.records, 1, "a refused change set records nothing")
}

// memAssets applies decisions and terms in memory.
type memAssets struct {
	prepared, applied []string
	// bases are the authoritative revisions each decision was recorded
	// against, in the order applied.
	bases  []string
	refuse string
	// during, when set, is called as each operation is applied.
	during func()
}

func (a *memAssets) Prepare(_ context.Context, _ change.Actor, op change.Op, target *change.DecisionTarget) *change.Error {
	a.prepared = append(a.prepared, string(op.Kind))
	if body, ok := op.Body.(*change.Term); ok && body.Term == a.refuse {
		return &change.Error{Code: change.CodeInvalid, Field: "term", Message: "refused"}
	}
	return nil
}

func (a *memAssets) Apply(_ context.Context, _ change.Actor, _ *change.Set, op change.Op, target *change.DecisionTarget) (change.OpStatus, *change.Error) {
	if a.during != nil {
		a.during()
	}
	switch body := op.Body.(type) {
	case *change.Decide:
		a.applied = append(a.applied, fmt.Sprintf("decide %s %s@%s %s %q on %q", body.Outcome, target.Ref.Block, target.Ref.EditionText(), target.Rev, target.Text, target.SourceText))
		a.bases = append(a.bases, target.SourceRev)
	case *change.Term:
		a.applied = append(a.applied, "term "+body.Term)
	}
	return change.OpApplied, nil
}

func TestService_DecisionsAndAssetsFollowTheContent(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	assets := &memAssets{}
	svc := newMemService(h, change.WithAssets(assets))
	b := readBlock(t, svc, "a", "one")
	nb := b.Editions["nb"]

	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "handbook"}},
		edit(atEdition(b.Ref, "nb"), nb.Rev, "Innledende"),
		{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	after := res.Ops[1].After
	assert.Equal(t, []string{"term handbook", `decide establish one@nb ` + after + ` "Innledende" on "First"`}, assets.applied,
		"assets apply in the order of the change set, after the content, and a decision binds to the content that landed")
	assert.Equal(t, []string{b.Rev}, assets.bases, "a decision names the authoritative revision beside it, its basis")
	assert.Equal(t, change.OpApplied, res.Ops[2].Status)
	assert.Equal(t, after, res.Ops[2].After)

	t.Run("a decision on content that moved is stale", func(t *testing.T) {
		res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
			{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
		}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status)
		assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
		require.NotNil(t, res.Ops[0].Current)
		assert.Equal(t, "Innledende", res.Ops[0].Current.Text)
	})

	t.Run("an asset the store would refuse refuses the content too", func(t *testing.T) {
		assets.refuse = "bad"
		cur := readBlock(t, svc, "a", "one")
		before := h.snapshot("a")
		res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
			edit(cur.Ref, cur.Rev, "Changed"),
			{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "bad"}},
		}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status)
		assert.Equal(t, change.OpNotApplied, res.Ops[0].Status)
		assert.Equal(t, before, h.snapshot("a"))
	})

	t.Run("without a host for assets they are unsupported", func(t *testing.T) {
		res, err := newMemService(h).Apply(context.Background(), change.Set{Ops: []change.Op{
			{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "handbook"}},
		}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status)
		assert.Equal(t, change.CodeUnsupported, res.Ops[0].Error.Code)
	})
}

// A decision's basis binds the source its sender read: under require_basis a
// decision on a translation whose source moved is refused as stale, and a
// correction and its approval in one change set both name the revisions read
// before the change set began.
func TestService_ADecisionBasisBindsTheSource(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	assets := &memAssets{}
	svc := newMemService(h, change.WithAssets(assets))
	ctx := context.Background()
	b := readBlock(t, svc, "a", "one")
	nb := b.Editions["nb"]
	decideOn := func(rev, basis string) change.Op {
		return change.Op{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: rev, Basis: basis,
			Body: &change.Decide{Outcome: change.OutcomeEstablish}}
	}

	t.Run("a basis that names another source is stale under require_basis", func(t *testing.T) {
		res, err := svc.Apply(ctx, change.Set{RequireBasis: true, Ops: []change.Op{decideOn(nb.Rev, "r:0000000000000000")}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetRefused, res.Status)
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
		assert.Equal(t, "basis", res.Ops[0].Error.Field)
		require.NotNil(t, res.Ops[0].Current)
		assert.Equal(t, b.Rev, res.Ops[0].Current.Rev)
		assert.Equal(t, "First", res.Ops[0].Current.Text)
	})

	t.Run("without require_basis the basis is not checked", func(t *testing.T) {
		res, err := svc.Apply(ctx, change.Set{Mode: change.ModePreview, Ops: []change.Op{decideOn(nb.Rev, "r:0000000000000000")}}, svcPerson)
		require.NoError(t, err)
		assert.Equal(t, change.SetPreviewed, res.Status, "%+v", res.Ops)
	})

	t.Run("a basis taken under another key of the source holds", func(t *testing.T) {
		// A reader that knows no language for the source names it by the zero
		// key, and one that does by that language.
		for _, key := range []model.EditionKey{{}, model.Variant("en")} {
			basis := model.RunsRevision(key, []model.Run{model.TextR("First")})
			res, err := svc.Apply(ctx, change.Set{RequireBasis: true, Mode: change.ModePreview, Ops: []change.Op{
				decideOn(nb.Rev, basis),
				{Kind: change.KindSetContent, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Basis: basis,
					Body: edit(b.Ref, "", "Innledende").Body},
			}}, svcPerson)
			require.NoError(t, err)
			assert.Equal(t, change.SetPreviewed, res.Status, "%q: %+v", key.Canonical(), res.Ops)
		}
	})

	t.Run("a correction and its approval name the revisions read", func(t *testing.T) {
		res, err := svc.Apply(ctx, change.Set{RequireBasis: true, Ops: []change.Op{
			{Kind: change.KindSetContent, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Basis: b.Rev,
				Body: edit(b.Ref, "", "Innledende").Body},
			decideOn(nb.Rev, b.Rev),
		}}, svcPerson)
		require.NoError(t, err)
		require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
		assert.Equal(t, []string{`decide establish one@nb ` + res.Ops[0].After + ` "Innledende" on "First"`}, assets.applied,
			"the decision binds to the corrected wording")
	})
}

// outdatedStates grades every derived edition as made for an earlier source.
// With newer, the document does not have the newer edition yet. The errors are
// those of the two reads.
type outdatedStates struct {
	newer               bool
	records, newerError error
}

func (s outdatedStates) Document(context.Context, change.DocInfo, int) change.DocumentStates {
	return s
}

func (outdatedStates) EditionState(*model.Block, model.EditionKey) (change.EditionState, bool) {
	return change.EditionState{}, false
}

func (outdatedStates) Approves(*model.Block, model.EditionKey) bool { return false }

func (s outdatedStates) Outdated(*model.Block, model.EditionKey) (bool, error) {
	return s.records == nil, s.records
}

func (s outdatedStates) Replaced(*model.Block, model.EditionKey) (bool, error) {
	return s.newer, s.newerError
}

// An approval of a translation made for an earlier source gives the revision
// of the current one as its basis, with or without require_basis. A rejection,
// and an approval of the source, need none.
func TestService_ApprovesATranslationOfAnEarlierSourceBesideTheCurrentOne(t *testing.T) {
	const older = "r:0000000000000000"
	decide := func(at change.Ref, rev, basis string, outcome change.Outcome) change.Op {
		return change.Op{Kind: change.KindDecide, At: at, IfMatch: rev, Basis: basis, Body: &change.Decide{Outcome: outcome}}
	}
	tests := []struct {
		name    string
		newer   bool
		require bool
		op      func(b, nb change.BlockRead) change.Op
		subcode change.Subcode
		field   string
	}{
		{name: "no basis", subcode: change.SubcodeEarlierOriginal, field: "basis", op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, "", change.OutcomeEstablish)
		}},
		{name: "the basis of an earlier source", subcode: change.SubcodeEarlierOriginal, field: "basis", op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, older, change.OutcomeEstablish)
		}},
		{name: "the current source", op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, b.Rev, change.OutcomeEstablish)
		}},
		{name: "the current source, checked", require: true, op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, b.Rev, change.OutcomeEstablish)
		}},
		{name: "a newer translation the document does not have", newer: true, subcode: change.SubcodeNewerEdition, field: "at/edition", op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, b.Rev, change.OutcomeEstablish)
		}},
		{name: "a rejection", op: func(b, nb change.BlockRead) change.Op {
			return decide(nb.Ref, nb.Rev, "", change.OutcomeReject)
		}},
		{name: "the source", op: func(b, nb change.BlockRead) change.Op {
			return decide(b.Ref, b.Rev, "", change.OutcomeEstablish)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
			assets := &memAssets{}
			svc := newMemService(h, change.WithAssets(assets), change.WithEditionStates(outdatedStates{newer: tt.newer}))
			b := readBlock(t, svc, "a", "one")
			nb := change.BlockRead{Ref: atEdition(b.Ref, "nb"), Rev: b.Editions["nb"].Rev}

			res, err := svc.Apply(context.Background(), change.Set{RequireBasis: tt.require, Ops: []change.Op{tt.op(b, nb)}}, svcPerson)
			require.NoError(t, err)
			if tt.subcode == "" {
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
				assert.Len(t, assets.applied, 1)
				return
			}
			require.Equal(t, change.SetRefused, res.Status)
			require.NotNil(t, res.Ops[0].Error)
			assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
			assert.Equal(t, tt.subcode, res.Ops[0].Error.Subcode)
			assert.Equal(t, tt.field, res.Ops[0].Error.Field)
			assert.Empty(t, assets.applied, "nothing is recorded")
			if !tt.newer {
				require.NotNil(t, res.Ops[0].Current)
				assert.Equal(t, b.Rev, res.Ops[0].Current.Rev, "the revision to read and send")
				assert.Equal(t, "First", res.Ops[0].Current.Text)
			}
		})
	}
}

// A failed read never approves. Without the records of a translation, the
// approval needs the revision of the current source, as for a translation of an
// earlier one. Without the stored editions, no approval applies, because a newer
// translation can be among them.
func TestService_AFailedReadDoesNotApprove(t *testing.T) {
	for name, tt := range map[string]struct {
		states  outdatedStates
		basis   bool
		code    change.Code
		subcode change.Subcode
	}{
		"the records, without a basis":         {states: outdatedStates{records: errors.New("disk I/O error")}, code: change.CodeStale, subcode: change.SubcodeEarlierOriginal},
		"the records, beside the source":       {states: outdatedStates{records: errors.New("disk I/O error")}, basis: true},
		"the stored editions, without a basis": {states: outdatedStates{newerError: errors.New("disk I/O error")}, code: change.CodeUnreachable},
		"the stored editions, beside the source": {states: outdatedStates{newerError: errors.New("disk I/O error")}, basis: true,
			code: change.CodeUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
			assets := &memAssets{}
			svc := newMemService(h, change.WithAssets(assets), change.WithEditionStates(tt.states))
			b := readBlock(t, svc, "a", "one")
			op := change.Op{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: b.Editions["nb"].Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}}
			if tt.basis {
				op.Basis = b.Rev
			}
			res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{op}}, svcPerson)
			require.NoError(t, err)
			if tt.code == "" {
				require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
				return
			}
			require.NotNil(t, res.Ops[0].Error)
			assert.Equal(t, tt.code, res.Ops[0].Error.Code)
			assert.Equal(t, tt.subcode, res.Ops[0].Error.Subcode)
			assert.Contains(t, res.Ops[0].Error.Message, "disk I/O error", "the message has the reason")
			assert.Empty(t, assets.applied, "nothing is recorded")
		})
	}
}

func TestService_Refusals(t *testing.T) {
	h := newMemHome(map[string][]memBlock{
		"a":   {textBlock("one", "First"), textBlock("dup", "Twice"), textBlock("dup", "Again"), {key: "code", editions: map[model.EditionKey][]model.Run{{}: {model.TextR("x := 1")}}}},
		"big": {textBlock("one", "First")},
	})
	svc := newMemService(h)
	ctx := context.Background()
	one := readBlock(t, svc, "a", "one")

	tests := []struct {
		name string
		op   change.Op
		code change.Code
	}{
		{"an operation that names no document is invalid", edit(change.Ref{Block: "one"}, one.Rev, "x"), change.CodeInvalid},
		{"a document the home does not hold is not found", edit(change.Ref{Doc: "missing", Block: "one"}, one.Rev, "x"), change.CodeNotFound},
		{"a key two blocks share is ambiguous", edit(change.Ref{Doc: "a", Block: "dup"}, "*", "x"), change.CodeAmbiguous},
		{"a block the document marks as not content is not editable", edit(change.Ref{Doc: "a", Block: "code"}, "*", "y := 2"), change.CodeUnsupported},
		{"an operation the format does not support is unsupported",
			change.Op{Kind: change.KindSetAttribute, At: one.Ref, IfMatch: one.Rev, Body: &change.SetAttribute{Code: "1", Name: "href", Value: "x"}}, change.CodeUnsupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{tc.op}}, svcPerson)
			require.NoError(t, err)
			require.Equal(t, change.SetRefused, res.Status, "%+v", res.Ops)
			require.NotNil(t, res.Ops[0].Error)
			assert.Equal(t, tc.code, res.Ops[0].Error.Code, res.Ops[0].Error.Message)
		})
	}

	t.Run("a near key is named among the candidates of a block not found", func(t *testing.T) {
		res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{edit(change.Ref{Doc: "a", Block: "onee"}, "*", "x")}}, svcPerson)
		require.NoError(t, err)
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeNotFound, res.Ops[0].Error.Code)
		require.NotEmpty(t, res.Ops[0].Error.Candidates)
		assert.Equal(t, "one", res.Ops[0].Error.Candidates[0].Key)
	})

	t.Run("a resource bound the home hits is budget_exceeded", func(t *testing.T) {
		h.openErr = fmt.Errorf("read big: %w", safeio.DefaultBudget().WithMaxBytes(10).CheckSize(11))
		defer func() { h.openErr = nil }()
		res, err := svc.Apply(ctx, change.Set{Ops: []change.Op{edit(change.Ref{Doc: "big", Block: "one"}, "*", "x")}}, svcPerson)
		require.NoError(t, err)
		require.NotNil(t, res.Ops[0].Error)
		assert.Equal(t, change.CodeBudgetExceeded, res.Ops[0].Error.Code)
	})
}

func TestService_Describe(t *testing.T) {
	svc := newMemService(newMemHome(map[string][]memBlock{"a": {textBlock("one", "First")}}))
	ctx := context.Background()
	d, err := svc.Describe(ctx, change.DescribeRequest{Doc: "a"})
	require.NoError(t, err)
	assert.Equal(t, "memory", d.Format)
	assert.Equal(t, change.EditionsInFile, d.Editions)
	require.NotNil(t, d.Ops.SetContent)
	assert.Equal(t, []string{"text", "runs"}, d.Ops.SetContent.Forms)
	assert.NotNil(t, d.Ops.ReplaceText)
	assert.NotNil(t, d.Ops.RemoveEdition, "a format that holds editions in one file removes one")
	assert.Nil(t, d.Ops.SetAttribute)
	assert.Nil(t, d.Ops.Mark)
	js, err := json.Marshal(d)
	require.NoError(t, err)
	assert.Contains(t, string(js), `"insert_block":null`, "every operation is listed, null when refused")

	_, err = svc.Describe(ctx, change.DescribeRequest{Format: "nonesuch"})
	var ce *change.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, change.CodeNotFound, ce.Code)

	plugged := newMemService(newMemHome(nil), change.WithDescriber(func(f change.FormatFacts) change.Description {
		f.Edit.WritableAttrs = map[string][]string{"link:hyperlink": {"href"}}
		return change.DescribeFormat(f)
	}))
	d, err = plugged.Describe(ctx, change.DescribeRequest{Format: "memory"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"link:hyperlink": {"href"}}, d.Ops.SetAttribute, "the capability table plugs in through one function")
}

// A document the home cannot open for a reason that is no refusal is an
// error from Describe, never an empty description.
func TestService_DescribeReportsAFailedOpen(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First")}})
	h.openErr = errors.New("the disk is gone")
	d, err := newMemService(h).Describe(context.Background(), change.DescribeRequest{Doc: "a"})
	require.Error(t, err)
	assert.Nil(t, d)
	var ce *change.Error
	assert.NotErrorAs(t, err, &ce, "a failure that is no refusal is no *change.Error")
	assert.Contains(t, err.Error(), "the disk is gone")
}

func TestService_ReadsShowEditionsAndStaleness(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første", "de", "Erste")}})
	var authRev string
	states := editionStates(func(b *model.Block, k model.EditionKey) (change.EditionState, bool) {
		if k.Locale == "nb" {
			return change.EditionState{Status: "translated", Basis: authRev}, true
		}
		return change.EditionState{Status: "draft", Basis: "r:0000000000000000"}, true
	})
	svc := newMemService(h, change.WithEditionStates(states))
	b := readBlock(t, svc, "a", "one")
	authRev = b.Rev
	b = readBlock(t, svc, "a", "one")
	require.Contains(t, b.Editions, "nb")
	require.Contains(t, b.Editions, "de")
	assert.False(t, b.Editions["nb"].Stale, "made from the authoritative edition as it stands")
	assert.Equal(t, "translated", b.Editions["nb"].Status)
	assert.True(t, b.Editions["de"].Stale, "made from an older authoritative edition")
	assert.Equal(t, "Erste", b.Editions["de"].Text)
	assert.Equal(t, []change.Kind{change.KindSetContent, change.KindReplaceText, change.KindRemoveEdition}, b.Ops)
}

// An edition without a basis is stale where the host's records show that it was
// made for an earlier authoritative edition, as for an edit made outside kapi.
func TestService_ReadsShowAStaleEditionWithoutABasis(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første", "de", "Erste")}})
	states := editionStates(func(_ *model.Block, k model.EditionKey) (change.EditionState, bool) {
		return change.EditionState{Stale: true}, k.Locale == "nb"
	})
	b := readBlock(t, newMemService(h, change.WithEditionStates(states)), "a", "one")
	assert.True(t, b.Editions["nb"].Stale)
	assert.Empty(t, b.Editions["nb"].Basis)
	assert.False(t, b.Editions["de"].Stale, "the host has no record of it")
}

// An edition that records what it was made from is read by its own record: its
// basis and its staleness come from the content, and the host's answer gives
// only its status. An edition that records nothing is read by the host's.
func TestService_ReadsTheDerivationAnEditionRecords(t *testing.T) {
	mb := textBlock("one", "First", "nb", "Første", "de", "Erste", "sv", "Första")
	probe := model.NewBlock("probe", "First")
	probe.SourceLocale = "en"
	current := model.EditionRevision(probe, model.EditionKey{})
	old := "r:0000000000000000"
	mb.derived = map[model.EditionKey]model.Derivation{
		{Locale: "nb"}: {From: model.Variant("en"), Rev: current},
		{Locale: "de"}: {From: model.Variant("en"), Rev: old},
	}
	h := newMemHome(map[string][]memBlock{"a": {mb}})
	states := editionStates(func(b *model.Block, k model.EditionKey) (change.EditionState, bool) {
		return change.EditionState{Status: "translated", Basis: "r:1111111111111111"}, true
	})
	b := readBlock(t, newMemService(h, change.WithEditionStates(states)), "a", "one")
	require.Equal(t, current, b.Rev)

	assert.Equal(t, current, b.Editions["nb"].Basis)
	assert.False(t, b.Editions["nb"].Stale, "made from the authoritative edition as it stands")
	assert.Equal(t, "translated", b.Editions["nb"].Status, "the host still gives the status")
	assert.Equal(t, old, b.Editions["de"].Basis)
	assert.True(t, b.Editions["de"].Stale, "made from an older authoritative edition")
	assert.Equal(t, "r:1111111111111111", b.Editions["sv"].Basis, "an edition with no derivation of its own is read by the host's record")
	assert.True(t, b.Editions["sv"].Stale)
}

// An approval holds for the authoritative edition as it stands, so an edition
// it approves is not stale, whether the edition or the host records what it
// was made from. Nobody is asked about an edition that is up to date.
func TestService_AnApprovedEditionIsNotStale(t *testing.T) {
	mb := textBlock("one", "First", "nb", "Første", "de", "Erste", "sv", "Första")
	probe := model.NewBlock("probe", "First")
	probe.SourceLocale = "en"
	mb.derived = map[model.EditionKey]model.Derivation{
		{Locale: "nb"}: {From: model.Variant("en"), Rev: model.EditionRevision(probe, model.EditionKey{})},
		{Locale: "de"}: {From: model.Variant("en"), Rev: "r:0000000000000000"},
	}
	states := &approvedStates{}
	svc := newMemService(newMemHome(map[string][]memBlock{"a": {mb}}), change.WithEditionStates(states))
	stale := func() []string {
		states.asked = nil
		var out []string
		for k, e := range readBlock(t, svc, "a", "one").Editions {
			if e.Stale {
				out = append(out, k)
			}
		}
		return out
	}
	assert.ElementsMatch(t, []string{"de", "sv"}, stale())
	assert.ElementsMatch(t, []string{"de", "sv"}, states.asked)
	states.approved = true
	assert.Empty(t, stale())
}

// approvedStates gives every edition an older basis, and records which it is
// asked for an approval of.
type approvedStates struct {
	approved bool
	asked    []string
}

func (s *approvedStates) Document(context.Context, change.DocInfo, int) change.DocumentStates {
	return s
}

func (s *approvedStates) EditionState(*model.Block, model.EditionKey) (change.EditionState, bool) {
	return change.EditionState{Basis: "r:1111111111111111"}, true
}

func (s *approvedStates) Approves(_ *model.Block, k model.EditionKey) bool {
	s.asked = append(s.asked, string(k.Locale))
	return s.approved
}

func (s *approvedStates) Outdated(*model.Block, model.EditionKey) (bool, error) { return false, nil }
func (s *approvedStates) Replaced(*model.Block, model.EditionKey) (bool, error) { return false, nil }

// A read lists every plural and select with the path that reaches it and the
// text of each branch: one inside a branch after the one that holds it, so an
// operation can name any branch from what a read shows.
func TestService_ReadsListEveryStructureWithItsPath(t *testing.T) {
	n := model.PhR(model.PlaceholderRun{ID: "p1", Type: "icu", Data: "#"})
	items := func(prefix string) []model.Run {
		return []model.Run{model.TextR(prefix), {Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne:   {n, model.TextR(" item")},
			model.PluralOther: {n, model.TextR(" items")},
		}}}}
	}
	runs := []model.Run{model.TextR("Today "), {Select: &model.SelectRun{Pivot: "gender", Cases: map[string][]model.Run{
		"female": items("she has "),
		"other":  items("they have "),
	}}}, model.TextR(".")}
	h := newMemHome(map[string][]memBlock{"a": {{key: "cart", translatable: true, editions: map[model.EditionKey][]model.Run{{}: runs}}}})
	b := readBlock(t, newMemService(h), "a", "cart")

	assert.Equal(t, `Today they have <x id="p1/"/> items.`, b.Text)
	path := func(steps ...model.RunPathStep) model.RunPath { return steps }
	at := func(i int) model.RunPathStep { return model.RunPathStep{Kind: model.StepIndex, Index: i} }
	sel := func(v string) model.RunPathStep { return model.RunPathStep{Kind: model.StepSelect, SelectValue: v} }
	assert.Equal(t, []change.StructureRead{
		{Path: path(at(1)), Kind: "select", Pivot: "gender", Branches: map[string]string{
			"female": `she has <x id="p1/"/> items`, "other": `they have <x id="p1/"/> items`,
		}},
		{Path: path(at(1), sel("female"), at(1)), Kind: "plural", Pivot: "count", Branches: map[string]string{
			"one": `<x id="p1/"/> item`, "other": `<x id="p1/"/> items`,
		}},
		{Path: path(at(1), sel("other"), at(1)), Kind: "plural", Pivot: "count", Branches: map[string]string{
			"one": `<x id="p1/"/> item`, "other": `<x id="p1/"/> items`,
		}},
	}, b.Structures)
	assert.Equal(t, change.CodeRead{Kind: "placeholder", Type: "icu"}, b.Codes["p1/"])
}

type editionStates func(b *model.Block, k model.EditionKey) (change.EditionState, bool)

func (f editionStates) Document(context.Context, change.DocInfo, int) change.DocumentStates {
	return f
}

func (f editionStates) EditionState(b *model.Block, k model.EditionKey) (change.EditionState, bool) {
	return f(b, k)
}

func (editionStates) Approves(*model.Block, model.EditionKey) bool { return false }

func (editionStates) Outdated(*model.Block, model.EditionKey) (bool, error) { return false, nil }
func (editionStates) Replaced(*model.Block, model.EditionKey) (bool, error) { return false, nil }

// TestService_ReadAsksForEditionStatesOncePerDocument pins that a read asks
// the host where a document's editions stand once for the document, a page
// read and a streamed read alike, so a host answers from one read of its
// records rather than one per block. The read says how many blocks it shows
// at most, so the host can tell a read of a few blocks from a read of them all.
func TestService_ReadAsksForEditionStatesOncePerDocument(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {
		textBlock("one", "First", "nb", "Første"),
		textBlock("two", "Second", "nb", "Andre"),
		textBlock("three", "Third", "nb", "Tredje"),
	}})
	states := &countingStates{}
	svc := newMemService(h, change.WithEditionStates(states))
	ctx := context.Background()

	page, err := svc.Read(ctx, change.ReadRequest{Doc: "a"})
	require.NoError(t, err)
	require.Len(t, page.Blocks, 3)
	assert.Equal(t, 1, states.documents, "one question for the document")
	assert.Equal(t, 3, states.editions, "answered for each block's edition")
	for _, b := range page.Blocks {
		assert.Equal(t, "r:basis", b.Editions["nb"].Basis)
	}

	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: "a"}, func(*model.Block, change.BlockRead) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, 2, states.documents, "a streamed read asks once too")

	_, err = svc.Read(ctx, change.ReadRequest{Doc: "a", Limit: 2})
	require.NoError(t, err)
	_, err = svc.Read(ctx, change.ReadRequest{Doc: "a", Blocks: []string{"two"}})
	require.NoError(t, err)
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: "a", Blocks: []string{"one", "three"}}, func(*model.Block, change.BlockRead) error { return nil })
	require.NoError(t, err)
	assert.Equal(t, []int{change.DefaultReadLimit, 0, 2, 1, 2}, states.shows,
		"a page shows at most its limit, a streamed read every block, and a read naming blocks those blocks")
}

type countingStates struct {
	documents, editions int
	shows               []int
}

func (c *countingStates) Document(_ context.Context, _ change.DocInfo, shows int) change.DocumentStates {
	c.documents++
	c.shows = append(c.shows, shows)
	return editionStates(func(*model.Block, model.EditionKey) (change.EditionState, bool) {
		c.editions++
		return change.EditionState{Basis: "r:basis"}, true
	})
}

// TestService_EachOperationReportsItsOwnOutcome pins that a refusal on one
// block leaves the operations on another block of the document to report
// what they would have done (not_applied, blocked by the refusal). It also
// pins that an operation held back by a refusal on its own block is not_applied, never
// a block that is not there.
func TestService_EachOperationReportsItsOwnOutcome(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First"), textBlock("two", "Second")}})
	svc := newMemService(h, change.WithAssets(&memAssets{}))
	one := readBlock(t, svc, "a", "one")
	two := readBlock(t, svc, "a", "two")
	stale := "r:0000000000000000"

	tests := []struct {
		name string
		ops  []change.Op
	}{
		{"a stale edit before a valid one on another block", []change.Op{edit(one.Ref, stale, "x"), edit(two.Ref, two.Rev, "y")}},
		{"a stale decision before an edit of its block", []change.Op{
			{Kind: change.KindDecide, At: two.Ref, IfMatch: stale, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
			edit(two.Ref, two.Rev, "y"),
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := h.snapshot("a")
			res, err := svc.Apply(context.Background(), change.Set{Ops: tc.ops}, svcPerson)
			require.NoError(t, err)
			require.Equal(t, change.SetRefused, res.Status)
			require.NotNil(t, res.Ops[0].Error)
			assert.Equal(t, change.CodeStale, res.Ops[0].Error.Code)
			assert.Equal(t, change.OpNotApplied, res.Ops[1].Status, "%+v", res.Ops[1].Error)
			require.NotNil(t, res.Ops[1].BlockedBy)
			assert.Equal(t, 0, *res.Ops[1].BlockedBy)
			assert.Equal(t, before, h.snapshot("a"))
		})
	}
}

// toneAndChannelBlock holds the document's own edition, a same-language
// channel edition, and a French edition with and without a tone.
func toneAndChannelBlock() memBlock {
	return memBlock{key: "one", translatable: true, editions: map[model.EditionKey][]model.Run{
		{}:                               {model.TextR("Read the guide")},
		{Locale: "en", Channel: "short"}: {model.TextR("Read")},
		{Locale: "fr", Tone: "formal"}:   {model.TextR("Veuillez lire le guide")},
		{Locale: "fr"}:                   {model.TextR("Lis le guide")},
	}}
}

// editionTexts is a memory block's editions as text, by key.
func editionTexts(mb memBlock) map[string]string {
	out := make(map[string]string, len(mb.editions))
	for k, runs := range mb.editions {
		key, _ := k.MarshalText()
		out[string(key)] = model.RunsEditText(runs)
	}
	return out
}

// TestMemHome_KeepsEachEditionUnderItsOwnKey pins that the memory home files
// a tone or a channel edition under its own key: the blocks it builds come
// back from capture with the editions they were built from, and a channel
// edition in the source language leaves the document's own edition where it
// was.
func TestMemHome_KeepsEachEditionUnderItsOwnKey(t *testing.T) {
	in := toneAndChannelBlock()
	d := &memDoc{blocks: []memBlock{in}}
	blocks := d.build()
	require.Len(t, blocks, 1)
	assert.Equal(t, model.EditionKey{Locale: "en"}, blocks[0].Authoritative(model.AuthorityPolicy{}),
		"a channel edition in the source language is not the source language's edition")
	got := capture(blocks)
	require.Len(t, got, 1)
	assert.Equal(t, editionTexts(in), editionTexts(got[0]))
}

// TestService_ReadsAndEditsAToneOrChannelEdition pins that a read lists a
// tone or a channel edition under its own key, and that an edit to one lands
// on it and leaves every other edition as it was.
func TestService_ReadsAndEditsAToneOrChannelEdition(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {toneAndChannelBlock()}})
	svc := newMemService(h)
	b := readBlock(t, svc, "a", "one")
	assert.Equal(t, "Read the guide", b.Text)
	assert.Equal(t, []string{"en;channel=short", "fr", "fr;tone=formal"}, slices.Sorted(maps.Keys(b.Editions)))
	assert.Equal(t, "Read", b.Editions["en;channel=short"].Text)
	assert.Equal(t, "Veuillez lire le guide", b.Editions["fr;tone=formal"].Text)
	assert.Equal(t, "Lis le guide", b.Editions["fr"].Text)

	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(atEdition(b.Ref, "en;channel=short"), b.Editions["en;channel=short"].Rev, "Read it"),
		edit(atEdition(b.Ref, "fr;tone=formal"), b.Editions["fr;tone=formal"].Rev, "Lisez le guide"),
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)

	got := readBlock(t, svc, "a", "one")
	assert.Equal(t, "Read the guide", got.Text)
	assert.Equal(t, []string{"en;channel=short", "fr", "fr;tone=formal"}, slices.Sorted(maps.Keys(got.Editions)))
	assert.Equal(t, "Read it", got.Editions["en;channel=short"].Text)
	assert.Equal(t, "Lisez le guide", got.Editions["fr;tone=formal"].Text)
	assert.Equal(t, "Lis le guide", got.Editions["fr"].Text)
}

// TestService_OneBlockAddressedByTwoKeys pins that two operations naming one
// block by two of the keys it answers to (its name and its id) both reach it.
func TestService_OneBlockAddressedByTwoKeys(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	svc := newMemService(h)
	b := readBlock(t, svc, "a", "one")
	byID := b.Ref
	byID.Block = "tu1"
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(b.Ref, b.Rev, "Initial"),
		edit(atEdition(byID, "nb"), b.Editions["nb"].Rev, "Innledende"),
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	got := readBlock(t, svc, "a", "one")
	assert.Equal(t, "Initial", got.Text)
	assert.Equal(t, "Innledende", got.Editions["nb"].Text)
}

// TestService_TheCommitCheckSeesThePassThatCommits pins that when the home
// applies a change set again at commit, because the document moved, the
// commit check runs over that second pass. An operation that writes
// whatever is there (if_match *) can introduce a finding the first pass did
// not have, and that pass is the one that lands.
func TestService_TheCommitCheckSeesThePassThatCommits(t *testing.T) {
	tests := []struct {
		name   string
		gate   change.Gate
		status change.SetStatus
	}{
		{"enforce refuses it", change.GateEnforce, change.SetRefused},
		{"report lands it with the finding", change.GateReport, change.SetApplied},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "Clean text")}})
			check := &wordCheck{word: "utilize"}
			svc := newMemService(h, change.WithCommitCheck(check))
			b := readBlock(t, svc, "a", "one")
			h.beforeSettle = func(string) {
				h.beforeSettle = nil
				// Another writer lands first; the edit below applies again
				// to what it wrote.
				h.mu.Lock()
				h.docs["a"].blocks[0].editions[model.EditionKey{}] = []model.Run{model.TextR("Clean utiltext")}
				h.docs["a"].head++
				h.mu.Unlock()
			}
			find := "text"
			res, err := svc.Apply(context.Background(), change.Set{Gate: tc.gate, Ops: []change.Op{{
				Kind: change.KindReplaceText, At: b.Ref, IfMatch: change.AnyRevision,
				Body: &change.ReplaceText{Edits: []change.TextEdit{{Find: &find, Text: "ize"}}},
			}}}, svcPerson)
			require.NoError(t, err)
			require.Len(t, check.seen, 2, "the check runs over the first pass and again over the pass that commits")
			assert.Equal(t, "Clean ize", model.RunsText(check.seen[0][0].After))
			assert.Equal(t, "Clean utilize", model.RunsText(check.seen[1][0].After))
			require.Equal(t, tc.status, res.Status, "%+v", res.Ops)
			require.Len(t, res.Docs, 1)
			require.Len(t, res.Docs[0].Findings, 1, "the finding of the pass that commits is reported")
			assert.Equal(t, "avoid utilize", res.Docs[0].Findings[0].Message)
			if tc.status == change.SetRefused {
				assert.Equal(t, change.CodeGateFailed, res.Ops[0].Error.Code)
				assert.Equal(t, "Clean utiltext", readBlock(t, svc, "a", "one").Text, "nothing is written")
			} else {
				assert.Equal(t, "Clean utilize", readBlock(t, svc, "a", "one").Text)
			}
		})
	}
}

// TestService_APartialCommitReportsWhatLanded pins what an I/O error during
// the final commits reports: partial, with the documents that landed written
// and their operations applied, the rest not_applied, the decisions and
// assets not_applied because the content they bind to did not all land, and
// a record of what did.
func TestService_APartialCommitReportsWhatLanded(t *testing.T) {
	h := newMemHome(map[string][]memBlock{
		"a": {textBlock("one", "First", "nb", "Første")},
		"b": {textBlock("two", "Second")},
	})
	h.failCommit = "b"
	rec := &memRecorder{}
	assets := &memAssets{}
	svc := newMemService(h, change.WithRecorder(rec), change.WithAssets(assets))
	one := readBlock(t, svc, "a", "one")
	two := readBlock(t, svc, "b", "two")

	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(one.Ref, one.Rev, "Initial"),
		edit(two.Ref, two.Rev, "Next"),
		{Kind: change.KindDecide, At: atEdition(one.Ref, "nb"), IfMatch: one.Editions["nb"].Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
		{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "handbook"}},
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetPartial, res.Status, "%+v", res.Ops)
	assert.Equal(t, change.OpApplied, res.Ops[0].Status)
	assert.Equal(t, change.OpNotApplied, res.Ops[1].Status)
	assert.Equal(t, change.OpNotApplied, res.Ops[2].Status, "a decision waits for content that all landed")
	assert.Equal(t, change.OpNotApplied, res.Ops[3].Status, "so does an asset")
	assert.Empty(t, assets.applied)
	written := map[string]bool{}
	for _, d := range res.Docs {
		written[d.Doc] = d.Written
	}
	assert.Equal(t, map[string]bool{"a": true, "b": false}, written)
	require.Len(t, rec.records, 1, "what landed is recorded")
	require.Len(t, rec.records[0].Transitions, 1)
	assert.Equal(t, "a", rec.records[0].Transitions[0].Ref.Doc)
	require.NotNil(t, res.Record)

	t.Run("a failure before anything landed is an error", func(t *testing.T) {
		h.failCommit = "a"
		cur := readBlock(t, svc, "a", "one")
		_, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{edit(cur.Ref, cur.Rev, "Again")}}, svcPerson)
		require.Error(t, err)
	})
}

// TestService_DecisionsAreAppliedUnderTheCommitLock pins that the service
// holds a document's commit lock until the decisions on it are applied, so
// no other writer's content can land between the commit and the decision.
func TestService_DecisionsAreAppliedUnderTheCommitLock(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	var heldDuringDecision bool
	assets := &memAssets{during: func() {
		if h.docs["a"].commit.TryLock() {
			h.docs["a"].commit.Unlock()
			return
		}
		heldDuringDecision = true
	}}
	svc := newMemService(h, change.WithAssets(assets))
	b := readBlock(t, svc, "a", "one")
	nb := b.Editions["nb"]
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(atEdition(b.Ref, "nb"), nb.Rev, "Innledende"),
		{Kind: change.KindDecide, At: atEdition(b.Ref, "nb"), IfMatch: nb.Rev, Body: &change.Decide{Outcome: change.OutcomeEstablish}},
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.True(t, heldDuringDecision, "the commit lock is held while the decision is applied")
	assert.True(t, h.docs["a"].commit.TryLock(), "and released once the change set is done")
	h.docs["a"].commit.Unlock()
}

// batchAssets applies a change set's asset operations as a batch.
type batchAssets struct {
	memAssets
	batches, dones int
	appliedAtDone  int
	doneErr        *change.Error
}

func (a *batchAssets) Batch(context.Context) (change.Assets, func(context.Context) *change.Error) {
	a.batches++
	return a, func(context.Context) *change.Error {
		a.dones++
		a.appliedAtDone = len(a.applied)
		return a.doneErr
	}
}

// A host that batches its asset operations gets one batch per change set,
// closed after the last operation, and a batch it cannot write leaves none of
// its operations applied.
func TestService_AssetsApplyAsOneBatch(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First", "nb", "Første")}})
	assets := &batchAssets{}
	svc := newMemService(h, change.WithAssets(assets))
	terms := change.Set{Ops: []change.Op{
		{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "handbook"}},
		{Kind: change.KindTerm, Body: &change.Term{Action: "upsert", Term: "manual"}},
	}}

	res, err := svc.Apply(context.Background(), terms, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	assert.Equal(t, 1, assets.batches)
	assert.Equal(t, 1, assets.dones)
	assert.Equal(t, 2, assets.appliedAtDone, "the batch closes after its last operation")

	assets.doneErr = &change.Error{Code: change.CodeInvalid, Message: "the ledger refused the batch"}
	res, err = svc.Apply(context.Background(), terms, svcPerson)
	require.NoError(t, err)
	assert.NotEqual(t, change.SetApplied, res.Status)
	for _, op := range res.Ops {
		assert.Equal(t, change.OpRefused, op.Status)
		require.NotNil(t, op.Error)
		assert.Equal(t, "the ledger refused the batch", op.Error.Message)
	}
}

// standingCheck reports one standing failing finding on every changed
// edition, and nothing about the text.
type standingCheck struct{}

func (standingCheck) Check(_ context.Context, changes []change.EditionChange) ([]change.CheckOutcome, string, error) {
	out := make([]change.CheckOutcome, len(changes))
	for i := range changes {
		out[i].Standing = []change.Finding{{Rule: "voice.unresolved.voice", Message: "the bound voice is not held", Fails: true}}
	}
	return out, "gov_1", nil
}

// A standing finding is reported once per document and never refuses the
// change: no edit of the edition changes it.
func TestService_CommitCheckStandingFindings(t *testing.T) {
	h := newMemHome(map[string][]memBlock{"a": {textBlock("one", "First"), textBlock("two", "Second")}})
	svc := newMemService(h, change.WithCommitCheck(standingCheck{}))
	one, two := readBlock(t, svc, "a", "one"), readBlock(t, svc, "a", "two")
	res, err := svc.Apply(context.Background(), change.Set{Ops: []change.Op{
		edit(one.Ref, one.Rev, "First, edited"), edit(two.Ref, two.Rev, "Second, edited"),
	}}, svcPerson)
	require.NoError(t, err)
	require.Equal(t, change.SetApplied, res.Status, "%+v", res.Ops)
	require.Len(t, res.Docs, 1)
	require.Len(t, res.Docs[0].Findings, 1, "the standing finding is listed once for the document")
	f := res.Docs[0].Findings[0]
	assert.Equal(t, "voice.unresolved.voice", f.Rule)
	assert.True(t, f.Fails)
	require.NotNil(t, f.At)
	assert.Equal(t, "one", f.At.Block)
}
