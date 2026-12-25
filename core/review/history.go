package review

import (
	"context"
	"slices"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
)

// ApprovedFor is the best of what the content memory holds approved for the
// words of a block (ApprovedAnswers), written with the block's own links and
// images (memory.ReuseFor). Where the codes of none pair up with the block's, it
// is the words alone of the first whose translation writes the same
// placeholders. It is nil when there is none.
//
// Among equals the entries of project come first, and allow limits the answer
// to the projects the reader may view, nil for every one.
func ApprovedFor(
	ctx context.Context,
	tm memory.ContentMemory,
	b *model.Block,
	source, target model.LocaleID,
	project string,
	allow *memory.ProjectAllowList,
) (*MemoryMatch, error) {
	matches, err := ApprovedAnswers(ctx, tm, b, source, target, project, allow)
	if err != nil {
		return nil, err
	}
	if r, ok := memory.ReuseFor(matches, b.SourceRuns(), source, target); ok {
		return matchWith(r.Match, source, target, r.Target), nil
	}
	m, ok := memory.FirstReusable(matches, model.RunsText(b.SourceRuns()), target)
	if !ok {
		return nil, nil
	}
	return matchWith(m, source, target, nil), nil
}

// matchWith is MatchOf with runs as the translation a person takes over.
func matchWith(m memory.Match, source, target model.LocaleID, runs []model.Run) *MemoryMatch {
	out := MatchOf(m, source, target)
	if out == nil {
		return nil
	}
	out.TargetRuns = nil
	if model.RunsHaveInlineCodes(runs) {
		out.TargetRuns = runs
	}
	return out
}

// ApprovedAnswers is every answer the content memory holds approved for the
// words of a block, the best first, found as recycle finds them: an exact match
// or a cosmetic edit of an approved source (memory.ReuseOptions). The same words
// can have several, approved in other projects or at other points.
//
// A text that only reads alike is no answer for this one, and neither is the
// same sentence about another customer or product (memory.SameNames). A text
// whose words changed has its own earlier version (EarlierAnswer). The caller
// checks the codes and placeholders of the one it uses.
func ApprovedAnswers(
	ctx context.Context,
	tm memory.ContentMemory,
	b *model.Block,
	source, target model.LocaleID,
	project string,
	allow *memory.ProjectAllowList,
) ([]memory.Match, error) {
	if tm == nil || b == nil {
		return nil, nil
	}
	opts := memory.ReuseOptions("")
	opts.ProjectID, opts.AllowProjects = project, allow
	matches, err := tm.Lookup(ctx, b, source, target, opts)
	return slices.DeleteFunc(matches, func(m memory.Match) bool {
		return !memory.SameNames(b.SourceRuns(), m.Entry.Variant(source))
	}), err
}

// MatchOf renders a content memory match as the history layer carries it: the
// score on the percent scale, rounded half up, with the wording on both sides
// as a person reads it (model.RunsDisplayText) and the answer's runs when it
// holds a code or a plural.
// Every assembler converts through this one function, so a 0.915 reads as 92
// on each surface rather than as 92 on one and 91 on the other.
//
// A match whose entry holds no wording for the target locale answers nil: there
// is nothing to read.
func MatchOf(m memory.Match, source, target model.LocaleID) *MemoryMatch {
	answer := model.RunsDisplayText(m.Entry.Variant(target))
	if answer == "" {
		return nil
	}
	out := &MemoryMatch{
		Score:  int(m.Score*100 + 0.5),
		Kind:   string(m.MatchType),
		Source: model.RunsDisplayText(m.Entry.Variant(source)),
		Target: answer,
	}
	if runs := m.Entry.Variant(target); model.RunsHaveInlineCodes(runs) {
		out.TargetRuns = runs
	}
	return out
}

// GoverningFingerprint is the fingerprint of the context the unit's current
// target stands under: what a prior version is judged governed against.
//
// The producer stamps it on the target's origin (model.Origin.ContextFingerprint,
// the same value the translate prompt gates its own prior version on). The
// format's stamp wins where the format carries one, because it describes the
// bytes on disk; recorded is what the unit's state record says governed the
// answer (state.UnitState.GoverningContext), and answers when the format keeps
// no provenance. Empty when neither carries a stamp, which reads as ungoverned.
func GoverningFingerprint(b *model.Block, loc model.LocaleID, recorded string) string {
	if b != nil {
		if t, ok := b.TargetEdition(loc); ok && t.Origin.ContextFingerprint != "" {
			return t.Origin.ContextFingerprint
		}
	}
	return recorded
}

// PriorVersionOf is the answer immediately before this one (EarlierAnswer), as
// a reviewer reads it.
//
// Ungated, unlike the prompt's. A prompt withholds a prior version approved
// under superseded rules because it would anchor the model to wording those
// rules now reject, while a reviewer reading history is the party who judges
// whether the rules moved. Governed says which it is: fingerprint is the
// governing context the current target was produced under
// (GoverningFingerprint), and an empty one reports the version as ungoverned,
// because nothing vouches for it.
func PriorVersionOf(
	ctx context.Context,
	vr memory.VersionReader,
	project string,
	b *model.Block,
	source, target model.LocaleID,
	fingerprint string,
) (*PriorVersion, error) {
	v, err := EarlierAnswer(ctx, vr, project, b, source, target)
	return priorOf(v, source, target, fingerprint), err
}

// PriorOf is the newest of versions that is not the pair b holds now, judged as
// PriorVersionOf judges it. A caller whose own record names a block's versions
// passes them, newest first.
func PriorOf(versions []memory.Version, b *model.Block, source, target model.LocaleID, fingerprint string) *PriorVersion {
	return priorOf(earlierOf(versions, b, source, target), source, target, fingerprint)
}

func priorOf(v *memory.Version, source, target model.LocaleID, fingerprint string) *PriorVersion {
	if v == nil {
		return nil
	}
	return &PriorVersion{
		Source:             model.RunsDisplayText(v.Entry.Variant(source)),
		Target:             model.RunsDisplayText(v.Entry.Variant(target)),
		ContextFingerprint: v.ContextFingerprint,
		Governed:           v.GovernedBy(fingerprint),
	}
}

// EarlierAnswer reads the answer immediately before this one from the version
// chain, keyed on the block's chain identity (never its key: a chain links
// successive answers across edits, and an edit moves the key). Once the block's
// text is approved it is the newest answer of its own chain, and is passed over:
// what came before it is the answer before that.
//
// project is the block's project where several share the memory, and empty
// where the memory is one project's own (memory.VersionQuery.Project). An error
// says the chain could not be read, which is not the same as having no earlier
// version.
func EarlierAnswer(
	ctx context.Context,
	vr memory.VersionReader,
	project string,
	b *model.Block,
	source, target model.LocaleID,
) (*memory.Version, error) {
	if vr == nil || b == nil {
		return nil, nil
	}
	chain := b.ChainKey()
	if chain == "" {
		return nil, nil
	}
	versions, err := vr.Versions(ctx, memory.VersionQuery{Unit: chain, Project: project, Locale: target}, "")
	if err != nil {
		return nil, err
	}
	return earlierOf(versions, b, source, target), nil
}

// earlierOf is the newest of versions that is not the pair b holds now, or nil
// where that one lacks a side.
func earlierOf(versions []memory.Version, b *model.Block, source, target model.LocaleID) *memory.Version {
	current := model.RunsDisplayText(b.SourceRuns())
	translation := model.RunsDisplayText(b.TargetRuns(target))
	for i := range versions {
		v := &versions[i]
		was, answer := model.RunsDisplayText(v.Entry.Variant(source)), model.RunsDisplayText(v.Entry.Variant(target))
		if was == current && answer == translation {
			continue
		}
		if was == "" || answer == "" {
			return nil
		}
		return v
	}
	return nil
}
