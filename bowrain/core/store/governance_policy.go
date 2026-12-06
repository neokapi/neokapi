package store

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/project"
)

// GovernanceLoosens names what replacing a stream's governance document with
// another would loosen, as the recipe settings a push may loosen only for a
// pusher who may manage the project (DecideRecipeSettings).
//
// It compares the two at every point either document declares (the project
// default, every profile, every collection and every content item) and at
// every path the caller names, which a venue passes as the content paths its
// project holds. Each point is resolved as declared and at the instant now, so
// a window that has already closed cannot hide a change. At a point the
// replacement loosens when:
//
//   - a character or line limit in force, for the source or any language an
//     allowance names, is lifted or raised;
//   - the constraint's kind or modality changes;
//   - a voice binding in force is removed or bound to another voice;
//   - the terms store bound there changes;
//   - the governing profile's validity window narrows.
//
// Lowering a limit, or adding a limit or a voice where there was none,
// tightens. A nil held document (the first push) loosens nothing.
func GovernanceLoosens(held, next *project.KapiProject, paths []string, now time.Time) []string {
	if held == nil || next == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	points := append(governancePoints(held), governancePoints(next)...)
	for _, path := range paths {
		points = append(points, namedPoint{name: path, point: project.GovernancePoint{Path: path}})
	}
	visited := map[project.GovernancePoint]bool{}
	for _, pt := range points {
		for _, at := range []time.Time{{}, now} {
			point := pt.point
			point.At = at
			if visited[point] {
				continue
			}
			visited[point] = true
			compareAt(pt.name, point, held, next, add)
		}
	}
	return out
}

// compareAt reports what the replacement loosens at one point.
func compareAt(name string, point project.GovernancePoint, held, next *project.KapiProject, add func(string)) {
	before, err := held.ResolveGovernanceFor(point)
	if err != nil {
		// A point the held document does not declare (a profile only the
		// replacement names) held nothing to loosen.
		return
	}
	after, err := next.ResolveGovernanceFor(point)
	if err != nil {
		// A profile the replacement no longer declares: what it bound is
		// gone with it.
		after = &project.ResolvedGovernance{}
	}
	for _, lang := range limitLanguages(before.Constraints, after.Constraints) {
		b, a := before.Constraints.For(lang), after.Constraints.For(lang)
		what := "the source"
		if lang != "" {
			what = lang
		}
		if lifts(b.MaxChars, a.MaxChars) {
			add(fmt.Sprintf("%s: the character limit for %s goes from %d to %s", name, what, b.MaxChars, limitText(a.MaxChars)))
		}
		if lifts(b.MaxLines, a.MaxLines) {
			add(fmt.Sprintf("%s: the line limit for %s goes from %d to %s", name, what, b.MaxLines, limitText(a.MaxLines)))
		}
	}
	if b, a := before.Constraints, after.Constraints; b.Kind != a.Kind || b.Modality != a.Modality {
		add(name + ": the constraint's kind or modality changes")
	}
	if bv := voiceOf(before.Voice); bv != "" && bv != voiceOf(after.Voice) {
		av := voiceOf(after.Voice)
		if av == "" {
			av = "none"
		}
		add(fmt.Sprintf("%s: the voice goes from %s to %s", name, bv, av))
	}
	if before.TermStore != after.TermStore {
		add(fmt.Sprintf("%s: the terms store goes from %s to %s", name, storeText(before.TermStore), storeText(after.TermStore)))
	}
	if before.Profile != "" && before.Profile == after.Profile && narrows(before.Validity, after.Validity) {
		add(fmt.Sprintf("%s: profile %s's validity window narrows", name, before.Profile))
	}
}

// storeText names a terms-store binding, the project's own terms for none.
func storeText(name string) string {
	if name == "" {
		return "the project's own terms"
	}
	return name
}

// narrows reports a validity window the replacement makes shorter: a bound
// added, a start moved later or an end moved earlier.
func narrows(before, after *graph.Validity) bool {
	var bf, bt, af, at *time.Time
	if before != nil {
		bf, bt = before.ValidFrom, before.ValidTo
	}
	if after != nil {
		af, at = after.ValidFrom, after.ValidTo
	}
	switch {
	case af != nil && (bf == nil || af.After(*bf)):
		return true
	case at != nil && (bt == nil || at.Before(*bt)):
		return true
	}
	return false
}

type namedPoint struct {
	name  string
	point project.GovernancePoint
}

// governancePoints are the points a document declares, as declared: the
// project default, each profile, each collection and each content item.
func governancePoints(p *project.KapiProject) []namedPoint {
	out := []namedPoint{{name: "the project default"}}
	for _, name := range slices.Sorted(maps.Keys(p.Profiles)) {
		out = append(out, namedPoint{name: "profile " + name, point: project.GovernancePoint{Profile: name}})
	}
	for _, c := range p.Collections {
		label := project.CollectionLabel(c.Name)
		out = append(out, namedPoint{name: "collection " + label, point: project.GovernancePoint{Collection: c.Name}})
		for _, item := range c.Content {
			out = append(out, namedPoint{
				name:  "collection " + label + " item " + item.Path,
				point: project.GovernancePoint{Collection: c.Name, Path: project.JoinBase(c.Base, item.Path)},
			})
		}
	}
	return out
}

// limitLanguages are the languages whose limits a comparison checks: the
// source, and every language either side's allowance names.
func limitLanguages(a, b constraint.Constraint) []string {
	langs := map[string]bool{"": true}
	for l := range a.Allowance {
		langs[l] = true
	}
	for l := range b.Allowance {
		langs[l] = true
	}
	return slices.Sorted(maps.Keys(langs))
}

// lifts reports a limit in force that the replacement lifts or raises. Zero
// is no limit.
func lifts(before, after int) bool {
	return before > 0 && (after == 0 || after > before)
}

func limitText(n int) string {
	if n == 0 {
		return "none"
	}
	return strconv.Itoa(n)
}

// voiceOf names a voice binding: the profile, or `pack:<name>`.
func voiceOf(v *project.VoiceBinding) string {
	switch {
	case v == nil:
		return ""
	case v.Pack != "":
		return "pack:" + v.Pack
	}
	return v.Profile
}
