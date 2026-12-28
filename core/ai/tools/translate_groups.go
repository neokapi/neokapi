package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/panics"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/tool"
)

// maxHeldParts is how many parts of a document processGroups keeps in memory
// while they wait for a request. It is several times what one request takes, so
// only a document with few texts between many other parts reaches it.
const maxHeldParts = 1024

// blockEntry tracks a translatable block within the batch pipeline.
type blockEntry struct {
	index          int              // position in the stream of parts
	block          *model.Block     // the Block resource
	sourceText     string           // text to send to the LLM (placeholder-rendered when inline codes present)
	hasInlineCodes bool             // whether the source has inline codes (Ph/PcOpen/PcClose/Sub)
	sourceRuns     []model.Run      // source Run sequence (for placeholder reconstruction)
	codes          model.ModelCodes // the plain ids sourceText names its inline codes by
	cacheFP        string           // the key its translation is stored under (cacheFingerprint)
}

// heldPart is a part that waits until its text and every part before it are
// finished.
type heldPart struct {
	part     *model.Part
	finished bool
}

// textGroup is the texts of one request, all drafted by one tool (forBlock).
type textGroup struct {
	by      *AITranslateTool
	fill    batchFill
	entries []blockEntry
	parts   []*heldPart
}

// textGroups groups the texts of a document into requests while it is read.
type textGroups struct {
	t      *AITranslateTool
	stored *storedTargets // nil without a session

	read  int
	held  []*heldPart  // in the order of the document
	open  []*textGroup // the request that the next text joins, one for each tool
	ready []*textGroup // the requests to send, in order
}

// processGroups translates the texts of the stream several to a request, as
// batchFill groups them, and passes the parts on in the order they came.
//
// It sends a request as soon as the request is full, and stores its
// translations before the next one starts. So a run that stops has lost only
// the requests in flight, a person sees the progress of a long file, and the
// memory it takes does not depend on the length of the file.
//
// Neighbour context is the exception: a text needs the texts after it, so the
// document is read whole first.
func (t *AITranslateTool) processGroups(ctx context.Context, stored *storedTargets, in <-chan *model.Part, out chan<- *model.Part) error {
	if t.contextPolicy == ContextNeighbours {
		parts, err := tool.ReadAll(ctx, in)
		if err != nil {
			return err
		}
		ctx = withDocument(ctx, t.textsOf(ctx, parts))
		whole := make(chan *model.Part, len(parts))
		for _, p := range parts {
			whole <- p
		}
		close(whole)
		in = whole
	}

	type result struct {
		group *textGroup
		err   error
	}
	var (
		g         = &textGroups{t: t, stored: stored}
		results   = make(chan result)
		cancelled = ctx.Done()
		most      = max(maxHeldParts, 4*t.batchSize)
		relay     panics.Relay
		running   int
		failed    error
	)
	stop := func(err error) {
		if failed == nil {
			failed = err
		}
		in, g.open, g.ready = nil, nil, nil
	}
	for {
		for running < t.concurrency && len(g.ready) > 0 {
			next := g.ready[0]
			g.ready = g.ready[1:]
			running++
			go func() {
				r := result{next, errors.New("translate: the request did not finish")}
				defer func() { results <- r }()
				relay.Run(func() { r.err = next.by.translateBatch(ctx, next.entries, g.keep) })
			}()
		}
		for len(g.held) > 0 && g.held[0].finished {
			select {
			case out <- g.held[0].part:
				g.held[0] = nil
				g.held = g.held[1:]
			case <-ctx.Done():
				g.held = nil
				stop(ctx.Err())
			}
		}
		if in == nil && running == 0 && len(g.ready) == 0 {
			break
		}
		if len(g.held) >= most && running == 0 && len(g.ready) == 0 {
			g.sendFirst()
			continue
		}
		// Read on while a request runs, and stop with the next one waiting.
		next := in
		if len(g.ready) > 0 || len(g.held) >= most {
			next = nil
		}
		select {
		case <-cancelled:
			cancelled = nil
			stop(ctx.Err())
		case part, ok := <-next:
			if !ok {
				in = nil
				g.ready, g.open = append(g.ready, g.open...), nil
				continue
			}
			if err := g.add(ctx, part); err != nil {
				stop(err)
			}
		case r := <-results:
			running--
			if r.err != nil {
				stop(r.err)
				continue
			}
			for _, p := range r.group.parts {
				p.finished = true
			}
		}
	}
	relay.Raise()
	return failed
}

// add takes the next part of the document. A text that needs a draft joins a
// request, and any other part is finished.
func (g *textGroups) add(ctx context.Context, part *model.Part) error {
	p := &heldPart{part: part}
	g.held = append(g.held, p)
	g.read++
	block := translatableOf(part)
	if block == nil || g.t.limitOf(block).Untranslated {
		p.finished = true
		return nil
	}
	if g.stored.serve(ctx, g.t, block) {
		p.finished = true
		return nil
	}
	entry := blockEntry{index: g.read, block: block, cacheFP: g.stored.fingerprint(ctx, g.t, block)}
	if !g.t.needsDraft(ctx, block) {
		p.finished = true
		return g.keep(ctx, entry)
	}
	text := modelTextOf(block.SourceRuns())
	entry.sourceText, entry.hasInlineCodes, entry.sourceRuns, entry.codes = text.text, text.coded, text.runs, text.codes

	by := g.t.forBlock(constraint.BlockOf(block))
	if by.draftsAlone(block) {
		g.ready = append(g.ready, &textGroup{by: by, entries: []blockEntry{entry}, parts: []*heldPart{p}})
		return nil
	}
	i := slices.IndexFunc(g.open, func(o *textGroup) bool { return o.by == by })
	if i < 0 {
		i = len(g.open)
		g.open = append(g.open, &textGroup{by: by, fill: by.batchFill()})
	}
	if g.open[i].fill.opens(entry.sourceText) && len(g.open[i].entries) > 0 {
		full := g.open[i]
		g.ready = append(g.ready, full)
		g.open[i] = &textGroup{by: by, fill: full.fill}
	}
	g.open[i].entries = append(g.open[i].entries, entry)
	g.open[i].parts = append(g.open[i].parts, p)
	return nil
}

// sendFirst sends the request that the first held part waits for, though the
// request is not full.
func (g *textGroups) sendFirst() {
	i := slices.IndexFunc(g.open, func(o *textGroup) bool { return o.parts[0] == g.held[0] })
	g.ready = append(g.ready, g.open[i])
	g.open = slices.Delete(g.open, i, i+1)
}

// keep stores the translation of a finished text.
func (g *textGroups) keep(ctx context.Context, e blockEntry) error {
	return g.stored.keep(ctx, g.t, e.block, e.cacheFP)
}

// needsDraft reports whether the tool sends the block's text to the model.
func (t *AITranslateTool) needsDraft(ctx context.Context, b *model.Block) bool {
	switch key := b.UnitKey(); {
	case b.SourceHeld(): // below the active translate_after level
		return false
	case t.grant.LeavesUndrafted(ctx, key): // a person's re-draft of one unit drafts that unit alone
		return false
	case t.feedback.ForBlock(ctx, key).Held && !t.grant.Redrafts(ctx, key): // rejected too often, so a person writes it
		return false
	}
	return !t.leavesProducedAlone(ctx, b) && !NothingToDraft(b.SourceRuns())
}

// draftsAlone reports whether the block's text is a request of its own, however
// many texts a request can take. A plural or select is translated one sequence
// at a time (translateStructured). A text a redact step read is sent without
// other texts, so its reply has no tokens of theirs, unless the caller set how
// many texts a request has.
func (t *AITranslateTool) draftsAlone(b *model.Block) bool {
	return model.HasStructuredRuns(b.SourceRuns()) || t.batchSize < 1 && redaction.EntryOf(b) != nil
}

func translatableOf(part *model.Part) *model.Block {
	if part == nil || part.Type != model.PartBlock {
		return nil
	}
	b, ok := part.Resource.(*model.Block)
	if !ok || b == nil || !b.Translatable {
		return nil
	}
	return b
}

// documentKey is the context key of the texts of a document (withDocument).
type documentKey struct{}

// withDocument returns a context with the texts of the document in order. A
// request made with it can give a text its neighbours. A tool translates several
// files at once, so the texts belong to the call and not to the tool.
func withDocument(ctx context.Context, texts []blockEntry) context.Context {
	return context.WithValue(ctx, documentKey{}, texts)
}

func documentOf(ctx context.Context) []blockEntry {
	texts, _ := ctx.Value(documentKey{}).([]blockEntry)
	return texts
}

// textsOf is the texts of the parts that the tool sends to the model.
func (t *AITranslateTool) textsOf(ctx context.Context, parts []*model.Part) []blockEntry {
	var texts []blockEntry
	for i, p := range parts {
		b := translatableOf(p)
		if b == nil || t.limitOf(b).Untranslated || !t.needsDraft(ctx, b) {
			continue
		}
		texts = append(texts, blockEntry{index: i + 1, block: b, sourceText: modelTextOf(b.SourceRuns()).text})
	}
	t.run.totalBlocks.Store(int32(len(texts)))
	return texts
}

// storedTargets is the translations a session has from earlier runs, its
// `targets/<locale>` overlays. The nil value has none and keeps none.
type storedTargets struct {
	sess         blockstore.Session
	kind         string
	randomAccess bool
}

func storedTargetsOf(sess blockstore.Session, locale model.LocaleID) *storedTargets {
	return &storedTargets{sess: sess, kind: blockstore.TargetOverlayKind(locale), randomAccess: sess.Capabilities().RandomAccess}
}

// serve puts the stored translation on the block when it answers this source
// under this configuration (ReusesStoredTarget), and reports whether it did. A
// block a redact step read is neither served nor stored (cachesTarget).
func (s *storedTargets) serve(ctx context.Context, t *AITranslateTool, b *model.Block) bool {
	if s == nil || !s.randomAccess || b.ID == "" || !cachesTarget(b) || t.leavesProducedAlone(ctx, b) {
		return false
	}
	o, err := s.sess.GetOverlay(s.kind, blockstore.OverlayKey(ctx, b.ID, b.SourceText()))
	return err == nil && len(o.Payload) > 0 && t.serveStored(ctx, s.sess, o, b)
}

// fingerprint is the key the block's translation is stored under. It is read
// before the draft, because a draft can add a rejected wording to the prompt of
// the next one (repeatsRejected).
func (s *storedTargets) fingerprint(ctx context.Context, t *AITranslateTool, b *model.Block) string {
	if s == nil {
		return ""
	}
	return t.cacheFingerprint(ctx, b)
}

// keep stores the block's translation, so that the next run serves it.
//
// The key is unique for each source file (OverlayKey), and falls back to the
// block's id in a run over a single document without a project.
func (s *storedTargets) keep(ctx context.Context, t *AITranslateTool, b *model.Block, cacheFP string) error {
	if s == nil || b.ID == "" || !cachesTarget(b) {
		return nil
	}
	target := b.TargetText(t.targetLocale)
	if target == "" {
		return nil
	}
	payload, err := json.Marshal(t.storedTarget(ctx, b, target, cacheFP))
	if err != nil {
		return fmt.Errorf("translate: encode overlay: %w", err)
	}
	err = s.sess.PutOverlay(blockstore.Overlay{Kind: s.kind, BlockHash: blockstore.OverlayKey(ctx, b.ID, b.SourceText()), Payload: payload})
	if err != nil && !errors.Is(err, blockstore.ErrReadOnly) {
		return fmt.Errorf("translate: write overlay: %w", err)
	}
	return nil
}
