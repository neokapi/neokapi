package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/contextchange"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The client screens a feed entry can open: a closed list. A link names a
// screen and its arguments, never a URL, so web and mobile each route it.
const (
	FeedScreenStream      = "stream"
	FeedScreenRun         = "run"
	FeedScreenReviewDeck  = "review_deck"
	FeedScreenRecipeDiff  = "recipe_diff"
	FeedScreenContextDeck = "context_deck"
	FeedScreenChangeSet   = "change_set"
	FeedScreenLanguage    = "language"
)

// FeedActor is who did what a feed entry records, as recorded.
type FeedActor struct {
	ID string `json:"id"`
	// Kind is person, agent or tool.
	Kind    string `json:"kind"`
	Name    string `json:"name,omitempty"`
	Session string `json:"session,omitempty"`
	Host    string `json:"host,omitempty"`
	// Viewer marks the entries the signed-in reader made, which a client
	// words in the second person.
	Viewer bool `json:"viewer,omitempty"`
}

// FeedMember is the signed-in member an agent or tool acted for.
type FeedMember struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Viewer bool   `json:"viewer,omitempty"`
}

// FeedLink names the client screen an entry opens and what to open there.
type FeedLink struct {
	Screen string `json:"screen"`
	// ID names the object on the screen: a push, a run, a change set, the
	// entry itself for a recipe diff.
	ID     string `json:"id,omitempty"`
	Stream string `json:"stream,omitempty"`
	Locale string `json:"locale,omitempty"`
	// Mode is the context deck's mode, pending or replay.
	Mode  string   `json:"mode,omitempty"`
	Items []string `json:"items,omitempty"`
}

// FeedEntry is one entry of a project's feed. It carries counts and names,
// never a sentence: a client renders each in its own language.
type FeedEntry struct {
	ID         string      `json:"id"`
	Kind       string      `json:"kind"`
	At         time.Time   `json:"at"`
	Actor      FeedActor   `json:"actor"`
	OnBehalfOf *FeedMember `json:"on_behalf_of,omitempty"`
	Locales    []string    `json:"locales,omitempty"`
	// Coordinates is the point the entry sits at (brand, product, channel,
	// market).
	Coordinates map[string]string `json:"coordinates,omitempty"`
	Counts      map[string]int    `json:"counts"`
	// Stream is the stream a push, run or review happened on.
	Stream string `json:"stream,omitempty"`
	// State is a run's outcome (converged, parked, failed, canceled) or a
	// change set's step (submitted, approved, rejected, merged, created,
	// abandoned, superseded).
	State string `json:"state,omitempty"`
	// StallReason is why a parked run stopped (no_progress, checks_failing,
	// source_not_ready, needs_credits, needs_ai_key, rate_limited, read_only,
	// first_import). A client words a parked run from it: no_progress means the remaining work waits
	// for a person's review.
	StallReason string `json:"stall_reason,omitempty"`
	// Diff is a recipe change's values before and after.
	Diff *platev.RecipeChange `json:"diff,omitempty"`
	// Samples names the first few items a context change touched; counts
	// holds the full number.
	Samples []platev.ContextSample `json:"samples,omitempty"`
	// ProposedBy are the members who proposed what the actor of a context
	// change approved, the actor left out.
	ProposedBy []FeedMember `json:"proposed_by,omitempty"`
	// ApprovedAlone reports that the actor owns the workspace and approved work
	// of their own, which no other member could approve.
	ApprovedAlone bool `json:"approved_alone,omitempty"`
	// ReviewBasis says what the actor of a context change kept where no other
	// person is shown to have reviewed it and the workspace lets them:
	// self_warned for an item of their own, and unknown_author for one that no
	// record names an author for.
	ReviewBasis string `json:"review_basis,omitempty"`
	// Note is the reason that the actor of a context change wrote.
	Note string `json:"note,omitempty"`
	// Standing is a run's result per language, one entry per target
	// language.
	Standing []FeedStanding `json:"standing,omitempty"`
	// Name is a change set's name.
	Name string `json:"name,omitempty"`
	// Project is the project the entry is filed under. A list of one project's
	// entries leaves it out, and so does an entry about what the workspace
	// shares.
	Project *FeedProject `json:"project,omitempty"`
	// Texts are the last few texts that somebody's review or editing touched, or
	// the first few a push wrote, as their work left them. text_count is how many
	// different ones a review was about: counts holds each decision, and a text
	// can be changed and then approved.
	Texts     []FeedText `json:"texts,omitempty"`
	TextCount int        `json:"text_count,omitempty"`
	// Change is what a change set changes, for a reader who may read it.
	Change *FeedChange `json:"change,omitempty"`
	// LedTo is what a decision about the terms or the voice led to, once the
	// translations it reaches are checked. The workspace's feed has it alone.
	LedTo *bstore.LedTo `json:"led_to,omitempty"`
	// Activity is what a stream's convergence activity did over its period
	// and the state the stream reached.
	Activity *FeedStreamActivity `json:"activity,omitempty"`
	Link     FeedLink            `json:"link"`
}

// FeedProject names a project.
type FeedProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FeedText is a text somebody worked on, with its address in its document.
type FeedText struct {
	Place passage.Address `json:"place"`
	// Locale is the language they worked in: the source language for the source
	// text.
	Locale string      `json:"locale"`
	Source []model.Run `json:"source"`
	// Text is the translation as their work left it, and left out for the source
	// text. Was is what the text said before, when they changed it.
	Text []model.Run `json:"text,omitempty"`
	Was  []model.Run `json:"was,omitempty"`
}

// FeedChange is the first of what a change set changes, in the shape its own page
// gets it in (ChangeSetDetailResponse), so that a client words both alike.
type FeedChange struct {
	Ops []FeedChangeOp `json:"ops"`
	// More is set when the change set holds more than Ops says.
	More         bool              `json:"more,omitempty"`
	ConceptNames map[string]string `json:"concept_names,omitempty"`
}

// FeedChangeOp is one operation of a change set.
type FeedChangeOp struct {
	Op      knowledge.OpType `json:"op"`
	Payload json.RawMessage  `json:"payload"`
}

// FeedStreamActivity is a stream's convergence activity over one quiet
// period: the work its views did, by kind, and each language's state when
// the stream went quiet.
type FeedStreamActivity struct {
	// Views counts the views of the period.
	Views int `json:"views"`
	// Drafted counts the item and language pairs drafted; Converged those
	// found current; CheckFailed the rechecks that failed; Held the rows a
	// gate held; NeedsPerson the rows left to a person.
	Drafted     int `json:"drafted"`
	Converged   int `json:"converged"`
	CheckFailed int `json:"check_failed"`
	Held        int `json:"held"`
	NeedsPerson int `json:"needs_person"`
	// LanguagesPassed and LanguagesBehind are the languages that owed no
	// work, and owed some, when the stream went quiet.
	LanguagesPassed []string `json:"languages_passed,omitempty"`
	LanguagesBehind []string `json:"languages_behind,omitempty"`
}

// feedStreamActivityOf reads a stream activity entry's work from its
// summary's data; nil for an entry recorded before summaries carried it.
func feedStreamActivityOf(data map[string]string) *FeedStreamActivity {
	if data["views"] == "" {
		return nil
	}
	n := func(k string) int {
		v, _ := strconv.Atoi(data[k])
		return v
	}
	list := func(k string) []string {
		if data[k] == "" {
			return nil
		}
		return strings.Split(data[k], ",")
	}
	return &FeedStreamActivity{
		Views:           n("views"),
		Drafted:         n("drafted_count"),
		Converged:       n("converged_count"),
		CheckFailed:     n("check_failed"),
		Held:            n("held_count"),
		NeedsPerson:     n("needs_person"),
		LanguagesPassed: list("languages_passed"),
		LanguagesBehind: list("languages_behind"),
	}
}

// FeedStanding is one language's standing at the end of a run.
type FeedStanding struct {
	Locale string `json:"locale"`
	// State is shippable, parked or pending.
	State    string `json:"state"`
	Units    int    `json:"units,omitempty"`
	Produced int    `json:"produced,omitempty"`
}

// FeedResponse is one page of a project's feed, newest first. NextCursor is
// omitted on the last page.
type FeedResponse struct {
	Entries    []FeedEntry `json:"entries"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

// HandleProjectFeed lists a project's feed: GET /:ws/:id/feed. feedQuery reads
// its filters.
func (s *Server) HandleProjectFeed(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	q, err := feedQuery(c)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	q.ProjectID = projectParam(c)
	resp, _, err := s.feedPage(c, q)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// HandleFeed lists what changed in the workspace: GET /:ws/feed, or in one
// project with ?project_id. It holds the entries of the projects the caller may
// view that are not archived, and the ones about what the workspace shares, such
// as its terms, for a caller who may view the workspace. Entries that tell a
// reader nothing are left out (ActivityQuery.News), an entry about review or
// editing carries the last texts of it, and one about a decision what that led
// to. feedQuery reads the other filters.
func (s *Server) HandleFeed(c *echo.Context) error {
	q, err := feedQuery(c)
	if err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	projects, err := s.homeProjects(c)
	if err != nil {
		return serverErr(c, err)
	}
	view, err := s.listInView(c)
	if err != nil {
		return err
	}
	names, sources := map[string]string{}, map[string]string{}
	for _, p := range projects {
		names[p.Project.ID], sources[p.Project.ID] = p.Project.Name, string(p.Project.DefaultSourceLanguage)
	}
	q.News, q.ProjectIDs = true, slices.Collect(maps.Keys(names))
	if view.has("") {
		q.ProjectIDs = append(q.ProjectIDs, "")
	}
	resp, rows, err := s.feedPage(c, q)
	if err != nil {
		return serverErr(c, err)
	}
	for i, a := range rows {
		if name, ok := names[a.ProjectID]; ok {
			resp.Entries[i].Project = &FeedProject{ID: a.ProjectID, Name: name}
		}
	}
	if err := s.withFeedTexts(c.Request().Context(), resp.Entries, rows); err != nil {
		return serverErr(c, err)
	}
	if err := s.withPushedTexts(c.Request().Context(), resp.Entries, rows, sources); err != nil {
		return serverErr(c, err)
	}
	if err := s.withFeedChanges(c, view, resp.Entries); err != nil {
		return serverErr(c, err)
	}
	if err := s.withLedTo(c, resp.Entries, rows); err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, resp)
}

// feedQuery reads the filters of a feed: kind (comma-separated), locale,
// coordinate (axis:value, repeatable), actor (a user id), actor_kind, since and
// until (RFC 3339), and the cursor of a page this server returned. An error says
// which one a client got wrong.
func feedQuery(c *echo.Context) (bstore.ActivityQuery, error) {
	q := bstore.ActivityQuery{
		FeedOnly:  true,
		Locale:    c.QueryParam("locale"),
		ActorID:   c.QueryParam("actor"),
		ActorKind: c.QueryParam("actor_kind"),
		Cursor:    c.QueryParam("cursor"),
	}
	q.Limit, _ = pageParams(c, 50, maxListPageSize)
	for _, k := range csvParam(c, "kind") {
		kind := bstore.FeedKind(k)
		if kind == bstore.FeedKindConvergenceActivity || kind == bstore.FeedKindConvergenceRun {
			q.Kinds = append(q.Kinds, bstore.FeedKindConvergenceActivity, bstore.FeedKindConvergenceRun)
			continue
		}
		if !slices.Contains(bstore.FeedKinds, kind) {
			return q, errors.New("unknown feed kind " + k)
		}
		q.Kinds = append(q.Kinds, kind)
	}
	switch q.ActorKind {
	case "", bstore.ActorKindPerson, bstore.ActorKindAgent, bstore.ActorKindTool:
	default:
		return q, errors.New("actor_kind is person, agent or tool")
	}
	for _, raw := range c.QueryParams()["coordinate"] {
		axis, value, ok := strings.Cut(raw, ":")
		if !ok || axis == "" || value == "" {
			return q, errors.New("coordinate is axis:value")
		}
		if q.Coordinates == nil {
			q.Coordinates = map[string]string{}
		}
		q.Coordinates[axis] = value
	}
	// until closes a period, as a tile of the time lens opens one.
	for _, p := range []struct {
		name string
		to   *time.Time
	}{{"since", &q.Since}, {"until", &q.Until}} {
		raw := c.QueryParam(p.name)
		if raw == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return q, errors.New(p.name + " is an RFC 3339 time")
		}
		*p.to = at
	}
	return q, nil
}

// feedPage reads one page of the feed q asks for, as the caller reads it, and
// the row of each of its entries. An error goes through serverErr.
func (s *Server) feedPage(c *echo.Context, q bstore.ActivityQuery) (*FeedResponse, []bstore.Activity, error) {
	if s.ActivityStore == nil {
		return &FeedResponse{Entries: []FeedEntry{}}, nil, nil
	}
	ctx := c.Request().Context()
	wsID, err := s.activityWorkspaceID(c)
	if err != nil {
		return nil, nil, err
	}
	q.WorkspaceID = wsID
	result, err := s.ActivityStore.List(ctx, q)
	if errors.Is(err, bstore.ErrInvalidActivityCursor) {
		_ = c.JSON(http.StatusBadRequest, ErrorResponse{Error: "cursor is not one this endpoint returned"})
		return nil, nil, errAnswered
	}
	if err != nil {
		return nil, nil, err
	}

	// known names the kinds the client knows beyond the ones every client
	// knows. A client that does not know convergence_activity reads it as
	// convergence_run, the kind it renders the same entries under.
	runKind := !slices.Contains(csvParam(c, "known"), string(bstore.FeedKindConvergenceActivity))
	names := s.feedMemberNames(ctx, wsID)
	viewer, _ := c.Get("user_id").(string)
	resp := &FeedResponse{Entries: make([]FeedEntry, 0, len(result.Activities)), NextCursor: result.NextCursor}
	for i := range result.Activities {
		e := feedEntryOf(&result.Activities[i], names, viewer)
		if runKind && e.Kind == string(bstore.FeedKindConvergenceActivity) {
			e.Kind = string(bstore.FeedKindConvergenceRun)
		}
		resp.Entries = append(resp.Entries, e)
	}
	if err := s.withTextCounts(ctx, resp.Entries, result.Activities); err != nil {
		return nil, nil, err
	}
	return resp, result.Activities, nil
}

// feedMemberNames returns a lookup of the name to show for a user
// (personName) that reads each user at most once per request. It names only
// the members of the workspace: a user id from anywhere else answers "", so a
// row that names someone outside the workspace never reveals their name. The
// members are listed once.
func (s *Server) feedMemberNames(ctx context.Context, workspaceID string) func(string) string {
	members := map[string]bool{}
	if s.AuthStore != nil && workspaceID != "" {
		if list, err := s.AuthStore.ListMembers(ctx, workspaceID); err == nil {
			for _, m := range list {
				if m != nil {
					members[m.UserID] = true
				}
			}
		}
	}
	cache := map[string]string{}
	return func(userID string) string {
		if !members[userID] {
			return ""
		}
		if name, ok := cache[userID]; ok {
			return name
		}
		name := s.personName(ctx, userID)
		cache[userID] = name
		return name
	}
}

// shownActor is the name of who an activity row is by. A person shows under
// the name their account carries now; the name the row recorded is kept for an
// account that is no member, and for an agent or a tool. A row where an agent
// or a tool has the name of the member it worked for recorded no name of its
// own, and shows none. memberName is feedMemberNames' lookup.
func shownActor(a *bstore.Activity, memberName func(string) string) string {
	member := memberName(a.ActorID)
	if a.ActorKind == "" || a.ActorKind == bstore.ActorKindPerson {
		return cmp.Or(member, a.ActorName)
	}
	if a.ActorName == member {
		return ""
	}
	return a.ActorName
}

// feedEntryOf renders one activity row as a feed entry.
// viewer is the user id of the reader, which marks their own entries.
func feedEntryOf(a *bstore.Activity, memberName func(string) string, viewer string) FeedEntry {
	e := FeedEntry{
		ID:          a.ID,
		Kind:        string(a.Kind),
		At:          a.CreatedAt,
		Locales:     a.Locales,
		Coordinates: a.Coordinates,
		Counts:      a.Counts,
		Stream:      a.Stream,
		Actor: FeedActor{
			ID:      a.ActorID,
			Kind:    a.ActorKind,
			Name:    shownActor(a, memberName),
			Session: a.Session,
			Host:    a.Data["host"],
		},
	}
	if e.Counts == nil {
		e.Counts = map[string]int{}
	}
	if e.Actor.Kind == "" {
		e.Actor.Kind = bstore.ActorKindPerson
	}
	isViewer := viewer != "" && a.ActorID == viewer
	if e.Actor.Kind == bstore.ActorKindPerson {
		e.Actor.Viewer = isViewer
	}
	// An agent or a tool that ran under a member's login names the member.
	if e.Actor.Kind != bstore.ActorKindPerson {
		if name := memberName(a.ActorID); name != "" {
			e.OnBehalfOf = &FeedMember{ID: a.ActorID, Name: name, Viewer: isViewer}
		}
	}

	switch a.Kind {
	case bstore.FeedKindPush:
		e.Link = FeedLink{Screen: FeedScreenStream, ID: a.EntityID, Stream: a.Stream}
	case bstore.FeedKindConvergenceActivity, bstore.FeedKindConvergenceRun:
		e.Kind = string(bstore.FeedKindConvergenceActivity)
		e.State = a.Data["state"]
		e.StallReason = a.Data["stall_reason"]
		if raw := a.Data["standing"]; raw != "" {
			_ = json.Unmarshal([]byte(raw), &e.Standing)
		}
		e.Activity = feedStreamActivityOf(a.Data)
		// The link opens the stream's runs at its last view.
		e.Link = FeedLink{Screen: FeedScreenRun, ID: a.EntityID, Stream: a.Stream}
	case bstore.FeedKindReviewSummary:
		locale := a.EntityID
		e.Link = FeedLink{Screen: FeedScreenReviewDeck, Locale: locale, Stream: a.Stream}
	case bstore.FeedKindRecipeChange:
		diff := platev.ParseRecipeChange(a.Data)
		e.Diff = &diff
		e.Link = FeedLink{Screen: FeedScreenRecipeDiff, ID: a.ID}
	case bstore.FeedKindContextChange:
		change := platev.ParseContextChange(a.Data)
		e.Samples, e.Note = change.Samples, change.Note
		if name := a.Data["name"]; change.ItemKind == platev.ContextItemVoiceProfile && len(change.Samples) == 0 && name != "" {
			e.Samples = []platev.ContextSample{{Kind: change.ItemKind, Operation: change.Operation, Term: name}}
		}
		switch contextop.ReviewBasis(change.ReviewBasis) {
		case contextop.BasisSoloOwner:
			e.ApprovedAlone = true
		case contextop.BasisSelfWarned, contextop.BasisUnknownAuthor:
			e.ReviewBasis = change.ReviewBasis
		}
		for _, id := range change.ProposedBy {
			if name := memberName(id); name != "" {
				e.ProposedBy = append(e.ProposedBy, FeedMember{ID: id, Name: name, Viewer: viewer != "" && id == viewer})
			}
		}
		link := FeedLink{Screen: FeedScreenContextDeck, Mode: contextDeckMode(change)}
		if change.ItemID != "" {
			link.Items = []string{change.ItemID}
		}
		e.Link = link
	case bstore.FeedKindChangeSet:
		e.State = a.Data["state"]
		e.Name = a.Data["changeset_name"]
		e.ApprovedAlone = e.State == "approved" && a.Data["review_basis"] == string(knowledge.BasisSoloOwner)
		e.Link = FeedLink{Screen: FeedScreenChangeSet, ID: a.EntityID}
	case bstore.FeedKindCoverageMilestone:
		locale := a.EntityID
		if locale == "" && len(a.Locales) > 0 {
			locale = a.Locales[0]
		}
		e.Link = FeedLink{Screen: FeedScreenLanguage, Locale: locale}
	}
	return e
}

// contextDeckMode is the deck a context change opens: Pending for a push all
// of whose items wait for a decision, and Replay for everything else.
func contextDeckMode(c platev.ContextChange) string {
	if c.Source != contextchange.SourcePush || c.Counts.Total() == 0 {
		return "replay"
	}
	for _, ops := range c.Counts {
		for op := range ops {
			if op != platev.ContextOpAdd && op != platev.ContextOpPropose {
				return "replay"
			}
		}
	}
	return "pending"
}

// activityWorkspaceID returns the id of the workspace the request names, and
// answers the request itself when it cannot. A server without accounts has no
// workspaces, and files under the address.
func (s *Server) activityWorkspaceID(c *echo.Context) (string, error) {
	if wsID, _ := c.Get("workspace_id").(string); wsID != "" {
		return wsID, nil
	}
	if s.AuthStore == nil {
		return c.Param("ws"), nil
	}
	w, err := s.requestWorkspace(c)
	if err != nil {
		return "", err
	}
	return w.ID, nil
}
