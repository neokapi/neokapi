package server

// The review queue: everything in a workspace that waits for a decision the
// caller may make, as one list read a page at a time.
//
// An entry names what waits and where it is: its kind, the address of the
// passage it is about, who it waits for and one line. It carries no block and
// no document. A client reads the text with the passage routes and decides
// with the route of the entry's kind.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The kinds of entry the review queue holds, in the order it lists them: what
// governs the content before the content it governs.
const (
	queueChange = "change"
	// A suggestion is a question about the project's context log, a term or a
	// translation of a term proposed for the terms store, or a word rule that
	// repeated corrections suggest.
	queueSuggestion = "suggestion"
	// A conflict is a source text that changed on the server and in its file
	// to two different texts, or a block its file dropped after somebody
	// changed it on the server. HandleDecideConflict answers it.
	queueConflict    = "conflict"
	queueSource      = "source"
	queueTranslation = "translation"
)

var queueKinds = []string{queueChange, queueSuggestion, queueConflict, queueSource, queueTranslation}

const (
	queuePageDefault = 50
	queuePageMax     = 200
	// queueLineRunes is how much of a sentence an entry's line shows.
	queueLineRunes = 160
	// queueMinCorrections is how many times a person must make the same
	// correction before it is suggested as a rule.
	queueMinCorrections = 3
)

// queueEntry is one entry of the review queue.
type queueEntry struct {
	// ID names the entry within its kind: the change, the question
	// (questionKey), the correction, the conflict, the source proposal, or the
	// block and the language of a translation. It holds no text of the project.
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Project is the project the entry belongs to. A change or a correction
	// of the whole workspace has none.
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
	Stream      string `json:"stream,omitempty"`
	// Place is the passage the entry is about, the first where it is about
	// several. An entry that names none has no place. A suggestion's is the
	// one recorded with it, and its text can have changed since.
	Place *passage.Address `json:"place,omitempty"`
	// Line says in one line what waits.
	Line string `json:"line"`
	// Own marks a change the caller wrote and somebody else has to approve.
	// It is listed and not counted.
	Own bool `json:"own,omitempty"`
	// Mine marks an entry the caller wrote, by their user id, whoever decides
	// it.
	Mine bool `json:"mine,omitempty"`
	// Assignee is the member the entry is assigned to. Without one, anyone
	// who may decide it can.
	Assignee *ruleAssignee `json:"assignee,omitempty"`
	// State is where a change stands: draft, in_review or approved.
	State string `json:"state,omitempty"`
	// Outdated is set for a proposed change to the source that can't be
	// approved any more: the text has changed since (changed), already has the
	// wording (written), or is gone (gone).
	Outdated string `json:"outdated,omitempty"`
	// BlockID is the stored block of a translation, a source proposal or a
	// conflict, and Locale the translation's language.
	BlockID string `json:"block_id,omitempty"`
	Locale  string `json:"locale,omitempty"`
	// Term is the term a suggestion proposes for the terms store, and
	// Correction the word rule that corrections suggest. A suggestion with
	// neither is a question about the context log, which the Decide route
	// answers.
	Term       *queueTerm       `json:"term,omitempty"`
	Correction *queueCorrection `json:"correction,omitempty"`
	// Conflict is the two texts a conflict is about.
	Conflict *queueConflictTexts `json:"conflict,omitempty"`
	// At is when the entry began to wait, where that is recorded.
	At *time.Time `json:"at,omitempty"`
}

// queueTerm is a term proposed for the terms store.
type queueTerm struct {
	// Item names it on the context deck of the entry's project, which decides
	// it. A term of the whole workspace is decided in any project.
	Item contextop.ItemRef `json:"item"`
	// Text is the term in the project's own language, and Avoid the term it
	// takes the place of, for a proposed word rule.
	Text  string `json:"text"`
	Avoid string `json:"avoid,omitempty"`
	// Edit marks a proposed change to a term the project holds, OtherProject
	// one to a term of another project, and More is how many other terms the
	// same proposal writes.
	Edit         bool `json:"edit,omitempty"`
	OtherProject bool `json:"other_project,omitempty"`
	More         int  `json:"more,omitempty"`
	// Removes is a term the proposal takes out of the project, RemovesMore how
	// many others, and Links how many links between terms it writes. Text is
	// empty for a proposal that writes no term.
	Removes     string `json:"removes,omitempty"`
	RemovesMore int    `json:"removes_more,omitempty"`
	Links       int    `json:"links,omitempty"`
	// Translation is the term proposed in the entry's language.
	Translation string `json:"translation,omitempty"`
	Definition  string `json:"definition,omitempty"`
	// Blocks is how many blocks use the term, where that was counted.
	Blocks int `json:"blocks,omitempty"`
}

// queueCorrection is a word rule that repeated corrections suggest.
type queueCorrection struct {
	ProfileID   string `json:"profile_id"`
	Term        string `json:"term"`
	Replacement string `json:"replacement"`
	Dimension   string `json:"dimension"`
	Corrections int    `json:"corrections"`
}

type queueKindCount struct {
	Kind string `json:"kind"`
	// Waiting is what waits for the caller. A change of their own that waits
	// for somebody else is not counted.
	Waiting int `json:"waiting"`
}

type queueLocaleCount struct {
	Locale  string `json:"locale"`
	Waiting int    `json:"waiting"`
}

// queueCounts counts the whole queue under the request's filters, except that
// Kinds counts every kind the caller may decide, whichever the request asks
// for.
type queueCounts struct {
	Kinds []queueKindCount `json:"kinds"`
	// Languages counts the waiting translations by language.
	Languages []queueLocaleCount `json:"languages"`
}

type queueResponse struct {
	Entries []queueEntry `json:"entries"`
	// Counts comes with the first page.
	Counts *queueCounts `json:"counts,omitempty"`
	// Next reads the page after this one. Without it, this is the last.
	Next string `json:"next,omitempty"`
	// Pinned is the block set ?pinned= narrows the queue to.
	Pinned *pinnedReviewScope `json:"pinned,omitempty"`
}

// HandleReviewQueue answers one page of what waits for the caller's decision
// in the workspace. What they may not decide is left out before anything is
// counted. The query narrows it (parseQueueFilter).
//
// Translations, conflicts and source proposals are paged in the database by
// key, so an entry decided between two pages hides no other. Changes and
// suggestions are read whole.
//
// GET /:ws/review/queue
func (s *Server) HandleReviewQueue(c *echo.Context) error {
	if s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "content store not configured")
	}
	f, err := parseQueueFilter(c)
	if err != nil {
		return apiErr(c, http.StatusBadRequest, err.Error())
	}
	projects, err := s.queueProjects(c, f)
	if errors.Is(err, errAnswered) {
		return err
	}
	if err != nil {
		return serverErr(c, err)
	}
	if f.project != "" && len(projects) == 0 {
		return apiErr(c, http.StatusNotFound, "project not found")
	}
	out := queueResponse{Entries: []queueEntry{}}
	if f.pinned != "" {
		pin, handled, err := s.pinnedScopeIn(c, f.project, f.pinned)
		if handled || err != nil {
			return err
		}
		f.translations.ContentKeys, out.Pinned = pin.contentKeys(), pin
	}
	sections, err := s.queueSections(c, f, projects)
	if err != nil {
		return serverErr(c, err)
	}

	ctx := c.Request().Context()
	empty := map[int]bool{}
	if f.after == nil {
		if out.Counts, empty, err = countQueue(ctx, sections); err != nil {
			return serverErr(c, err)
		}
	}
	for i, sec := range sections {
		if len(out.Entries) >= f.limit {
			break
		}
		if empty[i] || !f.lists(sec.kind) {
			continue
		}
		var after []string
		if f.after != nil {
			switch order := slices.Compare(sec.place(), f.after.Section); {
			case order < 0:
				continue
			case order == 0:
				after = f.after.Key
				if !sec.follows(after) {
					return apiErr(c, http.StatusBadRequest, errQueueCursor.Error())
				}
			}
		}
		rows, err := sec.tracedRead(ctx, after, f.limit-len(out.Entries))
		if err != nil {
			return serverErr(c, err)
		}
		for _, r := range rows {
			out.Entries = append(out.Entries, r.entry)
		}
		if len(out.Entries) >= f.limit && len(rows) > 0 {
			out.Next = encodeQueueCursor(queueCursor{Section: sec.place(), Key: rows[len(rows)-1].key})
		}
	}
	return c.JSON(http.StatusOK, out)
}

// queueFilter is what a request asks of the queue.
type queueFilter struct {
	project, stream string
	kinds, locales  []string
	assignedTo      string
	// translations are the filters that hold for translations alone.
	translations platstore.PendingReviewQuery
	pinned       string
	after        *queueCursor
	limit        int
}

// onlyTranslations reports whether the request narrows the queue by what only
// a translation has.
func (f queueFilter) onlyTranslations() bool {
	return f.pinned != "" || f.translations.ItemName != "" || f.translations.CollectionID != nil || f.translations.CoAuthored != ""
}

var errQueueCursor = errors.New("the cursor cannot be read; start from the first page")

// lists reports whether the request asks for entries of kind.
func (f queueFilter) lists(kind string) bool {
	return len(f.kinds) == 0 || slices.Contains(f.kinds, kind)
}

// parseQueueFilter reads what the query asks of the queue.
//
// ?project= narrows it to one project, read on ?stream=. ?kind= and ?locale=
// are comma-separated lists; without ?locale= the languages are the ones the
// caller follows in each project (GET …/review/languages). ?assigned=me keeps
// the suggestions assigned to the caller.
//
// In one project, ?document=, ?collection= (empty for the documents in none),
// ?pinned= (a pinned collection's id) and ?written= (agent, or mine for the
// agent work the caller directed) narrow it to translations.
func parseQueueFilter(c *echo.Context) (queueFilter, error) {
	f := queueFilter{
		project: c.QueryParam("project"), stream: c.QueryParam("stream"),
		kinds: splitParam(c.QueryParam("kind")), locales: splitParam(c.QueryParam("locale")),
		limit: queuePageDefault,
	}
	for _, k := range f.kinds {
		if !slices.Contains(queueKinds, k) {
			return f, fmt.Errorf("kind %q is none of %s", k, strings.Join(queueKinds, ", "))
		}
	}
	switch v := c.QueryParam("assigned"); v {
	case "":
	case "me":
		f.assignedTo, _ = c.Get("user_id").(string)
		f.kinds = []string{queueSuggestion}
	default:
		return f, fmt.Errorf("assigned %q is not me", v)
	}
	f.pinned = strings.TrimSpace(c.QueryParam("pinned"))
	f.translations.ItemName = c.QueryParam("document")
	if c.QueryParams().Has("collection") {
		id := strings.TrimSpace(c.QueryParam("collection"))
		f.translations.CollectionID = &id
	}
	switch v := c.QueryParam("written"); v {
	case "":
	case platstore.CoAuthoredAgent, platstore.CoAuthoredMine:
		f.translations.CoAuthored = v
		f.translations.DirectedBy, _ = c.Get("user_id").(string)
	default:
		return f, fmt.Errorf("written %q is neither agent nor mine", v)
	}
	if f.onlyTranslations() {
		if f.project == "" {
			return f, errors.New("document, collection, pinned and written narrow one project; name it in project")
		}
		f.kinds = []string{queueTranslation}
	}
	// A limit of 0 asks for the counts alone.
	if v := c.QueryParam("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return f, fmt.Errorf("limit %q is no number of entries", v)
		}
		f.limit = min(n, queuePageMax)
	}
	if v := c.QueryParam("cursor"); v != "" {
		cur, err := decodeQueueCursor(v)
		if err != nil {
			return f, errQueueCursor
		}
		f.after = &cur
	}
	return f, nil
}

func splitParam(v string) []string {
	var out []string
	for part := range strings.SplitSeq(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// queueCursor is the last entry of a page: the section it came from and its
// key there.
type queueCursor struct {
	Section []string `json:"s"`
	Key     []string `json:"k"`
}

func encodeQueueCursor(cur queueCursor) string {
	raw, _ := json.Marshal(cur)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeQueueCursor(v string) (queueCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(v)
	if err != nil {
		return queueCursor{}, err
	}
	var cur queueCursor
	if err := json.Unmarshal(raw, &cur); err != nil {
		return queueCursor{}, err
	}
	if len(cur.Section) != queueSectionParts || len(cur.Key) == 0 {
		return queueCursor{}, errors.New("malformed cursor")
	}
	return cur, nil
}

// queueRow is an entry with its key, which orders the entries of its section.
type queueRow struct {
	entry queueEntry
	key   []string
}

// queueSection is the entries of one kind in one project, or in the whole
// workspace when project is nil.
type queueSection struct {
	kind    string
	project *queueProject
	// count is how many entries wait for the caller, by language for the
	// translations and under "" otherwise. listed adds the entries that wait
	// for somebody else.
	count func(ctx context.Context) (waiting map[string]int, listed int, err error)
	// read returns up to limit entries in key order, after a key when there
	// is one.
	read func(ctx context.Context, after []string, limit int) ([]queueRow, error)
	// follows reports whether key is one of the section's, which read takes.
	follows func(key []string) bool
}

// queueSpan traces one step of a request for the queue. A trace leaves the
// workspace, so a span holds the step and counts, and no text, name or id.
func queueSpan(ctx context.Context, step string) (context.Context, coreobserve.Span) {
	return coreobserve.Start(ctx, "review.queue", "review queue: "+step)
}

func (q queueSection) tracedCount(ctx context.Context) (waiting map[string]int, listed int, err error) {
	ctx, span := queueSpan(ctx, "count "+q.kind)
	defer func() {
		span.SetAttr("entries", strconv.Itoa(listed))
		span.End(err)
	}()
	return q.count(ctx)
}

func (q queueSection) tracedRead(ctx context.Context, after []string, limit int) (rows []queueRow, err error) {
	ctx, span := queueSpan(ctx, "read "+q.kind)
	defer func() {
		span.SetAttr("entries", strconv.Itoa(len(rows)))
		span.End(err)
	}()
	return q.read(ctx, after, limit)
}

const queueSectionParts = 3

// place orders the sections: by kind, then by the project's name.
func (q queueSection) place() []string {
	rank := strconv.Itoa(slices.Index(queueKinds, q.kind))
	if q.project == nil {
		return []string{rank, "", ""}
	}
	return []string{rank, strings.ToLower(q.project.Name), q.project.ID}
}

// countQueue counts every section, and names the ones with no entry.
func countQueue(ctx context.Context, sections []queueSection) (*queueCounts, map[int]bool, error) {
	out := &queueCounts{Kinds: []queueKindCount{}, Languages: []queueLocaleCount{}}
	kinds, locales, empty := map[string]int{}, map[string]int{}, map[int]bool{}
	for i, sec := range sections {
		waiting, listed, err := sec.tracedCount(ctx)
		if err != nil {
			return nil, nil, err
		}
		kinds[sec.kind] += 0
		for locale, n := range waiting {
			kinds[sec.kind] += n
			if sec.kind == queueTranslation {
				locales[locale] += n
			}
		}
		empty[i] = listed == 0
	}
	for _, k := range queueKinds {
		if n, ok := kinds[k]; ok {
			out.Kinds = append(out.Kinds, queueKindCount{Kind: k, Waiting: n})
		}
	}
	for l, n := range locales {
		out.Languages = append(out.Languages, queueLocaleCount{Locale: l, Waiting: n})
	}
	slices.SortFunc(out.Languages, func(a, b queueLocaleCount) int {
		return cmp.Or(cmp.Compare(b.Waiting, a.Waiting), cmp.Compare(a.Locale, b.Locale))
	})
	return out, empty, nil
}

// queueProject is a project of the queue: the caller's access to it, the
// stream read and the languages the request covers there.
type queueProject struct {
	*platstore.Project
	may    principal.Principal
	stream string
	// locales is the target languages the caller may review and the request
	// covers.
	locales []string
}

// governs reports whether the caller may decide some of the project's context.
func (p *queueProject) governs() bool {
	return (p.may.Project|p.may.Workspace)&governingPermissions != 0
}

// queueProjects lists the workspace's projects the caller may view, or the one
// the request names, by name. It answers a failed read of their permissions
// itself (errAnswered).
func (s *Server) queueProjects(c *echo.Context, f queueFilter) (out []*queueProject, err error) {
	ctx, span := queueSpan(c.Request().Context(), "find projects")
	defer func() {
		span.SetAttr("projects", strconv.Itoa(len(out)))
		span.End(err)
	}()
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	all, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return nil, err
	}
	// A request that names languages reads those, followed or not.
	followed := map[string][]string{}
	if fs, ok := platstore.FollowedLanguages(s.ContentStore); ok && len(f.locales) == 0 {
		if followed, err = fs.ListFollowedLanguages(ctx, userID); err != nil {
			return nil, err
		}
	}
	access, err := s.accessInView(c, slices.DeleteFunc(all, func(p *platstore.Project) bool {
		return p == nil || p.Archived || f.project != "" && p.ID != f.project
	}))
	if err != nil {
		return nil, err
	}
	for _, a := range access {
		p, may := a.Project, a.Caller
		q := &queueProject{Project: p, may: may, stream: cmp.Or(p.DefaultStream, "main")}
		if f.project != "" && f.stream != "" {
			q.stream = f.stream
		}
		if may.Project.Has(platauth.PermReview) {
			for _, l := range p.TargetLanguages {
				if may.ReachesLanguage(string(l)) && (len(f.locales) == 0 || slices.Contains(f.locales, string(l))) {
					q.locales = append(q.locales, string(l))
				}
			}
		}
		if len(f.locales) == 0 {
			if saved, ok := followed[p.ID]; ok {
				q.locales = keepFollowed(q.locales, saved)
			} else {
				q.locales = followedByDefault(q.locales)
			}
		}
		out = append(out, q)
	}
	slices.SortFunc(out, func(a, b *queueProject) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// queueSections lists the sections the caller may decide entries of, in queue
// order. A kind they can decide nowhere has none.
func (s *Server) queueSections(c *echo.Context, f queueFilter, projects []*queueProject) (out []queueSection, err error) {
	_, span := queueSpan(c.Request().Context(), "list sections")
	defer func() {
		span.SetAttr("sections", strconv.Itoa(len(out)))
		span.End(err)
	}()
	if f.onlyTranslations() {
		return s.translationSections(c, f, projects)
	}
	wsID, _ := c.Get("workspace_id").(string)
	terms := s.termDeciderOf(c, wsID)
	reviewer := sync.OnceValue(func() deckReviewer {
		rv := s.requestReviewer(c, wsID)
		rv.terms = terms
		return rv
	})
	proposed := s.proposedTerms(c, projects, terms, reviewer)
	changes, err := s.openChanges(c)
	if err != nil {
		return nil, err
	}
	if f.assignedTo == "" {
		sec, ok, err := s.changeSection(c, f, projects, changes)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, sec)
		}
		if sec, ok := s.correctionSection(c, proposed); ok {
			out = append(out, sec)
		}
	}
	for _, p := range projects {
		if p.governs() {
			out = append(out, s.suggestionSection(c, f, p, proposed, changes, reviewer))
		}
	}
	if f.assignedTo != "" {
		return out, nil
	}
	userID, _ := c.Get("user_id").(string)
	if store, ok := platstore.Capability[platstore.ConflictStore](s.ContentStore); ok {
		wsID, _ := c.Get("workspace_id").(string)
		names := sync.OnceValue(func() func(string) string { return s.feedMemberNames(c.Request().Context(), wsID) })
		name := func(userID string) string { return names()(userID) }
		for _, p := range projects {
			if p.may.Project.Has(platauth.PermEditSource) {
				out = append(out, s.conflictSection(p, store, userID, name))
			}
		}
	}
	for _, p := range projects {
		if kinds := p.sourceKinds(); len(kinds) > 0 && s.SourceProposalStore != nil {
			out = append(out, s.sourceSection(p, kinds, userID))
		}
	}
	translations, err := s.translationSections(c, f, projects)
	return append(out, translations...), err
}

// translationSections is the translations waiting in each project, narrowed by
// the filters that hold for translations alone.
func (s *Server) translationSections(c *echo.Context, f queueFilter, projects []*queueProject) ([]queueSection, error) {
	pager, ok := platstore.Capability[platstore.PendingReviewPager](s.ContentStore)
	if !ok {
		return nil, fmt.Errorf("content store %T cannot list the translations that wait for review", s.ContentStore)
	}
	var out []queueSection
	userID, _ := c.Get("user_id").(string)
	for _, p := range projects {
		if len(p.locales) == 0 {
			continue
		}
		exclude, err := sourceOnlyCollections(c.Request().Context(), s.ContentStore, p.ID, p.stream)
		if err != nil {
			return nil, err
		}
		q := f.translations
		q.ProjectID, q.Stream, q.Locales, q.ExcludeCollections = p.ID, p.stream, p.locales, exclude
		// What the caller self-reviewed waits for a peer, not for them.
		q.SelfReviewedBy = userID
		out = append(out, s.translationSection(p, pager, q))
	}
	return out, nil
}

// followsTime reports whether key is a time (sortTime) and an id.
func followsTime(key []string) bool {
	if len(key) != 2 {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, key[0])
	return err == nil
}

// heldRows is a section whose entries are read whole, once. Their keys are a
// time and an id.
func heldRows(kind string, p *queueProject, load func(ctx context.Context) ([]queueRow, error)) queueSection {
	var rows []queueRow
	var loaded bool
	all := func(ctx context.Context) ([]queueRow, error) {
		if loaded {
			return rows, nil
		}
		var err error
		if rows, err = load(ctx); err != nil {
			return nil, err
		}
		slices.SortStableFunc(rows, func(a, b queueRow) int { return slices.Compare(a.key, b.key) })
		loaded = true
		return rows, nil
	}
	return queueSection{
		kind: kind, project: p, follows: followsTime,
		count: func(ctx context.Context) (map[string]int, int, error) {
			rows, err := all(ctx)
			n := 0
			for _, r := range rows {
				if !r.entry.Own {
					n++
				}
			}
			return map[string]int{"": n}, len(rows), err
		},
		read: func(ctx context.Context, after []string, limit int) ([]queueRow, error) {
			rows, err := all(ctx)
			if err != nil {
				return nil, err
			}
			from := 0
			if after != nil {
				from = len(rows)
				if i := slices.IndexFunc(rows, func(r queueRow) bool { return slices.Compare(r.key, after) > 0 }); i >= 0 {
					from = i
				}
			}
			return rows[from:min(len(rows), from+limit)], nil
		},
	}
}

// changeSection is the workspace's open changes: the ones in review the caller
// may approve, the approved ones they may apply, and their own, which they
// follow until somebody else approves them. Someone who may do neither in the
// workspace, and governs the context of a project, has the section only while a
// change of their own waits. A change is read by who may view the workspace, and
// its author also reads it with the view of the project it was pushed from, the
// one project a change records. With a project named, a change another
// project's push brought is left out.
func (s *Server) changeSection(c *echo.Context, f queueFilter, projects []*queueProject, changes openChanges) (queueSection, bool, error) {
	approves, applies := hasPermission(c, platauth.PermManageVoice), hasPermission(c, platauth.PermManageTerms)
	views := hasPermission(c, platauth.PermViewContent)
	if s.KnowledgeStore == nil || !approves && !applies && !slices.ContainsFunc(projects, (*queueProject).governs) {
		return queueSection{}, false, nil
	}
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	decider := s.termDeciderOf(c, wsID)
	sec := heldRows(queueChange, nil, func(ctx context.Context) ([]queueRow, error) {
		open, err := changes(ctx)
		if err != nil {
			return nil, err
		}
		wrote := make(map[string]bool, len(open.list))
		for _, ch := range open.list {
			if wrote[ch.ID], err = s.wroteChange(ctx, ch, open.ops[ch.ID], userID); err != nil {
				return nil, err
			}
		}
		may, alone, err := s.changeApprovals(ctx, decider, wsID, userID, open, wrote)
		if err != nil {
			return nil, err
		}
		var rows []queueRow
		for _, ch := range open.list {
			from, _, _, pushed := knowledge.PushOriginOf(ch.Origin)
			if f.project != "" && pushed && from != f.project {
				continue
			}
			at := slices.IndexFunc(projects, func(p *queueProject) bool { return p.ID == from })
			if !views && at < 0 {
				continue
			}
			mine := wrote[ch.ID]
			if !views && !mine {
				continue
			}
			own := false
			switch ch.Status {
			case knowledge.ChangeSetDraft:
				if !mine || !applies {
					continue
				}
			case knowledge.ChangeSetApproved:
				if !applies {
					continue
				}
			default:
				own = mine && !alone[ch.ID]
				if !own && (!approves || !mine && !may[ch.ID]) {
					continue
				}
			}
			when := ch.CreatedAt
			if ch.SubmittedAt != nil {
				when = *ch.SubmittedAt
			}
			e := queueEntry{ID: ch.ID, Kind: queueChange, Line: queueLine(ch.Name), Own: own, Mine: mine, State: string(ch.Status), At: &when}
			// A project the caller may not view is not named.
			if at >= 0 {
				e.Project, e.ProjectName = from, projects[at].Name
			}
			rows = append(rows, queueRow{key: []string{sortTime(when), ch.ID}, entry: e})
		}
		return rows, nil
	})
	if approves || applies {
		return sec, true, nil
	}
	_, listed, err := sec.count(c.Request().Context())
	return sec, listed > 0, err
}

// heldChanges is the workspace's open changes.
type heldChanges struct {
	// list are the ones the caller may read.
	list []knowledge.OpenChange
	// ops are the operations of each change that releases some of a context
	// log, by the change's id, and released the log operations they name.
	ops      map[string][]knowledge.ChangeSetOp
	released map[string]bool
}

// openChanges reads the open changes, once for a request.
type openChanges func(ctx context.Context) (heldChanges, error)

func (s *Server) openChanges(c *echo.Context) (openChanges, error) {
	view, err := s.listInView(c)
	if err != nil {
		return nil, err
	}
	wsID, _ := c.Get("workspace_id").(string)
	wsSlug := c.Param("ws")
	var held heldChanges
	var loaded bool
	return func(ctx context.Context) (_ heldChanges, err error) {
		if loaded || s.KnowledgeStore == nil {
			return held, nil
		}
		ctx, span := queueSpan(ctx, "read changes")
		defer func() {
			span.SetAttr("changes", strconv.Itoa(len(held.list)))
			span.End(err)
		}()
		open, err := s.KnowledgeStore.ListOpenChanges(ctx, wsID)
		if err != nil {
			return held, err
		}
		read := heldChanges{list: open, ops: map[string][]knowledge.ChangeSetOp{}, released: map[string]bool{}}
		for _, ch := range open {
			if !ch.Releases {
				continue
			}
			stored, err := s.KnowledgeStore.ListOps(ctx, wsID, ch.ID)
			if err != nil {
				return held, err
			}
			read.ops[ch.ID] = changeSetOpValues(stored)
			releases, err := knowledge.LogReleases(read.ops[ch.ID])
			if err != nil {
				return held, err
			}
			for _, rel := range releases {
				for _, id := range rel.Ops {
					read.released[id] = true
				}
			}
		}
		// What waits in a change is taken out of the suggestions whoever may
		// read it, and the change itself is listed to those who may.
		sets := make([]*knowledge.ChangeSet, len(open))
		for i, ch := range open {
			sets[i] = ch.ChangeSet
		}
		inView, err := s.changeSetsIn(ctx, view, wsID, wsSlug, sets)
		if err != nil {
			return held, err
		}
		read.list = slices.DeleteFunc(open, func(ch knowledge.OpenChange) bool { return !inView(ch.ID) })
		held, loaded = read, true
		return held, nil
	}, nil
}

// wroteChange reports whether member is an author of the change, as the review
// of a change-set judges it: who opened it, who wrote its operations, and who
// sent what it releases (releaseAuthors). ops are the operations of a change
// that releases some.
func (s *Server) wroteChange(ctx context.Context, ch knowledge.OpenChange, ops []knowledge.ChangeSetOp, member string) (bool, error) {
	if member == "" {
		return false, nil
	}
	if slices.Contains(ch.Authors, member) {
		return true, nil
	}
	also, err := s.releaseAuthors(ctx, *ch.ChangeSet, ops)
	return slices.Contains(also, member), err
}

// waitingRules is a voice store that lists the word rules repeated corrections
// suggest.
type waitingRules interface {
	ListWaitingRules(ctx context.Context, workspaceID string, minCount int) ([]voice.WaitingRule, error)
}

// correctionSection is the word rules that repeated corrections suggest. They
// belong to a voice profile, which every project of the workspace shares.
// Keeping one writes the workspace's terms and the profile's decisions, so it
// takes both permissions. A rule already proposed for the terms store is
// listed there.
func (s *Server) correctionSection(c *echo.Context, proposed proposedTerms) (queueSection, bool) {
	rules, ok := s.VoiceStore.(waitingRules)
	if !ok || !hasPermission(c, platauth.PermManageTerms|platauth.PermManageVoice) {
		return queueSection{}, false
	}
	wsID, _ := c.Get("workspace_id").(string)
	return heldRows(queueSuggestion, nil, func(ctx context.Context) ([]queueRow, error) {
		waiting, err := rules.ListWaitingRules(ctx, wsID, queueMinCorrections)
		if err != nil {
			return nil, err
		}
		filed, err := proposed(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]queueRow, 0, len(waiting))
		for _, r := range waiting {
			if filed.claims(r) {
				continue
			}
			// The words stay out of the id and the key, which travel in
			// addresses.
			sum := sha256.Sum256([]byte(partjoin.NUL(r.ProfileID, r.Term, r.Replacement, string(r.Dimension))))
			id, since := hex.EncodeToString(sum[:8]), r.Since.UTC()
			rows = append(rows, queueRow{key: []string{sortTime(r.Since), id}, entry: queueEntry{
				ID: id, Kind: queueSuggestion, Line: queueLine(wordRuleLine(r.Term, r.Replacement)), At: &since,
				Correction: &queueCorrection{
					ProfileID: r.ProfileID, Term: r.Term, Replacement: r.Replacement,
					Dimension: string(r.Dimension), Corrections: r.Corrections,
				},
			}})
		}
		return rows, nil
	}), true
}

// suggestionSection is the project's suggestions the caller may decide: the
// questions about its context log and the terms somebody suggested,
// disagreements first, and then the terms proposed for the terms store. A
// question takes the permission of its
// subject, where the suggestion applies. One a member already answered, whose
// answer waits in an open change, is decided there and not listed again.
func (s *Server) suggestionSection(c *echo.Context, f queueFilter, p *queueProject, proposed proposedTerms, changes openChanges, reviewer func() deckReviewer) queueSection {
	userID, _ := c.Get("user_id").(string)
	sec := heldRows(queueSuggestion, p, func(ctx context.Context) ([]queueRow, error) {
		asked, err := s.tracedQuestions(ctx, p, userID)
		if err != nil {
			return nil, err
		}
		inChange, err := s.answeredInChange(ctx, p.ID, asked, changes)
		if err != nil {
			return nil, err
		}
		names := map[string]string{}
		documentAt := s.documentsByPath(p)
		var rows []queueRow
		for _, d := range asked.list {
			if !p.mayAnswer(d) || inChange(d) {
				continue
			}
			id, rank := questionKey(d), "1"
			if d.Kind == rulesview.DecisionDisagreement {
				rank = "0"
			}
			e := queueEntry{
				ID: id, Kind: queueSuggestion, Project: p.ID, ProjectName: p.Name, Stream: p.stream,
				Line: queueLine(cmp.Or(d.Sentence, d.Question)), Mine: asked.wrote(d, userID),
			}
			if d.Seen != nil && d.Seen.Path != "" {
				doc, err := documentAt(ctx, d.Seen.Path)
				if err != nil {
					return nil, err
				}
				if doc != "" {
					at := passage.At(doc, d.Seen.Unit, model.EditionKey{})
					e.Place = &at
				}
			}
			if a, ok := assignmentOf(d, asked.assigned); ok {
				name, _ := s.memberName(ctx, a.Assignee, names)
				e.Assignee = &ruleAssignee{ID: a.Assignee, Name: name, Me: a.Assignee == userID}
			}
			if f.assignedTo != "" && (e.Assignee == nil || e.Assignee.ID != f.assignedTo) {
				continue
			}
			rows = append(rows, queueRow{key: []string{rank, id}, entry: e})
		}
		if f.assignedTo != "" {
			return rows, nil
		}
		held, err := proposed(ctx)
		if err != nil {
			return nil, err
		}
		for _, w := range held.in[p.ID] {
			rows = append(rows, p.termRows(w, f.locales)...)
		}
		if len(held.suggested[p.ID].writes) == 0 {
			return rows, nil
		}
		suggested, err := s.suggestedTermRows(ctx, p, reviewer(), held, f.locales, slices.Collect(maps.Values(asked.records)))
		return append(rows, suggested...), err
	})
	// The key of a question, and of a term somebody suggested, is its rank and
	// its id, and that of a proposed term its rank, how many blocks use it, the
	// concept and the language.
	sec.follows = func(key []string) bool {
		switch key[0] {
		case "0", "1":
			return len(key) == 2
		case "2":
			return len(key) == 4
		}
		return false
	}
	return sec
}

// tracedQuestions is projectQuestions as a step of a request for the queue.
func (s *Server) tracedQuestions(ctx context.Context, p *queueProject, userID string) (asked waitingQuestions, err error) {
	ctx, span := queueSpan(ctx, "read questions")
	defer func() {
		span.SetAttr("records", strconv.Itoa(len(asked.records)))
		span.SetAttr("questions", strconv.Itoa(len(asked.list)))
		span.End(err)
	}()
	return s.projectQuestions(ctx, p.Project, p.may, userID)
}

// tracedSettled is settledBySuggestion as a step of a request for the queue. It
// reads the card of each write that can take the place of a proposal.
func (s *Server) tracedSettled(ctx context.Context, rv deckReviewer, wsID, wsSlug string, suggested suggestedByProject, waiting map[termproposal.Pair]bool) (settled map[termproposal.Pair]string, err error) {
	ctx, span := queueSpan(ctx, "read cards of suggested terms")
	defer func() {
		span.SetAttr("proposals", strconv.Itoa(len(waiting)))
		span.SetAttr("settled", strconv.Itoa(len(settled)))
		span.End(err)
	}()
	return s.settledBySuggestion(ctx, rv, wsID, wsSlug, suggested, waiting)
}

// waitingTerms is the concepts of the terms store that hold a proposal, by the
// project whose deck decides them, and the terms members suggested.
type waitingTerms struct {
	in map[string][]waitingTerm
	// rules are the word rules among them, by ruleKey.
	rules map[string]bool
	// suggested are the suggested writes in the logs of the workspace's
	// projects, and concepts those the writes name that the workspace holds.
	suggested suggestedByProject
	concepts  map[string]termtypes.Concept
	// projects are the projects the queue covers, in its order.
	projects []*queueProject
	// names caches the names of members.
	names map[string]string
}

// waitingTerm is a concept that asks the caller something: whether to keep it,
// when candidate, and what to call it in the languages of translations.
type waitingTerm struct {
	concept      termtypes.Concept
	candidate    bool
	translations []termproposal.Proposal
}

// proposedTerms reads the waiting terms, once for a request.
type proposedTerms func(ctx context.Context) (waitingTerms, error)

func ruleKey(profileID, avoid string) string {
	return partjoin.NUL(profileID, strings.ToLower(strings.TrimSpace(avoid)))
}

// claims reports whether a proposed term says it proposes the rule.
func (w waitingTerms) claims(r voice.WaitingRule) bool { return w.rules[ruleKey(r.ProfileID, r.Term)] }

// managesTerms reports whether the caller may answer a proposed term from the
// project's deck.
func (p *queueProject) managesTerms() bool {
	return p.may.Project.Has(platauth.PermManageTerms)
}

// asks is what a concept asks the caller in the project: what they may decide
// about it (termDecider.may), or a target term they may suggest a wording for
// and have not.
func (p *queueProject) asks(ctx context.Context, terms *termDecider, userID string, cp termtypes.Concept, held termproposal.Held) (waitingTerm, error) {
	out := waitingTerm{
		concept: cp, candidate: termcandidate.IsCandidate(cp, p.DefaultSourceLanguage), translations: held.Waiting(cp, p.DefaultSourceLanguage),
	}
	if !p.managesTerms() || !termscope.AppliesIn(cp, p.ID) || !out.candidate && len(out.translations) == 0 {
		return waitingTerm{}, nil
	}
	may, err := terms.may(ctx, p.ID, p.DefaultSourceLanguage, cp)
	switch {
	case err != nil || may == termNothing:
		return waitingTerm{}, err
	case may == termSuggests:
		out.candidate = false
		out.translations = slices.DeleteFunc(out.translations, func(tr termproposal.Proposal) bool { return tr.SuggestedBy(userID) })
	}
	return out, nil
}

// proposedTerms reads the concepts that hold a proposal, each under the first
// project where it asks the caller something, and the suggested writes of
// terms. A proposal that a suggested write settles is listed as that write.
func (s *Server) proposedTerms(c *echo.Context, projects []*queueProject, terms *termDecider, reviewer func() deckReviewer) proposedTerms {
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	var held waitingTerms
	var loaded bool
	return func(ctx context.Context) (_ waitingTerms, err error) {
		if loaded || s.wsStores == nil || !slices.ContainsFunc(projects, (*queueProject).managesTerms) {
			return held, nil
		}
		var concepts []termtypes.Concept
		ctx, span := queueSpan(ctx, "read proposed terms")
		defer func() {
			span.SetAttr("concepts", strconv.Itoa(len(concepts)))
			span.End(err)
		}()
		tb, err := s.wsStores.getTerms(ctx, c.Param("ws"))
		if err != nil {
			return held, fmt.Errorf("open the terms store: %w", err)
		}
		translations, err := s.TermProposals.In(ctx, wsID)
		if err != nil {
			return held, err
		}
		if q, ok := tb.(interface {
			ConceptsWith(ctx context.Context, status model.TermStatus, ids []string) ([]termtypes.Concept, error)
		}); ok {
			concepts, err = q.ConceptsWith(ctx, model.TermProposed, slices.Collect(maps.Keys(translations)))
		} else {
			concepts, err = tb.Concepts(ctx)
		}
		if err != nil {
			return held, fmt.Errorf("read the proposed terms: %w", err)
		}
		found := waitingTerms{in: map[string][]waitingTerm{}, rules: map[string]bool{}, projects: projects, names: map[string]string{}}
		waiting := map[termproposal.Pair]bool{}
		for _, cp := range concepts {
			for _, p := range projects {
				for _, tr := range translations.Waiting(cp, p.DefaultSourceLanguage) {
					waiting[tr.Pair] = true
				}
			}
		}
		if found.suggested, err = s.suggestedTerms(ctx, projects[0].Project, func(_ string, sg suggestedTerm) bool { return sg.touches(waiting) }); err != nil {
			return held, err
		}
		var settled map[termproposal.Pair]string
		if len(found.suggested) > 0 {
			if found.concepts, err = s.heldConcepts(ctx, c.Param("ws"), namedIn(found.suggested)); err != nil {
				return held, err
			}
			if settled, err = s.tracedSettled(ctx, reviewer(), wsID, c.Param("ws"), found.suggested, waiting); err != nil {
				return held, err
			}
		}
		for _, cp := range concepts {
			for _, p := range projects {
				w, err := p.asks(ctx, terms, userID, cp, translations)
				if err != nil {
					return held, err
				}
				w.translations = slices.DeleteFunc(w.translations, func(tr termproposal.Proposal) bool { return settled[tr.Pair] != "" })
				if !w.candidate && len(w.translations) == 0 {
					continue
				}
				found.in[p.ID] = append(found.in[p.ID], w)
				if rule, profile, ok := termcandidate.ClaimedRule(cp, p.DefaultSourceLanguage); ok {
					found.rules[ruleKey(profile, rule.Term)] = true
				}
				break
			}
		}
		held, loaded = found, true
		return held, nil
	}
}

// termRows is the entries of a concept that asks the caller something: the
// concept, when nobody has kept it, and the translations proposed for it in
// the languages the caller reaches. The terms most blocks use come first.
func (p *queueProject) termRows(w waitingTerm, locales []string) []queueRow {
	cp, source := w.concept, p.DefaultSourceLanguage
	term := queueTerm{Text: termcandidate.SourceText(cp, source), Definition: queueLine(cp.Definition)}
	if reach, ok := termcandidate.ReachOf(cp); ok {
		term.Blocks = reach.Blocks
	}
	var out []queueRow
	add := func(item contextop.ItemRef, line, locale string, term queueTerm) {
		term.Item = item
		at := cp.CreatedAt.UTC()
		out = append(out, queueRow{
			key: []string{"2", fmt.Sprintf("%010d", 1e9-min(term.Blocks, 1e9)), cp.ID, locale},
			entry: queueEntry{
				ID: item.ID, Kind: queueSuggestion, Project: p.ID, ProjectName: p.Name, Stream: p.stream,
				Line: queueLine(line), Locale: locale, Term: &term, At: &at,
			},
		})
	}
	if w.candidate {
		line, proposal := fmt.Sprintf("Add “%s” to the terms", term.Text), term
		if rule, _, ok := termcandidate.ClaimedRule(cp, source); ok {
			proposal.Text, proposal.Avoid = rule.Replacement, rule.Term
			line = wordRuleLine(rule.Term, rule.Replacement)
		}
		add(contextop.ItemRef{Kind: contextop.ItemConcept, ID: cp.ID}, line, "", proposal)
	}
	for _, tr := range w.translations {
		locale := string(tr.Locale)
		if !p.may.ReachesLanguage(locale) || len(locales) > 0 && !slices.Contains(locales, locale) {
			continue
		}
		proposal := term
		proposal.Translation = tr.Text
		add(termProposalItem(cp.ID, tr.Locale), fmt.Sprintf("Translate “%s” as “%s”", term.Text, tr.Text), locale, proposal)
	}
	return out
}

// wordRuleLine says a word rule in one line.
func wordRuleLine(avoid, use string) string {
	if use == "" {
		return fmt.Sprintf("Avoid “%s”", avoid)
	}
	return fmt.Sprintf("Write “%s”, not “%s”", use, avoid)
}

// mayAnswer reports whether the caller holds what an answer to the question
// takes, on the workspace for a voice or a rule that holds across it.
func (p *queueProject) mayAnswer(d rulesview.Decision) bool {
	need := governingPermission(d.Subject.Kind)
	// A voice belongs to the workspace, whichever project asks about it.
	if d.Scope.Level == contextop.LevelWorkspace || d.Voice != nil {
		return p.may.Workspace.Has(need)
	}
	return p.may.Project.Has(need) && p.may.Coordinates.Reaches(d.Scope.Coordinates)
}

// documentsByPath finds the stored document of the path a suggestion records,
// "" when the stream has none. It reads the names of the stream's documents
// once, for the first path asked.
func (s *Server) documentsByPath(p *queueProject) func(context.Context, string) (string, error) {
	var byPath map[string]string
	return func(ctx context.Context, path string) (string, error) {
		if byPath == nil {
			items, err := s.ContentStore.ListItems(ctx, p.ID, p.stream)
			if err != nil {
				return "", err
			}
			byPath = make(map[string]string, len(items))
			for _, it := range items {
				byPath[itemSourcePath(it)] = it.Name
			}
		}
		return byPath[path], nil
	}
}

// waitingQuestions is the questions waiting in a project's context log, who
// each is assigned to, and the records they were read from, by id, with who
// pushed each.
type waitingQuestions struct {
	list     []rulesview.Decision
	assigned map[string]platstore.ContextAssignment
	records  map[string]contextop.Record
	pushers  map[string]platstore.Pusher
}

// wrote reports whether member recorded the suggestion d asks about
// themselves: no agent or tool did for them, and nobody else pushed it. A
// question about several suggestions is nobody's own.
func (w waitingQuestions) wrote(d rulesview.Decision, member string) bool {
	by := w.pushers[d.ID]
	return member != "" && by.UserID == member && by.Tool == "" && w.records[d.ID].Actor.Kind == optypes.ActorPerson
}

// projectQuestions reads a project's questions as the member, who may do on
// the project what reader holds. A project whose context no push has bound has
// none.
func (s *Server) projectQuestions(ctx context.Context, p *platstore.Project, reader principal.Principal, userID string) (waitingQuestions, error) {
	var out waitingQuestions
	projectID := p.ID
	cos, ok := s.contextObjects()
	if !ok {
		return out, nil
	}
	key, err := cos.ContextKey(ctx, projectID)
	if err != nil || key == "" {
		return out, err
	}
	ledger, err := s.ContextLedger(ctx, projectID, LedgerMember{UserID: userID})
	if err != nil {
		return out, err
	}
	records, err := ledger.Records(ctx, contextop.Filter{})
	if err != nil {
		return out, err
	}
	if out.assigned, err = s.assignees(ctx, projectID); err != nil {
		return out, err
	}
	if _, _, out.pushers, err = s.contextLogs.project(projectID).readPushers(ctx, cos, projectID); err != nil {
		return out, err
	}
	waiting, err := s.waitingIn(ctx, reader, p, workspace.ProjectKey(key), records)
	if err != nil {
		return out, err
	}
	digest := rulesview.BuildDigest(rulesview.AllAsAsked(records, projectSourceLocale(p)), workspace.ProjectKey(key), time.Time{}, time.Now().UTC(), nil, waiting)
	out.list = rulesview.Questions(digest, records)
	out.records = make(map[string]contextop.Record, len(records))
	for _, r := range records {
		out.records[r.ID] = r
	}
	return out, nil
}

// answeredInChange reports, for a question of the project, whether an answer
// to it waits for review in an open change.
func (s *Server) answeredInChange(ctx context.Context, projectID string, asked waitingQuestions, changes openChanges) (func(rulesview.Decision) bool, error) {
	none := func(rulesview.Decision) bool { return false }
	if len(asked.list) == 0 {
		return none, nil
	}
	open, err := changes(ctx)
	if err != nil || len(open.released) == 0 {
		return none, err
	}
	var src deckSource
	if err := s.readWaiting(ctx, projectID, &src); err != nil {
		return none, err
	}
	return func(d rulesview.Decision) bool {
		waiting, _ := src.waitingForAny(answerIDs(d))
		return slices.ContainsFunc(waiting, func(op string) bool { return open.released[op] })
	}, nil
}

// sourceKinds is the kinds of source proposal the caller may decide: a change
// of the wording takes the permission to edit the source, and an approval the
// permission to review the source language.
func (p *queueProject) sourceKinds() []bstore.SourceProposalKind {
	var out []bstore.SourceProposalKind
	if p.may.Project.Has(platauth.PermEditSource) {
		out = append(out, bstore.SourceProposalTextFix, bstore.SourceProposalMarkDNT)
	}
	if p.may.Project.Has(platauth.PermReview) && p.may.ReachesLanguage(string(p.DefaultSourceLanguage)) {
		out = append(out, bstore.SourceProposalApprove)
	}
	return out
}

// sourceSection is the project's open proposals about its source.
func (s *Server) sourceSection(p *queueProject, kinds []bstore.SourceProposalKind, userID string) queueSection {
	return queueSection{
		kind: queueSource, project: p, follows: followsTime,
		count: func(ctx context.Context) (map[string]int, int, error) {
			byKind, err := s.SourceProposalStore.CountOpenByKind(ctx, p.ID, p.stream)
			n := 0
			for _, k := range kinds {
				n += byKind[k]
			}
			return map[string]int{"": n}, n, err
		},
		read: func(ctx context.Context, after []string, limit int) ([]queueRow, error) {
			var key *bstore.OpenProposalKey
			if after != nil {
				at, err := time.Parse(time.RFC3339Nano, after[0])
				if err != nil {
					return nil, err
				}
				key = &bstore.OpenProposalKey{CreatedAt: at, ID: after[1]}
			}
			open, err := s.SourceProposalStore.ListOpenAfter(ctx, p.ID, p.stream, kinds, key, limit)
			if err != nil {
				return nil, err
			}
			why, err := s.outdatedProposals(ctx, p.ID, open)
			if err != nil {
				return nil, err
			}
			rows := make([]queueRow, 0, len(open))
			for _, o := range open {
				at := passage.At(o.ItemName, cmp.Or(o.Unit, o.BlockID), model.EditionKey{})
				rows = append(rows, queueRow{
					key: []string{o.CreatedAt.UTC().Format(time.RFC3339Nano), o.ID},
					entry: queueEntry{
						ID: o.ID, Kind: queueSource, Project: p.ID, ProjectName: p.Name, Stream: p.stream,
						Place: &at, BlockID: o.BlockID, At: &o.CreatedAt, Mine: userID != "" && o.FinderUser == userID,
						Line: queueLine(cmp.Or(proposedWords(&o), o.OriginalSource)), Outdated: why[o.ID],
					},
				})
			}
			return rows, nil
		},
	}
}

// translationSection is the project's translations waiting for review, in
// document order. A page reads the blocks it names and no other.
func (s *Server) translationSection(p *queueProject, pager platstore.PendingReviewPager, q platstore.PendingReviewQuery) queueSection {
	return queueSection{
		kind: queueTranslation, project: p,
		follows: func(key []string) bool { return pendingKey(key) != nil },
		count: func(ctx context.Context) (map[string]int, int, error) {
			byLocale, err := pager.CountPendingReviewByLocale(ctx, q)
			n := 0
			for _, waiting := range byLocale {
				n += waiting
			}
			return byLocale, n, err
		},
		read: func(ctx context.Context, after []string, limit int) ([]queueRow, error) {
			refs, err := pager.PendingReviewAfter(ctx, q, pendingKey(after), limit)
			if err != nil || len(refs) == 0 {
				return nil, err
			}
			ids := make([]string, 0, len(refs))
			for _, r := range refs {
				if !slices.Contains(ids, r.BlockID) {
					ids = append(ids, r.BlockID)
				}
			}
			stored, err := s.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: p.ID, Stream: p.stream, IDs: ids})
			if err != nil {
				return nil, err
			}
			blocks := make(map[string]*model.Block, len(stored))
			for _, sb := range stored {
				if sb.Block != nil {
					blocks[sb.Block.ID] = sb.Block
				}
			}
			rows := make([]queueRow, 0, len(refs))
			for _, r := range refs {
				row := queueRow{
					key: []string{r.ItemName, strconv.Itoa(r.Position), r.BlockID, r.Locale},
					entry: queueEntry{
						ID: r.BlockID + "::" + r.Locale, Kind: queueTranslation,
						Project: p.ID, ProjectName: p.Name, Stream: p.stream,
						BlockID: r.BlockID, Locale: r.Locale,
					},
				}
				at := passage.At(r.ItemName, r.BlockID, model.Variant(model.LocaleID(r.Locale)))
				if b := blocks[r.BlockID]; b != nil {
					at.Block = change.BlockKey(b)
					row.entry.Line = queueLine(model.RunsDisplayText(b.SourceRuns()))
				}
				row.entry.Place = &at
				rows = append(rows, row)
			}
			return rows, nil
		},
	}
}

// pendingKey reads the key of a translation: its document, its position there,
// the block and the language. It is nil for a key that is none.
func pendingKey(key []string) *platstore.PendingReviewKey {
	if len(key) != 4 {
		return nil
	}
	position, err := strconv.Atoi(key[1])
	if err != nil {
		return nil
	}
	return &platstore.PendingReviewKey{ItemName: key[0], Position: position, BlockID: key[2], Locale: key[3]}
}

// queueLine is text as one line of the queue, cut where it is long.
func queueLine(text string) string {
	line := []rune(strings.Join(strings.Fields(text), " "))
	if len(line) <= queueLineRunes {
		return string(line)
	}
	return strings.TrimSpace(string(line[:queueLineRunes-1])) + "…"
}

// sortTime writes a time so that the text sorts as the time does.
func sortTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000000Z") }
