package termcandidate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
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
// the term to avoid forbidden and the replacement preferred (PromoteAvoiding).
//
// A rule whose term to avoid a concept of the project already carries, in the
// source language, is not filed again, and neither is one in rejected (lower
// case). Filing is idempotent: the candidate's id is derived from the
// project, the profile and the term to avoid (RuleID), so of two filings that
// race, the store keeps the first and the second changes nothing.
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
		ID:         RuleID(projectID, profileID, avoid),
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
		if errors.Is(err, sqlterms.ErrConceptExists) {
			res.Existing = true
			return res, nil
		}
		return res, fmt.Errorf("file the rule %q: %w", avoid, err)
	}
	res.Filed = cp.ID
	return res, nil
}

// RuleID is the id of the candidate FileRule files for a term to avoid in a
// project under a voice profile: the same for every filing of the rule, so
// the store holds one candidate however many filings race.
func RuleID(projectID, profileID, avoid string) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(projectID, profileID, strings.ToLower(strings.TrimSpace(avoid)))))
	return "voice-rule-" + hex.EncodeToString(sum[:16])
}

// ClaimedRule is the word rule a concept's properties claim it proposes: the
// term to avoid, its replacement (the other source-language term), the
// corrections behind it and the voice profile. ok is false when the concept
// names the corrections loop as proposer without a term to avoid among its
// source-language terms, or names another proposer.
//
// A client can write a concept's properties, so the claim proves nothing on
// its own. The caller believes it only for a concept the log shows the
// server alone wrote (admission.ScanWork), under a profile of the workspace.
func ClaimedRule(cp termtypes.Concept, source model.LocaleID) (rule coreprofile.SuggestedRule, profileID string, ok bool) {
	avoid := strings.TrimSpace(cp.Properties[PropAvoid])
	if avoid == "" || cp.Properties[PropProposedBy] != CorrectionsIdentity {
		return rule, "", false
	}
	found := false
	for _, t := range cp.Terms {
		if !sameLanguage(t.Locale, source) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(t.Text), avoid) {
			found = true
		} else if rule.Replacement == "" {
			rule.Replacement = t.Text
		}
	}
	if !found || rule.Replacement == "" {
		return rule, "", false
	}
	rule.Term = avoid
	rule.Dimension = coreprofile.Dimension(cp.Properties[PropRuleDimension])
	rule.CorrectionCount, _ = strconv.Atoi(cp.Properties[PropCorrections])
	return rule, cp.Properties[PropRuleProfile], true
}
