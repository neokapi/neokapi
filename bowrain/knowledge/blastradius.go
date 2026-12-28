package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/venue"
)

// DefaultMaxSamples caps the number of inspectable sample blocks a blast radius
// or concept-usage report carries when EvalOptions.MaxSamples is not set.
const DefaultMaxSamples = 20

// sampleTextLimit caps the rune length of a sample block's quoted text so a
// report stays light to transfer and render.
const sampleTextLimit = 500

// EvalOptions tunes a blast-radius or concept-usage walk.
type EvalOptions struct {
	// PilotStreams adds streams (beyond the always-included "main") to the walk,
	// keyed by project ID. A change-set's pilots map naturally onto this so a
	// preview can include the content already exercising the draft.
	PilotStreams map[string][]string

	// ProjectID restricts the walk to one project. Empty walks every project of
	// the workspace.
	ProjectID string
	// Visible, when set, limits the walk to the projects it reports true for:
	// the projects whose content the reader may view. Nil walks every project.
	Visible func(projectID string) bool
	// Streams replaces the default stream set ("main" plus the project's pilot
	// streams) with exactly these, for a walk that is about one branch rather
	// than about the workspace. A stream the project does not have is dropped,
	// same as a pilot stream is.
	Streams []string

	// Locales restricts which locales each block is evaluated in. When empty,
	// each block is evaluated in its own source locale, the canonical, compliant
	// source text, which is what brand vocabulary and terminology enforcement
	// match against. When set, each block is evaluated in every listed locale
	// for which it has text (Block.Text): the source locale uses the source
	// runs, a target locale uses that target's runs.
	Locales []model.LocaleID

	// MaxSamples caps the number of sample blocks collected (0 →
	// DefaultMaxSamples).
	MaxSamples int

	// Budget limits the block scan. When exhausted, the scan stops and marks the
	// report Partial. Zero means no limit beyond cancellation of the request context.
	Budget time.Duration
}

func (o EvalOptions) maxSamples() int {
	if o.MaxSamples > 0 {
		return o.MaxSamples
	}
	return DefaultMaxSamples
}

// ---------------------------------------------------------------------------
// Report types
// ---------------------------------------------------------------------------

// ChangeSetImpact is the blast radius of a change-set over stored content: how
// many blocks across the workspace would be newly flagged or resolved if the
// draft merged, per project → collection → (stream, locale). A word count
// stands in for re-translation effort, and a capped sample of affected blocks
// is kept for inspection (AD-021).
//
// An evaluation unit is a (block, locale) pair: a block flagged in three target
// locales counts three affected blocks and contributes its source word count
// three times, since each locale is a separate re-translation. The per-level
// counts therefore sum exactly to the totals.
type ChangeSetImpact struct {
	TotalBlocks    int             `json:"total_blocks"`    // (block, locale) rows scanned
	AffectedBlocks int             `json:"affected_blocks"` // rows whose flags or guidance changed
	NewViolations  int             `json:"new_violations"`  // forbidden terms / vocabulary hits the draft raises
	Resolved       int             `json:"resolved"`        // violations the draft clears
	Words          int             `json:"words"`           // source words of affected rows (effort proxy)
	Projects       []ProjectImpact `json:"projects"`
	Samples        []BlockSample   `json:"samples"`

	// Reach splits the affected content by what acting on it costs, see
	// reach.go. Nil only on a report built before the split existed.
	Reach *Reach `json:"reach,omitempty"`

	// Partial indicates an incomplete scan. Counts are lower bounds, and the
	// project breakdown may omit projects that the scan never reached.
	//
	// The scan visits projects sequentially. Completed projects have full counts;
	// the interrupted project may be undercounted. A missing project may be
	// unvisited or unaffected, so consumers must present a partial breakdown
	// as a sample.
	Partial bool `json:"partial,omitempty"`
	// PartialReason names why the walk stopped (e.g. "time budget exhausted").
	PartialReason string `json:"partial_reason,omitempty"`

	// Stored reports that this report came from the summary computed when the
	// change-set was submitted rather than from a walk run for this request.
	// The totals stand as of ComputedAt; Projects and Samples are absent. A
	// caller that needs the breakdown asks for a fresh scan.
	Stored bool `json:"stored,omitempty"`
	// ComputedAt stamps a stored summary. Nil on a live walk.
	ComputedAt *time.Time `json:"computed_at,omitempty"`
}

// ImpactSummary is the headline of a change-set's blast radius: the totals, the
// number of projects they span and the first affected places, without the
// per-project breakdown. It is computed once when a change-set is submitted and stored on it,
// so every later reader answers from one row instead of a walk over every
// stored block.
type ImpactSummary struct {
	TotalBlocks    int       `json:"total_blocks"`
	AffectedBlocks int       `json:"affected_blocks"`
	NewViolations  int       `json:"new_violations"`
	Resolved       int       `json:"resolved"`
	Words          int       `json:"words"`
	Projects       int       `json:"projects"`
	Partial        bool      `json:"partial,omitempty"`
	PartialReason  string    `json:"partial_reason,omitempty"`
	ComputedAt     time.Time `json:"computed_at"`
	// Reach is the cost split, kept on the summary because it is the number a
	// reviewer reads first and the stored summary is what they read by default.
	// Absent on summaries computed before the split existed.
	Reach *ReachSummary `json:"reach,omitempty"`
	// Places are the first texts the change-set affects, stored with the totals
	// so that a reviewer reads them without a walk. They name documents of any
	// project of the workspace, so a summary never carries them to a client: a
	// reader takes the ones in the projects they may view (PlacesIn).
	Places []AffectedPlace `json:"-"`
}

// AffectedPlace is one text about which a change-set changes what the checks
// say.
type AffectedPlace struct {
	ProjectID     string          `json:"project"`
	ProjectName   string          `json:"project_name"`
	Stream        string          `json:"stream"`
	Place         passage.Address `json:"place"`
	NewViolations int             `json:"new_violations,omitempty"`
	Resolved      int             `json:"resolved,omitempty"`
}

// PlacesIn is the summary's places in the projects visible reports true for.
func (s *ImpactSummary) PlacesIn(visible func(projectID string) bool) []AffectedPlace {
	out := []AffectedPlace{}
	if s == nil {
		return out
	}
	for _, p := range s.Places {
		if visible(p.ProjectID) {
			out = append(out, p)
		}
	}
	return out
}

// storedSummary is an ImpactSummary as the change-set's row holds it, with its
// places.
type storedSummary struct {
	ImpactSummary
	Places []AffectedPlace `json:"places,omitempty"`
}

// Summarize reduces a walked impact report to the summary stored on the
// change-set, stamped at.
func (i ChangeSetImpact) Summarize(at time.Time) ImpactSummary {
	s := ImpactSummary{
		TotalBlocks:    i.TotalBlocks,
		AffectedBlocks: i.AffectedBlocks,
		NewViolations:  i.NewViolations,
		Resolved:       i.Resolved,
		Words:          i.Words,
		Projects:       len(i.Projects),
		Partial:        i.Partial,
		PartialReason:  i.PartialReason,
		ComputedAt:     at.UTC(),
	}
	if i.Reach != nil {
		rs := i.Reach.Summarize()
		s.Reach = &rs
	}
	names := make(map[string]string, len(i.Projects))
	for _, p := range i.Projects {
		names[p.ProjectID] = p.ProjectName
	}
	for _, b := range i.Samples {
		s.Places = append(s.Places, AffectedPlace{
			ProjectID: b.ProjectID, ProjectName: names[b.ProjectID], Stream: b.Stream, Place: b.Place,
			NewViolations: b.NewViolations, Resolved: b.Resolved,
		})
	}
	return s
}

// Report renders a stored summary as an impact report, flagged Stored and
// stamped with the instant it was computed. Projects and Samples stay empty:
// the summary never carried them.
func (s ImpactSummary) Report() ChangeSetImpact {
	at := s.ComputedAt
	out := ChangeSetImpact{
		TotalBlocks:    s.TotalBlocks,
		AffectedBlocks: s.AffectedBlocks,
		NewViolations:  s.NewViolations,
		Resolved:       s.Resolved,
		Words:          s.Words,
		Partial:        s.Partial,
		PartialReason:  s.PartialReason,
		Stored:         true,
		ComputedAt:     &at,
	}
	if s.Reach != nil {
		r := s.Reach.Report()
		out.Reach = &r
	}
	return out
}

// ProjectImpact is the per-project slice of a ChangeSetImpact.
type ProjectImpact struct {
	ProjectID      string             `json:"project_id"`
	ProjectName    string             `json:"project_name"`
	AffectedBlocks int                `json:"affected_blocks"`
	NewViolations  int                `json:"new_violations"`
	Resolved       int                `json:"resolved"`
	Words          int                `json:"words"`
	Collections    []CollectionImpact `json:"collections"`
}

// CollectionImpact is the per-collection slice of a ProjectImpact. When the
// block's item could not be resolved to a collection, CollectionID is empty and
// CollectionName is the item name (blocks group by item).
type CollectionImpact struct {
	CollectionID   string         `json:"collection_id"`
	CollectionName string         `json:"collection_name"`
	AffectedBlocks int            `json:"affected_blocks"`
	NewViolations  int            `json:"new_violations"`
	Resolved       int            `json:"resolved"`
	Words          int            `json:"words"`
	Locales        []LocaleImpact `json:"locales"`
}

// LocaleImpact is the per-(stream, locale) leaf of a CollectionImpact.
type LocaleImpact struct {
	Stream         string         `json:"stream"`
	Locale         model.LocaleID `json:"locale"`
	AffectedBlocks int            `json:"affected_blocks"`
	NewViolations  int            `json:"new_violations"`
	Resolved       int            `json:"resolved"`
	Words          int            `json:"words"`
}

// ConceptUsage is the where-used footprint of a single concept: every stored
// block whose text contains one of the concept's terms, grouped per project →
// collection → (stream, locale). It powers GET /concepts/:cid/blast-radius, the
// "consequences" a steward sees before proposing a change.
type ConceptUsage struct {
	ConceptID   string         `json:"concept_id"`
	TotalBlocks int            `json:"total_blocks"` // (block, locale) rows scanned
	Blocks      int            `json:"blocks"`       // rows containing a term of the concept
	Occurrences int            `json:"occurrences"`  // total term occurrences
	Words       int            `json:"words"`        // source words of rows that contain the concept
	Projects    []ProjectUsage `json:"projects"`
	Samples     []BlockSample  `json:"samples"`

	// Partial indicates an incomplete scan. Counts are lower bounds, and Projects
	// may omit projects the scan never reached. Consumers must not interpret a
	// missing project as unaffected.
	Partial bool `json:"partial,omitempty"`
	// PartialReason names why the walk stopped (e.g. "time budget exhausted").
	PartialReason string `json:"partial_reason,omitempty"`
}

// ProjectUsage is the per-project slice of a ConceptUsage.
type ProjectUsage struct {
	ProjectID   string            `json:"project_id"`
	ProjectName string            `json:"project_name"`
	Blocks      int               `json:"blocks"`
	Occurrences int               `json:"occurrences"`
	Words       int               `json:"words"`
	Collections []CollectionUsage `json:"collections"`
}

// CollectionUsage is the per-collection slice of a ProjectUsage.
type CollectionUsage struct {
	CollectionID   string        `json:"collection_id"`
	CollectionName string        `json:"collection_name"`
	Blocks         int           `json:"blocks"`
	Occurrences    int           `json:"occurrences"`
	Words          int           `json:"words"`
	Locales        []LocaleUsage `json:"locales"`
}

// LocaleUsage is the per-(stream, locale) leaf of a CollectionUsage.
type LocaleUsage struct {
	Stream      string         `json:"stream"`
	Locale      model.LocaleID `json:"locale"`
	Blocks      int            `json:"blocks"`
	Occurrences int            `json:"occurrences"`
	Words       int            `json:"words"`
}

// BlockSample is one inspectable affected (or matching) block: enough to locate
// it and show why it surfaced. NewViolations/Resolved are populated for a
// change-set impact; Occurrences is populated for a concept-usage report.
type BlockSample struct {
	ProjectID      string         `json:"project_id"`
	Stream         string         `json:"stream"`
	CollectionID   string         `json:"collection_id"`
	CollectionName string         `json:"collection_name"`
	Locale         model.LocaleID `json:"locale"`
	ItemName       string         `json:"item_name"`
	BlockID        string         `json:"block_id"`
	Text           string         `json:"text"`
	NewViolations  int            `json:"new_violations,omitempty"`
	Resolved       int            `json:"resolved,omitempty"`
	Occurrences    int            `json:"occurrences,omitempty"`
	// Place is where a person reads the text: the block's, in the language that
	// surfaced it. The source is the edition without a language.
	Place passage.Address `json:"place"`
}

// placeOf is the address of a block's text in locale.
func placeOf(p *store.Project, b *venue.StoredBlock, locale model.LocaleID) passage.Address {
	var edition model.EditionKey
	if locale != cmp.Or(b.SourceLocale, p.DefaultSourceLanguage) {
		edition = model.Variant(locale)
	}
	return passage.At(b.ItemName, cmp.Or(b.SourceID, b.ID), edition)
}

// ---------------------------------------------------------------------------
// EvaluateChangeSet, change-set blast radius
// ---------------------------------------------------------------------------

// EvaluateChangeSet computes the blast radius of a change-set's ops over the
// stored content of a workspace, without persisting anything. It walks every
// project's "main" stream, plus any pilot streams named in opts. For each block
// in each evaluated locale it compares the terms the block contains under the
// live graph (the "before") and under the candidate the ops would produce (the
// "after"). A block is affected when a term it contains gains or loses
// forbidden status, or when its USE_INSTEAD replacement guidance changes.
// Newly-forbidden terms count as new violations; no-longer-forbidden terms as
// resolved.
//
// Each project's texts are compared under the terms that apply in it, so a
// project the change does not reach has no affected text.
//
// The ops slice is authoritative for the evaluation. cs says where they come
// from, which is where a pushed one applies.
func (e *Engine) EvaluateChangeSet(ctx context.Context, workspaceID string, cs ChangeSet, ops []ChangeSetOp, opts EvalOptions) (*ChangeSetImpact, error) {
	ops = pushedFrom(cs, ops)

	// Term side: build the before/after terms snapshots once.
	before, err := e.buildBeforeTerms(ctx, ops)
	if err != nil {
		return nil, fmt.Errorf("build before terms: %w", err)
	}
	after, err := ApplyOpsToTerms(ctx, before, ops)
	if err != nil {
		return nil, fmt.Errorf("build after terms: %w", err)
	}

	t := newTree(opts.maxSamples())
	reach := newReachAcc()
	held, proposed := newProjectTerms(before), newProjectTerms(after)

	walkErr := e.walkBlocks(ctx, workspaceID, opts, func(p *store.Project, stream string, b *venue.StoredBlock, locale model.LocaleID, text, colID, colName string) error {
		t.scan()

		newV, resolved, affected, prescribed, err := termImpact(ctx, held.in(p.ID), proposed.in(p.ID), locale, text)
		if err != nil {
			return err
		}

		if !affected {
			return nil
		}

		words := b.WordCount()
		targets, approved := blockTargetLocales(b)
		reach.observe([3]string{p.ID, stream, b.ID}, prescribed,
			p, collKey(colID, colName), words, targets, approved)
		t.hit(p, colID, colName, stream, locale, newV, resolved, words, 0, BlockSample{
			ProjectID:      p.ID,
			Stream:         stream,
			CollectionID:   colID,
			CollectionName: colName,
			Locale:         locale,
			ItemName:       b.ItemName,
			BlockID:        b.ID,
			Text:           truncateText(text),
			NewViolations:  newV,
			Resolved:       resolved,
			Place:          placeOf(p, b, locale),
		})
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errBudgetExhausted) {
		return nil, walkErr
	}

	impact := t.toImpact()
	r := reach.reach()
	impact.Reach = &r
	if errors.Is(walkErr, errBudgetExhausted) {
		impact.Partial = true
		// The reason names the cause only. Each consumer states the consequence
		// in its own voice, the web panel qualifies its breakdown, the MCP tool
		// qualifies its totals, so a reason that also spelled out the
		// consequence would read twice in one sentence wherever it is embedded.

		// This string is embedded, never shown bare. The MCP experiment-status
		// tool composes it into "lower bounds, any project the scan did not
		// reach contributes nothing to these totals (<this>)", and its test
		// asserts the composed line still contains "time budget". Reword freely,
		// but keep the cause nameable in those words or update that assertion,
		// it is the only place this wording is pinned outside this package.
		impact.PartialReason = "the scan reached this preview's time budget before it had covered the workspace"
	}
	return impact, nil
}

// ---------------------------------------------------------------------------
// Term impact (before vs after terms)
// ---------------------------------------------------------------------------

// projectTerms are the terms of one graph as each project has them.
type projectTerms struct {
	graph terms.Terminology
	views map[string]terms.Terminology
}

func newProjectTerms(graph terms.Terminology) projectTerms {
	return projectTerms{graph, map[string]terms.Terminology{}}
}

// in is the terms that apply in a project.
func (p projectTerms) in(projectID string) terms.Terminology {
	view, ok := p.views[projectID]
	if !ok {
		view = termscope.View(p.graph, projectID)
		p.views[projectID] = view
	}
	return view
}

// termSig is the resolution signature of a term occurrence: its lifecycle status
// and the preferred replacement its concept's USE_INSTEAD relation points to (if
// any). A change to either is what makes a block "affected" on the term side.
type termSig struct {
	status      model.TermStatus
	replacement string
}

// termImpact compares the terms a block's text contains under the before and
// after terms stores. newV counts terms that become forbidden (present and newly
// forbidden); resolved counts terms that stop being forbidden (or are removed);
// changed reports whether any contained term's status or replacement guidance
// differs at all.
//
// prescribed marks the block as one the draft tells someone to REWRITE rather
// than merely flag: a term it contains ends up forbidden with a replacement the
// after-graph can resolve, and that guidance is new. Banning a word and naming
// its successor is an instruction to edit the source; banning a word with no
// successor is an instruction to look at it. The two cost different work, so the
// reach split needs them apart.
func termImpact(ctx context.Context, before, after terms.Terminology, locale model.LocaleID, text string) (newV, resolved int, changed, prescribed bool, err error) {
	beforeSig, err := termSignatures(ctx, before, locale, text)
	if err != nil {
		return 0, 0, false, false, err
	}
	afterSig, err := termSignatures(ctx, after, locale, text)
	if err != nil {
		return 0, 0, false, false, err
	}

	for k, sa := range afterSig {
		sb, ok := beforeSig[k]
		if sa.status == model.TermForbidden && (!ok || sb.status != model.TermForbidden) {
			newV++
		}
		if sa.status == model.TermForbidden && sa.replacement != "" && (!ok || sb != sa) {
			prescribed = true
		}
	}
	for k, sb := range beforeSig {
		sa, ok := afterSig[k]
		if sb.status == model.TermForbidden && (!ok || sa.status != model.TermForbidden) {
			resolved++
		}
	}
	return newV, resolved, !sigMapsEqual(beforeSig, afterSig), prescribed, nil
}

// conceptTerm is a term by its concept and its lowered text.
type conceptTerm struct{ concept, term string }

// lookupIn finds the terms of locale that text uses, and those of the language
// beneath it (terms.LookupLocales), as a check of the text does. A word that both
// languages record is the regional one.
func lookupIn(ctx context.Context, tb terms.Terminology, locale model.LocaleID, text string) ([]terms.TermMatch, error) {
	type use struct {
		text  string
		start int
	}
	seen := map[use]bool{}
	var out []terms.TermMatch
	for _, l := range terms.LookupLocales(locale) {
		matches, err := tb.LookupAll(ctx, text, terms.LookupOptions{SourceLocale: l})
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if u := (use{strings.ToLower(m.Term.Text), m.Position.Start}); !seen[u] {
				seen[u] = true
				out = append(out, m)
			}
		}
	}
	return out, nil
}

// termSignatures returns the resolution signature of every term of the lookup
// locale that occurs in text, keyed by concept ID + lowered term text so the
// same designation is comparable across the before and after snapshots.
func termSignatures(ctx context.Context, tb terms.Terminology, locale model.LocaleID, text string) (map[conceptTerm]termSig, error) {
	out := map[conceptTerm]termSig{}
	matches, err := lookupIn(ctx, tb, locale, text)
	if err != nil {
		return nil, err
	}
	for _, m := range matches {
		key := conceptTerm{m.Concept.ID, strings.ToLower(m.Term.Text)}
		out[key] = termSig{
			status:      m.Term.Status,
			replacement: resolveReplacement(ctx, tb, m.Concept, m.Term.Locale),
		}
	}
	return out, nil
}

// resolveReplacement returns the preferred term (in locale) of the concept that
// c's USE_INSTEAD relation points to, the recommended substitute a steward
// would see, or "" when c has no such guidance.
func resolveReplacement(ctx context.Context, tb terms.Terminology, c termtypes.Concept, locale model.LocaleID) string {
	rels, err := tb.RelationsOf(ctx, c.ID, nil)
	if err != nil {
		return ""
	}
	for _, r := range rels {
		if r.RelationType != graph.LabelUseInstead || r.SourceID != c.ID {
			continue
		}
		target, ok, err := tb.GetConcept(ctx, r.TargetID)
		if err != nil || !ok {
			continue
		}
		if pt := target.PreferredTerm(locale); pt != nil {
			return pt.Text
		}
	}
	return ""
}

// sigMapsEqual reports whether two signature maps describe the same set of
// contained terms with the same status and replacement guidance.
func sigMapsEqual(a, b map[conceptTerm]termSig) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// ConceptUsage, concept where-used
// ---------------------------------------------------------------------------

// ConceptUsage walks the workspace's stored content and reports every block
// whose text contains one of the concept's terms, grouped per project →
// collection → (stream, locale). It is the same walk as EvaluateChangeSet
// filtered to one concept's terms, without a candidate side, the "where used"
// behind GET /concepts/:cid/blast-radius.
func (e *Engine) ConceptUsage(ctx context.Context, workspaceID, conceptID string, opts EvalOptions) (*ConceptUsage, error) {
	// A single-concept terms so LookupAll matches only this concept's terms.
	cTB := terms.NewInMemoryStore()
	if e.concepts != nil {
		if c, ok, err := e.concepts.GetConcept(ctx, conceptID); err != nil {
			return nil, fmt.Errorf("load concept %q: %w", conceptID, err)
		} else if ok {
			if err := cTB.AddConcept(ctx, deepCopyConcept(c)); err != nil {
				return nil, err
			}
		}
	}

	t := newTree(opts.maxSamples())

	walkErr := e.walkBlocks(ctx, workspaceID, opts, func(p *store.Project, stream string, b *venue.StoredBlock, locale model.LocaleID, text, colID, colName string) error {
		t.scan()

		matches, err := lookupIn(ctx, cTB, locale, text)
		if err != nil {
			return err
		}
		occ := len(matches)
		if occ == 0 {
			return nil
		}

		words := b.WordCount()
		t.hit(p, colID, colName, stream, locale, 0, 0, words, occ, BlockSample{
			ProjectID:      p.ID,
			Stream:         stream,
			CollectionID:   colID,
			CollectionName: colName,
			Locale:         locale,
			ItemName:       b.ItemName,
			BlockID:        b.ID,
			Text:           truncateText(text),
			Occurrences:    occ,
			Place:          placeOf(p, b, locale),
		})
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errBudgetExhausted) {
		return nil, walkErr
	}

	usage := t.toUsage(conceptID)
	if errors.Is(walkErr, errBudgetExhausted) {
		usage.Partial = true
		// The reason names the cause only; each consumer states the consequence
		// in its own voice, so a reason that spelled it out too would read twice
		// wherever it is embedded.
		usage.PartialReason = "the scan reached this report's time budget before it had covered the workspace"
	}
	return usage, nil
}

// ---------------------------------------------------------------------------
// Block walk (shared by EvaluateChangeSet and ConceptUsage)
// ---------------------------------------------------------------------------

// errBudgetExhausted stops a walk that has run out of its time budget. It never
// escapes walkBlocks: the caller turns it into a Partial report.
var errBudgetExhausted = errors.New("blast-radius time budget exhausted")

// walkBlocks visits every (project, stream, block, locale) evaluation unit in
// the workspace with non-empty text, resolving each block's collection. It
// always walks each project's "main" stream and adds the pilot streams named in
// opts. visit errors abort the walk.
//
// It returns errBudgetExhausted when opts.Budget runs out, and the request
// context's error when the caller goes away. Both matter: this is the most
// expensive read in the platform, so a client that has already given up must
// not leave it scanning a whole workspace, and whichever way it stops, the
// caller has to learn that the numbers are not a total.
func (e *Engine) walkBlocks(
	ctx context.Context,
	workspaceID string,
	opts EvalOptions,
	visit func(p *store.Project, stream string, b *venue.StoredBlock, locale model.LocaleID, text, colID, colName string) error,
) error {
	projects, err := e.blocks.ListWorkspaceProjects(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("list projects: %w", err)
	}
	var deadline time.Time
	if opts.Budget > 0 {
		deadline = time.Now().Add(opts.Budget)
	}
	// Collections resolve per item, and a project has orders of magnitude more
	// blocks than items. Resolving per block costs two database round-trips per
	// block, 35k sequential queries on a 17.5k-block workspace, which is a
	// minute of walk. One cache per walk makes it two round-trips per item.
	cols := newCollectionCache(e)

	for _, p := range projects {
		if opts.ProjectID != "" && p.ID != opts.ProjectID {
			continue
		}
		if opts.Visible != nil && !opts.Visible(p.ID) {
			continue
		}
		for _, stream := range e.resolveStreams(ctx, p.ID, opts) {
			blocks, err := e.blocks.GetBlocks(ctx, store.BlockQuery{ProjectID: p.ID, Stream: stream})
			if err != nil {
				return fmt.Errorf("get blocks (project %q, stream %q): %w", p.ID, stream, err)
			}
			for _, b := range blocks {
				if b == nil || b.Block == nil {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if !deadline.IsZero() && time.Now().After(deadline) {
					return errBudgetExhausted
				}
				colID, colName := cols.resolve(ctx, p.ID, stream, b)
				for _, locale := range evalLocales(opts, b, p) {
					text := blockText(b, p, locale)
					if isBlank(text) {
						continue
					}
					if err := visit(p, stream, b, locale, text, colID, colName); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// collectionCache memoizes collection resolution for the length of one walk.
// Keyed by (project, stream, item), which is what resolveCollection actually
// varies on, the block only contributes its item name.
type collectionCache struct {
	engine *Engine
	seen   map[[3]string]collectionRef
}

type collectionRef struct{ id, name string }

func newCollectionCache(e *Engine) *collectionCache {
	return &collectionCache{engine: e, seen: map[[3]string]collectionRef{}}
}

func (c *collectionCache) resolve(ctx context.Context, projectID, stream string, b *venue.StoredBlock) (id, name string) {
	key := [3]string{projectID, stream, b.ItemName}
	if ref, ok := c.seen[key]; ok {
		return ref.id, ref.name
	}
	rid, rname := c.engine.resolveCollection(ctx, projectID, stream, b)
	c.seen[key] = collectionRef{id: rid, name: rname}
	return rid, rname
}

// resolveStreams returns the streams to walk for a project: "main" always, plus
// each pilot stream named in opts that the project actually has.
func (e *Engine) resolveStreams(ctx context.Context, projectID string, opts EvalOptions) []string {
	if len(opts.Streams) > 0 {
		return e.existingStreams(ctx, projectID, opts.Streams, nil)
	}
	pilots := opts.PilotStreams[projectID]
	if len(pilots) == 0 {
		return []string{"main"}
	}
	return e.existingStreams(ctx, projectID, pilots, []string{"main"})
}

// existingStreams keeps the names the project actually has, appended to base in
// first-seen order without repeats. "main" always exists, it is the implicit
// stream every project has whether or not a row records it.
func (e *Engine) existingStreams(ctx context.Context, projectID string, names, base []string) []string {
	existing := map[string]bool{"main": true}
	if list, err := e.blocks.ListStreams(ctx, projectID, false); err == nil {
		for _, s := range list {
			existing[s.Name] = true
		}
	}
	out := append([]string{}, base...)
	seen := map[string]bool{}
	for _, n := range base {
		seen[n] = true
	}
	for _, name := range names {
		if name != "" && existing[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// resolveCollection maps a block to its collection via the BlockSource when it
// implements CollectionResolver; otherwise (or on lookup failure) the block
// groups under its item name with an empty collection ID.
func (e *Engine) resolveCollection(ctx context.Context, projectID, stream string, b *venue.StoredBlock) (id, name string) {
	cr, ok := e.blocks.(CollectionResolver)
	if ok && b.ItemName != "" {
		if item, err := cr.GetItem(ctx, projectID, stream, b.ItemName); err == nil && item != nil && item.CollectionID != "" {
			if col, err := cr.GetCollection(ctx, projectID, item.CollectionID); err == nil && col != nil {
				return col.ID, col.Name
			}
			return item.CollectionID, item.CollectionID
		}
	}
	return "", b.ItemName
}

// blockText returns the text in which the terms of a block are looked for in a
// locale (coreprofile.SearchText). A stored block with no SourceLocale is in the
// source language of its project. Without that, the text would be looked for
// among the translations and could be empty.
func blockText(b *venue.StoredBlock, p *store.Project, locale model.LocaleID) string {
	source := b.SourceLocale
	if source == "" && p != nil {
		source = p.DefaultSourceLanguage
	}
	runs := b.TargetRuns(locale)
	if source != "" && model.NormalizeLocale(source) == model.NormalizeLocale(locale) {
		runs = b.SourceRuns()
	}
	return coreprofile.SearchTextOf(runs).Text
}

// evalLocales selects opts.Locales when provided, otherwise the block's source
// locale or the project's default source language.
func evalLocales(opts EvalOptions, b *venue.StoredBlock, p *store.Project) []model.LocaleID {
	if len(opts.Locales) > 0 {
		return opts.Locales
	}
	if b.SourceLocale != "" {
		return []model.LocaleID{b.SourceLocale}
	}
	if p != nil && p.DefaultSourceLanguage != "" {
		return []model.LocaleID{p.DefaultSourceLanguage}
	}
	return nil
}
