// Package leverage bridges a content memory to the framework's producers.
//
// The framework declares what a producer may ask (core/memory) and owns what it
// does with the answer — the fill policy, provenance stamping, prompt
// assembly. A content memory (memory) owns tiered matching, entity adaptation
// and version chains. This package is the one adapter between them, so the
// single registered `recycle` tool and the single `translate` tool back both
// the kapi CLI and the bowrain platform: there is no second implementation to
// answer differently.
//
// It lives beside memory rather than inside it because the interface is in
// core/, and core/tools already depends on memory (through terms); importing it
// back into memory would be a cycle. That constraint is why the interface is
// declared with its callers — which is also the right shape independently.
package leverage

import (
	"context"
	"math"
	"slices"

	"github.com/neokapi/neokapi/core/edit"
	corememory "github.com/neokapi/neokapi/core/memory"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/memory"
)

// NewTool builds the framework recycle tool backed by a content memory, with
// the canonical fill policy: an exact match or a cosmetic edit of an approved
// source fills as a reviewable draft, and nothing else does. This is the one
// constructor both the kapi CLI and the bowrain platform build recycle from,
// so a recycled target is stamped the same way everywhere. termRules are the
// term rules governing the blocks the tool runs over: a match that breaks one
// is recorded and not filled, so the unit goes to the drafter. nil means no
// terms govern them.
func NewTool(tm memory.ContentMemory, source, target model.LocaleID, termRules []coreprofile.TermRule) tool.Tool {
	cfg := &tools.MemoryLeverageConfig{}
	cfg.Reset()
	cfg.SourceLocale = source
	cfg.TargetLocale = target
	cfg.Memory = NewProvider(tm)
	cfg.TermRules = termRules
	return tools.NewMemoryLeverageTool(cfg)
}

// Provider answers a content memory's questions for the framework.
type Provider struct {
	tm      memory.ContentMemory
	project string
}

// NewProvider wraps a content memory as a producer-facing provider.
func NewProvider(tm memory.ContentMemory) *Provider {
	return &Provider{tm: tm}
}

// ForProject has the provider answer for the blocks of one project of a
// memory that several share. A match is any project's, and an earlier version
// of a text is its own project's.
func (p *Provider) ForProject(id string) *Provider {
	return &Provider{tm: p.tm, project: id}
}

var _ corememory.Provider = (*Provider)(nil)

// Lookup answers what the corpus has approved for the request's content, or
// for a cosmetic edit of it.
//
// The corpus is asked the automatic question (memory.ReuseOptions): its exact
// tiers, and the entries whose source has the same words.
//
// The two request forms reach the corpus differently, and deliberately. A block
// is matched over its full Run sequence, and its answer comes back with the
// block's own inline codes (memory.ReuseFor). When no answer can take them, the
// first that writes the block's text placeholders is returned as Unfit, for a
// reviewer to see. Text is the flattened form, which is how an entry stored
// without codes can still be found, and its answer is text
// (memory.FirstReusable).
func (p *Provider) Lookup(ctx context.Context, req corememory.Request) (corememory.Match, bool) {
	opts := memory.ReuseOptions(req.Point)
	if req.Verbatim {
		// Plain tier only: no entity adaptation, no structural generalization.
		// A verbatim request wants the guarantee that one string does not
		// render two ways, which a best-effort tier cannot give.
		opts.MatchModes = []memory.MatchMode{memory.MatchModePlain}
	}

	var (
		matches []memory.Match
		err     error
		source  string // the request's content as flattened text
		text    string // its text, as a placeholder written as text reads
	)
	switch {
	case req.Block != nil:
		matches, err = p.tm.Lookup(ctx, req.Block, req.Source, req.Target, opts)
		source, text = model.FlattenRuns(req.Block.SourceRuns()), model.RunsText(req.Block.SourceRuns())
	case req.Text != "":
		matches, err = p.tm.LookupText(ctx, req.Text, req.Source, req.Target, opts)
		source, text = req.Text, req.Text
	default:
		return corememory.Match{}, false
	}
	if err != nil {
		return corememory.Match{}, false
	}
	var reuse memory.Reuse
	fits := false
	if req.Block != nil {
		reuse, fits = memory.ReuseFor(matches, req.Block.SourceRuns(), req.Source, req.Target)
	}
	m := reuse.Match
	if !fits {
		if req.Block != nil {
			// A reviewer is shown no answer that names another customer.
			matches = slices.DeleteFunc(matches, func(m memory.Match) bool {
				_, named := m.NamedFor(req.Block.SourceRuns(), req.Source, req.Target)
				return !named
			})
		}
		var ok bool
		if m, ok = memory.FirstReusable(matches, text, req.Target); !ok {
			return corememory.Match{}, false
		}
	}

	out := corememory.Match{
		Score:     int(math.Round(m.Score * 100)),
		Exact:     m.MatchType.IsExact(),
		Ambiguous: m.Ambiguous,
		// Classified here because this is the only place both sources are in
		// hand: the content being translated, and the content the matched
		// answer was approved for. An exact tier is none by construction, a
		// generalized one included: its entity values differ and are adapted.
		Edit: edit.None,
	}
	if !out.Exact {
		out.Edit = edit.Classify(m.Entry.VariantText(req.Source), source)
	}

	switch {
	case fits:
		out.TargetRuns = reuse.Target
	case req.Block != nil:
		out.TargetRuns, out.Unfit = ApplyEntityAdaptations(m.Entry.Variant(req.Target), m.EntityAdaptations), true
	default:
		target := m.Entry.VariantText(req.Target)
		if target == "" {
			return corememory.Match{}, false
		}
		out.TargetRuns = []model.Run{{Text: &model.TextRun{Text: target}}}
	}
	if len(out.TargetRuns) == 0 {
		return corememory.Match{}, false
	}
	return out, true
}

// PriorVersion answers what a block said before, when the rules it was approved
// under still hold. It answers by the block's durable key alone
// (corememory.VersionRequest.Unit): the corpus names no file, so a block without
// one gets no answer.
//
// A store that cannot answer version queries returns nothing rather than
// erroring: an in-memory corpus seeded for one run has no history worth the
// name, and that is a true statement about the answer rather than a failure.
// Expressed as a return value rather than a missing method, so a caller cannot
// distinguish "this store keeps no chains" from "this block has no history" —
// because it should not behave differently on them.
func (p *Provider) PriorVersion(ctx context.Context, req corememory.VersionRequest) (corememory.Version, bool) {
	vr, versioned := p.tm.(memory.VersionReader)
	if !versioned {
		return corememory.Version{}, false
	}
	src, tgt, ok := PriorVersionFor(ctx, vr, p.project, req.Unit, req.Point, req.Source, req.Target, req.GovernedBy)
	if !ok {
		return corememory.Version{}, false
	}
	return corememory.Version{Source: src, Target: tgt}, true
}

// ApplyEntityAdaptations returns target with each adaptation computed during
// matching substituted where the target holds the entity exactly: its
// placeholder run, or the one whole-word occurrence of the stored value
// (memory.AdaptEntities). An adaptation the target does not locate is skipped,
// so text that only contains the stored value is never rewritten. Inline codes
// and structure pass through; the input runs are not mutated.
func ApplyEntityAdaptations(target []model.Run, adaptations []memory.EntityAdaptation) []model.Run {
	return memory.AdaptEntities(target, adaptations)
}
