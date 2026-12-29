package server

// Decide on the server: the questions `kapi rules` asks about the suggestions
// waiting in a project's context ledger, answered by a signed-in member.
//
// core/rulesview builds the questions and fills in their counts, and
// host/screens shapes them, the same calls the desktop's Decide makes. This
// file reads the inputs from the server's stores: the ledger's records as the
// member sees them, the collections of the stream with the coordinates each
// one sits at, and the stream's source texts, read one at a time.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/screens"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// The answers a member gives to a question, as `kapi rules` names them.
const (
	ruleAnswerKeep  = "keep"
	ruleAnswerDrop  = "drop"
	ruleAnswerLater = "later"
)

// registerRulesDecideRoutes adds the Decide routes under the project group
// /:ws. The stream is the :ref segment, as the item routes take it.
func (s *Server) registerRulesDecideRoutes(g *echo.Group) {
	g.GET("/:id/rules/:ref/decide", s.HandleRulesDecideView)
	// The form is content, so it travels in the body and never in the URL,
	// which is logged.
	g.POST("/:id/rules/:ref/decide/consequence", s.HandleRulesDecideConsequence)
	// A tool's decision is admitted as a suggestion (admission).
	g.POST("/:id/rules/:ref/decide", s.HandleDecideRule)
	g.POST("/:id/rules/:ref/assign", s.HandleAssignRule)
	g.GET("/:id/rules/:ref/assignees", s.HandleRuleAssignees)
	g.GET("/:id/rules/:ref/kept", s.HandleKeptRules)
	g.GET("/context/queue", s.HandleContextQueue)
	g.GET("/review/queue", s.HandleReviewQueue)
	g.POST("/:id/context/uses", s.HandleContextUses)
}

// decideState is what every Decide call reads once: the project, its key,
// its ledger, the records as the member sees them, and the places a rule's
// scope is read against.
type decideState struct {
	project *platstore.Project
	// wsSlug is the slug of the request's workspace, whose stores have the
	// project's terms.
	wsSlug  string
	stream  string
	key     workspace.ProjectKey
	member  LedgerMember
	reader  optypes.Actor
	ledger  *contextop.Ledger
	records []contextop.Record
	byID    map[string]contextop.Record
	// waiting says which of the suggestions a person is asked about.
	waiting rulesview.Waiting
	places  rulesview.Places
	// items are the stream's items, and collectionOf names the collection
	// each item's path sits in.
	items        []*platstore.Item
	collectionOf map[string]string
	coordinates  map[string]map[string]string
	// settings are the project settings the last push brought, nil for none.
	settings *project.KapiProject
	// also are further projects whose logs get the answer (contextLog.also).
	also []admission.Project
}

// errNoProject reports a project id the content store does not hold.
var errNoProject = errors.New("project not found")

// decideState reads a project for a Decide call made by the request's
// member.
func (s *Server) decideState(c *echo.Context) (*decideState, error) {
	if s.ContentStore == nil {
		return nil, errors.New("content store not configured")
	}
	cos, ok := s.contextObjects()
	if !ok {
		return nil, errors.New("context objects not configured")
	}
	ctx := c.Request().Context()
	pid := projectParam(c)
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil {
		return nil, noSuchProject(err)
	}
	member := s.ledgerMemberOf(c)
	st := &decideState{
		project: proj,
		wsSlug:  c.Param("ws"),
		stream:  streamParamWithProject(c, proj),
		member:  member,
		reader:  optypes.Actor{Kind: optypes.ActorPerson, Name: s.ledgerName(ctx, member.UserID)},
		byID:    map[string]contextop.Record{},
		places:  rulesview.Places{Space: axis.Space{}},
	}
	raw, err := cos.ContextKey(ctx, pid)
	if err != nil {
		return nil, err
	}
	st.key = workspace.ProjectKey(raw)
	if st.ledger, err = s.ContextLedger(ctx, pid, member); err != nil {
		return nil, err
	}
	if st.key != "" {
		records, rerr := st.ledger.Records(ctx, contextop.Filter{})
		if rerr != nil {
			return nil, rerr
		}
		st.records = rulesview.SeenBy(records, st.reader)
		if st.waiting, err = s.waitingIn(ctx, member.admissionPrincipal(pid), proj, st.key, st.records); err != nil {
			return nil, err
		}
	}
	for _, r := range st.records {
		st.byID[r.ID] = r
	}
	if err := st.readPlaces(ctx, s.ContentStore); err != nil {
		return nil, err
	}
	return st, nil
}

// readPlaces reads the stream's collections and items, and the coordinates each
// sits at. The project settings the last push brought say where a file sits,
// which can be a place of its own inside its collection, and where the project
// itself does. Without them a file sits where the push stored its collection,
// and the project at the coordinates every collection shares. A collection the
// workspace owns declares no point, and its files sit at the project's own. The
// default one holds what is in no named collection, so its files go by their
// folders.
func (st *decideState) readPlaces(ctx context.Context, cs platstore.ContentStore) error {
	collections, err := cs.ListCollections(ctx, st.project.ID, st.stream)
	if err != nil {
		return err
	}
	settings, err := platstore.GovernanceProject(ctx, cs, st.project.ID, st.stream)
	if err != nil {
		return err
	}
	st.settings = settings
	byID := map[string]*platstore.Collection{}
	var root map[string]string
	first := true
	for _, col := range collections {
		if col == nil || col.Name == "" {
			continue
		}
		byID[col.ID] = col
		if !venue.IsRecipeOwned(col.Owner) {
			continue
		}
		st.places.Collections = append(st.places.Collections, rulesview.Place{Name: col.Name, Coordinates: maps.Clone(col.Context)})
		if first {
			root, first = maps.Clone(col.Context), false
			continue
		}
		maps.DeleteFunc(root, func(axis, value string) bool { return col.Context[axis] != value })
	}
	if settings != nil {
		st.places.Space, root = settings.AxisSpace(), contextnav.ProjectFileCoordinates(settings, "", "")
	}
	st.places.Root = root
	if st.items, err = cs.ListItems(ctx, st.project.ID, st.stream); err != nil {
		return err
	}
	st.collectionOf = map[string]string{}
	st.coordinates = map[string]map[string]string{}
	for _, it := range st.items {
		path := itemSourcePath(it)
		place := rulesview.Place{Name: path, Coordinates: root}
		if col, ok := byID[it.CollectionID]; ok {
			if !col.IsDefault {
				place.Collection = col.Name
			}
			if venue.IsRecipeOwned(col.Owner) {
				st.collectionOf[path], place.Coordinates = col.Name, col.Context
			}
		}
		if settings != nil {
			place.Coordinates = contextnav.ProjectFileCoordinates(settings, st.collectionOf[path], path)
		}
		st.places.Files = append(st.places.Files, place)
		st.coordinates[path] = place.Coordinates
	}
	return nil
}

// itemSourcePath is the path a person knows an item's content by: the file
// it was lifted out of, or the item's own name.
func itemSourcePath(it *platstore.Item) string {
	if p := it.Properties[platstore.ItemPropSourcePath]; p != "" {
		return p
	}
	return it.Name
}

// itemFor is the item doc names: by its name, or by the file its content was
// lifted out of, which is the path a checkout and the project's screens have.
func itemFor(items []*platstore.Item, doc string) *platstore.Item {
	for _, name := range []func(*platstore.Item) string{func(it *platstore.Item) string { return it.Name }, itemSourcePath} {
		for _, it := range items {
			if name(it) == doc {
				return it
			}
		}
	}
	return nil
}

// collectionFor names the collection a path sits in, for the digest. A
// stream with no named collection has none.
func (st *decideState) collectionFor() func(string) string {
	if len(st.places.Collections) == 0 {
		return nil
	}
	return func(path string) string { return st.collectionOf[path] }
}

// questions reads the suggestions waiting as questions, without counts.
func (st *decideState) questions() []rulesview.Decision {
	if st.key == "" {
		return []rulesview.Decision{}
	}
	digest := rulesview.BuildDigest(rulesview.AllAsAsked(st.records, st.language()), st.key, time.Time{}, time.Now().UTC(), st.collectionFor(), st.waiting)
	return rulesview.Questions(digest, st.records)
}

// maxSeenFiles is how many files are read to show where the suggestions were
// seen before they are counted.
const maxSeenFiles = 50

// placed reads the questions without their counts, each with the place it was
// seen in, for which it reads the files of the first maxSeenFiles. A question
// seen in another file has its place when it is counted.
func (st *decideState) placed(ctx context.Context, cs platstore.ContentStore) ([]rulesview.Decision, error) {
	questions := st.questions()
	var wanted rulesview.Wanted
	for _, d := range questions {
		for _, path := range rulesview.WantedBy([]rulesview.Decision{d}).Files {
			if len(wanted.Files) < maxSeenFiles && !slices.Contains(wanted.Files, path) {
				wanted.Files = append(wanted.Files, path)
			}
		}
	}
	source := rulesview.NewSource(wanted)
	if !wanted.Empty() {
		var err error
		if source, _, err = st.read(ctx, cs, wanted); err != nil {
			return nil, err
		}
	}
	for i := range questions {
		counter := st.counter(source)
		if files := rulesview.WantedBy(questions[i : i+1]).Files; len(files) > 0 && !slices.Contains(wanted.Files, files[0]) {
			counter.Source = nil
		}
		counter.Place(&questions[i])
	}
	return questions, nil
}

// source is the source text the questions are counted over: every block of the
// files they were seen in, and in every other file the blocks that may write
// one of their wordings. To find them every text of the stream is read, so
// members who ask the same at the same moment share one read (sharedReads), and
// what it found stays for the next count (keptSources).
func (st *decideState) source(ctx context.Context, s *Server, questions ...rulesview.Decision) (*rulesview.Source, error) {
	wanted := rulesview.WantedBy(questions)
	if wanted.Empty() {
		return rulesview.NewSource(wanted), nil
	}
	places, err := json.Marshal([]any{st.itemPaths(), st.coordinates})
	if err != nil {
		return nil, err
	}
	points := sha256.Sum256(places)
	key, err := json.Marshal([]any{st.project.ID, st.stream, wanted, points})
	if err != nil {
		return nil, err
	}
	read := func(ctx context.Context) (*keptSource, error) { return st.keptOrRead(ctx, s, wanted, points) }
	got, joined, err := s.sourceReads.do(ctx, string(key), read)
	if err != nil {
		return nil, err
	}
	if joined {
		mark, err := s.ContentStore.SourceTextMark(ctx, st.texts(got.wanted))
		if err != nil {
			return nil, err
		}
		if mark != got.mark {
			// A read under way now began after this one ended, and so after the
			// caller asked.
			if got, _, err = s.sourceReads.do(ctx, string(key), read); err != nil {
				return nil, err
			}
		}
	}
	return got.source, nil
}

// keptOrRead answers with what is kept of the stream when the stream's texts
// are still those and it holds what is wanted, and reads them otherwise.
func (st *decideState) keptOrRead(ctx context.Context, s *Server, wanted rulesview.Wanted, points [32]byte) (*keptSource, error) {
	stream := sourceStream{project: st.project.ID, stream: st.stream}
	// Without a wording only some documents are read, which is soon done and
	// takes nobody's place.
	whole := len(wanted.Words) > 0
	if was := s.keptSources.of(stream); was != nil && was.points == points && (whole || was.wanted.Covers(wanted)) {
		mark, err := s.ContentStore.SourceTextMark(ctx, st.texts(was.wanted))
		if err != nil {
			return nil, err
		}
		if mark == was.mark {
			if was.wanted.Covers(wanted) {
				return was, nil
			}
			wanted = was.wanted.With(wanted)
		}
	}
	source, mark, err := st.read(ctx, s.ContentStore, wanted)
	if err != nil {
		return nil, err
	}
	got := &keptSource{source: source, mark: mark, wanted: wanted, points: points}
	if whole {
		s.keptSources.keep(stream, got)
	}
	return got, nil
}

// itemPaths is the path each of the stream's items is known by, by its name.
func (st *decideState) itemPaths() map[string]string {
	paths := make(map[string]string, len(st.items))
	for _, it := range st.items {
		paths[it.Name] = itemSourcePath(it)
	}
	return paths
}

// texts names the texts of the stream that are read to find what is wanted.
func (st *decideState) texts(wanted rulesview.Wanted) platstore.SourceTextQuery {
	query := platstore.SourceTextQuery{ProjectID: st.project.ID, Stream: st.stream}
	if len(wanted.Words) == 0 {
		// A wording may stand in any file, and a file's own text in it alone.
		query.Items = []string{}
		for _, it := range st.items {
			if slices.Contains(wanted.Files, itemSourcePath(it)) {
				query.Items = append(query.Items, it.Name)
			}
		}
	}
	return query
}

// read reads what is wanted of the stream's source, each block with its address
// and the path and coordinates of its item's point, and the mark of the texts
// it went through. They are read one at a time, and those nobody wants are not
// kept.
func (st *decideState) read(ctx context.Context, cs platstore.ContentStore, wanted rulesview.Wanted) (*rulesview.Source, platstore.SourceMark, error) {
	out, paths := rulesview.NewSource(wanted), st.itemPaths()
	mark, err := cs.EachSourceText(ctx, st.texts(wanted), func(t platstore.SourceText) error {
		if path, listed := paths[t.ItemName]; listed {
			out.Add(rulesview.Block{
				Path: path, Coordinates: st.coordinates[path], Text: t.Text,
				Doc: t.ItemName, Key: cmp.Or(t.SourceID, t.ID), Name: t.Name,
			})
		}
		return nil
	})
	return out, mark, err
}

// counter counts over source where the project's places say a rule applies.
func (st *decideState) counter(source *rulesview.Source) rulesview.Counter {
	return rulesview.Counter{Space: st.places.Space, Applies: st.places.Applies, Source: source, Language: st.language()}
}

// language is the one the project is written in, as the rules it keeps are
// written (admission).
func (st *decideState) language() model.LocaleID { return projectSourceLocale(st.project) }

// offering is counter with what it needs to offer the other forms of a rule's
// words: the words that the project's terms or another question have already.
func (st *decideState) offering(ctx context.Context, s *Server, source *rulesview.Source, questions []rulesview.Decision) (rulesview.Counter, error) {
	counter := st.counter(source)
	words := rulesview.WordsToLookUp(questions, counter.Language)
	if len(words) == 0 {
		return counter, nil
	}
	var concepts []termtypes.Concept
	if s.wsStores != nil {
		tb, err := s.wsStores.getProjectTerms(ctx, st.wsSlug, st.project.ID)
		if err != nil {
			return counter, fmt.Errorf("open the project's terms: %w", err)
		}
		if concepts, err = termscope.ConceptsSpelled(ctx, tb, words); err != nil {
			return counter, fmt.Errorf("read the project's terms: %w", err)
		}
	}
	counter.Known = rulesview.Known(concepts, questions)
	return counter, nil
}

// counted reads the questions and fills in their counts from the stream's
// blocks.
func (st *decideState) counted(ctx context.Context, s *Server) ([]rulesview.Decision, error) {
	questions := st.questions()
	source, err := st.source(ctx, s, questions...)
	if err != nil {
		return nil, err
	}
	counter, err := st.offering(ctx, s, source, questions)
	if err != nil {
		return nil, err
	}
	for i := range questions {
		counter.Fill(&questions[i])
	}
	return questions, nil
}

// find returns the question id belongs to and the option it names: id is a
// suggestion's own, one side's of a disagreement, or that of a record that
// says the same again. The option is -1 for a suggestion's own id.
func find(questions []rulesview.Decision, id string) (rulesview.Decision, int, bool) {
	if id == "" {
		return rulesview.Decision{}, -1, false
	}
	for _, d := range questions {
		if d.ID == id || slices.Contains(d.Others, id) {
			return d, -1, true
		}
		for i, o := range d.Options {
			if o.ID == id || slices.Contains(o.Others, id) {
				return d, i, true
			}
		}
	}
	return rulesview.Decision{}, -1, false
}

// answerIDs are the ids of every record an answer to a question settles:
// those it answers to, and those that say the same again.
func answerIDs(d rulesview.Decision) []string {
	ids := append(questionIDs(d), d.Others...)
	for _, o := range d.Options {
		ids = append(ids, o.Others...)
	}
	return ids
}

// questionIDs are the ids a question answers to: the suggestion's, or each
// side's of a disagreement.
func questionIDs(d rulesview.Decision) []string {
	if d.ID != "" {
		return []string{d.ID}
	}
	ids := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		if o.ID != "" {
			ids = append(ids, o.ID)
		}
	}
	return ids
}

// established is every rule in force the ledger holds for the project: term
// rules and notes a person kept or the evidence settled, newest first. An edit
// of a voice is no rule: the voice says what it changed.
func (st *decideState) established() []contextop.Record {
	var out []contextop.Record
	for _, r := range st.records {
		if r.Project != st.key || !r.Kind.Bears() || r.Provenance() || r.VoiceWrite() || !r.Established || !r.Status.Answers() {
			continue
		}
		if r.Subject.Kind != optypes.SubjectTerm && r.Subject.Kind != optypes.SubjectNote {
			continue
		}
		out = append(out, r)
	}
	return out
}

// counts are the rules the ledger holds in force, the suggestions waiting and
// the rules that hold in only part of the project.
func (st *decideState) counts() (rules, suggested, narrowed int) {
	for _, r := range st.established() {
		rules++
		if _, part := st.places.Applies(r.Scope); part {
			narrowed++
		}
	}
	return rules, st.waiting.Count(), narrowed
}

// assignees reads who each question is assigned to, by suggestion id.
func (s *Server) assignees(ctx context.Context, projectID string) (map[string]platstore.ContextAssignment, error) {
	out := map[string]platstore.ContextAssignment{}
	as, ok := platstore.ContextAssignments(s.ContentStore)
	if !ok {
		return out, nil
	}
	list, err := as.ListContextAssignments(ctx, projectID)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		out[a.SuggestionID] = a
	}
	return out, nil
}

// questionKey is the id a question's assignment is held under: the
// suggestion's own, or for a disagreement the smallest of its sides' ids,
// which stays the same however the sides are ordered.
func questionKey(d rulesview.Decision) string {
	ids := questionIDs(d)
	if len(ids) == 0 {
		return ""
	}
	return slices.Min(ids)
}

// assignmentOf is the assignment a question holds: the one under
// questionKey, or else one under another of its sides or of the records that
// say the same, in id order. A question can hold one under another side when it
// was assigned before it gained an older side; the next assignment moves it to
// questionKey.
func assignmentOf(d rulesview.Decision, assigned map[string]platstore.ContextAssignment) (platstore.ContextAssignment, bool) {
	if a, ok := assigned[questionKey(d)]; ok && a.Assignee != "" {
		return a, true
	}
	for _, id := range slices.Sorted(slices.Values(answerIDs(d))) {
		if a, ok := assigned[id]; ok && a.Assignee != "" {
			return a, true
		}
	}
	return platstore.ContextAssignment{}, false
}

// assigneeOf is the member a question is assigned to, by name, and the
// member's user id, which tells a reader the questions that are theirs.
func (s *Server) assigneeOf(ctx context.Context, d rulesview.Decision, assigned map[string]platstore.ContextAssignment) (*screentypes.ContextActorDTO, string) {
	a, ok := assignmentOf(d, assigned)
	if !ok {
		return nil, ""
	}
	who := screentypes.ContextActorDTO{Kind: string(optypes.ActorPerson), Name: s.personName(ctx, a.Assignee)}
	return &who, a.Assignee
}

// ruleAssignee is one member a question can be assigned to. Name is empty
// for a member with no name to show.
type ruleAssignee struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Me marks the member who asked.
	Me bool `json:"me,omitempty"`
}

// errCannotDecide is the refusal of an assignee who holds no permission that
// governs a rule in the project.
const errCannotDecide = "That member cannot decide here"

// projectDeciders lists the members of the project's workspace whose
// permissions on the project, resolved as a request of theirs would be,
// include one that governs a rule, by name. Without an auth store there are
// no members to list, and ok is false.
func (s *Server) projectDeciders(c *echo.Context, proj *platstore.Project) (out []ruleAssignee, ok bool, err error) {
	if s.AuthStore == nil {
		return nil, false, nil
	}
	ctx := c.Request().Context()
	me, _ := c.Get("user_id").(string)
	members, err := s.AuthStore.ListMembers(ctx, proj.WorkspaceID)
	if err != nil {
		return nil, true, err
	}
	out = []ruleAssignee{}
	for _, m := range members {
		if m == nil || m.UserID == "" {
			continue
		}
		p, _ := s.resolvePrincipal(ctx, principal.Request{
			UserID: m.UserID, ProjectID: proj.ID, WorkspaceID: proj.WorkspaceID, Role: m.Role,
		})
		if p.Project&governingPermissions == 0 {
			continue
		}
		out = append(out, ruleAssignee{ID: m.UserID, Name: s.personName(ctx, m.UserID), Me: m.UserID == me})
	}
	slices.SortStableFunc(out, func(a, b ruleAssignee) int { return strings.Compare(a.Name, b.Name) })
	return out, true, nil
}

// HandleRuleAssignees answers GET /:ws/:id/rules/:ref/assignees with the
// members a question of the project can be assigned to: those whose
// permissions on it govern a rule. Only a member who governs a rule there
// may read it, as only such a member assigns.
func (s *Server) HandleRuleAssignees(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if p, _ := principalOf(c); p.Project&governingPermissions == 0 {
		return s.denyLacking(c, governingPermissions)
	}
	proj, err := s.requestProject(c)
	if err != nil {
		return err
	}
	out, _, err := s.projectDeciders(c, proj)
	if err != nil {
		return serverErr(c, err)
	}
	if out == nil {
		out = []ruleAssignee{}
	}
	return c.JSON(http.StatusOK, out)
}

// decideError answers an error reading a Decide call's state.
func decideError(c *echo.Context, err error) error {
	if errors.Is(err, errNoProject) {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: "project not found"})
	}
	return serverErr(c, err)
}

// HandleRulesDecideView answers GET /:ws/:id/rules/:ref/decide with every
// question waiting for a decision (screentypes.RulesDecideViewDTO), each option
// counted over the stream's blocks. The count reads every text of the stream, so
// ?counts=false answers without it: each question with the place it was seen in,
// marked uncounted, for a page that shows it before the counts are there.
func (s *Server) HandleRulesDecideView(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	var questions []rulesview.Decision
	if c.QueryParam("counts") == "false" {
		questions, err = st.placed(ctx, s.ContentStore)
	} else {
		questions, err = st.counted(ctx, s)
	}
	if err != nil {
		return countErr(c, err)
	}
	assigned, err := s.assignees(ctx, st.project.ID)
	if err != nil {
		return serverErr(c, err)
	}
	out := screentypes.RulesDecideViewDTO{
		Project:     string(st.key),
		ProjectName: st.project.Name,
		Decisions:   []screentypes.RuleDecisionDTO{},
	}
	out.Rules, out.Suggested, out.Narrowed = st.counts()
	proposers, err := s.proposers(ctx, st, questions)
	if err != nil {
		return serverErr(c, err)
	}
	for _, d := range questions {
		dto := screens.RuleDecisionFrom(d)
		dto.Assignee, dto.AssigneeID = s.assigneeOf(ctx, d, assigned)
		dto.ProposedBy = proposers[d.ID]
		for i, o := range dto.Options {
			dto.Options[i].ProposedBy = proposers[o.ID]
		}
		out.Decisions = append(out.Decisions, dto)
	}
	return c.JSON(http.StatusOK, out)
}

// countErr answers for a count that did not come to its end. A page ends its
// request when the reader goes on before the count is there, and that is no
// failure of the server.
func countErr(c *echo.Context, err error) error {
	if errors.Is(c.Request().Context().Err(), context.Canceled) {
		return c.NoContent(statusClientClosed)
	}
	return serverErr(c, err)
}

// proposers are the members whose decision on a question waits for review, by
// the id of the suggestion they decided: a rule a teammate already kept is
// asked about until someone approves it.
func (s *Server) proposers(ctx context.Context, st *decideState, questions []rulesview.Decision) (map[string][]screentypes.ContextActorDTO, error) {
	var ids []string
	for _, d := range questions {
		ids = append(ids, questionIDs(d)...)
	}
	waiting, err := s.waitingOn(ctx, st, ids...)
	if err != nil {
		return nil, err
	}
	out := map[string][]screentypes.ContextActorDTO{}
	for id, w := range waiting {
		for _, userID := range w.senders {
			out[id] = append(out[id], s.memberActor(ctx, userID))
		}
	}
	return out, nil
}

// memberActor is the member userID as a screen names them.
func (s *Server) memberActor(ctx context.Context, userID string) screentypes.ContextActorDTO {
	return screentypes.ContextActorDTO{Kind: string(optypes.ActorPerson), Name: s.personName(ctx, userID)}
}

// waitingDecision is what waits for review to settle one suggestion: the
// operations, and the user ids of the members who sent them.
type waitingDecision struct{ ops, senders []string }

// waitingOn is what waits for review to settle each of the suggestions ids.
// A suggestion nobody decided is absent. A decision on a record that says the
// same again counts for the suggestion.
func (s *Server) waitingOn(ctx context.Context, st *decideState, ids ...string) (map[string]waitingDecision, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var src deckSource
	if err := s.readWaiting(ctx, st.project.ID, &src); err != nil || len(src.waiting) == 0 {
		return nil, err
	}
	out := map[string]waitingDecision{}
	for _, id := range ids {
		if ops, senders := src.waitingForAny(st.waiting.IDs(id)); len(ops) > 0 {
			out[id] = waitingDecision{ops: ops, senders: senders}
		}
	}
	return out, nil
}

// ruleConsequenceRequest is the body of POST
// /:ws/:id/rules/:ref/decide/consequence.
type ruleConsequenceRequest struct {
	// ID is the id of the suggestion or of one side of a disagreement, and Form
	// is the form to write, for a name.
	ID   string `json:"id"`
	Form string `json:"form"`
	// WordForms are the other forms of the rule's words the person left in, and
	// none when it is empty. Absent, the answer is for the words alone, with
	// the forms to offer.
	WordForms []screentypes.FormOfferDTO `json:"word_forms"`
}

// HandleRulesDecideConsequence answers POST
// /:ws/:id/rules/:ref/decide/consequence with what keeping the suggestion id
// names does (screentypes.RuleConsequenceDTO), with form as the one to write
// for a name, or with the other forms of its words the person left in: the
// sentence rulesview.Counter.Consequence writes, counted over the stream's
// blocks, where a check then reports it, and the forms to offer. It records
// nothing.
func (s *Server) HandleRulesDecideConsequence(c *echo.Context) error {
	var req ruleConsequenceRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	questions := st.questions()
	d, option, ok := find(questions, req.ID)
	if !ok {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("no suggestion %s waits for a decision", contextop.ShortID(req.ID))})
	}
	if d.Kind != rulesview.DecisionName && req.Form != "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "only a name takes a form of its own"})
	}
	source, err := st.source(ctx, s, d)
	if err != nil {
		return countErr(c, err)
	}
	counter, err := st.offering(ctx, s, source, questions)
	if err != nil {
		return serverErr(c, err)
	}
	kept := counter.Consequence(d, option, req.Form, screens.AcceptedForms(req.WordForms))
	return c.JSON(http.StatusOK, screens.ConsequenceFrom(kept))
}

// wordFormsAnswer is what a keep says about the other forms of the rule's words
// that the question showed. A client from before the offer sends neither field,
// and the rule is then kept for its words alone, with the forms still offered.
type wordFormsAnswer struct {
	// WordForms are the forms the person accepted, each as it was shown.
	WordForms []screentypes.FormOfferDTO `json:"word_forms,omitempty"`
	// Exact is set when the person left out a form that was shown, so none is
	// offered again.
	Exact bool `json:"exact,omitempty"`
}

func (a wordFormsAnswer) answer() rulesview.FormAnswer {
	return rulesview.FormAnswer{Forms: screens.AcceptedForms(a.WordForms), Exact: a.Exact}
}

// ruleDecideRequest is the body of POST /:ws/:id/rules/:ref/decide.
type ruleDecideRequest struct {
	// ID names the suggestion, or for a disagreement the side a keep
	// chooses.
	ID string `json:"id"`
	// Answer is "keep", "drop" or "later".
	Answer string `json:"answer"`
	// Form is the form a kept name says to write. Empty keeps the form the
	// suggestion names.
	Form string `json:"form,omitempty"`
	wordFormsAnswer
	// Revision is the revision of a change to a voice that a keep accepts, as
	// the question carried it (rulesview.VoiceQuestion). Another one is refused
	// with 409.
	Revision string `json:"revision,omitempty"`
}

// decideRefusal is a decision the ledger is not asked to record, with the
// status it is answered with.
type decideRefusal struct {
	status int
	code   string
	msg    string
}

func (e *decideRefusal) Error() string { return e.msg }

// HandleDecideRule answers POST /:ws/:id/rules/:ref/decide: one answer to one
// question, recorded through the project's context ledger as the signed-in
// member. A keep records a keep of the suggestion, with the form a name
// writes; a keep of one side of a disagreement drops every rival side first;
// a drop records a drop of the suggestion, or of every side. "Later" records
// nothing. The member needs the permission the subject's kind takes
// (governingPermission) over the coordinates the suggestion holds at. The
// records of one answer are written together or not at all.
func (s *Server) HandleDecideRule(c *echo.Context) error {
	var req ruleDecideRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	if st.key == "" {
		return c.JSON(http.StatusConflict, ErrorResponse{Error: ErrNoContextKey.Error()})
	}
	d, option, ok := find(st.questions(), req.ID)
	if !ok {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("no suggestion %s waits for a decision", contextop.ShortID(req.ID))})
	}
	out := screentypes.RuleDecideResultDTO{Answer: req.Answer}
	var plan []contextop.Record
	switch req.Answer {
	case ruleAnswerLater:
		out.Later = len(questionIDs(d))
		return c.JSON(http.StatusOK, out)
	case ruleAnswerKeep:
		if d.Voice != nil {
			if err := d.Voice.Shown(req.Revision); err != nil {
				return c.JSON(http.StatusConflict, ErrorResponse{Error: err.Error()})
			}
		}
		plan, err = st.keepPlan(d, option, req.Form, req.answer())
	case ruleAnswerDrop:
		plan, err = st.dropPlan(d)
	default:
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: fmt.Sprintf("answer %q is none of keep, drop and later", req.Answer)})
	}
	if refusal, ok := errors.AsType[*decideRefusal](err); ok {
		return c.JSON(refusal.status, ErrorResponse{Error: refusal.msg, Code: refusal.code})
	}
	if err != nil {
		return serverErr(c, err)
	}
	// The answer settles what teammates proposed about the question, so that
	// is read before it is recorded.
	proposed, err := s.waitingOn(ctx, st, questionIDs(d)...)
	if err != nil {
		return serverErr(c, err)
	}
	if len(proposed) > 0 || d.Voice != nil || st.decidesTerm(plan) {
		if st.member, err = s.memberEverywhere(c, st.member); err != nil {
			return err
		}
	}
	var recorded recordedPlan
	if d.Voice != nil {
		recorded, err = s.recordVoiceAnswer(ctx, st, plan, *d.Voice, req.Answer == ruleAnswerKeep)
	} else {
		recorded, err = s.recordPlan(ctx, st, plan)
	}
	if err != nil {
		if d.Voice != nil {
			if refused, ok := refuseVoiceAnswer(c, err); ok {
				return refused
			}
		}
		if errors.Is(err, ErrOutsideReach) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
		}
		if errors.Is(err, contextop.ErrRefused) {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error()})
		}
		return serverErr(c, err)
	}
	if req.Answer == ruleAnswerKeep {
		recorded.proposers = proposed[st.waiting.ID(req.ID)].senders
	}
	for _, r := range plan {
		if len(r.Because) > 0 {
			// It says the same again, and the answer counts once.
			continue
		}
		switch r.Kind {
		case contextop.KindKeep:
			out.Kept++
		case contextop.KindDrop:
			out.Dropped++
		}
	}
	s.emitDecidedContext(c, st, req.ID, recorded)
	if recorded.tookEffect() {
		var answered []string
		for _, w := range proposed {
			answered = append(answered, w.ops...)
		}
		s.settleAnswered(ctx, st.project.WorkspaceID, admission.Project{ID: st.project.ID, Key: st.key}, st.member.admissionPrincipal(st.project.ID), answered)
		return c.JSON(http.StatusOK, out)
	}
	// The answer stands as a suggestion. What waits is read again, because
	// admission judged the answer against what waited then. The answer is
	// recorded, so a failed read leaves what was read before it.
	if now, err := s.waitingOn(ctx, st, questionIDs(d)...); err == nil {
		proposed = now
	}
	var senders []string
	for _, id := range slices.Sorted(maps.Keys(proposed)) {
		senders = append(senders, proposed[id].senders...)
	}
	for _, userID := range othersThan(c, senders) {
		out.ProposedBy = append(out.ProposedBy, s.memberActor(ctx, userID))
	}
	return c.JSON(http.StatusOK, out)
}

// keepPlan is the records a keep of option of d writes: for a disagreement, a
// drop of every rival side that still answers and a keep of the chosen side;
// otherwise a keep of the suggestion, which edits a name to write form. forms is
// the answer about the other forms of the rule's words.
func (st *decideState) keepPlan(d rulesview.Decision, option int, form string, forms rulesview.FormAnswer) ([]contextop.Record, error) {
	if d.Kind == rulesview.DecisionDisagreement {
		if option < 0 || option >= len(d.Options) {
			option = d.Chosen
		}
		chosen, ok := st.byID[d.Options[option].ID]
		if !ok {
			return nil, fmt.Errorf("the ledger holds no operation %s", d.Options[option].ID)
		}
		if !chosen.Status.Answers() {
			return nil, &decideRefusal{status: http.StatusConflict, msg: fmt.Sprintf("operation %s is %s: record it again to choose it", chosen.Short, chosen.Status)}
		}
		var plan []contextop.Record
		for _, id := range chosen.ContestedBy {
			rival, ok := st.byID[id]
			if !ok || !rival.Kind.Bears() || !rival.Status.Answers() {
				continue
			}
			plan = append(plan, st.record(contextop.KindDrop, rival))
		}
		keep := st.record(contextop.KindKeep, chosen)
		keep.Scope = chosen.Scope
		if kept, changed := rulesview.AsKept(chosen, st.recordsOf(d.Options[option].Others), st.language()); changed {
			keep.Subject, chosen.Subject = kept.Subject, kept.Subject
		}
		if answered, changed := rulesview.WithForms(chosen.Subject, st.language(), forms); changed {
			keep.Subject = answered
		}
		return append(append(plan, keep), st.settleOthers(chosen, d.Options[option].Others)...), nil
	}
	target, ok := st.byID[d.ID]
	if !ok {
		return nil, fmt.Errorf("the ledger holds no operation %s", d.ID)
	}
	switch {
	case target.Status == optypes.StatusContested && !target.Established && !target.ContestedByEvidence():
		return nil, &decideRefusal{status: http.StatusConflict, msg: fmt.Sprintf("operation %s cannot be kept yet: it is contested", target.Short)}
	case !target.Status.Answers():
		return nil, &decideRefusal{status: http.StatusConflict, msg: fmt.Sprintf("operation %s is %s: record it again to keep it", target.Short, target.Status)}
	}
	if form == "" && option >= 0 && option < len(d.Options) {
		form = d.Options[option].Form
	}
	keep := st.record(contextop.KindKeep, target)
	keep.Scope = target.Scope
	if kept, changed := rulesview.AsKept(target, st.recordsOf(d.Others), st.language()); changed {
		keep.Subject, target.Subject = kept.Subject, kept.Subject
	}
	if rule, ok := target.Subject.Rule(); ok && form != "" && form != rule.Replacement {
		if edited, changed := rulesview.EditSubject(target.Subject, form, nil); changed {
			keep.Subject, target.Subject = edited, edited
		}
	}
	if answered, changed := rulesview.WithForms(target.Subject, st.language(), forms); changed {
		keep.Subject = answered
	}
	return append([]contextop.Record{keep}, st.settleOthers(target, d.Others)...), nil
}

// recordsOf are the records of ids that the log holds.
func (st *decideState) recordsOf(ids []string) []contextop.Record {
	var out []contextop.Record
	for _, id := range ids {
		if r, ok := st.byID[id]; ok {
			out = append(out, r)
		}
	}
	return out
}

// settleOthers is the records that settle others, which say the same as the
// suggestion an answer is given to: each is set aside and names it.
func (st *decideState) settleOthers(answered contextop.Record, others []string) []contextop.Record {
	var plan []contextop.Record
	for _, id := range others {
		if again, ok := st.byID[id]; ok && again.Status.Answers() {
			drop := st.record(contextop.KindDrop, again)
			drop.Because = []string{answered.ID}
			plan = append(plan, drop)
		}
	}
	return plan
}

// dropPlan is the records a drop of d writes: a drop of the suggestion, or of
// every side of a disagreement, and of what says the same again.
func (st *decideState) dropPlan(d rulesview.Decision) ([]contextop.Record, error) {
	var plan []contextop.Record
	for _, id := range questionIDs(d) {
		target, ok := st.byID[id]
		if !ok {
			return nil, fmt.Errorf("the ledger holds no operation %s", id)
		}
		if !target.Status.Answers() {
			return nil, &decideRefusal{status: http.StatusConflict, msg: fmt.Sprintf("operation %s is already %s", target.Short, target.Status)}
		}
		plan = append(plan, st.record(contextop.KindDrop, target))
		plan = append(plan, st.settleOthers(target, st.waiting.Others(id))...)
	}
	return plan, nil
}

// record is a keep or a drop of target by the member.
func (st *decideState) record(kind contextop.Kind, target contextop.Record) contextop.Record {
	return contextop.Record{
		Actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: st.reader.Name},
		Kind:    kind,
		Target:  target.ID,
		Project: target.Project,
	}
}

// governs refuses a decision about a subject of kind at point that the
// member's permissions or coordinates do not cover.
func (m LedgerMember) governs(kind optypes.SubjectKind, point map[string]string) error {
	need := governingPermission(kind)
	if !m.Permissions.Has(need) {
		return fmt.Errorf("deciding this needs the %s permission", need)
	}
	if !m.Reach.Reaches(point) {
		return fmt.Errorf("this suggestion applies at %s, outside the coordinates you hold (%s)",
			describePoint(point), describeReach(m.Reach))
	}
	return nil
}

// ruleAssignRequest is the body of POST /:ws/:id/rules/:ref/assign. A null
// or empty UserID removes the assignment.
type ruleAssignRequest struct {
	ID     string  `json:"id"`
	UserID *string `json:"user_id"`
}

// ruleAssignment is what an assignment holds now.
type ruleAssignment struct {
	ID       string                       `json:"id"`
	Assignee *screentypes.ContextActorDTO `json:"assignee"`
	// AssigneeID is the assigned member's user id.
	AssigneeID string `json:"assignee_id,omitempty"`
}

// HandleAssignRule answers POST /:ws/:id/rules/:ref/assign: it assigns the
// question id names to a member, or to no one. An assignment is team
// workflow and records nothing in the ledger. It needs the permission
// deciding the question needs.
func (s *Server) HandleAssignRule(c *echo.Context) error {
	var req ruleAssignRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
	}
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	as, ok := platstore.ContextAssignments(s.ContentStore)
	if !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "assignments not configured"})
	}
	ctx := c.Request().Context()
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	d, _, ok := find(st.questions(), req.ID)
	if !ok {
		return c.JSON(http.StatusNotFound, ErrorResponse{Error: fmt.Sprintf("no suggestion %s waits for a decision", contextop.ShortID(req.ID))})
	}
	for _, id := range questionIDs(d) {
		side := st.byID[id]
		if err := st.member.governs(side.Subject.Kind, side.Scope.Coordinates); err != nil {
			return c.JSON(http.StatusForbidden, ErrorResponse{Error: err.Error(), Code: contextOutsideReachCode})
		}
	}
	assignee := ""
	if req.UserID != nil {
		assignee = *req.UserID
	}
	if assignee != "" {
		deciders, listed, derr := s.projectDeciders(c, st.project)
		if derr != nil {
			return serverErr(c, derr)
		}
		if listed && !slices.ContainsFunc(deciders, func(m ruleAssignee) bool { return m.ID == assignee }) {
			return c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Error: errCannotDecide})
		}
	}
	// One question holds one assignment, under questionKey whichever side
	// the request names: another side's assignment of the same disagreement
	// goes.
	key := questionKey(d)
	for _, id := range answerIDs(d) {
		if id == key {
			continue
		}
		if err := as.AssignContextSuggestion(ctx, platstore.ContextAssignment{ProjectID: st.project.ID, SuggestionID: id}); err != nil {
			return serverErr(c, err)
		}
	}
	if err := as.AssignContextSuggestion(ctx, platstore.ContextAssignment{
		ProjectID: st.project.ID, SuggestionID: key, Assignee: assignee,
		AssignedBy: st.member.UserID, AssignedAt: time.Now().UTC(),
	}); err != nil {
		return serverErr(c, err)
	}
	out := ruleAssignment{ID: req.ID}
	if assignee != "" {
		out.Assignee, out.AssigneeID = s.assigneeOf(ctx, d, map[string]platstore.ContextAssignment{key: {Assignee: assignee}})
	}
	return c.JSON(http.StatusOK, out)
}

// HandleKeptRules answers GET /:ws/:id/rules/:ref/kept with every rule in
// force the project's ledger holds (screentypes.KeptRuleDTO), newest first, each
// with who put it in force and when, as the member sees them.
func (s *Server) HandleKeptRules(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	st, err := s.decideState(c)
	if err != nil {
		return decideError(c, err)
	}
	acts := rulesview.Acts(st.records, st.byID)
	type kept struct {
		dto screentypes.KeptRuleDTO
		at  time.Time
	}
	var rules []kept
	for _, r := range st.established() {
		who, at := keptBy(r, acts[r.ID])
		applies, _ := st.places.Applies(r.Scope)
		rules = append(rules, kept{at: at, dto: screentypes.KeptRuleDTO{
			Kind:    keptKind(r.Subject),
			Rule:    rulesview.Sentence(r.Subject),
			From:    keptFrom(r),
			Applies: applies,
			KeptBy:  screens.ActorFrom(who),
			KeptAt:  at.UTC().Format(time.RFC3339),
		}})
	}
	slices.SortStableFunc(rules, func(a, b kept) int { return b.at.Compare(a.at) })
	out := make([]screentypes.KeptRuleDTO, 0, len(rules))
	for _, k := range rules {
		out = append(out, k.dto)
	}
	return c.JSON(http.StatusOK, out)
}

// keptBy is who put a rule in force and when: the actor of the latest keep
// or establishment that acts on it, or the rule's own actor when nothing
// does.
func keptBy(r contextop.Record, acts []contextop.Record) (optypes.Actor, time.Time) {
	who, at := r.Actor, r.At
	for _, act := range acts {
		if act.Kind == contextop.KindKeep || act.Kind == contextop.KindEstablish {
			who, at = act.Actor, act.At
		}
	}
	return who, at
}

// keptKind sorts a rule in force into the kinds Decide asks about.
func keptKind(s optypes.Subject) string {
	switch {
	case s.Kind == optypes.SubjectNote:
		return rulesview.DecisionNote
	case rulesview.ThemeOf(s) == rulesview.ThemeNames:
		return rulesview.DecisionName
	}
	return rulesview.DecisionWord
}

// keptFrom is where a rule in force is held besides the ledger: the
// workspace, for a rule that holds across it. The server holds every other
// rule in the ledger alone, which screentypes.KeptRuleDTO leaves empty.
func keptFrom(r contextop.Record) string {
	if r.Scope.Level == contextop.LevelWorkspace {
		return "workspace"
	}
	return ""
}

// contextQueueProject is one project of the workspace's Decide queue.
type contextQueueProject struct {
	ProjectID   string `json:"project_id"`
	ProjectName string `json:"project_name"`
	// Waiting counts the questions waiting for a decision, and Assigned the
	// ones among them assigned to the caller.
	Waiting  int `json:"waiting"`
	Assigned int `json:"assigned"`
}

// contextQueue is the body of GET /:ws/context/queue.
type contextQueue struct {
	Projects []contextQueueProject `json:"projects"`
}

// HandleContextQueue answers GET /:ws/context/queue with, for every project
// of the workspace the caller can view, how many questions wait for a
// decision and how many of them are assigned to the caller. A project whose
// context no push has bound counts none.
func (s *Server) HandleContextQueue(c *echo.Context) error {
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "content store not configured"})
	}
	if _, ok := s.contextObjects(); !ok {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "context objects not configured"})
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	listed, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return serverErr(c, err)
	}
	projects, err := s.accessInView(c, listed)
	if err != nil {
		return err
	}
	out := contextQueue{Projects: []contextQueueProject{}}
	for _, a := range projects {
		p := a.Project
		row := contextQueueProject{ProjectID: p.ID, ProjectName: p.Name}
		asked, qerr := s.projectQuestions(ctx, p, a.Caller, userID)
		if qerr != nil {
			return serverErr(c, qerr)
		}
		for _, d := range asked.list {
			row.Waiting++
			if a, ok := assignmentOf(d, asked.assigned); ok && a.Assignee == userID {
				row.Assigned++
			}
		}
		out.Projects = append(out.Projects, row)
	}
	return c.JSON(http.StatusOK, out)
}

// recordPlan records the records of one answer in one write: the ledger
// appends them to a staged log, which holds what it is given, and the staged
// operations go to the project's log in one Record call. That call checks
// every operation against the member's permissions and reach before it
// writes, and writes them as one segment, so a refusal of any record writes
// none.
func (s *Server) recordPlan(ctx context.Context, st *decideState, plan []contextop.Record) (recordedPlan, error) {
	log, err := s.answerLog(st)
	if err != nil {
		return recordedPlan{}, err
	}
	if st.decidesTerm(plan) {
		if log.inTx, err = s.withTerms(ctx, st.project.ID); err != nil {
			return recordedPlan{}, err
		}
	}
	var out recordedPlan
	log.onJudged = func(j contextop.Judged) { out.judged = j }
	ops, err := stage(ctx, log, st.key, plan)
	if err != nil {
		return recordedPlan{}, err
	}
	if out.ops, err = log.Record(ctx, ops...); err != nil {
		return recordedPlan{}, err
	}
	return out, nil
}

// stagePlan returns the operations recordPlan would write, each stamped with
// who answers, and writes none of them.
func (s *Server) stagePlan(ctx context.Context, st *decideState, plan []contextop.Record) ([]workspace.Op, error) {
	log, err := s.answerLog(st)
	if err != nil {
		return nil, err
	}
	ops, err := stage(ctx, log, st.key, plan)
	if err != nil {
		return nil, err
	}
	for i := range ops {
		if ops[i].Payload, err = stampActor(ops[i].Payload, log.actor); err != nil {
			return nil, err
		}
	}
	return ops, nil
}

// decidesTerm reports a plan that puts a term rule in force or takes one out.
// Its answer changes the terms too, which can apply in several projects.
func (st *decideState) decidesTerm(plan []contextop.Record) bool {
	return slices.ContainsFunc(plan, func(r contextop.Record) bool {
		rule, err := contextop.RuleOf(contextop.OpKindPrefix + string(r.Kind))
		if err != nil || !rule.Governs() {
			return false
		}
		return r.Subject.Kind == optypes.SubjectTerm || st.byID[r.Target].Subject.Kind == optypes.SubjectTerm
	})
}

// answerLog is the project's log as the member who answers writes it.
func (s *Server) answerLog(st *decideState) (*contextLog, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, errors.New("context objects not configured")
	}
	return &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(st.project.ID),
		project: st.project.ID,
		actor:   optypes.Actor{Kind: optypes.ActorPerson, Name: st.reader.Name},
		member:  st.member,
		also:    st.also,
	}, nil
}

// stage appends the records of a plan to a log held back, and returns the
// operations it holds.
func stage(ctx context.Context, log *contextLog, key workspace.ProjectKey, plan []contextop.Record) ([]workspace.Op, error) {
	staged := &stagedLog{log: log, key: key}
	ledger := contextop.NewLedger(staged, contextop.AdmissionDecides)
	for _, r := range plan {
		if _, err := ledger.Append(ctx, r); err != nil {
			return nil, err
		}
	}
	return staged.ops, nil
}

// recordedPlan is what one answer recorded: its operations, one per record of
// the plan, and what admission decided about them. proposers are the user ids
// of the members who had already proposed what a keep settled, and voice says
// what an answer to a suggested edit of a voice was about.
type recordedPlan struct {
	ops       []workspace.Op
	judged    contextop.Judged
	proposers []string
	voice     string
}

// tookEffect reports whether admission put the answer in force. An answer
// that stands as a suggestion settles nothing a teammate proposed. What
// governs nothing, such as a review recorded beside a keep, does not count.
func (p recordedPlan) tookEffect() bool {
	return slices.ContainsFunc(p.judged.Ops, func(j contextop.Judgement) bool {
		rule, err := contextop.RuleOf(j.Op.Kind)
		return err == nil && rule.Governs() && j.Outcome == contextop.Admitted
	})
}

// stagedLog is a project's log with the operations recorded through it held
// back: a read answers with the log followed by the held operations, and a
// write holds its operations, each given an id that sorts after every id
// read.
type stagedLog struct {
	log *contextLog
	key workspace.ProjectKey
	ops []workspace.Op
}

var _ contextop.Log = (*stagedLog)(nil)

// Select implements contextop.Log.
func (l *stagedLog) Select(ctx context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	all, err := l.log.Select(ctx, workspace.OpQuery{})
	if err != nil {
		return nil, err
	}
	for _, op := range l.ops {
		op.Seq = int64(len(all) + 1)
		all = append(all, op)
	}
	out := []workspace.Op{}
	for _, op := range all {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

// Record implements contextop.Log. It writes nothing.
func (l *stagedLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	held, err := l.log.Select(ctx, workspace.OpQuery{})
	if err != nil {
		return nil, err
	}
	after := ""
	for _, op := range held {
		after = max(after, op.ID)
	}
	for _, op := range l.ops {
		after = max(after, op.ID)
	}
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		if op.Project == "" {
			op.Project = l.key
		}
		if op.At.IsZero() {
			op.At = time.Now()
		}
		op.At = op.At.UTC()
		if op.ID == "" {
			op.ID = workspace.NewOpID(op.At, after)
		}
		after = max(after, op.ID)
		l.ops = append(l.ops, op)
		out[i] = op
	}
	return out, nil
}
