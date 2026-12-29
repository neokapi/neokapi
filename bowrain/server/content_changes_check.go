package server

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// streamCommitCheck is the server's change.CommitCheck: each changed edition
// held to the checks in force where its item sits (checksAtPoint), resolved
// the way the editor's check routes and the ship gate resolve them.
//
//   - A translation meets the standard per-locale checks (the rule check with
//     placeholder integrity against the source beside it, and the protected
//     terms) and the term gate: a forbidden or competitor term it uses, or a
//     rendering a source concept mandates and it omits, is a failing
//     terms.vocabulary finding.
//   - The source meets the vocabulary governing the point: the voice
//     profile's rules and the workspace's retired, forbidden and competitor
//     terms.
//   - The edit of an agent or a tool also reports the values that it changed,
//     such as a number or a date (check.AddFactFindings). What a person types
//     is not compared.
//
// Every analyzer is deterministic; a model-backed check never runs at commit.
// The governance is resolved once per item and language within one call.
type streamCommitCheck struct {
	s      *Server
	proj   *store.Project
	stream string
	wsID   string
	wsSlug string

	points map[pointKey]pointChecks
	gate   *termGate
}

type pointKey struct {
	item   string
	locale model.LocaleID
}

var _ change.CommitCheck = (*streamCommitCheck)(nil)

func (k *streamCommitCheck) point(ctx context.Context, item string, locale model.LocaleID) (pointChecks, error) {
	key := pointKey{item, locale}
	if pc, ok := k.points[key]; ok {
		return pc, nil
	}
	pc, err := k.s.checksAtPoint(ctx, k.proj.ID, k.stream, item, k.wsID, k.wsSlug, locale)
	if err != nil {
		return pc, err
	}
	if k.points == nil {
		k.points = map[pointKey]pointChecks{}
	}
	k.points[key] = pc
	return pc, nil
}

// Check returns the findings on each changed edition before and after the
// change, and the fingerprint of the governance the term gate applied.
func (k *streamCommitCheck) Check(ctx context.Context, changes []change.EditionChange) ([]change.CheckOutcome, string, error) {
	source := k.proj.DefaultSourceLanguage
	type blockRef struct{ doc, block string }
	sources := map[blockRef]int{}
	languageOf := func(ch change.EditionChange) model.LocaleID {
		if ch.Role == change.RoleDerived {
			return ch.Ref.Edition.Locale
		}
		return source
	}
	var (
		languages []model.LocaleID
		docs      []string
	)
	for i, ch := range changes {
		if ch.Role == change.RoleAuthoritative {
			sources[blockRef{ch.Ref.Doc, ch.Ref.Block}] = i
		}
		if l := languageOf(ch); !slices.Contains(languages, l) {
			languages = append(languages, l)
		}
		if !slices.Contains(docs, ch.Ref.Doc) {
			docs = append(docs, ch.Ref.Doc)
		}
	}
	slices.Sort(languages)
	var err error
	if k.gate, err = k.s.resolveTermGate(ctx, k.proj, k.stream, k.wsID, languages); err != nil {
		return nil, "", fmt.Errorf("resolve the checks: %w", err)
	}
	outcomes := make([]change.CheckOutcome, len(changes))
	for i, ch := range changes {
		pc, err := k.point(ctx, ch.Ref.Doc, languageOf(ch))
		if err != nil {
			return nil, "", fmt.Errorf("resolve the checks for %s: %w", ch.Ref.Doc, err)
		}
		// A voice binding that does not resolve is reported on the change as
		// a standing finding. No edit changes it, so it never refuses one,
		// a rollback included.
		if pc.VoiceUnresolved != "" {
			at := ch.Ref
			outcomes[i].Standing = []change.Finding{{Rule: jobs.VoiceUnresolvedCheck + ".voice", Fails: true, At: &at, Message: pc.VoiceUnresolved}}
			pc.VoiceUnresolved = ""
		}
		for _, before := range []bool{true, false} {
			runs := ch.After
			if before {
				if ch.Before == nil {
					continue // the change set created the edition
				}
				runs = ch.Before
			} else if ch.AfterRev == model.AbsentRevision {
				continue // the change set removed the edition
			}
			var found []change.Finding
			if ch.Role == change.RoleAuthoritative {
				found, err = k.sourceFindings(ctx, ch, runs, pc)
			} else {
				srcRuns := sourceRuns(ch.Block)
				if j, ok := sources[blockRef{ch.Ref.Doc, ch.Ref.Block}]; ok && before {
					srcRuns = changes[j].Before
				}
				found, err = k.targetFindings(ctx, ch, srcRuns, runs, pc)
			}
			if err != nil {
				return nil, "", err
			}
			if before {
				outcomes[i].Before = found
			} else {
				outcomes[i].After = found
			}
		}
	}
	if sender, ok := change.Sender(ctx); ok {
		check.AddFactFindings(sender, source, changes, outcomes)
	}
	locales := make([]string, 0, len(languages))
	for _, l := range languages {
		locales = append(locales, string(l))
	}
	return outcomes, k.gate.itemsFingerprint(docs, locales), nil
}

// sourceRuns is the source of b, as the change left it.
func sourceRuns(b *model.Block) []model.Run {
	if b == nil {
		return nil
	}
	src, _ := b.Edition(model.EditionKey{})
	return src.Runs
}

// analysisBlock is a block for the analyzers: b's kind and properties, with
// none of the findings a previous check left on it.
func analysisBlock(b *model.Block, source model.LocaleID) *model.Block {
	out := &model.Block{ID: "edition", Translatable: true, SourceLocale: source}
	if b == nil {
		return out
	}
	out.Type, out.MimeType, out.Translatable = b.Type, b.MimeType, b.Translatable
	out.PreserveWhitespace = b.PreserveWhitespace
	if len(b.Properties) > 0 {
		out.Properties = make(map[string]string, len(b.Properties))
		for name, v := range b.Properties {
			switch name {
			case coretools.PropTermCheckErrors, coretools.PropTermCheckWarnings:
				continue
			}
			out.Properties[name] = v
		}
	}
	return out
}

func (k *streamCommitCheck) sourceFindings(ctx context.Context, ch change.EditionChange, runs []model.Run, pc pointChecks) ([]change.Finding, error) {
	b := analysisBlock(ch.Block, k.proj.DefaultSourceLanguage)
	b.SetSourceRuns(runs)
	found, err := jobs.SourceFindings(ctx, b, pc)
	if err != nil {
		return nil, err
	}
	return commitFindings(found, ch.Ref), nil
}

// targetFindings holds a translation as the change leaves it to the checks at
// its point. That it is its source's text is no finding here, as in kapi's
// commit check: whoever writes it may keep the text, and the review reports it
// until a person approves the pair or a term keeps it.
func (k *streamCommitCheck) targetFindings(ctx context.Context, ch change.EditionChange, src, runs []model.Run, pc pointChecks) ([]change.Finding, error) {
	b := analysisBlock(ch.Block, k.proj.DefaultSourceLanguage)
	b.SetSourceRuns(src)
	b.SetTargetRuns(ch.Ref.Edition.Locale, runs)
	pc.AllowIdentical = true
	found, err := standardFindings(ctx, b, pc)
	if err != nil {
		return nil, err
	}
	out := commitFindings(found, ch.Ref)
	if k.gate.compliance(ctx, b, ch.Ref.Doc, ch.Ref.Edition.Locale) == store.TermComplianceViolation {
		at := ch.Ref
		out = append(out, change.Finding{Rule: "terms.vocabulary", Fails: true, At: &at,
			Message: fmt.Sprintf("the %s translation uses a term the terms in force forbid, or leaves out the rendering a source term requires", ch.Ref.Edition.Locale)})
	}
	return out, nil
}

// commitFindings is the check's findings as the change contract reports them,
// at the edition they were found on. A finding a suggested rule raised
// reports and never fails.
func commitFindings(found []check.Finding, at change.Ref) []change.Finding {
	out := make([]change.Finding, 0, len(found))
	for _, f := range found {
		ref := at
		rule := f.Category
		if f.Check != "" {
			rule = f.Check + "." + f.Category
		}
		out = append(out, change.Finding{Rule: rule, Message: check.MessageWithAdvice(f.Message, f.Suggestion, f.Metadata), Fails: f.Fails && !f.Suggested, Suggested: f.Suggested, At: &ref,
			Range: change.FindingRange(&f.Position), Replacement: f.Metadata["replacement"]})
	}
	return out
}
