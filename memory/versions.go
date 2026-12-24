package memory

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// Version history groups content-memory entries by Entry.Unit. Rewriting a
// block's source creates a new entry while retaining the approved earlier entry.
// Versions are ordered by write time and may be restricted to one context point.
//
// History uses an exact block identity. Unlike fuzzy lookup, it returns prior
// versions without ranking them as candidates for reuse.

// VersionQuery selects a block's prior answers.
type VersionQuery struct {
	// Unit identifies the block whose history to return. Required: entries with
	// an empty unit cannot be associated with a specific block.
	Unit string
	// Point restricts history to versions approved at one context point. Empty
	// includes all points, including those the block occupied before a move.
	Point string
	// Project restricts history to the answers one project approved, and to
	// those that name no project. Two projects that hold the same file give its
	// blocks the same key, so a memory several projects share holds both their
	// histories under one unit. Empty includes every project's.
	Project string
	// Locale restricts history to the answers in one language. An entry holds
	// one language or several, and the newest entry of a unit may hold none in
	// the language a caller asks about. Empty includes every language.
	Locale model.LocaleID
	// Limit caps how many are returned, newest first. Zero means DefaultVersionLimit.
	Limit int
}

// DefaultVersionLimit caps the history returned when a query has no limit.
const DefaultVersionLimit = 10

// Version is one prior answer, with what governed it when it was approved.
type Version struct {
	Entry Entry
	// ContextFingerprint identifies the governing context the version was
	// approved under, in the language and by the project the query names. Empty
	// means nothing recorded one.
	// Callers can compare it with the current context before using the version as
	// reference material.
	ContextFingerprint string
}

// GovernedBy reports whether this answer was approved under the given context
// fingerprint. An empty fingerprint on either side is not a match: an ungoverned
// answer cannot be asserted to satisfy governance, and a caller that has no
// fingerprint of its own has nothing to compare against.
func (v Version) GovernedBy(fingerprint string) bool {
	return fingerprint != "" && v.ContextFingerprint == fingerprint
}

// VersionReader is an optional capability for retrieving a block's history.
// Callers use a type assertion because some content-memory backends have no
// persistent history.
type VersionReader interface {
	// Versions returns a block's prior answers, newest first, excluding any
	// entry whose ID matches excludeID (the answer currently in force, which
	// the caller already has).
	Versions(ctx context.Context, q VersionQuery, excludeID string) ([]Version, error)
}

// VersionsFrom filters loaded entries and returns the most recent versions.
// Backends can select entries in their own storage layer, then use this function
// for consistent filtering, ordering and limits.
func VersionsFrom(entries []Entry, q VersionQuery, excludeID string) []Version {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultVersionLimit
	}

	out := make([]Version, 0, len(entries))
	for i := range entries {
		e := entries[i]
		// An entry that names another text is an answer for this one when the
		// review history says so, which it does for a project.
		if e.ID == excludeID || (e.Unit != q.Unit && q.Project == "") {
			continue
		}
		v, ok := versionIn(e, q)
		if ok && (q.Point == "" || v.Entry.Point == q.Point) {
			out = append(out, v)
		}
	}

	// Newest first, and ties broken by ID so a chain written inside one second
	// does not reorder between calls. Two answers sharing a timestamp is the
	// ordinary case for a bulk absorb, not an edge one.
	sort.SliceStable(out, func(a, b int) bool {
		ta, tb := out[a].Entry.UpdatedAt, out[b].Entry.UpdatedAt
		if ta.Equal(tb) {
			return out[a].Entry.ID > out[b].Entry.ID
		}
		return ta.After(tb)
	})

	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ReadsHistory reports whether the answer to q depends on the review history of
// entries (decidedByHistory). A backend attaches the history before
// VersionsFrom then, and saves the read otherwise.
func (q VersionQuery) ReadsHistory(entries []Entry) bool {
	return slices.ContainsFunc(entries, q.decidedByHistory)
}

// decidedByHistory reports whether the review history says what e answers q
// with: q asks for one project's versions in a memory that several share, and e
// names a project or another text.
func (q VersionQuery) decidedByHistory(e Entry) bool {
	return q.Project != "" && (e.ProjectID != "" || e.Unit != q.Unit)
}

// versionIn is what an entry answers q with, and false when it answers nothing.
// An entry of q's unit that names no project is an answer as it stands. Any
// other is an answer in what q's project approved for the unit (approvedIn).
func versionIn(e Entry, q VersionQuery) (Version, bool) {
	v := Version{Entry: e}
	if q.decidedByHistory(e) {
		v = approvedIn(&e, q)
	} else {
		v.ContextFingerprint = e.fingerprintFor(q.Locale, "", q.Unit)
	}
	if len(v.Entry.Variants) == 0 || (q.Locale != "" && model.RunsDisplayText(v.Entry.Variant(q.Locale)) == "") {
		return Version{}, false
	}
	return v, true
}

// approvedIn is the part of an entry that q's project approved for q's unit.
// An entry names the project and the text whose approval made it, and another
// approval of the same pair, of another project or on another text, shares the
// entry. The review history says which verdict was a project's last one on a
// text in each language: an approval is its version, and dates it when it is
// later than the entry; a rejection is not, also while another approval keeps
// the entry. Where the history holds no verdict of the project on the text, the
// text the entry names was approved before the history was kept, and any other
// never was. A verdict that arrived with an import does not count, because
// nothing vouches for the project it names.
//
// The fingerprint and the point are those of the text's own approval. What was
// written on the entry about others, the origins, verdicts and notes, is left
// out.
func approvedIn(e *Entry, q VersionQuery) Version {
	own := e.ProjectID == q.Project && e.Unit == q.Unit
	v := Version{Entry: *e}
	if !own {
		v.Entry = Entry{ID: e.ID, ProjectID: q.Project, Unit: q.Unit, HintSrcLang: e.HintSrcLang}
	}
	v.Entry.Variants, v.Entry.Origins, v.Entry.Decisions = map[model.LocaleID][]model.Run{}, nil, nil
	for _, o := range e.Origins {
		if e.writtenBy(o, q.Project) && e.about(o, q.Unit) {
			v.Entry.Origins = append(v.Entry.Origins, o)
		}
	}
	for _, d := range e.Decisions {
		if d.ProjectID == q.Project && d.Unit == q.Unit {
			v.Entry.Decisions = append(v.Entry.Decisions, d)
		}
	}
	source := model.NormalizeLocale(e.HintSrcLang)
	last := e.lastVerdicts(q.Project, q.Unit)
	for locale, runs := range e.Variants {
		d, decided := last[model.NormalizeLocale(locale)]
		switch {
		case model.NormalizeLocale(locale) == source:
			continue
		case decided && d.Action != DecisionApproved, !decided && !own:
			continue
		}
		v.Entry.Variants[locale] = runs
		if decided && d.DecidedAt.After(v.Entry.UpdatedAt) {
			v.Entry.UpdatedAt = d.DecidedAt
			if !own {
				v.Entry.CreatedAt = d.DecidedAt
			}
		}
	}
	if len(v.Entry.Variants) == 0 {
		return v
	}
	if e.HintSrcLang != "" {
		v.Entry.Variants[e.HintSrcLang] = e.Variant(e.HintSrcLang)
	}
	v.ContextFingerprint = e.fingerprintFor(q.Locale, q.Project, q.Unit)
	if o, ok := e.originFor(q.Locale, q.Project, q.Unit, func(o Origin) bool { return o.Point != "" }); ok {
		v.Entry.Point = o.Point
	}
	return v
}

// lastVerdicts is the last verdict project gave on e for unit in each language,
// imported ones left out.
func (e *Entry) lastVerdicts(project, unit string) map[model.LocaleID]Decision {
	last := map[model.LocaleID]Decision{}
	for _, d := range e.Decisions { // oldest first
		if d.ProjectID == project && d.Unit == unit && !d.Imported {
			last[model.NormalizeLocale(d.Locale)] = d
		}
	}
	return last
}

// ApprovedElsewhere reports whether a project other than the one given still
// stands by the pair e holds in locale, on a text of its own with the key unit:
// the last verdict it gave there approved it. Where the history holds no verdict
// of the entry's own project, that project approved the text the entry names
// before the history was kept. It says nothing about any other text, nor does an
// entry that names none, so there the answer is no.
func (e *Entry) ApprovedElsewhere(project, unit string, locale model.LocaleID) bool {
	locale = model.NormalizeLocale(locale)
	if e.ProjectID != "" && e.ProjectID != project && e.Unit == unit && e.lastVerdicts(e.ProjectID, unit)[locale].Action == "" {
		return true
	}
	return slices.ContainsFunc(e.Decisions, func(d Decision) bool {
		return d.ProjectID != project && e.lastVerdicts(d.ProjectID, unit)[locale].Action == DecisionApproved
	})
}

// projectsBehind names the projects that may have written o on e: the one it
// names, or the one whose verdict in the review history it records. An origin
// written before either was kept can be from any project the entry and its
// history name, and those are returned together.
func (e *Entry) projectsBehind(o Origin) []string {
	if o.ProjectID != "" {
		return []string{o.ProjectID}
	}
	var out []string
	add := func(id string) {
		if id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	verdicts := e.verdictsBehind(o)
	for _, d := range verdicts {
		add(d.ProjectID)
	}
	if len(verdicts) > 0 {
		return out
	}
	add(e.ProjectID)
	for _, d := range e.Decisions {
		if !d.Imported {
			add(d.ProjectID)
		}
	}
	return out
}

// verdictsBehind are the verdicts in e's review history that o records: those
// of its person, at the time it refers to. Imported ones vouch for nothing and
// are left out.
func (e *Entry) verdictsBehind(o Origin) []Decision {
	at, err := time.Parse(time.RFC3339Nano, o.Reference)
	if err != nil {
		return nil
	}
	var out []Decision
	for _, d := range e.Decisions {
		if !d.Imported && d.DecidedBy == o.AddedBy && d.DecidedAt.Equal(DecisionTime(at)) {
			out = append(out, d)
		}
	}
	return out
}

// writtenBy reports whether o is project's. One that may be from another
// project says nothing about this one.
func (e *Entry) writtenBy(o Origin, project string) bool {
	by := e.projectsBehind(o)
	return len(by) == 1 && by[0] == project
}

// about reports whether o is about unit. One that names no unit is about the one
// of the verdict it records, and where the history does not say, about whichever
// is asked for.
func (e *Entry) about(o Origin, unit string) bool {
	if unit == "" || o.Unit != "" {
		return unit == "" || o.Unit == unit
	}
	return !slices.ContainsFunc(e.verdictsBehind(o), func(d Decision) bool { return d.Unit != unit })
}

// FingerprintIn returns the governing context the text e holds in locale was
// approved under, for the unit e names: that of the newest origin that stands
// for both and recorded one, or empty when none did. Decision re-seeding uses it
// to identify the entry's governing context.
func (e *Entry) FingerprintIn(locale model.LocaleID) string {
	return e.fingerprintFor(locale, "", e.Unit)
}

func (e *Entry) fingerprintFor(locale model.LocaleID, project, unit string) string {
	o, _ := e.originFor(locale, project, unit, func(o Origin) bool { return o.ContextFingerprint != "" })
	return o.ContextFingerprint
}

// originFor returns the newest origin of e that records what the caller looks
// for and stands for the language, the project and the unit, where they are
// given.
func (e *Entry) originFor(locale model.LocaleID, project, unit string, records func(Origin) bool) (Origin, bool) {
	var best Origin
	found := false
	for _, o := range e.Origins {
		if !records(o) || (locale != "" && !e.standsFor(o, locale)) {
			continue
		}
		if (project != "" && !e.writtenBy(o, project)) || !e.about(o, unit) {
			continue
		}
		if !found || !o.AddedAt.Before(best.AddedAt) {
			best, found = o, true
		}
	}
	return best, found
}

// standsFor reports whether o says something about the text e holds in locale.
// An origin written before origins named their language is about the one of the
// verdict it records. Where the history does not say, it speaks for a language
// only when e holds no other: on an entry of several it counts for none.
func (e *Entry) standsFor(o Origin, locale model.LocaleID) bool {
	locale = model.NormalizeLocale(locale)
	if o.Locale != "" {
		return model.NormalizeLocale(o.Locale) == locale
	}
	if verdicts := e.verdictsBehind(o); len(verdicts) > 0 {
		return !slices.ContainsFunc(verdicts, func(d Decision) bool { return model.NormalizeLocale(d.Locale) != locale })
	}
	source := model.NormalizeLocale(e.HintSrcLang)
	for l := range e.Variants {
		if l = model.NormalizeLocale(l); l != source && l != locale {
			return false
		}
	}
	return true
}

// Versions returns a block's prior answers from the in-memory corpus.
func (tm *InMemoryStore) Versions(ctx context.Context, q VersionQuery, excludeID string) ([]Version, error) {
	if q.Unit == "" {
		return nil, ErrVersionQueryNeedsUnit
	}
	entries, err := tm.Entries(ctx)
	if err != nil {
		return nil, err
	}
	return VersionsFrom(entries, q, excludeID), nil
}

// ErrVersionQueryNeedsUnit reports a history query without a block identity.
// Entries with no block key cannot establish that they belong to the same block.
var ErrVersionQueryNeedsUnit = errors.New("memory: version query needs a block key")

// Versions returns a block's history from the SQLite corpus. It selects the
// entries that name the unit and, for a project, those it decided on for the
// unit, and loads their variants, entities and origins through the shared entry
// loader.
func (tm *SQLiteStore) Versions(ctx context.Context, q VersionQuery, excludeID string) ([]Version, error) {
	if q.Unit == "" {
		return nil, ErrVersionQueryNeedsUnit
	}

	// The point is VersionsFrom's to compare: on an entry that projects share it
	// is the one of the project asked for.
	rows, err := tm.db.QueryContext(ctx, `SELECT id FROM tm_entries WHERE unit = ?
		UNION SELECT entry_id FROM memory_entry_decisions WHERE ? <> '' AND project_id = ? AND unit = ?`,
		q.Unit, q.Project, q.Project, q.Unit)
	if err != nil {
		return nil, fmt.Errorf("select versions: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan version id: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate versions: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}

	entries, err := tm.loadEntriesByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	if q.ReadsHistory(entries) {
		if err := tm.attachDecisions(ctx, entries); err != nil {
			return nil, err
		}
	}
	return VersionsFrom(entries, q, excludeID), nil
}
