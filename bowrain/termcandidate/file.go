package termcandidate

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"
)

// ScanIdentity is the identity the context scan files its candidates under.
// It carries the tool prefix, so the person who keeps a candidate reviews a
// tool's work, and a reserved tool name, so no token can carry it.
const ScanIdentity = platstore.ScanIdentity

// Candidate is one term to file, with its reach and the coordinates it is
// scoped to.
type Candidate struct {
	Term        string
	Definition  string
	Domain      string
	Reach       Reach
	Coordinates map[string]string
}

// FileResult says what filing did with each candidate.
type FileResult struct {
	// Filed are the ids of the concepts filed.
	Filed []string
	// Refreshed are the ids of earlier candidates whose reach was updated.
	Refreshed []string
	// Existing are the terms a concept already carries.
	Existing []string
	// Rejected are the terms a person has said are not terms.
	Rejected []string
}

// Scan is what File knows about the scan it files for.
type Scan struct {
	// RequestedBy are the members whose requests started the scan, from the
	// authenticated principal of each request. Empty for a scan the server
	// started on its own. File records them on each concept it writes
	// (PropRequestedBy), and the context deck counts them as directing it.
	RequestedBy []string
	// Wrote reports whether the scan alone wrote a stored concept
	// (admission.ScanWrote). File refreshes only such a concept. A nil Wrote
	// refreshes none.
	Wrote func(ctx context.Context, conceptID string) (bool, error)
}

// File stores each candidate as a proposed concept of the project: one
// source-language term with status proposed, the definition the model gave,
// the reach and the scope. A candidate a concept of the project already
// carries (case-insensitively, in the source language) is not filed again;
// when that concept is a candidate the scan alone wrote (Scan.Wrote) and
// nobody has kept, its reach and scope are brought up to date. A candidate in rejected (lower
// case) is skipped, and so is a repeat of an earlier candidate.
func File(ctx context.Context, tb terms.Terminology, projectID string, source model.LocaleID, cands []Candidate, rejected map[string]bool, by string, now time.Time, scan Scan) (FileResult, error) {
	var res FileResult
	concepts, err := tb.Concepts(ctx)
	if err != nil {
		return res, fmt.Errorf("read the terms store: %w", err)
	}
	byTerm := map[string]termtypes.Concept{}
	for _, cp := range concepts {
		if !termscope.AppliesIn(cp, projectID) {
			continue
		}
		for _, t := range cp.Terms {
			if sameLanguage(t.Locale, source) {
				byTerm[strings.ToLower(strings.TrimSpace(t.Text))] = cp
			}
		}
	}
	done := map[string]bool{}
	for _, cand := range cands {
		text := strings.TrimSpace(cand.Term)
		key := strings.ToLower(text)
		if key == "" || done[key] {
			continue
		}
		done[key] = true
		if rejected[key] {
			res.Rejected = append(res.Rejected, text)
			continue
		}
		if found, ok := byTerm[key]; ok {
			// A concept someone other than the scan wrote is never the
			// scan's to change, whatever properties it carries. Admission
			// refuses the write as well (admission.ScanWork).
			owned := false
			if scan.Wrote != nil {
				if owned, err = scan.Wrote(ctx, found.ID); err != nil {
					return res, fmt.Errorf("refresh candidate %q: read who wrote it: %w", text, err)
				}
			}
			if !owned {
				res.Existing = append(res.Existing, text)
				continue
			}
			w, isWriter := tb.(sqlterms.ConceptWriter)
			if !isWriter {
				return res, fmt.Errorf("refresh candidate %q: the terms store cannot write a concept at a revision", text)
			}
			// The refresh is derived from the candidate as it stands when
			// written: one a person kept or edited since the read is no longer
			// this scan's to change (sqlterms.Rederive).
			_, refreshed, err := sqlterms.Rederive(ctx, w, found.ID, "", func(cp termtypes.Concept, exists bool) (termtypes.Concept, bool, error) {
				// A candidate holding a term someone kept or added is no
				// longer only the scan's (platstore.IsScanFiling).
				if !exists || !IsCandidate(cp, source) || cp.Properties[PropProposedBy] != by || !platstore.AllProposed(cp) {
					return cp, false, nil
				}
				before := maps.Clone(cp.Properties)
				cp.Properties = maps.Clone(cp.Properties)
				scope(&cp, cand)
				requested(&cp, scan.RequestedBy)
				if maps.Equal(before, cp.Properties) {
					return cp, false, nil
				}
				cp.UpdatedAt = now
				return cp, true, nil
			})
			if err != nil {
				return res, fmt.Errorf("refresh candidate %q: %w", text, err)
			}
			if refreshed {
				res.Refreshed = append(res.Refreshed, found.ID)
			} else {
				res.Existing = append(res.Existing, text)
			}
			continue
		}
		cp := termtypes.Concept{
			ID:         id.New(),
			ProjectID:  projectID,
			Domain:     cand.Domain,
			Definition: cand.Definition,
			Terms:      []termtypes.Term{{Text: text, Locale: source, Status: model.TermProposed}},
			Properties: map[string]string{PropProposedBy: by, PropProject: projectID},
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		scope(&cp, cand)
		requested(&cp, scan.RequestedBy)
		if err := tb.AddConcept(ctx, cp); err != nil {
			return res, fmt.Errorf("file candidate %q: %w", text, err)
		}
		byTerm[key] = cp
		res.Filed = append(res.Filed, cp.ID)
	}
	return res, nil
}

// scope writes a candidate's coordinates and reach onto its concept.
func scope(cp *termtypes.Concept, cand Candidate) {
	cp.ScopeToPoint("", cand.Coordinates)
	cand.Reach.Apply(cp)
}

// requested adds the members who requested the scan to a concept's
// PropRequestedBy, keeping those an earlier scan recorded.
func requested(cp *termtypes.Concept, members []string) {
	set := RequestedBy(*cp)
	for _, m := range members {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(set, m) {
			set = append(set, m)
		}
	}
	if len(set) == 0 {
		return
	}
	slices.Sort(set)
	cp.Properties[PropRequestedBy] = strings.Join(set, ",")
}

// RequestedBy are the members a concept records as having requested the scan
// that filed it (PropRequestedBy). Only a concept the scan alone wrote
// carries a value worth believing (admission.ScanWork).
func RequestedBy(cp termtypes.Concept) []string {
	var out []string
	for m := range strings.SplitSeq(cp.Properties[PropRequestedBy], ",") {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, m)
		}
	}
	return out
}

// IsCandidate reports whether a concept is waiting to be kept: its term in
// the source language has status proposed.
func IsCandidate(cp termtypes.Concept, source model.LocaleID) bool {
	for _, t := range cp.Terms {
		if sameLanguage(t.Locale, source) {
			return t.Status == model.TermProposed
		}
	}
	return false
}

// Promote sets a candidate's proposed source-language terms to preferred,
// and reports whether it changed any.
func Promote(cp *termtypes.Concept, source model.LocaleID) bool {
	return PromoteAvoiding(cp, source, "")
}

// PromoteAvoiding is Promote for a word-rule candidate whose provenance the
// caller has verified: its term to avoid becomes forbidden, and the other
// proposed source-language terms become preferred. An empty avoid is
// Promote. The concept's own properties decide nothing here, because a
// client can write them.
func PromoteAvoiding(cp *termtypes.Concept, source model.LocaleID, avoid string) bool {
	changed := false
	avoid = strings.TrimSpace(avoid)
	cp.Terms = slices.Clone(cp.Terms)
	for i, t := range cp.Terms {
		if sameLanguage(t.Locale, source) && t.Status == model.TermProposed {
			cp.Terms[i].Status = model.TermPreferred
			if avoid != "" && strings.EqualFold(strings.TrimSpace(t.Text), avoid) {
				cp.Terms[i].Status = model.TermForbidden
			}
			changed = true
		}
	}
	return changed
}

// ChangesRule reports whether promoting a candidate would change a rule and not
// only add a term: its concept holds a governed term in the source language
// already, or is one to leave untranslated.
func ChangesRule(cp termtypes.Concept, source model.LocaleID) bool {
	return cp.DoNotTranslate || slices.ContainsFunc(cp.Terms, func(t termtypes.Term) bool {
		return sameLanguage(t.Locale, source) && terms.IsGovernedTerm(t)
	})
}

// SourceText is a concept's term in the source language, or "".
func SourceText(cp termtypes.Concept, source model.LocaleID) string {
	for _, t := range cp.Terms {
		if sameLanguage(t.Locale, source) {
			return t.Text
		}
	}
	return ""
}

// sameLanguage reports whether two locales name one language: en-GB is
// English.
func sameLanguage(a, b model.LocaleID) bool {
	la := terms.BaseLanguage(a)
	return la != "" && la == terms.BaseLanguage(b)
}

// ProjectPropRejected is the project property listing the terms a person
// has said are not terms, lower case, one per line.
//
// It sits on the project rather than in the terms store or the context
// ledger. A tombstone concept would be read by every surface that lists
// concepts, and a ledger note would be dealt as a card of its own. The
// project row is read by both the server, which records a rejection, and
// the worker, which files candidates, and the list is small: it grows by
// one line per rejected candidate.
const ProjectPropRejected = "term_candidates.rejected"

// Rejected reads the rejected terms from a project's properties.
func Rejected(props map[string]string) map[string]bool {
	out := map[string]bool{}
	for line := range strings.SplitSeq(props[ProjectPropRejected], "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out[line] = true
		}
	}
	return out
}

// AddRejected records term as rejected in a project's properties, and
// reports whether the list changed. props must be non-nil.
func AddRejected(props map[string]string, term string) bool {
	key := strings.ToLower(strings.TrimSpace(term))
	if key == "" {
		return false
	}
	set := Rejected(props)
	if set[key] {
		return false
	}
	set[key] = true
	lines := slices.Sorted(maps.Keys(set))
	props[ProjectPropRejected] = strings.Join(lines, "\n")
	return true
}

// RemoveRejected takes term off the rejected list in a project's
// properties, and reports whether the list changed.
func RemoveRejected(props map[string]string, term string) bool {
	key := strings.ToLower(strings.TrimSpace(term))
	set := Rejected(props)
	if !set[key] {
		return false
	}
	delete(set, key)
	lines := slices.Sorted(maps.Keys(set))
	if len(lines) == 0 {
		delete(props, ProjectPropRejected)
	} else {
		props[ProjectPropRejected] = strings.Join(lines, "\n")
	}
	return true
}
