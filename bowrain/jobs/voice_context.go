package jobs

import (
	"context"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// This file derives the term rules of a server-side translation, so every AI
// translation the worker runs (convergence-created jobs, manual enqueue,
// automation) carries the same terminology the CLI flow binds via
// ApplyProjectBindings. A workspace without terms translates without them. Terms
// that cannot be read end the attempt, and the queue delivers the job again: a
// draft made without them would be scored and stamped as if there were none.

// TermsResolver returns the workspace's server terms, so a translation job can
// build the per-locale term rules that reach the model's prompt. It mirrors the
// server's workspaceStores.getTerms: a per-workspace, PostgreSQL-backed terms
// store, asked for by the workspace's id. Optional on WorkerDeps: when nil the
// job translates without terminology.
type TermsResolver interface {
	GetTB(workspaceID string) (terms.Terminology, error)
}

// TermsResolverFunc adapts a plain function to the TermsResolver interface.
type TermsResolverFunc func(workspaceID string) (terms.Terminology, error)

// GetTB implements TermsResolver.
func (f TermsResolverFunc) GetTB(workspaceID string) (terms.Terminology, error) {
	return f(workspaceID)
}

// resolveJobTerms returns the terms a job's terminology derives from: the
// workspace's concepts that apply in the job's project (termscope.View). It
// returns nil when the worker has no resolver or the workspace has no store.
func resolveJobTerms(deps *WorkerDeps, job *TranslationJob) (terms.Terminology, error) {
	if deps == nil || deps.TermsResolver == nil || job.workspaceUnknown() {
		return nil, nil
	}
	tb, err := deps.TermsResolver.GetTB(job.WorkspaceID)
	if err != nil || tb == nil {
		return nil, err
	}
	return termscope.View(tb, job.ProjectID), nil
}

// TermRulesFromConcepts derives the term rules a translation carries from a
// workspace terms store. A concept naming a target-locale term yields a rule
// requiring that rendering: Term in the source, Replacement in the target. A
// concept marked do-not-translate yields a rule requiring the source term
// verbatim, which names no replacement and answers for every target language,
// including one the store has never heard of.
//
// Concepts of the whole workspace and concepts limited to this project both
// apply (termscope.AppliesIn); concepts limited to other projects are
// excluded, and a project-scoped claim wins over a workspace-scoped one for
// the same term in the same language. A word of the target's own region comes
// before both, as in the ship gate (terms.RulesFromConcepts).
// Returns nil (not an empty slice) when the terms store has no terms for the
// locale pair.
//
// Rules come back ordered by term, and a keep-verbatim claim before a rendering
// for the same term, so one terms store yields one prompt and one fingerprint
// however the concepts were read.
//
// It is the single derivation shared by every server-side translation surface —
// the worker's jobs (resolveJobTermRules) and the synchronous editor translate
// in bowrain/server — so both mandate identical renderings, and it is the
// server's mirror of the CLI's host.ResolveTermRules.
func TermRulesFromConcepts(ctx context.Context, tb terms.Terminology, projectID string, sourceLocale, targetLocale model.LocaleID) ([]coreprofile.TermRule, error) {
	if tb == nil || sourceLocale == "" || targetLocale == "" {
		return nil, nil
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return nil, err
	}

	// Another project's terminology is left out before the rules are derived, so
	// a word of it neither replaces a word that applies nor forbids one.
	concepts = slices.DeleteFunc(slices.Clone(concepts), func(c termtypes.Concept) bool {
		return !termscope.AppliesIn(c, projectID)
	})
	scopedToProject := make(map[string]bool, len(concepts))
	for _, c := range concepts {
		scopedToProject[c.ID] = projectID != "" && !termscope.Workspace(c)
	}

	byClaim := make(map[termClaim]coreprofile.TermRule)
	// The one derivation every surface shares (terms.RulesFromConcepts), so the
	// jobs mandate the renderings and forms the CLI gate accepts.
	for _, rule := range terms.RulesFromConcepts(concepts, sourceLocale, targetLocale) {
		// Keep replacement rules and do-not-translate rules. A DNT rule has no
		// replacement but must still reach drafting and content-memory reuse.
		if rule.Replacement == "" && !rule.DoNotTranslate {
			continue
		}
		claim := termClaim{term: rule.Term, keepVerbatim: rule.DoNotTranslate}
		if was, exists := byClaim[claim]; exists && (scopedToProject[was.ConceptID] || !scopedToProject[rule.ConceptID]) {
			// Keep the existing rule unless this one is more specific: a
			// project-scoped claim replaces a workspace-scoped one; equal
			// specificity keeps the first (Concepts is ordered by ID, so the
			// pick is deterministic across runs).
			continue
		}
		byClaim[claim] = rule
	}
	if len(byClaim) == 0 {
		return nil, nil
	}
	claims := make([]termClaim, 0, len(byClaim))
	for claim := range byClaim {
		claims = append(claims, claim)
	}
	slices.SortFunc(claims, func(a, b termClaim) int {
		if a.term != b.term {
			return strings.Compare(a.term, b.term)
		}
		if a.keepVerbatim == b.keepVerbatim {
			return 0
		}
		if a.keepVerbatim {
			return -1
		}
		return 1
	})
	rules := make([]coreprofile.TermRule, 0, len(byClaim))
	for _, claim := range claims {
		rules = append(rules, byClaim[claim])
	}
	return rules, nil
}

// termClaim identifies what a rule demands of one word, which is what the
// derivation deduplicates on. Two concepts can claim the same source term, one
// requiring it verbatim and one naming a rendering, and those are separate
// demands: the ship gate derives from the framework derivation, which holds a
// target to both, so collapsing them here is how the gate and the drafter came
// to disagree about a single word.
type termClaim struct {
	term         string
	keepVerbatim bool
}
