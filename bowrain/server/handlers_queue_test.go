package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// reviewQueueWorkspace is a workspace with an entry of every kind the review
// queue holds. Project alpha has translations into French and German, two source
// proposals, a conflict, the questions of the parity ledger, a proposed term and
// a term with a proposed translation. Project beta has translations into French.
// The workspace has three changes, and a word rule from corrections.
type reviewQueueWorkspace struct {
	*policyWorkspace
	alpha, beta string
	changes     map[string]*knowledge.ChangeSet
}

func newReviewQueueWorkspace(t *testing.T) *reviewQueueWorkspace {
	t.Helper()
	return newReviewQueueWorkspaceOn(t, pgtest.NewTestDB(t))
}

// newReviewQueueWorkspaceOn is newReviewQueueWorkspace over a caller-supplied
// database.
func newReviewQueueWorkspaceOn(t *testing.T, db *storage.PgDB) *reviewQueueWorkspace {
	t.Helper()
	pw := newPolicyWorkspaceOn(t, db)
	w := &reviewQueueWorkspace{policyWorkspace: pw, changes: map[string]*knowledge.ChangeSet{}}
	ctx := t.Context()
	pg, ok := pw.srv.ContentStore.(*bstore.PostgresStore)
	require.True(t, ok)
	voices, err := voice.NewPostgresVoiceStore(pg.DB())
	require.NoError(t, err)
	know, err := knowledge.NewPostgresKnowledgeStore(pg.DB())
	require.NoError(t, err)
	pw.srv.VoiceStore, pw.srv.KnowledgeStore = voices, know
	pw.srv.SourceProposalStore = bstore.NewSourceProposalStore(pg.SQLDB())

	w.alpha = seedDecideParityIn(t, pw.srv.ContentStore, pw.wsID, func(pid string) workspace.Remote {
		return &routeRemote{h: pw.srv.GetEcho(), base: "/api/v1/policy/" + pid + "/context/objects", bearer: pw.byRole[platauth.RoleOwner]}
	})
	proj, err := pw.srv.ContentStore.GetProject(ctx, w.alpha)
	require.NoError(t, err)
	proj.Name, proj.TargetLanguages = "Alpha", []model.LocaleID{"fr", "de"}
	require.NoError(t, pw.srv.ContentStore.UpdateProject(ctx, proj))
	both := pendingFrBlock("one", "Press {save} to keep your work.", "Un")
	both.SetTargetText("de", "Eins")
	both.SetEditionStatus(model.Variant("de"), model.Status(model.TargetStatusDraft))
	two := pendingFrBlock("two", "Two", "Deux")
	two.SetSourceRuns([]model.Run{
		model.TextR("Terms "),
		model.PhR(model.PlaceholderRun{ID: "1", Type: "code:entity", SubType: "html:entity", Data: "&amp;"}),
		model.TextR(" conditions"),
	})
	require.NoError(t, pw.srv.ContentStore.StoreBlocksForItem(ctx, w.alpha, "main", "zz-review.md", []*model.Block{both, two}))

	beta := &platstore.Project{Name: "Beta", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}}
	require.NoError(t, pw.srv.ContentStore.CreateProject(ctx, beta))
	w.beta = beta.ID
	require.NoError(t, pw.srv.ContentStore.StoreBlocksForItem(ctx, w.beta, "main", "b.md", []*model.Block{pendingFrBlock("three", "Three", "Trois")}))

	for _, kind := range []bstore.SourceProposalKind{bstore.SourceProposalTextFix, bstore.SourceProposalApprove} {
		require.NoError(t, pw.srv.SourceProposalStore.Create(ctx, &bstore.ProposedSourceChange{
			WorkspaceID: pw.wsID, ProjectID: w.alpha, Kind: kind, ItemName: "zz-review.md", BlockID: "b-" + string(kind),
			Unit: "unit-" + string(kind), OriginalSource: "Colour", ProposedSource: `<x id="1"/>Color<x id="/1"/>`,
		}))
	}

	leaveConflict(t, pw.srv.ContentStore, w.alpha, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")

	for name, by := range map[string]string{"by owner": pw.ownerID, "by member": "user-member", "pushed from beta": "user-member"} {
		cs := &knowledge.ChangeSet{WorkspaceID: pw.wsID, Name: name, CreatedBy: by}
		if name == "pushed from beta" {
			cs.ProposeFromPush(w.beta, "")
		}
		require.NoError(t, know.CreateChangeSet(ctx, cs))
		require.NoError(t, know.SetChangeSetStatus(ctx, pw.wsID, cs.ID, knowledge.ChangeSetInReview))
		w.changes[name] = cs
	}

	scoped := voices.InWorkspace(pw.wsID)
	vp := &coreprofile.VoiceProfile{Scope: pw.wsID, Name: "Docs", CreatedBy: pw.ownerID}
	require.NoError(t, scoped.CreateProfile(ctx, vp))
	for range queueMinCorrections {
		require.NoError(t, scoped.StoreCorrection(ctx, &coreprofile.Correction{
			ProfileID: vp.ID, BlockID: "b1", Dimension: coreprofile.DimensionVocabulary,
			OriginalText: "utilise", CorrectedText: "use", CorrectedBy: pw.ownerID,
		}))
	}

	tb, err := pw.srv.wsStores.getTerms(ctx, "policy")
	require.NoError(t, err)
	limited := map[string]string{platstore.ProjectsProperty: w.alpha}
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID: "c-new", Properties: limited, Definition: "Where work starts.",
		Terms: []termtypes.Term{{Text: "workbench", Locale: "en", Status: model.TermProposed}},
	}))
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID: "c-kept", Terms: []termtypes.Term{{Text: "dashboard", Locale: "en", Status: model.TermPreferred}},
	}))
	proposeTranslation(t, pw.srv, pw.wsID, "c-kept", "fr", "tableau de bord")
	proposeTranslation(t, pw.srv, pw.wsID, "c-kept", "de", "Übersicht")
	return w
}

// role adds a workspace member holding one role template on a project.
func (w *reviewQueueWorkspace) role(t *testing.T, user, project, template string, languages ...string) string {
	t.Helper()
	addInboxUser(t, w.srv, w.wsID, user, platauth.RoleMember)
	grantProjectRole(t, w.srv, w.wsID, project, user, template, languages)
	tok, err := platauth.GenerateToken(&platauth.User{ID: user, Email: user + "@rc.test"}, "test-secret", 3600e9)
	require.NoError(t, err)
	return tok
}

func (w *reviewQueueWorkspace) read(t *testing.T, bearer, query string) queueResponse {
	t.Helper()
	rec := w.do(t, http.MethodGet, "/api/v1/policy/review/queue"+query, bearer, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out queueResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func (w *reviewQueueWorkspace) owner() string { return w.byRole[platauth.RoleOwner] }

// waiting is the count of each kind the caller may decide.
func waiting(q queueResponse) map[string]int {
	out := map[string]int{}
	if q.Counts != nil {
		for _, k := range q.Counts.Kinds {
			out[k.Kind] = k.Waiting
		}
	}
	return out
}

func languagesWaiting(q queueResponse) map[string]int {
	out := map[string]int{}
	for _, l := range q.Counts.Languages {
		out[l.Locale] = l.Waiting
	}
	return out
}

func ofKind(q queueResponse, kind string) []queueEntry {
	return slices.DeleteFunc(slices.Clone(q.Entries), func(e queueEntry) bool { return e.Kind != kind })
}

// An owner reads every kind in one list, in the order the queue gives them,
// and each entry names the place it is about.
func TestReviewQueue_ListsEveryKindWithItsPlace(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	q := w.read(t, w.owner(), "?limit=200")
	assert.Empty(t, q.Next)

	var kinds []string
	for _, e := range q.Entries {
		kinds = append(kinds, e.Kind)
		assert.NotEmpty(t, e.ID)
		assert.NotEmpty(t, e.Line, "%s %s", e.Kind, e.ID)
		if e.Kind == queueSource {
			assert.Equal(t, "Color", e.Line, "the words proposed, without the codes between them")
		}
	}
	assert.Equal(t, queueKinds, slices.Compact(slices.Clone(kinds)))

	// The questions are the ones the Decide view asks.
	var view struct {
		Decisions []json.RawMessage `json:"decisions"`
	}
	rec := w.do(t, http.MethodGet, "/api/v1/policy/"+w.alpha+"/rules/main/decide", w.owner(), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	require.NotEmpty(t, view.Decisions)
	assert.Equal(t, map[string]int{
		// The owner's own change is listed and waits for somebody else.
		queueChange: 2, queueSuggestion: len(view.Decisions) + 4, queueConflict: 1, queueSource: 2, queueTranslation: 4,
	}, waiting(q))
	assert.Equal(t, map[string]int{"fr": 3, "de": 1}, languagesWaiting(q))

	own := map[string]bool{}
	for _, e := range ofKind(q, queueChange) {
		own[e.Line] = e.Own
	}
	assert.Equal(t, map[string]bool{
		"by owner": true, "by member": false, "pushed from beta": false,
		// The change that puts the terms the owner pushed in force.
		"Terms that wait for review": true,
	}, own)

	// A term of the whole workspace is listed once, under the first project.
	terms := map[string]queueEntry{}
	for _, e := range ofKind(q, queueSuggestion) {
		if e.Term != nil {
			assert.Equal(t, w.alpha, e.Project)
			terms[e.Line] = e
		}
	}
	require.Len(t, terms, 3)
	assert.Equal(t, contextop.ItemRef{Kind: contextop.ItemConcept, ID: "c-new"}, terms["Add “workbench” to the terms"].Term.Item)
	french := terms["Translate “dashboard” as “tableau de bord”"]
	assert.Equal(t, "fr", french.Locale)
	assert.Equal(t, termProposalItem("c-kept", "fr"), french.Term.Item)

	// A question names the document it was recorded in.
	var seen []string
	for _, e := range ofKind(q, queueSuggestion) {
		if e.Place != nil {
			seen = append(seen, e.Place.Doc)
		}
	}
	assert.ElementsMatch(t, []string{"docs/a.md", "docs/b.md", "help/c.md"}, seen)

	translations := ofKind(q, queueTranslation)
	require.Len(t, translations, 4)
	at := slices.IndexFunc(translations, func(e queueEntry) bool { return e.Line == "Press {save} to keep your work." })
	require.GreaterOrEqual(t, at, 0, "a placeholder stays in the line")
	assert.True(t, slices.ContainsFunc(translations, func(e queueEntry) bool { return e.Line == "Terms & conditions" }),
		"a character reference reads as its character")
	first := translations[at]
	assert.Equal(t, w.alpha, first.Project)
	assert.Equal(t, "Alpha", first.ProjectName)
	stored, err := w.srv.ContentStore.GetBlock(t.Context(), w.alpha, "main", first.BlockID)
	require.NoError(t, err)
	require.NotNil(t, first.Place)
	assert.Equal(t, "zz-review.md", first.Place.Doc)
	assert.Equal(t, change.BlockKey(stored.Block), first.Place.Block, "the place is the address a passage is read by")
	assert.Equal(t, model.Variant(model.LocaleID(first.Locale)), first.Place.Edition)

	for _, e := range ofKind(q, queueSource) {
		require.NotNil(t, e.Place)
		assert.Equal(t, "zz-review.md", e.Place.Doc)
		assert.Contains(t, e.Place.Block, "unit-")
	}
}

// A suggestion records the path a person knows a file by. Its place is the
// stored document of that path, and a path the stream has no document for
// gives no place.
func TestReviewQueue_FindsTheDocumentOfAPath(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	require.NoError(t, w.srv.ContentStore.StoreItem(ctx, w.beta, "main", &platstore.Item{
		Name: "src/App.tsx.json", Properties: map[string]string{platstore.ItemPropSourcePath: "src/App.tsx"},
	}))
	documentAt := w.srv.documentsByPath(&queueProject{Project: &platstore.Project{ID: w.beta}, stream: "main"})
	for path, want := range map[string]string{"src/App.tsx": "src/App.tsx.json", "b.md": "b.md", "gone.md": ""} {
		doc, err := documentAt(ctx, path)
		require.NoError(t, err)
		assert.Equal(t, want, doc, path)
	}
}

// A caller sees and counts only what they may decide.
func TestReviewQueue_CountsNothingTheCallerMayNotDecide(t *testing.T) {
	w := newReviewQueueWorkspace(t)

	t.Run("a reviewer of one language in one project", func(t *testing.T) {
		q := w.read(t, w.role(t, "fr-reviewer", w.alpha, "reviewer", "fr"), "?limit=200")
		assert.Equal(t, map[string]int{queueTranslation: 2}, waiting(q))
		assert.Equal(t, map[string]int{"fr": 2}, languagesWaiting(q))
		for _, e := range q.Entries {
			assert.Equal(t, w.alpha, e.Project)
			assert.Equal(t, "fr", e.Locale)
		}
		require.Len(t, q.Entries, 2)
	})
	t.Run("the language they may not review, asked for", func(t *testing.T) {
		tok := w.role(t, "de-reviewer", w.alpha, "reviewer", "de")
		q := w.read(t, tok, "?locale=fr")
		assert.Empty(t, q.Entries)
		assert.Empty(t, waiting(q))
	})
	t.Run("a reviewer of the source language", func(t *testing.T) {
		q := w.read(t, w.role(t, "en-reviewer", w.alpha, "reviewer", "en"), "?limit=200")
		assert.Equal(t, map[string]int{queueSource: 1}, waiting(q), "the approval, and not the correction of the wording")
		require.Len(t, q.Entries, 1)
		assert.Contains(t, q.Entries[0].Place.Block, string(bstore.SourceProposalApprove))
	})
	t.Run("a member with no role on a project", func(t *testing.T) {
		q := w.read(t, w.otherMember, "?limit=200")
		assert.Empty(t, q.Entries)
		assert.Empty(t, waiting(q))
	})
	t.Run("a project they may not view, asked for", func(t *testing.T) {
		tok := w.role(t, "beta-reviewer", w.beta, "reviewer")
		q := w.read(t, tok, "?limit=200")
		assert.Equal(t, map[string]int{queueSource: 0, queueTranslation: 1}, waiting(q))
		assert.Equal(t, http.StatusNotFound, w.do(t, http.MethodGet, "/api/v1/policy/review/queue?project=none", tok, "").Code)
	})
	t.Run("someone outside the workspace", func(t *testing.T) {
		rec := w.do(t, http.MethodGet, "/api/v1/policy/review/queue", w.outsider, "")
		assert.GreaterOrEqual(t, rec.Code, 400)
		assert.NotContains(t, rec.Body.String(), "counts")
	})
	t.Run("a manager of terms who reaches one language", func(t *testing.T) {
		q := w.read(t, w.role(t, "fr-admin", w.alpha, "project-admin", "fr"), "?kind=suggestion&limit=200")
		var proposed []string
		for _, e := range q.Entries {
			assert.Nil(t, e.Correction, "a rule of the workspace's voice profile")
			if e.Term != nil {
				proposed = append(proposed, e.ID+" "+e.Locale)
			}
		}
		assert.Equal(t, []string{"c-kept/fr fr", "c-new "}, proposed)
	})
	t.Run("a token narrowed to reading", func(t *testing.T) {
		q := w.read(t, w.mintToken(t, "reader", `["read"]`), "?limit=200")
		assert.Empty(t, q.Entries)
		assert.Empty(t, waiting(q))
	})
	t.Run("a token bound to one project", func(t *testing.T) {
		q := w.read(t, w.mintToken(t, "bound", `["project:`+w.alpha+`:*"]`), "?limit=200")
		for _, e := range q.Entries {
			assert.Equal(t, w.alpha, e.Project, "%s %s", e.Kind, e.ID)
			assert.Nil(t, e.Correction, "a rule of the workspace's voice profile")
		}
		changes := ofKind(q, queueChange)
		require.Len(t, changes, 1, "a change belongs to the workspace, but for one its member pushed from the project")
		assert.Equal(t, "Terms that wait for review", changes[0].Line)
		assert.True(t, changes[0].Own)
		other := w.read(t, w.mintToken(t, "bound to beta", `["project:`+w.beta+`:*"]`), "?limit=200")
		assert.Empty(t, ofKind(other, queueChange), "the change a teammate pushed from it")
		assert.NotContains(t, waiting(other), queueChange)
		assert.Equal(t, 3, waiting(q)[queueTranslation])
		assert.Equal(t, 2, waiting(q)[queueSource])
	})
}

// A store that cannot list the waiting translations is an error. A queue that
// leaves a kind out must not read as one with nothing in it.
func TestReviewQueue_RefusesAStoreThatListsNoTranslations(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	require.Equal(t, 4, waiting(w.read(t, w.owner(), "?limit=0"))[queueTranslation])
	w.srv.ContentStore = struct{ platstore.ContentStore }{w.srv.ContentStore}
	rec := w.do(t, http.MethodGet, "/api/v1/policy/review/queue?limit=0", w.owner(), "")
	assert.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
}

// A cursor whose key is not one of its section's is the caller's mistake,
// whichever kind the section holds.
func TestReviewQueue_RefusesACursorItCannotRead(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	cursorFor := func(kind, project string, key ...string) string {
		sec := queueSection{kind: kind}
		if project != "" {
			proj, err := w.srv.ContentStore.GetProject(t.Context(), project)
			require.NoError(t, err)
			sec.project = &queueProject{Project: proj}
		}
		return encodeQueueCursor(queueCursor{Section: sec.place(), Key: key})
	}
	for name, cursor := range map[string]string{
		"no cursor at all":                          "x",
		"a change with no time":                     cursorFor(queueChange, "", "yesterday", "id"),
		"a change with one part":                    cursorFor(queueChange, "", sortTime(time.Now())),
		"a correction with no time":                 cursorFor(queueSuggestion, "", "yesterday", "id"),
		"a suggestion of no rank":                   cursorFor(queueSuggestion, w.alpha, "9", "id"),
		"a term without its language":               cursorFor(queueSuggestion, w.alpha, "2", "0000000001", "c-new"),
		"a source proposal with no time":            cursorFor(queueSource, w.alpha, "yesterday", "id"),
		"a source proposal with three parts":        cursorFor(queueSource, w.alpha, time.Now().Format(time.RFC3339Nano), "id", "more"),
		"a translation of two parts":                cursorFor(queueTranslation, w.alpha, "zz-review.md", "1"),
		"a translation whose position is no number": cursorFor(queueTranslation, w.alpha, "zz-review.md", "first", "one", "fr"),
		"a key with no parts":                       cursorFor(queueTranslation, w.alpha),
	} {
		t.Run(name, func(t *testing.T) {
			rec := w.do(t, http.MethodGet, "/api/v1/policy/review/queue?cursor="+url.QueryEscape(cursor), w.owner(), "")
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), errQueueCursor.Error())
		})
	}
}

// The filters only a translation answers to narrow one project's queue to
// translations, and are refused where no project is named.
func TestReviewQueue_NarrowsToTranslations(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	require.NoError(t, w.srv.ContentStore.CreateCollection(ctx, &platstore.Collection{ID: "c-docs", ProjectID: w.alpha, Name: "Docs"}))
	require.NoError(t, w.srv.ContentStore.StoreItem(ctx, w.alpha, "main", &platstore.Item{Name: "docs/guide.md", Format: "md", ItemType: "file", CollectionID: "c-docs"}))
	byAgent := pendingFrBlock("agent", "Open the guide.", "Ouvrez le guide.")
	byAgent.StampTargetProvenance("fr", model.TargetStatusDraft, model.Origin{Kind: model.OriginAI})
	require.NoError(t, w.srv.ContentStore.StoreBlocksForItem(ctx, w.alpha, "main", "docs/guide.md", []*model.Block{byAgent}))
	stored, err := w.srv.ContentStore.GetBlocks(ctx, platstore.BlockQuery{ProjectID: w.alpha, Stream: "main", ItemName: "zz-review.md"})
	require.NoError(t, err)
	require.NotEmpty(t, stored)
	rec := w.do(t, http.MethodPost, "/api/v1/policy/"+w.alpha+"/context/pinned", w.owner(),
		`{"name":"Buttons","items":[{"ref":"block:`+stored[0].ContentHash+`"}]}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var pin struct{ ID string }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &pin))

	in := "?limit=200&project=" + w.alpha
	whole := waiting(w.read(t, w.owner(), "?limit=0&project="+w.alpha))[queueTranslation]
	pinnedTo := 0
	for _, e := range w.read(t, w.owner(), in+"&kind=translation").Entries {
		if e.BlockID == stored[0].Block.ID {
			pinnedTo++
		}
	}
	require.Positive(t, pinnedTo)
	for query, want := range map[string]int{
		"&document=docs/guide.md": 1, "&document=none.md": 0,
		"&collection=c-docs": 1, "&collection=": whole - 1,
		"&pinned=" + pin.ID: pinnedTo,
		"&written=agent":    1, "&written=mine": 0,
	} {
		q := w.read(t, w.owner(), in+query)
		assert.Len(t, q.Entries, want, query)
		assert.Equal(t, map[string]int{queueTranslation: want}, waiting(q), query)
	}
	assert.Equal(t, "Buttons", w.read(t, w.owner(), in+"&pinned="+pin.ID).Pinned.Name)

	for query, status := range map[string]int{
		"?document=docs/guide.md": http.StatusBadRequest, "?collection=": http.StatusBadRequest,
		in + "&written=ada": http.StatusBadRequest, in + "&pinned=none": http.StatusNotFound,
	} {
		assert.Equal(t, status, w.do(t, http.MethodGet, "/api/v1/policy/review/queue"+query, w.owner(), "").Code, query)
	}
}

// The pages hold every entry once and in the order of the whole list, and only
// the first carries the counts.
func TestReviewQueue_PagesAcrossTheKinds(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ids := func(q queueResponse) []string {
		var out []string
		for _, e := range q.Entries {
			out = append(out, e.Kind+" "+e.Project+" "+e.ID)
		}
		return out
	}
	want := ids(w.read(t, w.owner(), "?limit=200"))
	require.Greater(t, len(want), 9)
	for _, size := range []string{"1", "2", "3", "7"} {
		var got []string
		cursor := ""
		for page := 0; ; page++ {
			require.Less(t, page, len(want)+2, "the pages end")
			q := w.read(t, w.owner(), "?limit="+size+"&cursor="+url.QueryEscape(cursor))
			assert.Equal(t, page == 0, q.Counts != nil)
			got = append(got, ids(q)...)
			if cursor = q.Next; cursor == "" {
				break
			}
		}
		assert.Equal(t, want, got, "pages of %s", size)
	}
	assert.Equal(t, http.StatusBadRequest, w.do(t, http.MethodGet, "/api/v1/policy/review/queue?cursor=x", w.owner(), "").Code)
}

// everyRow asserts that each number of the queue has its rows: a kind and a
// language count as many as the pages list for the reader to decide, and a read
// of the numbers alone says the same. A change the reader wrote waits for
// somebody else. It returns the total, the number beside Review and on Home.
func everyRow(t *testing.T, read func(query string) queueResponse) int {
	t.Helper()
	kinds, languages := map[string]int{}, map[string]int{}
	first := read("limit=2")
	require.NotNil(t, first.Counts)
	for page := first; ; page = read("limit=2&cursor=" + url.QueryEscape(page.Next)) {
		for _, e := range page.Entries {
			if e.Own {
				continue
			}
			kinds[e.Kind]++
			if e.Kind == queueTranslation {
				languages[e.Locale]++
			}
		}
		if page.Next == "" {
			break
		}
	}
	total := 0
	for _, k := range first.Counts.Kinds {
		assert.Equal(t, kinds[k.Kind], k.Waiting, "the rows of %s", k.Kind)
		delete(kinds, k.Kind)
		total += k.Waiting
	}
	assert.Empty(t, kinds, "rows of a kind without a number")
	for _, l := range first.Counts.Languages {
		assert.Equal(t, languages[l.Locale], l.Waiting, "the rows in %s", l.Locale)
		delete(languages, l.Locale)
	}
	assert.Empty(t, languages, "rows in a language without a number")
	assert.Equal(t, first.Counts, read("limit=0").Counts)
	return total
}

func TestReviewQueue_NoNumberWithoutItsRow(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	as := func(bearer, scope string) func(string) queueResponse {
		return func(query string) queueResponse { return w.read(t, bearer, "?"+scope+query) }
	}
	reviewer := w.role(t, "fr-counter", w.alpha, "reviewer", "fr")
	alpha, all := everyRow(t, as(w.owner(), "project="+w.alpha+"&")), everyRow(t, as(w.owner(), ""))
	assert.Greater(t, alpha, 5)
	assert.Greater(t, all, alpha)
	assert.Equal(t, 2, everyRow(t, as(reviewer, "")))

	// What waits in an archived project waits for nobody.
	beta := as(w.owner(), "project="+w.beta+"&")
	require.Positive(t, everyRow(t, beta))
	require.NoError(t, w.srv.ContentStore.ArchiveProject(t.Context(), w.beta))
	assert.Less(t, everyRow(t, as(w.owner(), "")), all)
	assert.Equal(t, http.StatusNotFound,
		w.do(t, http.MethodGet, "/api/v1/policy/review/queue?limit=0&project="+w.beta, w.owner(), "").Code)

	t.Run("a member limited to one brand", func(t *testing.T) {
		env, f := writerEnv(t)
		env.waitingRule(t, f, pManager, "acme")
		env.waitingRule(t, f, pManager, "globex")
		read := func(who principalKind) func(string) queueResponse {
			return func(query string) (q queueResponse) {
				env.ask(t, who, f, http.MethodGet, "/review/queue?"+query, nil, &q)
				return q
			}
		}
		everything := everyRow(t, read(pOwner))
		env.manages(t, matrixAdmin, f.A, acmeRegion)
		assert.Less(t, everyRow(t, read(pAdmin)), everything)
	})
}

// A word rule from corrections that is proposed for the terms store is listed
// there and nowhere else.
func TestReviewQueue_ListsAProposedRuleOnce(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	rules := func() (corrections, terms []queueEntry) {
		for _, e := range ofKind(w.read(t, w.owner(), "?kind=suggestion&limit=200"), queueSuggestion) {
			switch {
			case e.Correction != nil:
				corrections = append(corrections, e)
			case e.Term != nil && e.Term.Avoid != "":
				terms = append(terms, e)
			}
		}
		return corrections, terms
	}
	corrections, terms := rules()
	require.Len(t, corrections, 1)
	require.Empty(t, terms)
	c := corrections[0].Correction
	assert.Equal(t, "Write “use”, not “utilise”", corrections[0].Line)

	tb, err := w.srv.wsStores.getTerms(t.Context(), "policy")
	require.NoError(t, err)
	_, err = termcandidate.FileRule(t.Context(), tb, w.beta, "en", c.ProfileID,
		coreprofile.SuggestedRule{Term: c.Term, Replacement: c.Replacement, CorrectionCount: c.Corrections}, nil, nil, time.Now().UTC())
	require.NoError(t, err)
	corrections, terms = rules()
	assert.Empty(t, corrections)
	require.Len(t, terms, 1)
	assert.Equal(t, w.beta, terms[0].Project)
	assert.Equal(t, "Write “use”, not “utilise”", terms[0].Line)
	assert.Equal(t, "utilise", terms[0].Term.Avoid)
}

// The filters narrow the list. The kinds keep their counts, so a filter that
// is switched off still says what it holds.
func TestReviewQueue_Filters(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	whole := waiting(w.read(t, w.owner(), "?limit=0"))

	q := w.read(t, w.owner(), "?kind=translation&limit=200")
	assert.Len(t, q.Entries, 4)
	assert.Equal(t, whole, waiting(q))

	q = w.read(t, w.owner(), "?kind=translation&locale=de")
	require.Len(t, q.Entries, 1)
	assert.Equal(t, "de", q.Entries[0].Locale)
	assert.Equal(t, 1, waiting(q)[queueTranslation])

	q = w.read(t, w.owner(), "?limit=0")
	assert.Empty(t, q.Entries, "a limit of 0 asks for the counts alone")
	assert.Empty(t, q.Next)

	q = w.read(t, w.owner(), "?project="+w.alpha+"&limit=200")
	for _, e := range q.Entries {
		assert.Contains(t, []string{"", w.alpha}, e.Project)
		assert.NotEqual(t, "pushed from beta", e.Line, "a change another project pushed")
	}
	assert.Equal(t, 1, waiting(q)[queueChange])

	assert.Empty(t, w.read(t, w.owner(), "?assigned=me").Entries)
	question := ofKind(w.read(t, w.owner(), "?kind=suggestion&project="+w.alpha), queueSuggestion)
	at := slices.IndexFunc(question, func(e queueEntry) bool { return e.Correction == nil && e.Term == nil })
	require.GreaterOrEqual(t, at, 0)
	body, err := json.Marshal(ruleAssignRequest{ID: question[at].ID, UserID: &w.ownerID})
	require.NoError(t, err)
	rec := w.do(t, http.MethodPost, "/api/v1/policy/"+w.alpha+"/rules/main/assign", w.owner(), string(body))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	mine := w.read(t, w.owner(), "?assigned=me")
	require.Len(t, mine.Entries, 1)
	assert.Equal(t, question[at].ID, mine.Entries[0].ID)
	require.NotNil(t, mine.Entries[0].Assignee)
	assert.True(t, mine.Entries[0].Assignee.Me)
	assert.Equal(t, map[string]int{queueSuggestion: 1}, waiting(mine))

	for _, bad := range []string{"?kind=finding", "?assigned=ada", "?limit=x"} {
		assert.Equal(t, http.StatusBadRequest, w.do(t, http.MethodGet, "/api/v1/policy/review/queue"+bad, w.owner(), "").Code, bad)
	}
}

// Without a language asked for, the queue follows the languages the member
// chose for the project.
func TestReviewQueue_FollowsTheChosenLanguages(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	follow, ok := platstore.FollowedLanguages(w.srv.ContentStore)
	require.True(t, ok)
	require.NoError(t, follow.PutFollowedLanguages(t.Context(), w.ownerID, w.alpha, []string{"de"}))
	assert.Equal(t, map[string]int{"de": 1, "fr": 1}, languagesWaiting(w.read(t, w.owner(), "")), "French waits in beta")
	assert.Equal(t, map[string]int{"fr": 3}, languagesWaiting(w.read(t, w.owner(), "?locale=fr")))
}

// Nobody has to approve a translation into a test language, so the queue lists
// one only for a member who asks for the language or follows it.
func TestReviewQueue_LeavesTestLanguagesToWhoAsks(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	ctx := t.Context()
	proj, err := w.srv.ContentStore.GetProject(ctx, w.beta)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"fr", "qpa"}
	require.NoError(t, w.srv.ContentStore.UpdateProject(ctx, proj))
	b := pendingFrBlock("three", "Three", "Trois")
	b.SetTargetText("qpa", "Ṭḥṛẹẹ")
	b.SetEditionStatus(model.Variant("qpa"), model.Status(model.TargetStatusDraft))
	require.NoError(t, w.srv.ContentStore.StoreBlocksForItem(ctx, w.beta, "main", "b.md", []*model.Block{b}))

	in := "?project=" + w.beta
	assert.Equal(t, map[string]int{"fr": 1}, languagesWaiting(w.read(t, w.owner(), in)))
	assert.Equal(t, map[string]int{"qpa": 1}, languagesWaiting(w.read(t, w.owner(), in+"&locale=qpa")))

	follow, ok := platstore.FollowedLanguages(w.srv.ContentStore)
	require.True(t, ok)
	require.NoError(t, follow.PutFollowedLanguages(ctx, w.ownerID, w.beta, []string{"fr", "qpa"}))
	assert.Equal(t, map[string]int{"fr": 1, "qpa": 1}, languagesWaiting(w.read(t, w.owner(), in)))
}

// A keep that waits for approval is listed once, as the change that carries
// it: for the members who may approve it, and as their own for the member who
// sent it. The suggestion it keeps is not listed beside it.
func TestReviewQueue_AKeepThatWaitsIsListedAsItsChange(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	queueOf := func(p principalKind) queueResponse {
		t.Helper()
		status, raw := env.send(t, p, f, http.MethodGet, "/api/v1/test/review/queue", nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		var q queueResponse
		require.NoError(t, json.Unmarshal(raw, &q))
		return q
	}
	before := queueOf(pAdmin)
	require.Empty(t, before.Entries)

	open := env.pushRuleSuggestion(t, f, f.A, f.KeyA)
	rules, change := proposeKeeps(t, env, f, "mx-rule-queue", "mx-rule-queue-two")

	for _, tc := range []struct {
		reader  principalKind
		own     bool
		changes int
	}{{pAdmin, false, 1}, {pManager, true, 0}} {
		q := queueOf(tc.reader)
		changes := ofKind(q, queueChange)
		require.Len(t, changes, 1)
		assert.Equal(t, change, changes[0].ID)
		assert.Equal(t, tc.own, changes[0].Own)
		assert.Equal(t, tc.changes, waiting(q)[queueChange])
		suggestions := ofKind(q, queueSuggestion)
		require.Len(t, suggestions, 1, "the kept rules %v wait in the change", rules)
		assert.Equal(t, open, suggestions[0].ID, "a suggestion nobody kept is still asked about")
		assert.Equal(t, 1, waiting(q)[queueSuggestion])
	}

	for _, id := range rules {
		card := deckCardWhere(t, deckAs(t, env, f, pAdmin), func(c contextDeckCard) bool { return c.Item.ID == id })
		status, body := keepAs(t, env, f, pAdmin, card)
		require.Equal(t, http.StatusOK, status, body)
	}
	after := queueOf(pAdmin)
	assert.Empty(t, ofKind(after, queueChange), "nothing the change carried waits any more")
	assert.Len(t, ofKind(after, queueSuggestion), 1)
}

// Mine marks what the reader wrote themselves, by their user id: a suggestion
// an agent recorded and they pushed is not theirs, and neither is what a
// teammate wrote.
func TestReviewQueue_MarksWhatTheReaderWrote(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	mine := func(bearer, kind string) (lines, others []string) {
		for _, e := range ofKind(w.read(t, bearer, "?limit=200&kind="+kind), kind) {
			if e.Mine {
				lines = append(lines, e.Line)
			} else if e.Term == nil && e.Correction == nil {
				others = append(others, e.Line)
			}
		}
		return lines, others
	}
	changes, theirs := mine(w.owner(), queueChange)
	assert.ElementsMatch(t, []string{"by owner", "Terms that wait for review"}, changes)
	assert.ElementsMatch(t, []string{"by member", "pushed from beta"}, theirs)

	suggested, byOthers := mine(w.owner(), queueSuggestion)
	assert.NotEmpty(t, suggested)
	assert.NotEmpty(t, byOthers, "an agent's suggestions, which the owner pushed")
	suggested, _ = mine(w.role(t, "alpha-admin", w.alpha, "project-admin"), queueSuggestion)
	assert.Empty(t, suggested)
}

// One entry of the queue is read by itself: a term as its card, a wording as
// the places that write it, and a translation as its row of the pending list.
func TestReviewQueue_ReadsOneEntry(t *testing.T) {
	w := newReviewQueueWorkspace(t)
	in := "/api/v1/policy/" + w.alpha
	get := func(path, bearer string, out any) int {
		t.Helper()
		rec := w.do(t, http.MethodGet, in+path, bearer, "")
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
		}
		return rec.Code
	}

	entries := ofKind(w.read(t, w.owner(), "?limit=200&kind=suggestion"), queueSuggestion)
	i := slices.IndexFunc(entries, func(e queueEntry) bool { return e.Term != nil && e.Term.Text == "workbench" })
	require.GreaterOrEqual(t, i, 0)
	item := entries[i].Term.Item
	var card contextDeckCard
	require.Equal(t, http.StatusOK, get("/context/deck/card?kind="+string(item.Kind)+"&item="+url.QueryEscape(item.ID), w.owner(), &card))
	assert.Equal(t, item, card.Item)
	assert.NotEmpty(t, card.Revision, "what a decision names")
	assert.Equal(t, http.StatusNotFound, get("/context/deck/card?kind=concept&item=none", w.owner(), &card))
	assert.GreaterOrEqual(t, get("/context/deck/card?kind=concept&item=c-new", w.outsider, &card), 400)

	uses := func(bearer, body string) (contextUses, int) {
		t.Helper()
		rec := w.do(t, http.MethodPost, in+"/context/uses", bearer, body)
		var out contextUses
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		}
		return out, rec.Code
	}
	found, code := uses(w.owner(), `{"forms":["KEEP your work"]}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, 1, found.Blocks)
	assert.True(t, found.Complete)
	require.Len(t, found.Places, 1)
	assert.Equal(t, "zz-review.md", found.Places[0].Doc)
	assert.Equal(t, "keep your work", found.Places[0].Words, "as the document writes it")
	translations := w.read(t, w.owner(), "?kind=translation&locale=de")
	require.Len(t, translations.Entries, 1)
	assert.Equal(t, translations.Entries[0].Place.Block, found.Places[0].Block)
	for body, blocks := range map[string]int{
		`{"forms":["KEEP your work"],"case_sensitive":true}`:       0,
		`{"forms":["keep your wor"]}`:                              0,
		`{"forms":["keep your work", "", " ", "KEEP your work "]}`: 1,
	} {
		found, code = uses(w.owner(), body)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, blocks, found.Blocks, body)
	}
	for _, body := range []string{
		`{}`, `{"forms":[" "]}`, `{"forms":"work"}`, `{"forms":["a\u0000b"]}`,
		`{"forms":["` + strings.Repeat("å", usesMaxFormLen+1) + `"]}`,
	} {
		_, code = uses(w.owner(), body)
		assert.Equal(t, http.StatusBadRequest, code, body)
	}
	_, code = uses(w.outsider, `{"forms":["work"]}`)
	assert.GreaterOrEqual(t, code, 400)

	var one struct {
		Entries []struct {
			Locale string `json:"locale"`
		} `json:"entries"`
		Total int `json:"total"`
	}
	require.Equal(t, http.StatusOK, get("/pending-review/main?locales=fr,de&block="+url.QueryEscape(translations.Entries[0].BlockID), w.owner(), &one))
	assert.Equal(t, 2, one.Total, "the block's two languages, and no other block")
}

// A project can be deleted while a change it pushed still waits. The queue is
// still read, and the change is read and withdrawn.
func TestReviewQueue_OutlivesTheProjectOfAChange(t *testing.T) {
	env, f, _ := changeSetEnv(t)
	_, change := proposeKeeps(t, env, f, "mx-rule-orphan")
	require.NoError(t, env.s.ContentStore.DeleteProject(t.Context(), f.A))

	status, raw := env.send(t, pAdmin, f, http.MethodGet, "/api/v1/test/review/queue", nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	var q queueResponse
	require.NoError(t, json.Unmarshal(raw, &q))
	require.Len(t, ofKind(q, queueChange), 1)

	at := "/api/v1/test/changesets/" + change
	status, raw = env.send(t, pAdmin, f, http.MethodGet, at, nil)
	require.Equal(t, http.StatusOK, status, string(raw))
	status, raw = env.send(t, pAdmin, f, http.MethodPost, at+"/approve", map[string]string{})
	require.Equal(t, http.StatusOK, status, string(raw))
	status, raw = env.send(t, pAdmin, f, http.MethodPost, at+"/merge", map[string]string{})
	require.Equal(t, http.StatusNotFound, status, string(raw))
	status, raw = env.send(t, pAdmin, f, http.MethodPost, at+"/abandon", map[string]string{})
	require.Equal(t, http.StatusOK, status, string(raw))
}
