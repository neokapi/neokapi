package terms

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// ImportResult is what an import did. An import adds to the store and removes nothing: a
// term that is no longer in a file stays in the store until somebody retires it.
type ImportResult struct {
	// Concepts counts the concepts the file names.
	Concepts int
	// Added, Changed and Left count the terms the file names: the ones the store didn't
	// have, the ones the import changed, and the ones the store had like that already.
	Added, Changed, Left int
	// StoredAs is the id a concept of the file is stored under, by the id it has in the
	// file, where another concept has that one.
	StoredAs map[string]string
}

// ImportConcepts writes concepts that name their ids to tb, the way the import of a file
// does (ImportResult).
func ImportConcepts(ctx context.Context, tb Terminology, concepts []termtypes.Concept) (ImportResult, error) {
	rows := make([]ImportRow, len(concepts))
	for i, c := range concepts {
		rows[i] = rowOf(i+1, c)
	}
	return writeRows(ctx, tb, rows)
}

// ImportProjectConcepts writes the concepts of a project's own terms file to tb. It adds
// to the store as ImportConcepts does. The file also sets the wording to use: where it has
// a preferred term in a language, another term that the concept preferred there becomes
// admitted.
func ImportProjectConcepts(ctx context.Context, tb Terminology, concepts []termtypes.Concept) (ImportResult, error) {
	rows := make([]ImportRow, len(concepts))
	for i, c := range concepts {
		rows[i] = rowOf(i+1, c)
		rows[i].prefers = true
	}
	return writeRows(ctx, tb, rows)
}

// writeRows adds the concepts of a file to those tb holds.
//
// A row that names no id belongs to the concept with its source term. One that names an
// id belongs to the concept with that id, if the two share a term. A row that belongs to
// no concept is stored as one of its own, under a free id.
//
// A term is known by its text and language. The row changes one the concept has where it
// says something else about it, and adds the others.
func writeRows(ctx context.Context, tb Terminology, rows []ImportRow) (ImportResult, error) {
	advisory := false
	if w, ok := tb.(advisoryWriter); ok {
		// The marking is the file's, so it is set on the rows. Set on a stored concept,
		// it would also be on the rules somebody else gave it.
		tb, advisory = w.Terminology, true
	}
	held, err := tb.Concepts(ctx)
	if err != nil {
		return ImportResult{}, fmt.Errorf("read the terms: %w", err)
	}
	im := newImporter(held)
	for _, row := range rows {
		row.Concept = NormalizedConcept(row.Concept)
		row.Concept.Advisory = row.Concept.Advisory || advisory
		im.add(row)
	}
	for _, id := range im.written {
		if err := tb.AddConcept(ctx, *im.concepts[id]); err != nil {
			return ImportResult{}, fmt.Errorf("add concept %s: %w", id, err)
		}
	}
	return im.result, nil
}

// importer joins the rows of a file with the concepts of a store.
type importer struct {
	concepts map[string]*termtypes.Concept
	// holding lists the ids of the concepts that have a term.
	holding map[termtypes.TermKey][]string
	// written lists the ids of the new and the changed concepts, in the order of the file.
	written []string
	// named has the ids of the concepts the file names.
	named  map[string]bool
	result ImportResult
}

func newImporter(held []termtypes.Concept) *importer {
	im := &importer{
		concepts: make(map[string]*termtypes.Concept, len(held)),
		holding:  map[termtypes.TermKey][]string{},
		named:    map[string]bool{},
		result:   ImportResult{StoredAs: map[string]string{}},
	}
	for _, c := range held {
		im.hold(NormalizedConcept(c))
	}
	return im
}

func (im *importer) hold(c termtypes.Concept) {
	im.concepts[c.ID] = &c
	for _, t := range c.Terms {
		im.has(c.ID, t)
	}
}

func (im *importer) has(id string, t termtypes.Term) {
	if key := termtypes.TermIdentity(t); !slices.Contains(im.holding[key], id) {
		im.holding[key] = append(im.holding[key], id)
	}
}

func (im *importer) add(row ImportRow) {
	id := im.place(row)
	if !im.named[id] {
		im.named[id] = true
		im.result.Concepts++
	}
	if row.IDGiven && id != row.Concept.ID {
		im.result.StoredAs[row.Concept.ID] = id
	}
	c, ok := im.concepts[id]
	if !ok {
		row.Concept.ID = id
		im.hold(row.Concept)
		im.result.Added += len(row.Concept.Terms)
		im.written = append(im.written, id)
		return
	}

	concept := im.join(c, row.Concept)
	added, changed, left := 0, 0, 0
	for i, t := range row.Concept.Terms {
		at := TermIndex(c, t.Text, t.Locale)
		if at < 0 {
			c.Terms = append(slices.Clip(c.Terms), t)
			im.has(id, t)
			added++
			continue
		}
		was, now := c.Terms[at], joinTerm(c.Terms[at], t, row.assumes(i))
		if reflect.DeepEqual(was, now) {
			left++
			continue
		}
		c.Terms = slices.Clone(c.Terms)
		c.Terms[at] = now
		changed++
	}
	if row.prefers {
		changed += admitOthers(c, row.Concept)
	}
	if concept && added+changed == 0 && left > 0 {
		// What the file says about the concept is about the terms it names.
		changed, left = left, 0
	}
	im.result.Added, im.result.Changed, im.result.Left = im.result.Added+added, im.result.Changed+changed, im.result.Left+left
	if added+changed == 0 {
		return
	}
	if !slices.Contains(im.written, id) {
		im.written = append(im.written, id)
		c.UpdatedAt = time.Time{} // the store sets it
	}
}

// admitOthers makes the preferred terms of c admitted that file does not have, in each
// language that file has a preferred term in, and returns how many they are.
func admitOthers(c *termtypes.Concept, file termtypes.Concept) int {
	var at []int
	for i, t := range c.Terms {
		replaced := slices.ContainsFunc(file.Terms, func(f termtypes.Term) bool {
			return f.Status == model.TermPreferred && f.Locale == t.Locale
		})
		if replaced && t.Status == model.TermPreferred && TermIndex(&file, t.Text, t.Locale) < 0 {
			at = append(at, i)
		}
	}
	if len(at) > 0 {
		c.Terms = slices.Clone(c.Terms)
	}
	for _, i := range at {
		c.Terms[i].Status = model.TermAdmitted
	}
	return len(at)
}

// place is the id of the concept a row belongs to, or a free one.
func (im *importer) place(row ImportRow) string {
	id := row.Concept.ID
	if im.belongs(row, id) {
		return id
	}
	if !row.IDGiven {
		// One other concept can have the source term, for example as the word to write
		// instead of a forbidden one. With several, none of them is named.
		var of []string
		for _, other := range im.holding[sourceOf(row)] {
			if im.belongs(row, other) {
				of = append(of, other)
			}
		}
		if len(of) == 1 {
			return of[0]
		}
	}
	if im.concepts[id] == nil {
		return id
	}
	if row.IDGiven {
		id = ImportID(row.SourceTerm, row.SourceLocale)
	}
	for free, n := id, 2; ; n++ {
		if im.concepts[free] == nil || im.belongs(row, free) {
			return free
		}
		free = id + "-" + strconv.Itoa(n)
	}
}

func sourceOf(row ImportRow) termtypes.TermKey {
	return termtypes.TermIdentity(NormalizedConcept(termtypes.Concept{Terms: []termtypes.Term{{
		Text: row.SourceTerm, Locale: row.SourceLocale,
	}}}).Terms[0])
}

// belongs reports whether a row is about the concept with an id. The two have to hold in
// the same places. A concept also has one marking and one text scope for all its rules
// (sameRuleFlags), so a row that adds a rule with other ones is a concept of its own.
func (im *importer) belongs(row ImportRow, id string) bool {
	c := im.concepts[id]
	if c == nil {
		return false
	}
	shared := slices.Contains(im.holding[sourceOf(row)], id)
	if row.IDGiven {
		shared = slices.ContainsFunc(row.Concept.Terms, func(t termtypes.Term) bool { return TermIndex(c, t.Text, t.Locale) >= 0 })
	}
	for _, scope := range []string{termtypes.PropProfile, termtypes.PropCoordinates} {
		shared = shared && c.Properties[scope] == row.Concept.Properties[scope]
	}
	if !shared || c.Advisory == row.Concept.Advisory && c.TextScope() == row.Concept.TextScope() {
		return shared
	}
	says := row.Concept
	says.Terms = nil
	for i, t := range row.Concept.Terms {
		// A status the file doesn't give adds no rule to a term that is there.
		if !row.assumes(i) || TermIndex(c, t.Text, t.Locale) < 0 {
			says.Terms = append(says.Terms, t)
		}
	}
	if !hasRuleBeside(says, *c) {
		return true
	}
	return !hasRuleBeside(*c, row.Concept) && (row.Concept.Advisory || !c.Advisory) && (row.Concept.TextScope() != "" || c.TextScope() == "")
}

// hasRuleBeside reports whether c has a rule that other doesn't have.
func hasRuleBeside(c, other termtypes.Concept) bool {
	rule := func(t termtypes.Term) bool { return t.Status.Discouraged() || t.CompetitorTerm }
	return slices.ContainsFunc(c.Terms, func(t termtypes.Term) bool {
		at := TermIndex(&other, t.Text, t.Locale)
		return rule(t) && (at < 0 || !rule(other.Terms[at]))
	})
}

// join gives c what row says about the concept itself, and reports whether that changed
// it. What the row leaves out stays. The marking and the text scope are the ones of every
// rule c has, so they stay too where the row doesn't name all of those.
func (im *importer) join(c *termtypes.Concept, row termtypes.Concept) bool {
	was := *c
	c.Domain, c.Definition, c.Source = cmp.Or(row.Domain, c.Domain), cmp.Or(row.Definition, c.Definition), cmp.Or(row.Source, c.Source)
	c.DoNotTranslate = c.DoNotTranslate || row.DoNotTranslate
	c.Properties = maps.Clone(c.Properties)
	for name, value := range row.Properties {
		if name == termtypes.PropTextScope {
			continue
		}
		if c.Properties == nil {
			c.Properties = map[string]string{}
		}
		c.Properties[name] = value
	}
	if !hasRuleBeside(was, row) {
		c.Advisory = c.Advisory || row.Advisory
		if scope := row.TextScope(); scope != "" {
			c.SetTextScope(scope)
		}
	}
	return !SameConcept(was, *c)
}

// joinTerm is a stored term with what a file says about it. assumed says that the file
// doesn't give its status.
func joinTerm(was, t termtypes.Term, assumed bool) termtypes.Term {
	now := was
	now.Text = t.Text
	if !assumed {
		now.Status = cmp.Or(t.Status, was.Status)
	}
	now.PartOfSpeech, now.Gender, now.Note = cmp.Or(t.PartOfSpeech, was.PartOfSpeech), cmp.Or(t.Gender, was.Gender), cmp.Or(t.Note, was.Note)
	now.CompetitorTerm = was.CompetitorTerm || t.CompetitorTerm
	now.Validity = cmp.Or(t.Validity, was.Validity)
	if len(t.Forms) > 0 {
		now.Forms = NormalizeForms(now.Text, slices.Concat(was.Forms, t.Forms))
	}
	now.Exact = was.Exact || t.Exact
	return now
}
