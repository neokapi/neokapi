package terms

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
)

// TermLookupConfig holds configuration for the term lookup tool.
type TermLookupConfig struct {
	// TermRules are the terms declared outside the store — a voice profile's
	// vocabulary, a recipe's `term_rules:` — under the same key every governed
	// step takes them.
	TermRules    []profile.TermRule `json:"term_rules,omitempty" schema:"-"`
	SourceLocale model.LocaleID
	TargetLocale model.LocaleID
	Domains      []string // optional domain filter
	MinScore     float64  // fuzzy threshold (default: 0.8)
	// AsOf evaluates term and relation validity at this RFC3339 instant
	// instead of now. Empty = now.
	AsOf string
	// Tags constrains the validity scope (e.g. market: dach). With neither
	// AsOf nor Tags set, no validity filtering is applied.
	Tags map[string]string
}

// ToolName returns the tool name.
func (c *TermLookupConfig) ToolName() string { return "term-lookup" }

// Reset restores default values.
func (c *TermLookupConfig) Reset() {
	c.MinScore = 0.8
	c.Domains = nil
	c.AsOf = ""
	c.Tags = nil
}

// Validate checks configuration validity.
func (c *TermLookupConfig) Validate() error {
	if c.SourceLocale.IsEmpty() {
		return errors.New("term-lookup: SourceLocale is required")
	}
	if _, err := lookupScope(c.AsOf, c.Tags); err != nil {
		return fmt.Errorf("term-lookup: %w", err)
	}
	return nil
}

// TermLookupTool scans translatable blocks for terms from a Terminology and
// attaches TermAnnotation entries to each block. This is a discovery tool:
// it identifies which source terms appear and what their preferred translations
// are, without modifying the target text.
type TermLookupTool struct {
	tool.BaseTool
	tb  Terminology
	cfg TermLookupConfig
}

// NewTermLookupTool creates a new term lookup pipeline tool.
func NewTermLookupTool(tb Terminology, cfg TermLookupConfig) *TermLookupTool {
	if cfg.MinScore <= 0 {
		cfg.MinScore = 0.8
	}

	t := &TermLookupTool{tb: tb, cfg: cfg}
	t.ToolName = "term-lookup"
	t.ToolDescription = "Annotates blocks with matching terms from a terms store"
	t.Annotate = t.annotate
	return t
}

func (t *TermLookupTool) annotate(v tool.BlockView) error {
	if !v.Translatable() {
		return nil
	}

	sourceText := v.SourceText()
	if sourceText == "" {
		return nil
	}

	scope, err := lookupScope(t.cfg.AsOf, t.cfg.Tags)
	if err != nil {
		return fmt.Errorf("term-lookup: %w", err)
	}

	// Every declared term, wherever the project declared it: the concepts in
	// the store, and the rules a voice profile or a recipe carries. Asking the
	// store alone meant a project whose terminology lives in `term_rules:` got
	// nothing from this tool at all.
	occurrences, err := Locate(v.Context(), LocateRequest{
		Text:     sourceText,
		Runs:     v.SourceRuns(),
		RuleSets: []profile.TermRuleSet{{Rules: t.cfg.TermRules}},
		Store:    t.tb,
		Locale:   t.cfg.SourceLocale,
		Domains:  t.cfg.Domains,
		MinScore: t.cfg.MinScore,
		Scope:    scope,
	})
	if err != nil {
		return err
	}

	if len(occurrences) == 0 {
		return nil
	}

	// Attach each occurrence as a TermAnnotation.
	for i, occ := range occurrences {
		// Build target term refs for the target locale. A forbidden or
		// deprecated source term redirects through its USE_INSTEAD or
		// REPLACED_BY relation: the refs then name the replacement concept's
		// preferred term instead of the matched concept's own translations.
		var targetRefs []model.TermRef
		if !t.cfg.TargetLocale.IsEmpty() && occ.Concept != nil {
			targetRefs = termRefs(*occ.Concept, t.cfg.SourceLocale, t.cfg.TargetLocale)
			if replaceableStatus(occ.Status) {
				repl, ok, err := resolveReplacement(v.Context(), t.tb, occ.ConceptID, scope)
				if err != nil {
					return err
				}
				if ok {
					if use := Renderings(repl, t.cfg.SourceLocale, t.cfg.TargetLocale); len(use) > 0 {
						targetRefs = []model.TermRef{termRef(use[0])}
					}
				}
			}
		}

		annotation := &model.TermAnnotation{
			SourceTerm:  occ.Term,
			ConceptID:   occ.ConceptID,
			TargetTerms: targetRefs,
			Status:      occ.Status,
			Score:       occ.Score,
			MatchType:   occ.MatchType,
		}

		v.AddOverlaySpan(model.OverlayTerm, model.Span{
			ID: fmt.Sprintf("term:%d", i),
			// The pass already anchored it, so the offsets are not converted
			// twice and cannot be converted differently by two callers.
			Range: occ.Anchor,
			Value: annotation,
		})
	}

	// Set the count as a property for quick access.
	v.SetProperty("term-count", strconv.Itoa(len(occurrences)))

	return nil
}

// TermEnforceConfig holds configuration for the term enforcement tool.
type TermEnforceConfig struct {
	SourceLocale  model.LocaleID
	TargetLocale  model.LocaleID
	Domains       []string
	CaseSensitive bool
	// CheckStatuses controls which term statuses are enforced.
	// Default: preferred and approved.
	CheckStatuses []model.TermStatus
	// AsOf evaluates term and relation validity at this RFC3339 instant
	// instead of now. Empty = now.
	AsOf string
	// Tags constrains the validity scope (e.g. market: dach). With neither
	// AsOf nor Tags set, no validity filtering is applied.
	Tags map[string]string
}

// ToolName returns the tool name.
func (c *TermEnforceConfig) ToolName() string { return "term-enforce" }

// Reset restores default values.
func (c *TermEnforceConfig) Reset() {
	c.CaseSensitive = false
	c.CheckStatuses = []model.TermStatus{model.TermPreferred, model.TermApproved}
	c.AsOf = ""
	c.Tags = nil
}

// Validate checks configuration validity.
func (c *TermEnforceConfig) Validate() error {
	if c.SourceLocale.IsEmpty() {
		return errors.New("term-enforce: SourceLocale is required")
	}
	if c.TargetLocale.IsEmpty() {
		return errors.New("term-enforce: TargetLocale is required")
	}
	if _, err := lookupScope(c.AsOf, c.Tags); err != nil {
		return fmt.Errorf("term-enforce: %w", err)
	}
	return nil
}

// TermEnforceTool checks that translated blocks use the correct terminology
// from a Terminology. For each source term found, it verifies that a preferred
// or approved target term appears in the translation. Issues are reported
// as properties and TermAnnotations on the block.
type TermEnforceTool struct {
	tool.BaseTool
	tb  Terminology
	cfg TermEnforceConfig
}

// NewTermEnforceTool creates a new term enforcement pipeline tool.
func NewTermEnforceTool(tb Terminology, cfg TermEnforceConfig) *TermEnforceTool {
	if len(cfg.CheckStatuses) == 0 {
		cfg.CheckStatuses = []model.TermStatus{model.TermPreferred, model.TermApproved}
	}

	t := &TermEnforceTool{tb: tb, cfg: cfg}
	t.ToolName = "term-enforce"
	t.ToolDescription = "Verifies correct terminology usage in translations"
	t.Annotate = t.annotate
	return t
}

func (t *TermEnforceTool) annotate(v tool.BlockView) error {
	if !v.Translatable() {
		return nil
	}

	if !v.HasTarget(t.cfg.TargetLocale) {
		return nil
	}

	// Both texts are read as the page shows them (profile.SearchText), so a term
	// beside a line break or a tab is found.
	source := profile.NewSearchText(v.SourceText(), v.SourceRuns())
	sourceText := source.Text
	targetText := profile.NewSearchText(v.TargetText(t.cfg.TargetLocale), v.TargetRuns(t.cfg.TargetLocale)).Text
	if sourceText == "" || targetText == "" {
		return nil
	}

	scope, err := lookupScope(t.cfg.AsOf, t.cfg.Tags)
	if err != nil {
		return fmt.Errorf("term-enforce: %w", err)
	}

	// Find terms in source.
	matches, err := LookupApplying(v.Context(), t.tb, sourceText, LookupOptions{
		SourceLocale:  t.cfg.SourceLocale,
		TargetLocale:  t.cfg.TargetLocale,
		CaseSensitive: t.cfg.CaseSensitive,
		Domains:       t.cfg.Domains,
		StatusFilter:  t.cfg.CheckStatuses,
		Scope:         scope,
	})
	if err != nil {
		return err
	}

	if len(matches) == 0 {
		return nil
	}

	var violations []string
	violationCount := 0

	for i, match := range matches {
		at := model.RangeAnchorForBytes(v.SourceRuns(), source.ToText(match.Position.Start), source.ToText(match.Position.End))
		// A forbidden or deprecated source term redirects through its
		// USE_INSTEAD or REPLACED_BY relation: the expected translation is
		// then the replacement concept's preferred term, not the matched
		// concept's own translations.
		expected := match.Concept
		var replacement *termtypes.Term
		if replaceableStatus(match.Term.Status) {
			repl, ok, err := resolveReplacement(v.Context(), t.tb, match.Concept.ID, scope)
			if err != nil {
				return err
			}
			if ok {
				if use := Renderings(repl, t.cfg.SourceLocale, t.cfg.TargetLocale); len(use) > 0 {
					expected = repl
					replacement = &use[0]
				}
			}
		}

		// The concept's own terms in the target language, else those that apply
		// there from the language beneath it.
		targetTerms := expected.TargetTerms(t.cfg.TargetLocale)
		if len(expected.UsableTerms(t.cfg.TargetLocale)) == 0 {
			targetTerms = append(targetTerms, Renderings(expected, t.cfg.SourceLocale, t.cfg.TargetLocale)...)
		}
		var acceptable []termtypes.Term
		for _, tt := range targetTerms {
			if isAcceptableStatus(tt.Status, t.cfg.CheckStatuses) {
				acceptable = append(acceptable, tt)
			}
		}
		if replacement == nil && len(acceptable) == 0 {
			continue // no target term is of a status the check accepts
		}

		// Check if an acceptable target term appears in the translation: the
		// replacement's preferred term when redirected, otherwise any of the
		// concept's own acceptable-status terms.
		found := false
		var targetRefs []model.TermRef
		if replacement != nil {
			found = ContainsText(targetText, replacement.Text, t.cfg.CaseSensitive)
			targetRefs = []model.TermRef{termRef(*replacement)}
		} else {
			for _, tt := range acceptable {
				if ContainsText(targetText, tt.Text, t.cfg.CaseSensitive) {
					found = true
					break
				}
			}
			targetRefs = termRefs(expected, t.cfg.SourceLocale, t.cfg.TargetLocale)
		}

		if !found {
			// Build violation message.
			missed := targetRefs
			if replacement != nil {
				violations = append(violations, fmt.Sprintf(
					"source term %q (concept %s) is %s; expected replacement %q (concept %s) does not appear in target",
					match.Term.Text, match.Concept.ID, match.Term.Status, replacement.Text, expected.ID))
			} else {
				expectedTexts := make([]string, 0, len(acceptable))
				missed = nil
				for _, tt := range acceptable {
					expectedTexts = append(expectedTexts, tt.Text)
					missed = append(missed, termRef(tt))
				}
				violations = append(violations, fmt.Sprintf(
					"source term %q (concept %s) found but none of the expected translations [%s] appear in target",
					match.Term.Text, match.Concept.ID, strings.Join(expectedTexts, ", ")))
			}

			// Annotate the block with the violation.
			v.AddOverlaySpan(model.OverlayTerm, model.Span{
				ID:    fmt.Sprintf("term-violation:%d", violationCount),
				Range: at,
				Value: &model.TermAnnotation{
					SourceTerm:  match.Term.Text,
					ConceptID:   match.Concept.ID,
					TargetTerms: missed,
					Status:      match.Term.Status,
					Score:       match.Score,
					MatchType:   match.MatchType,
				},
			})
			violationCount++
		}

		// Also add discovery annotations.
		v.AddOverlaySpan(model.OverlayTerm, model.Span{
			ID:    fmt.Sprintf("term:%d", i),
			Range: at,
			Value: &model.TermAnnotation{
				SourceTerm:  match.Term.Text,
				ConceptID:   match.Concept.ID,
				TargetTerms: targetRefs,
				Status:      match.Term.Status,
				Score:       match.Score,
				MatchType:   match.MatchType,
			},
		})
	}

	if len(violations) == 0 {
		v.SetProperty("term-enforce-passed", "true")
	} else {
		v.SetProperty("term-enforce-passed", "false")
		v.SetProperty("term-enforce-errors", strings.Join(violations, "; "))
	}
	v.SetProperty("term-enforce-violations", strconv.Itoa(violationCount))

	return nil
}

// TermViolation is a structured terminology-enforcement finding extracted from
// the term-violation overlays that TermEnforceTool writes onto a block. It lets
// callers (the CLI, the server action, the desktop) report enforcement results
// without re-deriving the matching logic the tool already performed.
type TermViolation struct {
	SourceTerm string   // the source term as found
	ConceptID  string   // the matched concept
	Expected   []string // acceptable target-term texts that did not appear
}

// ViolationsFromBlock returns the enforcement violations TermEnforceTool
// recorded on a block — the "term-violation:*" OverlayTerm spans. Callers pair
// each violation with the block's own id and source/target text to build a
// report. It returns nil for a block with no recorded violations.
func ViolationsFromBlock(b *model.Block) []TermViolation {
	if b == nil {
		return nil
	}
	var out []TermViolation
	for i := range b.Overlays {
		o := &b.Overlays[i]
		if o.Type != model.OverlayTerm {
			continue
		}
		for _, span := range o.Spans {
			if !strings.HasPrefix(span.ID, "term-violation:") {
				continue
			}
			ann, ok := span.Value.(*model.TermAnnotation)
			if !ok || ann == nil {
				continue
			}
			expected := make([]string, 0, len(ann.TargetTerms))
			for _, ref := range ann.TargetTerms {
				expected = append(expected, ref.Text)
			}
			out = append(out, TermViolation{
				SourceTerm: ann.SourceTerm,
				ConceptID:  ann.ConceptID,
				Expected:   expected,
			})
		}
	}
	return out
}

// lookupScope builds the validity scope for a tool from an optional RFC3339
// AsOf instant and tag constraints. With neither set it returns nil — no
// validity filtering, the pre-scope behavior.
func lookupScope(asOf string, tags map[string]string) (*graph.Scope, error) {
	if asOf == "" && len(tags) == 0 {
		return nil, nil
	}
	at := time.Now()
	if asOf != "" {
		parsed, err := time.Parse(time.RFC3339, asOf)
		if err != nil {
			return nil, fmt.Errorf("invalid AsOf %q: %w", asOf, err)
		}
		at = parsed
	}
	return &graph.Scope{At: at, Tags: tags}, nil
}

// replaceableStatus reports whether a matched source term should redirect its
// translation guidance through a USE_INSTEAD or REPLACED_BY relation: forbidden
// and deprecated terms point away from themselves.
func replaceableStatus(s model.TermStatus) bool {
	return s == model.TermForbidden || s == model.TermDeprecated
}

// resolveReplacement follows the concept's outgoing USE_INSTEAD (guidance,
// preferred) or REPLACED_BY (succession) relation and returns the target
// concept. ok is false when the concept has no such relation in scope or the
// target concept no longer exists. RelationsOf returns relations in ID order,
// so ties resolve deterministically.
func resolveReplacement(ctx context.Context, tb Terminology, conceptID string, scope *graph.Scope) (termtypes.Concept, bool, error) {
	rels, err := tb.RelationsOf(ctx, conceptID, scope)
	if err != nil {
		return termtypes.Concept{}, false, err
	}
	var useInstead, replacedBy string
	for _, rel := range rels {
		if rel.SourceID != conceptID {
			continue
		}
		switch rel.RelationType {
		case graph.LabelUseInstead:
			if useInstead == "" {
				useInstead = rel.TargetID
			}
		case graph.LabelReplacedBy:
			if replacedBy == "" {
				replacedBy = rel.TargetID
			}
		}
	}
	targetID := useInstead
	if targetID == "" {
		targetID = replacedBy
	}
	if targetID == "" {
		return termtypes.Concept{}, false, nil
	}
	concept, ok, err := tb.GetConcept(ctx, targetID)
	if err != nil || !ok {
		return termtypes.Concept{}, false, err
	}
	return concept, true, nil
}

// termRefs are a concept's terms in target, of any status, as annotation refs.
// When none of them is usable, those that apply from the language beneath target
// follow (Renderings).
func termRefs(c termtypes.Concept, source, target model.LocaleID) []model.TermRef {
	var refs []model.TermRef
	for _, term := range c.TargetTerms(target) {
		refs = append(refs, termRef(term))
	}
	if len(c.UsableTerms(target)) == 0 {
		for _, term := range Renderings(c, source, target) {
			refs = append(refs, termRef(term))
		}
	}
	return refs
}

func termRef(t termtypes.Term) model.TermRef {
	return model.TermRef{Text: t.Text, Locale: t.Locale, Status: t.Status}
}

// ContainsText reports whether text contains substr, honoring caseSensitive,
// with any white space between two words (check.FindContained). This is the default
// term-enforcement comparison shared by the terms tool and platform callers.
func ContainsText(text, substr string, caseSensitive bool) bool {
	return len(check.FindContained(text, substr, caseSensitive)) > 0
}

func isAcceptableStatus(status model.TermStatus, accepted []model.TermStatus) bool {
	if len(accepted) == 0 {
		return true
	}
	return slices.Contains(accepted, status)
}
