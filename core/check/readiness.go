package check

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// SettleSourceStatus runs the provider-free source checks over one block,
// stamps its SourceStatus at the written baseline unless a person has
// established it, and records whether the source fails its checks
// (model.Block.SetSourceFailing). It is the one derivation both venues share,
// the Bowrain server's settle pass and the local converge's translate-after
// stage, so they hold a block on identical findings.
//
// wording is what the word rules and the voice in force at the block's place
// find in its source. Each venue resolves them as its own check does, so a word
// the check fails on holds the block's translations back (Holds).
//
// It is provider-free: gating on deterministic checks never spends AI credits
// on an unready corpus.
func SettleSourceStatus(ctx context.Context, b *model.Block, wording ...Finding) {
	if b == nil || !b.Translatable {
		return
	}
	part := &model.Part{Type: model.PartBlock, Resource: b}

	// Source hygiene (empty/whitespace, doubled words, stray control chars…).
	lint := NewContentLintTool()
	_, _ = lint.ApplyContext(ctx, part)

	// The emptiness guard is the shared run-aware presence predicate, so a
	// block that is only a placeholder is settled too.
	key := b.Authoritative(model.AuthorityPolicy{})
	src, _ := b.Edition(key)
	if !model.RunsHaveContent(src.Runs) {
		return
	}
	// The stamp goes through SetEditionStatus, which changes the status alone:
	// SetEdition on the authoritative edition is an edit, which records the
	// source as read and rewrites the source-origin annotation, and a status
	// stamp is neither.
	if model.SourceStatus(src.Status) != model.SourceStatusEstablished {
		b.SetEditionStatus(key, model.Status(model.SourceStatusWritten))
	}
	if seeded, ok := b.Anno(annoSourceWording); ok {
		wording = slices.Concat(wording, seeded.(sourceWording).findings)
		b.DelAnno(annoSourceWording)
	}
	b.SetSourceFailing(slices.ContainsFunc(wording, Holds) ||
		hasFailingSourceFinding(tool.NewBlockViewWithContext(ctx, b)))
}

// annoSourceWording is where SeedSourceWording leaves its findings.
const annoSourceWording = "source-wording"

type sourceWording struct{ findings []Finding }

// TypeName implements model.Payload. It is the key it is held under: the
// findings live from the reader to the settling stage and are never stored.
func (sourceWording) TypeName() string { return annoSourceWording }

// SeedSourceWording leaves what the wording rules find in a block's source on the
// block, for a run whose settling stage does not know the file the block comes
// from. No findings is a verdict too: the rules were read and nothing holds. The
// next SettleSourceStatus counts the findings and takes the verdict off.
func SeedSourceWording(b *model.Block, wording []Finding) {
	b.SetAnno(annoSourceWording, sourceWording{wording})
}

// SourceWordingSeeded reports whether a block carries a wording verdict that no
// settling has taken.
func SourceWordingSeeded(b *model.Block) bool {
	_, ok := b.Anno(annoSourceWording)
	return ok
}

// Holds reports whether a finding on a source text holds its translations back:
// it fails, and a person has confirmed the rule behind it.
func Holds(f Finding) bool { return f.Fails && !f.Suggested }

// FindingLister lets annotations outside the unified quality.findings shape
// (e.g. the voice annotation) expose their findings to the source-readiness
// gate without this package importing them.
type FindingLister interface {
	CheckFindings() []Finding
}

// hasFailingSourceFinding reports whether an upstream source check left a
// failing finding on the block, in the unified Findings annotation or in any
// FindingLister annotation (e.g. voice).
func hasFailingSourceFinding(v tool.BlockView) bool {
	for _, f := range Findings(v) {
		if f.Fails && !f.Suggested {
			return true
		}
	}
	for _, a := range v.Annotations() {
		if lister, ok := a.(FindingLister); ok {
			for _, f := range lister.CheckFindings() {
				if f.Fails && !f.Suggested {
					return true
				}
			}
		}
	}
	return false
}
