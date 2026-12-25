package contextnav

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextgraph"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
)

// A lens summarises one kind of node: concepts, voice profiles, the people,
// agents and tools who decide, or the days and weeks the project changed on.
// Each tile is one node, sized by how much of the project it reaches, shaded
// by what needs a look, and it opens that node's page. A lens counts within
// the files a slice of the map with the same filters holds.
//
// Every lens reads grouped queries a venue answers from its indexes.

// Lens names a summary of one kind of node.
type Lens string

// The lenses. Places is the map itself (MapSummaryOf).
const (
	LensPlaces Lens = "places"
	LensTerms  Lens = "terms"
	LensVoices Lens = "voices"
	LensPeople Lens = "people"
	LensTime   Lens = "time"
)

// Lenses is every lens LensSummaryOf answers.
var Lenses = []Lens{LensTerms, LensVoices, LensPeople, LensTime}

// ParseLens reads a lens name.
func ParseLens(s string) (Lens, error) {
	l := Lens(strings.ToLower(strings.TrimSpace(s)))
	switch l {
	case LensTerms, LensVoices, LensPeople, LensTime:
		return l, nil
	case LensPlaces:
		return l, errors.New("the places lens is the map: run it without a lens")
	}
	return "", fmt.Errorf("unknown lens %q: use terms, voices, people or time", s)
}

// The term statuses the terms lens groups concepts by.
const (
	TermGroupApproved       = "approved"
	TermGroupSuggested      = "suggested"
	TermGroupForbidden      = "forbidden"
	TermGroupNeverTranslate = "never_translate"
)

// The periods the time lens lays operations out in.
const (
	PeriodDay  = "day"
	PeriodWeek = "week"
)

// The kinds of operation the time lens counts.
const (
	OpKindPush       = "push"
	OpKindDecision   = "decision"
	OpKindRule       = "rule"
	OpKindSuggestion = "suggestion"
	OpKindCheck      = "check"
)

// The default and largest page of tiles a lens lists, and the default and
// largest number of periods the time lens lays out.
const (
	DefaultLensLimit = 60
	MaxLensLimit     = 500
	DefaultDays      = 14
	DefaultWeeks     = 12
	MaxPeriods       = 92
)

// LensRequest asks for one lens, within the files every filter keeps.
type LensRequest struct {
	Lens Lens `json:"lens"`
	// GroupBy groups the tiles: status for the terms lens, kind (person,
	// agent, tool) for the people lens. Empty lists them ungrouped.
	GroupBy string `json:"group_by,omitempty"`
	// Where keeps the files within every filter, as a slice of the map does.
	Where []AxisFilter `json:"where,omitempty"`
	// Limit caps the tiles listed; Total says how many there are.
	Limit int `json:"limit,omitempty"`
	// Period is day (default) or week, for the time lens, and Periods how
	// many of them the strip holds, ending with the one holding Until.
	Period  string `json:"period,omitempty"`
	Periods int    `json:"periods,omitempty"`
	// Until is the instant the time strip ends at; zero is now.
	Until time.Time `json:"until,omitzero"`
}

// LensShade is what a lens tile is shaded by. A nil measure is one the venue
// could not answer, which LensSummary.Unavailable explains; zero is an answer.
type LensShade struct {
	// Breaks counts the blocks that reach for a spelling of the concept the
	// project discourages.
	Breaks *int `json:"breaks,omitempty"`
	// Suggestions counts the open suggestions: on the concept's term rules,
	// seen in the content a voice governs, or recorded by a person.
	Suggestions *int `json:"suggestions,omitempty"`
	// Findings counts the check findings in the files a voice governs, as the
	// last check of each file found them.
	Findings *int `json:"findings,omitempty"`
	// FailingTone counts the tone rules (voice patterns and style measures)
	// whose findings fail a check in the files a voice governs.
	FailingTone *int `json:"failing_tone,omitempty"`
	// Waiting counts the reviews assigned to a person that still wait on
	// them.
	Waiting *int `json:"waiting,omitempty"`
}

// LensTile is one node of a lens.
type LensTile struct {
	// Ref is the node the tile opens: a concept, a voice, a person, or for a
	// period of the time strip a `period` reference whose id is its first
	// day.
	Ref Ref `json:"ref"`
	// Group is the tile's value of the grouping the request named: a term
	// status, or an actor kind. A person's kind is set whatever the grouping.
	Group string `json:"group,omitempty"`
	// Size is what the tile is sized by (LensSummary.Size names it).
	Size int `json:"size"`
	// Uses counts every occurrence of a concept, where Size counts the
	// blocks.
	Uses  int       `json:"uses,omitempty"`
	Shade LensShade `json:"shade"`
	// Points is how many points a voice governs.
	Points int `json:"points,omitempty"`
	// Kinds counts a period's operations by kind.
	Kinds map[string]int `json:"kinds,omitempty"`
	// From and Until bound a period: from its first instant up to, not
	// including, the next period's.
	From  *time.Time `json:"from,omitempty"`
	Until *time.Time `json:"until,omitempty"`
}

// LensGroup is one value of a lens's grouping: how many tiles hold it and
// their size in all.
type LensGroup struct {
	Value string `json:"value"`
	Tiles int    `json:"tiles"`
	Size  int    `json:"size"`
}

// LensSummary is one lens over the project, within the filters.
type LensSummary struct {
	Lens Lens `json:"lens"`
	// Size names what a tile's size counts: blocks (terms, voices),
	// decisions (people) or operations (time).
	Size    string       `json:"size"`
	GroupBy string       `json:"group_by,omitempty"`
	Groups  []LensGroup  `json:"groups,omitempty"`
	Where   []AxisFilter `json:"where"`
	Period  string       `json:"period,omitempty"`
	Tiles   []LensTile   `json:"tiles"`
	// Total is how many nodes the lens holds within the filters; Tiles lists
	// the first Limit of them, largest first (the time strip in time order).
	Total int `json:"total"`
	// Files is how many files the filters keep, and Filtered whether any
	// filter applies.
	Files    int  `json:"files"`
	Filtered bool `json:"filtered,omitempty"`
	// Unavailable names each measure this answer could not give, and why.
	Unavailable []string `json:"unavailable"`
	// Measures says how a number in the answer is counted, for a reader that
	// has only the field names. A page that draws the numbers explains them
	// beside the drawing.
	Measures []string `json:"measures,omitempty"`
	Notes    []string `json:"notes"`
}

// ─── the venue's tallies ────────────────────────────────────────

// TermUseTally is one concept's uses in a project: the blocks that use it, its
// occurrences in all, and the blocks that reach for a discouraged spelling.
type TermUseTally struct {
	ConceptID string
	// Term is a spelling the uses reached for, the preferred one where any
	// use reached for one, for a label.
	Term   string
	Blocks int
	Uses   int
	Breaks int
}

// TermUseIndex tallies a project's term uses per concept in one grouped read
// of the context graph's uses_term edges. documents, when non-nil, keeps the
// uses in those files only.
type TermUseIndex interface {
	TermUseTallies(ctx context.Context, scope contextgraph.Scope, documents []string) ([]TermUseTally, error)
}

// ConceptReader reads one concept from the terms store, for its label and its
// status.
type ConceptReader interface {
	GetConcept(ctx context.Context, id string) (termtypes.Concept, bool, error)
}

// TallyBy is how a decision tally groups the ledger.
type TallyBy string

// The groupings of a decision tally.
const (
	TallyByActor TallyBy = "actor"
	TallyByDay   TallyBy = "day"
)

// DecisionTally is a count of decisions: per person and file, or per day and
// file.
type DecisionTally struct {
	Actor    string
	Document string
	// Day is the UTC date a decision was recorded on, YYYY-MM-DD.
	Day       string
	Decisions int
}

// DecisionTallyQuery asks for the decisions grouped one way, in the named
// files (nil is every file), recorded at or after Since.
type DecisionTallyQuery struct {
	By        TallyBy
	Documents []string
	Since     time.Time
}

// DecisionTallyIndex counts a venue's decisions in one grouped query.
// Document is the file's path.
type DecisionTallyIndex interface {
	DecisionTallies(ctx context.Context, q DecisionTallyQuery) ([]DecisionTally, error)
}

// ReviewWaiting is how many reviews wait on one person.
type ReviewWaiting struct {
	Assignee string
	Reviews  int
}

// ReviewQueueIndex counts the reviews assigned to each person that still wait
// on them, in the named files (nil is every file). A venue that assigns no
// reviews leaves it nil.
type ReviewQueueIndex interface {
	ReviewsWaiting(ctx context.Context, documents []string) ([]ReviewWaiting, error)
}

// CheckRule is one rule's findings in one file's tally.
type CheckRule struct {
	// Key names the rule and its subject; Rule is the rule's id.
	Key   string
	Rule  string
	Fails bool
	Count int
}

// FileCheck is the last check of one file: its findings, and the rules that
// raised the most of them.
type FileCheck struct {
	Collection string
	Document   string
	Findings   int
	Rules      []CheckRule
}

// FileCheckIndex reads the last check of every file in one query. A venue that
// keeps no check per file leaves it nil.
type FileCheckIndex interface {
	FileChecks(ctx context.Context) ([]FileCheck, error)
}

// PushDay counts the pushes a venue accepted on one UTC day.
type PushDay struct {
	Day    string
	Pushes int
}

// PushIndex counts a project's pushes per day, at or after since. A venue
// that takes no pushes leaves it nil.
type PushIndex interface {
	PushDays(ctx context.Context, since time.Time) ([]PushDay, error)
}

// OperationLog is the optional capability of a ContextHistory that reads the
// project's context operations whole, folded, the newest first, for the
// lenses and the voice page.
type OperationLog interface {
	LensRecords(ctx context.Context) ([]contextop.Record, error)
}

// FileVoiceResolver is the optional capability of a CoordinateResolver that
// resolves the voice governing one file.
type FileVoiceResolver interface {
	FileVoice(collection, document string) string
}

// FileVoice implements FileVoiceResolver: the voice governance binds at the
// file's point.
func (r RecipeCoordinates) FileVoice(collection, document string) string {
	if r.Project == nil {
		return ""
	}
	if collection == project.CollectionLabel("") {
		collection = ""
	}
	rc, err := r.Project.ResolveGovernanceFor(project.GovernancePoint{Collection: collection, Path: document})
	if err != nil || rc == nil {
		return ""
	}
	return VoiceName(rc.Voice)
}

// baseLanguage is a locale's language subtag, lower-cased.
func baseLanguage(l model.LocaleID) string {
	s := strings.ToLower(string(l))
	if i := strings.IndexAny(s, "-_"); i >= 0 {
		s = s[:i]
	}
	return s
}

// ─── the question ───────────────────────────────────────────────

// lensFile is one file a lens counts within.
type lensFile struct {
	collection, document string
	blocks               int
	translatable         int
	coords               map[string]string
}

// lensScope is the files a lens counts within, and the document filter a tally
// takes: nil when no filter applies.
type lensScope struct {
	files    []lensFile
	byDoc    map[string]lensFile
	docs     []string
	filtered bool
	space    axis.Space
	where    []AxisFilter
}

// contains reports whether a file is within the scope.
func (s *lensScope) contains(document string) bool {
	_, ok := s.byDoc[document]
	return ok
}

// LensSummaryOf answers one lens over the project.
func LensSummaryOf(ctx context.Context, src Sources, req LensRequest) (*LensSummary, error) {
	lens, err := ParseLens(string(req.Lens))
	if err != nil {
		return nil, badRequest("contextnav: %s", err)
	}
	cat := src.catalog()
	if cat == nil {
		return nil, fmt.Errorf("contextnav: %s cannot count blocks", src.venue())
	}
	scope, err := newLensScope(ctx, src, cat, req.Where)
	if err != nil {
		return nil, err
	}
	ans := &LensSummary{
		Lens: lens, Where: scope.where, Tiles: []LensTile{},
		Files: len(scope.files), Filtered: scope.filtered,
		Unavailable: []string{}, Notes: []string{},
	}
	limit := req.Limit
	switch {
	case limit <= 0:
		limit = DefaultLensLimit
	case limit > MaxLensLimit:
		limit = MaxLensLimit
	}
	switch lens {
	case LensTerms:
		err = termsLens(ctx, src, scope, req, ans)
	case LensVoices:
		err = voicesLens(ctx, src, scope, ans)
	case LensPeople:
		err = peopleLens(ctx, src, scope, req, ans)
	case LensTime:
		err = timeLens(ctx, src, scope, req, ans)
		limit = MaxPeriods
	}
	if err != nil {
		return nil, err
	}
	ans.Total = len(ans.Tiles)
	if len(ans.Tiles) > limit {
		ans.Tiles = ans.Tiles[:limit]
		ans.Notes = append(ans.Notes, fmt.Sprintf("The %d largest of %d are listed; set a higher limit for more.", limit, ans.Total))
	}
	if scope.filtered && len(scope.files) == 0 {
		ans.Notes = append(ans.Notes, "No file matches every filter.")
	}
	return ans, nil
}

func newLensScope(ctx context.Context, src Sources, cat blockstore.Catalog, where []AxisFilter) (*lensScope, error) {
	s := &lensScope{space: src.Axes, where: []AxisFilter{}, byDoc: map[string]lensFile{}}
	for _, f := range where {
		f.Axis = normalizeGroup(f.Axis)
		if f.Axis == "" {
			return nil, badRequest("contextnav: a filter names an axis")
		}
		if !axisName.MatchString(f.Axis) {
			return nil, badRequest("contextnav: %q is not an axis name", f.Axis)
		}
		if f.Unset() && (f.Axis == GroupCollection || f.Axis == GroupFile) {
			return nil, badRequest("contextnav: every file has a %s, so %s= keeps nothing: name one", f.Axis, f.Axis)
		}
		s.where = append(s.where, f)
	}
	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
	if err != nil {
		return nil, err
	}
	files, err := sliceFiles(ctx, src, rows, s.where, src.Axes)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		lf := lensFile{collection: f.collection, document: f.document, blocks: f.blocks, translatable: f.translatable, coords: f.coords}
		s.files = append(s.files, lf)
		s.byDoc[f.document] = lf
	}
	if len(s.where) > 0 {
		s.filtered = true
		s.docs = make([]string, 0, len(files))
		for _, f := range files {
			s.docs = append(s.docs, f.document)
		}
		sort.Strings(s.docs)
	}
	return s, nil
}

// opInScope reports whether a context operation sits within the filters: its
// evidence names a file the scope holds, or, carrying none, its scope's
// coordinates sit within every filter on an axis.
func (s *lensScope) opInScope(r contextop.Record) bool {
	if !s.filtered {
		return true
	}
	for _, e := range r.Evidence {
		if e.Path != "" && s.contains(e.Path) {
			return true
		}
	}
	if len(r.Evidence) > 0 {
		return false
	}
	for _, f := range s.where {
		if f.Axis == GroupCollection || f.Axis == GroupFile {
			return false
		}
		v := r.Scope.Coordinates[f.Axis]
		if f.Unset() {
			if v != "" {
				return false
			}
			continue
		}
		if v == "" || !s.space.Contains(f.Axis, f.Value, v) {
			return false
		}
	}
	return true
}

// lensRecords reads the project's operations, or says why it cannot.
func lensRecords(ctx context.Context, src Sources) ([]contextop.Record, string, error) {
	log, ok := src.History.(OperationLog)
	if !ok || src.History == nil {
		return nil, capitalize(src.venue()) + " does not read its context operations here.", nil
	}
	records, err := log.LensRecords(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("contextnav: read the context operations: %w", err)
	}
	return records, "", nil
}

// ─── terms ──────────────────────────────────────────────────────

func termsLens(ctx context.Context, src Sources, scope *lensScope, req LensRequest, ans *LensSummary) error {
	ans.Size = "blocks"
	switch req.GroupBy {
	case "", "status":
		ans.GroupBy = req.GroupBy
	default:
		return badRequest("contextnav: the terms lens groups by status, not %q", req.GroupBy)
	}
	// Every status is listed when the lens is grouped, held or not.
	defer func() {
		if ans.GroupBy != "" && ans.Groups == nil {
			for _, v := range []string{TermGroupApproved, TermGroupSuggested, TermGroupForbidden, TermGroupNeverTranslate} {
				ans.Groups = append(ans.Groups, LensGroup{Value: v})
			}
		}
	}()
	if src.TermUses == nil {
		ans.Notes = append(ans.Notes, capitalize(src.venue())+" has no context graph to count term uses from.")
		return nil
	}
	if scope.filtered && len(scope.files) == 0 {
		return nil
	}
	tallies, err := src.TermUses.TermUseTallies(ctx, src.Scope, scope.docs)
	if err != nil {
		return fmt.Errorf("contextnav: count term uses: %w", err)
	}
	sort.SliceStable(tallies, func(i, j int) bool {
		if tallies[i].Blocks != tallies[j].Blocks {
			return tallies[i].Blocks > tallies[j].Blocks
		}
		return tallies[i].ConceptID < tallies[j].ConceptID
	})
	records, why, err := lensRecords(ctx, src)
	if err != nil {
		return err
	}
	if why != "" {
		ans.Unavailable = append(ans.Unavailable, "suggestions: "+why)
	}
	// The statuses come off the terms store for the concepts it holds; the
	// edges' own spelling statuses answer for the rest.
	if src.Concepts == nil {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("status: %s does not read its terms store here; each concept is graded by the spellings its uses reached for.", src.venue()))
	}
	spelled := map[string]string{}
	concepts := map[string]termtypes.Concept{}
	for i, t := range tallies {
		if src.Concepts == nil || i >= MaxLensLimit {
			break
		}
		c, ok, err := src.Concepts.GetConcept(ctx, t.ConceptID)
		if err != nil {
			return fmt.Errorf("contextnav: read concept %s: %w", t.ConceptID, err)
		}
		if !ok {
			continue
		}
		concepts[t.ConceptID] = c
		for _, term := range c.Terms {
			spelled[strings.ToLower(strings.TrimSpace(term.Text))] = t.ConceptID
		}
	}
	suggestions := map[string]int{}
	for _, r := range records {
		if r.Status != optypes.StatusSuggested || !scope.opInScope(r) {
			continue
		}
		rule, ok := r.Subject.Rule()
		if !ok {
			continue
		}
		id := rule.ConceptID
		if id == "" {
			id = spelled[strings.ToLower(strings.TrimSpace(rule.Term))]
		}
		if id == "" {
			id = spelled[strings.ToLower(strings.TrimSpace(rule.Replacement))]
		}
		if id != "" {
			suggestions[id]++
		}
	}
	groups := map[string]*LensGroup{}
	for _, t := range tallies {
		c, known := concepts[t.ConceptID]
		label := t.Term
		if known {
			if st := c.SourceTerm(src.SourceLocale); st != nil && st.Text != "" {
				label = st.Text
			} else if len(c.Terms) > 0 && c.Terms[0].Text != "" {
				label = c.Terms[0].Text
			}
		}
		tile := LensTile{
			Ref:   Ref{Kind: KindConcept, ID: t.ConceptID, Label: label},
			Group: conceptGroup(c, known, t, src.SourceLocale),
			Size:  t.Blocks,
			Uses:  t.Uses,
			Shade: LensShade{Breaks: new(t.Breaks)},
		}
		if records != nil {
			tile.Shade.Suggestions = new(suggestions[t.ConceptID])
		}
		g, ok := groups[tile.Group]
		if !ok {
			g = &LensGroup{Value: tile.Group}
			groups[tile.Group] = g
		}
		g.Tiles++
		g.Size += tile.Size
		ans.Tiles = append(ans.Tiles, tile)
	}
	if ans.GroupBy != "" {
		for _, v := range []string{TermGroupApproved, TermGroupSuggested, TermGroupForbidden, TermGroupNeverTranslate} {
			if g, ok := groups[v]; ok {
				ans.Groups = append(ans.Groups, *g)
			} else {
				ans.Groups = append(ans.Groups, LensGroup{Value: v})
			}
		}
		rank := map[string]int{TermGroupApproved: 0, TermGroupSuggested: 1, TermGroupForbidden: 2, TermGroupNeverTranslate: 3}
		sort.SliceStable(ans.Tiles, func(i, j int) bool { return rank[ans.Tiles[i].Group] < rank[ans.Tiles[j].Group] })
	}
	ans.Measures = append(ans.Measures, "Term uses are as of the last extraction.")
	if len(tallies) == 0 {
		ans.Notes = append(ans.Notes, "No block in this view uses a term the terms store holds.")
	}
	return nil
}

// conceptGroup grades a concept for the terms lens: never translate when the
// store marks it so, forbidden when every spelling in the source language is
// discouraged, suggested when its spellings are only proposed, and approved
// otherwise. A concept the store does not hold is graded by the spellings its
// uses reached for: forbidden when every use broke it.
func conceptGroup(c termtypes.Concept, known bool, t TermUseTally, source model.LocaleID) string {
	if !known {
		if t.Blocks > 0 && t.Breaks == t.Blocks {
			return TermGroupForbidden
		}
		return TermGroupApproved
	}
	if c.DoNotTranslate {
		return TermGroupNeverTranslate
	}
	var spellings []termtypes.Term
	if source != "" {
		for _, term := range c.Terms {
			if baseLanguage(term.Locale) == baseLanguage(source) {
				spellings = append(spellings, term)
			}
		}
	}
	if len(spellings) == 0 {
		spellings = c.Terms
	}
	if len(spellings) == 0 {
		return TermGroupApproved
	}
	discouraged, proposed := 0, 0
	for _, term := range spellings {
		switch {
		case term.Status.Discouraged():
			discouraged++
		case term.Status == model.TermProposed:
			proposed++
		}
	}
	switch {
	case discouraged == len(spellings):
		return TermGroupForbidden
	case proposed+discouraged == len(spellings):
		return TermGroupSuggested
	}
	return TermGroupApproved
}

// ─── voices ─────────────────────────────────────────────────────

// fileVoice is the voice governing a file: resolved per file where the venue
// resolves governance, else the voice its collection's placement binds.
func (s Sources) fileVoice(collection, document string) string {
	if r, ok := s.Coordinates.(FileVoiceResolver); ok && s.Coordinates != nil {
		return r.FileVoice(collection, document)
	}
	return s.placementOf(collection).Voice
}

func voicesLens(ctx context.Context, src Sources, scope *lensScope, ans *LensSummary) error {
	ans.Size = "blocks"
	type voiceTally struct {
		tile   *LensTile
		points map[string]bool
	}
	byVoice := map[string]*voiceTally{}
	voiceOf := map[string]string{}
	tally := func(name string) *voiceTally {
		v, ok := byVoice[name]
		if !ok {
			v = &voiceTally{tile: &LensTile{Ref: Ref{Kind: KindVoice, ID: name}}, points: map[string]bool{}}
			byVoice[name] = v
		}
		return v
	}
	for _, f := range scope.files {
		name := src.fileVoice(f.collection, f.document)
		voiceOf[f.document] = name
		if name == "" {
			continue
		}
		v := tally(name)
		v.tile.Size += f.blocks
		v.points[PointKey(f.coords["product"], f.coords["channel"])] = true
	}
	// A voice bound where the view holds no content still governs; it is
	// listed with nothing in it.
	if !scope.filtered {
		for _, p := range src.Placements {
			if p.Voice != "" {
				tally(p.Voice).points[p.Point()] = true
			}
		}
	}

	if src.FileChecks != nil {
		checks, err := src.FileChecks.FileChecks(ctx)
		if err != nil {
			return fmt.Errorf("contextnav: read the check tallies: %w", err)
		}
		failing := map[string]map[string]bool{}
		for _, v := range byVoice {
			v.tile.Shade.Findings, v.tile.Shade.FailingTone = new(0), new(0)
		}
		for _, c := range checks {
			name, ok := voiceOf[c.Document]
			if !ok || name == "" {
				continue
			}
			v := byVoice[name]
			*v.tile.Shade.Findings += c.Findings
			for _, r := range c.Rules {
				if r.Fails && strings.HasPrefix(r.Rule, "voice.") {
					if failing[name] == nil {
						failing[name] = map[string]bool{}
					}
					failing[name][r.Key] = true
				}
			}
		}
		for name, keys := range failing {
			*byVoice[name].tile.Shade.FailingTone = len(keys)
		}
		ans.Measures = append(ans.Measures, "findings count what the last check of each file found.")
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("findings and failing_tone: %s does not record a check per file.", src.venue()))
	}

	records, why, err := lensRecords(ctx, src)
	if err != nil {
		return err
	}
	if why != "" {
		ans.Unavailable = append(ans.Unavailable, "suggestions: "+why)
	} else {
		for _, v := range byVoice {
			v.tile.Shade.Suggestions = new(0)
		}
		for _, r := range records {
			if r.Status != optypes.StatusSuggested {
				continue
			}
			seen := map[string]bool{}
			for _, e := range r.Evidence {
				name := voiceOf[e.Path]
				if name == "" || seen[name] {
					continue
				}
				seen[name] = true
				*byVoice[name].tile.Shade.Suggestions++
			}
		}
	}

	for _, v := range byVoice {
		v.tile.Points = len(v.points)
		ans.Tiles = append(ans.Tiles, *v.tile)
	}
	sortLensTiles(ans.Tiles)
	governed := 0
	for _, f := range scope.files {
		if voiceOf[f.document] != "" {
			governed += f.blocks
		}
	}
	if total := sumBlocks(scope.files); governed < total {
		ans.Notes = append(ans.Notes, fmt.Sprintf("%d of %d blocks sit where no voice is bound.", total-governed, total))
	}
	if len(byVoice) == 0 {
		ans.Notes = append(ans.Notes, "No voice profile governs the content in this view.")
	}
	return nil
}

func sumBlocks(files []lensFile) int {
	n := 0
	for _, f := range files {
		n += f.blocks
	}
	return n
}

// ─── people ─────────────────────────────────────────────────────

// ActorKindOf reads the kind of actor a ledger names: an agent or a tool
// writes its kind first (optypes.Actor.String), and anyone else is a
// person.
func ActorKindOf(actor string) string {
	kind, _, _ := strings.Cut(actor, " ")
	switch optypes.ActorKind(kind) {
	case optypes.ActorAgent, optypes.ActorTool:
		return kind
	}
	return string(optypes.ActorPerson)
}

// lensActor names the actor of an operation the way the ledger names the
// actor of a decision: a person by name, an agent or a tool by its kind and
// name, without the session.
func lensActor(a optypes.Actor) string {
	if a.Kind == optypes.ActorPerson || a.Kind == "" {
		return a.Name
	}
	if a.Name == "" {
		return string(a.Kind)
	}
	return string(a.Kind) + " " + a.Name
}

func peopleLens(ctx context.Context, src Sources, scope *lensScope, req LensRequest, ans *LensSummary) error {
	ans.Size = "decisions"
	switch req.GroupBy {
	case "", "kind":
		ans.GroupBy = req.GroupBy
	default:
		return badRequest("contextnav: the people lens groups by kind, not %q", req.GroupBy)
	}
	people := map[string]*LensTile{}
	person := func(actor string) *LensTile {
		t, ok := people[actor]
		if !ok {
			t = &LensTile{Ref: personRef(actor), Group: ActorKindOf(actor)}
			people[actor] = t
		}
		return t
	}
	if src.DecisionTallies == nil {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("decisions: %s does not tally its decision ledger here.", src.venue()))
	} else if !scope.filtered || len(scope.files) > 0 {
		rows, err := src.DecisionTallies.DecisionTallies(ctx, DecisionTallyQuery{By: TallyByActor, Documents: scope.docs})
		if err != nil {
			return fmt.Errorf("contextnav: tally decisions: %w", err)
		}
		for _, r := range rows {
			if scope.filtered && !scope.contains(r.Document) {
				continue
			}
			person(r.Actor).Size += r.Decisions
		}
	}
	if src.Reviews != nil {
		for _, t := range people {
			t.Shade.Waiting = new(0)
		}
		if !scope.filtered || len(scope.files) > 0 {
			rows, err := src.Reviews.ReviewsWaiting(ctx, scope.docs)
			if err != nil {
				return fmt.Errorf("contextnav: count waiting reviews: %w", err)
			}
			for _, r := range rows {
				t := person(r.Assignee)
				if t.Shade.Waiting == nil {
					t.Shade.Waiting = new(0)
				}
				*t.Shade.Waiting += r.Reviews
			}
		}
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("waiting: %s assigns no reviews.", src.venue()))
	}
	records, why, err := lensRecords(ctx, src)
	if err != nil {
		return err
	}
	if why != "" {
		ans.Unavailable = append(ans.Unavailable, "suggestions: "+why)
	} else {
		suggested := map[string]int{}
		for _, r := range records {
			if r.Status == optypes.StatusSuggested && r.Subject.Kind != optypes.SubjectNone && scope.opInScope(r) {
				suggested[lensActor(r.Actor)]++
			}
		}
		for actor, n := range suggested {
			person(actor)
			people[actor].Shade.Suggestions = new(n)
		}
		for _, t := range people {
			if t.Shade.Suggestions == nil {
				t.Shade.Suggestions = new(0)
			}
			if src.Reviews != nil && t.Shade.Waiting == nil {
				t.Shade.Waiting = new(0)
			}
		}
	}
	groups := map[string]*LensGroup{}
	for _, t := range people {
		ans.Tiles = append(ans.Tiles, *t)
		g, ok := groups[t.Group]
		if !ok {
			g = &LensGroup{Value: t.Group}
			groups[t.Group] = g
		}
		g.Tiles++
		g.Size += t.Size
	}
	sortLensTiles(ans.Tiles)
	if ans.GroupBy != "" {
		for _, v := range []string{string(optypes.ActorPerson), string(optypes.ActorAgent), string(optypes.ActorTool)} {
			if g, ok := groups[v]; ok {
				ans.Groups = append(ans.Groups, *g)
			} else {
				ans.Groups = append(ans.Groups, LensGroup{Value: v})
			}
		}
		rank := map[string]int{string(optypes.ActorPerson): 0, string(optypes.ActorAgent): 1, string(optypes.ActorTool): 2}
		sort.SliceStable(ans.Tiles, func(i, j int) bool { return rank[ans.Tiles[i].Group] < rank[ans.Tiles[j].Group] })
	}
	if len(people) == 0 {
		ans.Notes = append(ans.Notes, "Nobody has recorded a decision or a suggestion in this view.")
	}
	return nil
}

// ─── time ───────────────────────────────────────────────────────

// opKind is the kind the time strip colours an operation by.
func opKind(k contextop.Kind) string {
	switch k {
	case contextop.KindObserve, contextop.KindSignal:
		return OpKindSuggestion
	case contextop.KindCheck, contextop.KindAttest:
		return OpKindCheck
	}
	return OpKindRule
}

// periodStart is the first instant of the period holding t, in UTC: the day,
// or the Monday of the ISO week.
func periodStart(t time.Time, period string) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	if period == PeriodWeek {
		offset := (int(day.Weekday()) + 6) % 7
		day = day.AddDate(0, 0, -offset)
	}
	return day
}

func periodStep(t time.Time, period string, n int) time.Time {
	if period == PeriodWeek {
		return t.AddDate(0, 0, 7*n)
	}
	return t.AddDate(0, 0, n)
}

func timeLens(ctx context.Context, src Sources, scope *lensScope, req LensRequest, ans *LensSummary) error {
	ans.Size = "operations"
	period := strings.ToLower(strings.TrimSpace(req.Period))
	switch period {
	case "", PeriodDay:
		period = PeriodDay
	case PeriodWeek:
	default:
		return badRequest("contextnav: a time strip is laid out by day or week, not %q", req.Period)
	}
	ans.Period = period
	n := req.Periods
	switch {
	case n <= 0 && period == PeriodWeek:
		n = DefaultWeeks
	case n <= 0:
		n = DefaultDays
	case n > MaxPeriods:
		n = MaxPeriods
	}
	until := req.Until
	if until.IsZero() {
		until = time.Now()
	}
	last := periodStart(until, period)
	first := periodStep(last, period, -(n - 1))
	slots := make([]*LensTile, n)
	index := map[string]int{}
	for i := range n {
		from := periodStep(first, period, i)
		to := periodStep(from, period, 1)
		id := from.Format(time.DateOnly)
		slots[i] = &LensTile{
			Ref:   Ref{Kind: KindPeriod, ID: id, Label: id},
			Kinds: map[string]int{},
			From:  &from, Until: &to,
		}
		index[id] = i
	}
	slotOf := func(t time.Time) *LensTile {
		if t.Before(first) {
			return nil
		}
		i, ok := index[periodStart(t, period).Format(time.DateOnly)]
		if !ok {
			return nil
		}
		return slots[i]
	}
	add := func(t time.Time, kind string, count int) {
		if s := slotOf(t); s != nil && count > 0 {
			s.Kinds[kind] += count
			s.Size += count
		}
	}

	if src.DecisionTallies == nil {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("decision: %s does not tally its decision ledger here.", src.venue()))
	} else if !scope.filtered || len(scope.files) > 0 {
		rows, err := src.DecisionTallies.DecisionTallies(ctx, DecisionTallyQuery{By: TallyByDay, Documents: scope.docs, Since: first})
		if err != nil {
			return fmt.Errorf("contextnav: tally decisions by day: %w", err)
		}
		for _, r := range rows {
			if scope.filtered && !scope.contains(r.Document) {
				continue
			}
			day, err := time.Parse(time.DateOnly, r.Day)
			if err != nil {
				continue
			}
			add(day, OpKindDecision, r.Decisions)
		}
	}
	records, why, err := lensRecords(ctx, src)
	if err != nil {
		return err
	}
	if why != "" {
		ans.Unavailable = append(ans.Unavailable, "rule, suggestion and check: "+why)
	}
	for _, r := range records {
		if r.At.Before(first) || !scope.opInScope(r) {
			continue
		}
		add(r.At, opKind(r.Kind), 1)
	}
	switch {
	case src.Pushes == nil:
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("push: %s records no pushes.", src.venue()))
	case scope.filtered:
		ans.Unavailable = append(ans.Unavailable,
			"push: a push is not placed on an axis; clear the filters to count pushes.")
	default:
		days, err := src.Pushes.PushDays(ctx, first)
		if err != nil {
			return fmt.Errorf("contextnav: count pushes: %w", err)
		}
		for _, d := range days {
			day, err := time.Parse(time.DateOnly, d.Day)
			if err != nil {
				continue
			}
			add(day, OpKindPush, d.Pushes)
		}
	}
	for _, s := range slots {
		ans.Tiles = append(ans.Tiles, *s)
	}
	ans.Measures = append(ans.Measures, "Periods are UTC days; a week starts on Monday.")
	return nil
}

// sortLensTiles orders tiles largest first, then by id, so a page boundary
// falls in the same place on every venue.
func sortLensTiles(tiles []LensTile) {
	sort.SliceStable(tiles, func(i, j int) bool {
		if tiles[i].Size != tiles[j].Size {
			return tiles[i].Size > tiles[j].Size
		}
		return tiles[i].Ref.ID < tiles[j].Ref.ID
	})
}
