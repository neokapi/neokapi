package termcandidate

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// CorrectionsIdentity is the identity a word rule that repeated corrections
// propose is filed under (platstore.CorrectionsIdentity).
const CorrectionsIdentity = platstore.CorrectionsIdentity

// PropAvoid names the term a word-rule candidate avoids: the term a keep makes
// forbidden (platstore.AvoidTermProperty).
const PropAvoid = platstore.AvoidTermProperty

// PropRuleProfile names the voice profile whose corrections proposed a
// word-rule candidate, where the decision on it is recorded.
const PropRuleProfile = "rule_profile"

// PropRuleDimension is the voice dimension of the corrections behind a
// word-rule candidate.
const PropRuleDimension = "rule_dimension"

// PropCorrections is the number of corrections behind a word-rule candidate
// when it was filed (terms.PropPromotedFrom), which the kept rule keeps.
const PropCorrections = terms.PropPromotedFrom

// RuleResult says what FileRule did.
type RuleResult struct {
	// Filed is the id of the concept filed, or "".
	Filed string
	// Existing reports a term to avoid that a concept of the project already
	// carries: the rule, or its candidate, is there already.
	Existing bool
	// Rejected reports a term to avoid a person has said is not a rule.
	Rejected bool
}

// FileRule files a word rule that repeated corrections suggest as a candidate
// of the project: one concept holding the term to avoid and its replacement,
// both proposed, with the corrections loop named as proposer and the members
// whose corrections produced it named as having requested it
// (PropRequestedBy). Nothing is in force until a person keeps it, which makes
// the term to avoid forbidden and the replacement preferred (Promote).
//
// A rule whose term to avoid a concept of the project already carries, in the
// source language, is not filed again, and neither is one in rejected (lower
// case).
func FileRule(ctx context.Context, tb terms.Terminology, projectID string, source model.LocaleID, profileID string, rule coreprofile.SuggestedRule, correctedBy []string, rejected map[string]bool, now time.Time) (RuleResult, error) {
	var res RuleResult
	avoid, use := strings.TrimSpace(rule.Term), strings.TrimSpace(rule.Replacement)
	if avoid == "" || use == "" || strings.EqualFold(avoid, use) {
		return res, nil
	}
	if rejected[strings.ToLower(avoid)] {
		res.Rejected = true
		return res, nil
	}
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return res, fmt.Errorf("read the terms store: %w", err)
	}
	for _, cp := range concepts {
		if !termscope.AppliesIn(cp, projectID) {
			continue
		}
		for _, t := range cp.Terms {
			if sameLanguage(t.Locale, source) && strings.EqualFold(strings.TrimSpace(t.Text), avoid) {
				res.Existing = true
				return res, nil
			}
		}
	}
	cp := termtypes.Concept{
		ID:         id.New(),
		ProjectID:  projectID,
		Definition: fmt.Sprintf("Use %q instead of %q.", use, avoid),
		Terms: []termtypes.Term{
			{Text: avoid, Locale: source, Status: model.TermProposed},
			{Text: use, Locale: source, Status: model.TermProposed},
		},
		Properties: map[string]string{
			PropProposedBy:  CorrectionsIdentity,
			PropProject:     projectID,
			PropAvoid:       avoid,
			PropRuleProfile: profileID,
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if rule.CorrectionCount > 0 {
		cp.Properties[PropCorrections] = strconv.Itoa(rule.CorrectionCount)
	}
	if rule.Dimension != "" {
		cp.Properties[PropRuleDimension] = string(rule.Dimension)
	}
	requested(&cp, correctedBy)
	if err := tb.AddConcept(ctx, cp); err != nil {
		return res, fmt.Errorf("file the rule %q: %w", avoid, err)
	}
	res.Filed = cp.ID
	return res, nil
}

// IsRule reports whether a candidate is a word rule (FileRule).
func IsRule(cp termtypes.Concept) bool {
	return cp.Properties[PropAvoid] != ""
}

// RuleOf is the word rule a candidate filed by FileRule proposes: the term
// to avoid, its replacement (the other source-language term), and the
// corrections behind it. ok is false for any other concept.
func RuleOf(cp termtypes.Concept, source model.LocaleID) (rule coreprofile.SuggestedRule, profileID string, ok bool) {
	avoid := strings.TrimSpace(cp.Properties[PropAvoid])
	if avoid == "" {
		return rule, "", false
	}
	rule.Term = avoid
	for _, t := range cp.Terms {
		if sameLanguage(t.Locale, source) && !strings.EqualFold(strings.TrimSpace(t.Text), avoid) {
			rule.Replacement = t.Text
			break
		}
	}
	rule.Dimension = coreprofile.Dimension(cp.Properties[PropRuleDimension])
	rule.CorrectionCount, _ = strconv.Atoi(cp.Properties[PropCorrections])
	return rule, cp.Properties[PropRuleProfile], true
}
