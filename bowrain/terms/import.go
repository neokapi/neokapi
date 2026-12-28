package terms

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	fw "github.com/neokapi/neokapi/terms"
)

// ImportFingerprintProperty is the property an import records on each
// concept it writes: a digest of the content it wrote (importFingerprint).
// The next import compares it with what the concept holds, and a concept
// whose content moved since was edited after the import.
const ImportFingerprintProperty = "import.fingerprint"

// ImportConflict is a row an import did not apply, and why.
type ImportConflict struct {
	Row       int    `json:"row"`
	Term      string `json:"term"`
	ConceptID string `json:"concept_id"`
	Reason    string `json:"reason"`
}

// ImportReport is what an import did with each row of its file.
type ImportReport struct {
	// Created and Updated count the concepts the import changed in the
	// workspace's terms.
	Created int `json:"created"`
	Updated int `json:"updated"`
	// Suggested counts the concepts that wait for a person, new ones and changes,
	// with those that an earlier import suggested and nobody decided about yet.
	// The workspace's terms are as they were until somebody keeps one.
	Suggested int              `json:"suggested"`
	Unchanged int              `json:"unchanged"`
	Conflicts []ImportConflict `json:"conflicts,omitempty"`
}

// Imported counts the concepts the import changed in the workspace's terms.
func (r ImportReport) Imported() int { return r.Created + r.Updated }

// ImportIDProperty is the property an import records on each concept it
// writes: the id the server minted for the import (ImportRecord.ID). Only an
// import that a person names as an update of that id changes the concept
// again.
const ImportIDProperty = "import.id"

// ImportSource is the import a file's rows belong to, with what its record says
// (ImportRecord).
type ImportSource struct {
	// ID is the import's id: one the server minted for a new import, or, with
	// Update, the id of the earlier import the person named this one an update
	// of. A row changes a stored concept only when an import with this id wrote
	// it.
	ID string
	// Update reports that ID is an import the workspace has a record of. Its
	// record keeps who created it, and By becomes who last updated it.
	Update bool
	// Name is the file's name, By who runs the import, and At when.
	Name, By string
	At       time.Time
	// Waits reports whether the write of a concept stands as a suggestion. It is
	// called once the import is stored. Without it, every write is in force.
	Waits func(conceptID string) bool
	// Repeats reports whether the suggestion of a concept was there before the
	// import, which then adds nothing for it. It is called as Waits is.
	Repeats func(conceptID string) bool
	// Wrote, when set, is called with each concept the import has written. It is
	// called once the import is stored, in the order of the rows.
	Wrote func(ImportedRow)
}

// ImportedRow is a concept as an import wrote it: Created for a new one, and
// Suggested for one that waits for a person.
type ImportedRow struct {
	Concept            termtypes.Concept
	Created, Suggested bool
}

// ImportRows writes the concepts of a terms file to st, as the import src.
//
// All of the import is stored, its record included, or none of it: after an
// error the workspace's terms are as they were. No other write of the terms comes
// between what the import reads and what it writes, so a person's edit is either
// there for the import to find, or waits and finds the import's
// (ImportLedger.WriteImport).
//
// A row without an id of its own is known by its source term (fw.ImportID).
// An id a file gives names a concept within that file, not in the workspace:
// the concept is stored under the id of its source term with the file's id
// beside it, so two files that both say c1 for different terms keep two
// concepts, and two that say c1 for the same term meet on one concept, which
// the second may change only as an update of the first. An id that also
// names a workspace concept is reported, never followed.
//
// A row of a file exported from the workspace carries the revision its
// concept had at the export (fw.JSONStore.Revisions), and is applied as an
// edit at that revision: a concept that changed since is reported.
//
// A row changes any other stored concept only when the import src.ID wrote
// it and nobody edited it since; otherwise it is reported by row and nothing
// is written for it. A row whose content the concept already holds is
// unchanged, so the same file imported twice changes nothing. That includes a file
// whose concepts wait for a person: no second suggestion is added. A row whose
// term belongs to another concept (a homonym), and a term given twice in one
// file with different content, are reported the same way. A reported row stops
// no other row.
func ImportRows(ctx context.Context, st Store, rows []fw.ImportRow, src ImportSource) (ImportReport, error) {
	var plan *importPlan
	err := st.WriteImport(ctx, src, func(held HeldTerms) ([]ImportedConcept, error) {
		plan = newImportPlan(src, held)
		for _, row := range rows {
			if err := plan.row(ctx, row); err != nil {
				return nil, fmt.Errorf("row %d: %w", row.Row, err)
			}
		}
		return plan.writes, nil
	})
	if err != nil {
		return ImportReport{}, err
	}
	for _, w := range plan.writes {
		row := ImportedRow{Concept: w.Concept, Created: w.Prior == nil, Suggested: src.Waits != nil && src.Waits(w.Concept.ID)}
		switch {
		case row.Suggested:
			plan.report.Suggested++
		case row.Created:
			plan.report.Created++
		default:
			plan.report.Updated++
		}
		if src.Wrote != nil && (src.Repeats == nil || !src.Repeats(w.Concept.ID)) {
			src.Wrote(row)
		}
	}
	return plan.report, nil
}

// importPlan is what an import does with each row, decided on the workspace's
// terms as the store holds them and on the rows before it.
type importPlan struct {
	src    ImportSource
	held   HeldTerms
	stored map[string]HeldConcept
	// holders gives, for each term, the concept holding it.
	holders map[termIdentity]string
	// inFile gives, by concept id, the fingerprint of its first row.
	inFile map[string]string
	// imports are the names of the imports read so far (describeImport).
	imports map[string]string
	writes  []ImportedConcept
	report  ImportReport
}

func newImportPlan(src ImportSource, held HeldTerms) *importPlan {
	p := &importPlan{src: src, held: held, stored: make(map[string]HeldConcept, len(held.Concepts)),
		holders: map[termIdentity]string{}, inFile: map[string]string{}, imports: map[string]string{}}
	for _, c := range held.Concepts {
		p.stored[c.Concept.ID] = c
		if fw.IsShadowID(c.Concept.ID) {
			continue
		}
		for _, t := range c.Concept.Terms {
			p.holders[termKey(t.Text, t.Locale)] = c.Concept.ID
		}
	}
	return p
}

// row decides one row, and adds what it writes to the plan.
func (p *importPlan) row(ctx context.Context, row fw.ImportRow) error {
	exported := row.IDGiven && row.BaseRevision != ""
	given := row.Concept.ID
	if !exported {
		row.Concept.ID = storedImportID(row)
	}
	id := row.Concept.ID
	fp := importFingerprint(row.Concept)
	if first, dup := p.inFile[id]; dup {
		if first == fp {
			p.report.Unchanged++
		} else {
			p.report.Conflicts = append(p.report.Conflicts, conflict(row,
				fmt.Sprintf("%q appears in more than one row of this file; give each row its own id in a concept_id column", row.SourceTerm)))
		}
		return nil
	}
	p.inFile[id] = fp
	var (
		next    termtypes.Concept
		outcome importOutcome
		reason  string
	)
	if t := slices.IndexFunc(row.Concept.Terms, func(t termtypes.Term) bool { return t.Status != "" && !fw.KnownTermStatus(t.Status) }); t >= 0 {
		outcome, reason = importRefused, fmt.Sprintf("the term %q has the unknown status %q", row.Concept.Terms[t].Text, row.Concept.Terms[t].Status)
	} else if exported {
		next, outcome, reason = p.exportedRow(row, fp)
	} else {
		var err error
		if next, outcome, reason, err = p.fileRow(ctx, row, given, fp); err != nil {
			return err
		}
	}
	switch outcome {
	case importCreated:
		p.writes = append(p.writes, ImportedConcept{Concept: next})
		p.stored[id] = HeldConcept{Concept: next}
		for _, t := range row.Concept.Terms {
			p.holders[termKey(t.Text, t.Locale)] = id
		}
	case importUpdated:
		at := p.stored[id]
		p.writes = append(p.writes, ImportedConcept{Concept: next, Prior: &at.Concept, Revision: at.Revision})
	case importUnchanged:
		p.report.Unchanged++
	case importRefused:
		p.report.Conflicts = append(p.report.Conflicts, conflict(row, reason))
	}
	return nil
}

// storedImportID is the id a row's concept is stored under: the id of its
// source term (fw.ImportID), with the file's own id beside it when the file
// gives one, so ids from different files never meet unless their terms do.
// An id that already is the source term's id is kept as it is.
func storedImportID(row fw.ImportRow) string {
	derived := fw.ImportID(row.SourceTerm, row.SourceLocale)
	if !row.IDGiven || row.Concept.ID == derived {
		return derived
	}
	return derived + ":" + idPart(row.Concept.ID)
}

// idPart is a file's concept id as it can stand in a stored id: letters and
// digits kept, anything else a dash, so it never holds the ':' that
// separates the parts, with a digest added whenever that changed the id, so
// two ids never collapse into one.
func idPart(id string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(id)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	part := strings.Trim(b.String(), "-")
	if part == id {
		return part
	}
	sum := sha256.Sum256([]byte(id))
	if part == "" {
		return "h-" + hex.EncodeToString(sum[:6])
	}
	return part + "-" + hex.EncodeToString(sum[:3])
}

type importOutcome int

const (
	importCreated importOutcome = iota
	importUpdated
	importUnchanged
	importRefused
)

// fileRow decides one row against the stored concept, and returns the concept
// to write.
func (p *importPlan) fileRow(ctx context.Context, row fw.ImportRow, given, fp string) (termtypes.Concept, importOutcome, string, error) {
	id := row.Concept.ID
	key := termKey(row.SourceTerm, row.SourceLocale)
	refused := func(format string, args ...any) (termtypes.Concept, importOutcome, string, error) {
		return termtypes.Concept{}, importRefused, fmt.Sprintf(format, args...), nil
	}
	if row.IDGiven && given != id {
		// The file's id names a concept within that file. When it also names
		// a workspace concept, the file may mean that one, or one of its own:
		// say so, and write nothing for the row.
		if _, held := p.stored[given]; held {
			return refused("this row's id %s is also the id of concept %s in the workspace, which this import does not change; to change that concept, export the workspace's terms and edit the exported file, or give this row another id", given, given)
		}
	}
	at, ok := p.stored[id]
	if !ok {
		if holder := p.holders[key]; !row.IDGiven && holder != "" && holder != id {
			return refused("%q is already a term of concept %s; to change that concept, export the workspace's terms and edit the exported file, or give this row an id of its own in a concept_id column for a different meaning", row.SourceTerm, holder)
		}
		return withImportRecord(row.Concept, nil, fp, p.src), importCreated, "", nil
	}
	stored := at.Concept
	if !holdsTerm(stored, key) {
		return refused("the id %s given for %q belongs to a concept with other terms; give this row an id of its own in a concept_id column", id, row.SourceTerm)
	}
	current := importFingerprint(stored)
	if current == fp {
		return termtypes.Concept{}, importUnchanged, "", nil
	}
	switch recorded := stored.Properties[ImportIDProperty]; {
	case recorded == "":
		return refused("concept %s was not written by an import, so it is left as it is; to change it, export the workspace's terms and edit the exported file", id)
	case recorded != p.src.ID:
		name, err := p.describeImport(ctx, recorded)
		if err != nil {
			return termtypes.Concept{}, 0, "", err
		}
		return refused("concept %s belongs to %s, so this row was not applied; to change it, import this file as an update of that import", id, name)
	case stored.Properties[ImportFingerprintProperty] != current:
		return refused("concept %s was edited after it was last imported, so this row was not applied; review the edit, then import again", id)
	}
	next := withImportRecord(row.Concept, stored.Properties, fp, p.src)
	next.CreatedAt = stored.CreatedAt
	return next, importUpdated, "", nil
}

// describeImport names an import for a person: its file, who created it and
// when, read from its record.
func (p *importPlan) describeImport(ctx context.Context, id string) (string, error) {
	if name, ok := p.imports[id]; ok {
		return name, nil
	}
	r, ok, err := p.held.Import(ctx, id)
	if err != nil {
		return "", err
	}
	name := "the import " + id
	if ok {
		name = fmt.Sprintf("the import of %s by %s on %s (%s)", cmp.Or(r.Name, "an unnamed file"), cmp.Or(r.CreatedBy, "an unknown person"), r.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"), r.ID)
	}
	p.imports[id] = name
	return name, nil
}

// exportedRow decides a row that carries the revision its concept had at an
// export. The concept it names is written only at that revision, as every
// writer's is: the edit is the person's, made on the export. A concept that
// changed since, or a revision that was never the concept's, is reported, and
// nothing is written for the row.
func (p *importPlan) exportedRow(row fw.ImportRow, fp string) (termtypes.Concept, importOutcome, string) {
	id := row.Concept.ID
	at, ok := p.stored[id]
	if !ok {
		return termtypes.Concept{}, importRefused, fmt.Sprintf("concept %s was deleted after this file was exported, so this row was not applied", id)
	}
	stored := at.Concept
	if importFingerprint(stored) == fp {
		return termtypes.Concept{}, importUnchanged, ""
	}
	if at.Revision != row.BaseRevision {
		return termtypes.Concept{}, importRefused, fmt.Sprintf("concept %s changed in Bowrain after this file was exported, so this row was not applied; export again and redo the edit", id)
	}
	next := row.Concept
	next.Properties = maps.Clone(stored.Properties)
	if next.Properties == nil && len(row.Concept.Properties) > 0 {
		next.Properties = map[string]string{}
	}
	maps.Copy(next.Properties, row.Concept.Properties)
	next.CreatedAt = stored.CreatedAt
	return next, importUpdated, ""
}

// withImportRecord is c carrying the properties it is stored with, the
// file's own over them, and the import's record: its fingerprint and its id.
func withImportRecord(c termtypes.Concept, stored map[string]string, fp string, src ImportSource) termtypes.Concept {
	props := maps.Clone(stored)
	if props == nil {
		props = map[string]string{}
	}
	maps.Copy(props, c.Properties)
	props[ImportFingerprintProperty] = fp
	props[ImportIDProperty] = src.ID
	c.Properties = props
	return c
}

// importFingerprint is a digest of the content an import writes: the
// concept's domain, definition, flags and terms, in a fixed order. What a
// later process adds (forms, properties, the scope a keep sets) is left out,
// so only a change to what the file states counts as an edit.
func importFingerprint(c termtypes.Concept) string {
	type term struct {
		Text, Locale, Status, Note, PartOfSpeech, Gender string
		Competitor                                       bool
	}
	terms := make([]term, 0, len(c.Terms))
	for _, t := range c.Terms {
		terms = append(terms, term{
			Text: strings.TrimSpace(t.Text), Locale: string(model.NormalizeLocale(t.Locale)),
			Status: string(t.Status), Note: t.Note, PartOfSpeech: t.PartOfSpeech, Gender: t.Gender,
			Competitor: t.CompetitorTerm,
		})
	}
	slices.SortFunc(terms, func(a, b term) int {
		return cmp.Or(cmp.Compare(a.Locale, b.Locale), cmp.Compare(a.Text, b.Text))
	})
	raw, _ := json.Marshal(struct {
		Domain, Definition, Source string
		DoNotTranslate, Advisory   bool
		Terms                      []term
	}{c.Domain, c.Definition, string(cmp.Or(c.Source, termtypes.TermSourceTerminology)), c.DoNotTranslate, c.Advisory, terms})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

// termIdentity is a term as the import compares terms: its locale and its
// text, case and surrounding space aside.
type termIdentity struct {
	locale model.LocaleID
	text   string
}

func termKey(text string, locale model.LocaleID) termIdentity {
	return termIdentity{model.NormalizeLocale(locale), strings.ToLower(strings.TrimSpace(text))}
}

func holdsTerm(c termtypes.Concept, key termIdentity) bool {
	for _, t := range c.Terms {
		if termKey(t.Text, t.Locale) == key {
			return true
		}
	}
	return false
}

func conflict(row fw.ImportRow, reason string) ImportConflict {
	return ImportConflict{Row: row.Row, Term: row.SourceTerm, ConceptID: row.Concept.ID, Reason: reason}
}
