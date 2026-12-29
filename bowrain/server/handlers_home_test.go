package server

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bevent "github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// workspaceFeed reads a workspace's feed through its route.
func workspaceFeed(t *testing.T, srv *Server, token, query string) FeedResponse {
	t.Helper()
	rec := serve(t, srv, http.MethodGet, "/api/v1/test/feed"+query, token, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out FeedResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// Home's feed holds the entries of the projects the caller may view that are not
// archived, and the workspace's own for a caller who may view the workspace.
func TestFeed_HoldsTheProjectsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	ctx, srv := t.Context(), env.srv
	archived := mustCreateProject(t, srv, "Archived", env.wsID).ID
	require.NoError(t, srv.ContentStore.ArchiveProject(ctx, archived))
	for summary, project := range map[string]string{"guide": env.pid, "feeds": env.feeds, "workspace": "", "archived": archived, "deleted": "gone"} {
		require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{
			WorkspaceID: env.wsID, ProjectID: project, Type: bstore.ActivityItemPushed, Kind: bstore.FeedKindPush, Summary: summary,
		}))
	}
	require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{
		WorkspaceID: env.wsID, ProjectID: env.pid, Type: bstore.ActivityItemPushed, Kind: bstore.FeedKindConvergenceActivity,
		Summary: "a run with nothing to do", Data: map[string]string{"state": "converged"},
	}))
	for _, counts := range []map[string]int{{"blocks": 0, "files_removed": 0, "collections": 4}, {"blocks": 0, "files_removed": 1}} {
		require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{
			WorkspaceID: env.wsID, ProjectID: env.feeds, Type: bstore.ActivityItemPushed, Kind: bstore.FeedKindPush, Counts: counts,
		}))
	}

	read := func(t *testing.T, who, query string) (int, FeedResponse) {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, "/feed"+query, "")
		var out FeedResponse
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		}
		return rec.Code, out
	}
	told := func(t *testing.T, who, query string) []string {
		t.Helper()
		code, out := read(t, who, query)
		require.Equal(t, http.StatusOK, code)
		var of []string
		for _, e := range out.Entries {
			switch {
			case e.Kind != string(bstore.FeedKindPush):
			case e.Project == nil:
				of = append(of, "workspace")
			case e.Project.ID == env.pid:
				of = append(of, "guide")
			case e.Project.ID == env.feeds:
				of = append(of, "feeds")
			default:
				of = append(of, e.Project.ID)
			}
			if e.Project != nil {
				assert.NotEmpty(t, e.Project.Name)
			}
		}
		slices.Sort(of)
		return of
	}
	for _, tc := range []struct {
		who, query string
		want       []string
	}{
		{"owner", "", []string{"feeds", "feeds", "guide", "workspace"}},
		{"member", "", []string{"guide", "workspace"}},
		{"guest", "", []string{"guide"}},
		{"token", "", []string{"guide"}},
		{"owner", "?project_id=" + env.feeds, []string{"feeds", "feeds", "workspace"}},
		{"guest", "?project_id=" + env.pid, []string{"guide"}},
		{"owner", "?project_id=" + archived, []string{"workspace"}},
	} {
		assert.Equal(t, tc.want, told(t, tc.who, tc.query), "%s %s", tc.who, tc.query)
	}
	for _, e := range func() []FeedEntry { _, out := read(t, "owner", ""); return out.Entries }() {
		assert.NotEqual(t, string(bstore.FeedKindConvergenceActivity), e.Kind, "a run that had nothing to do is no news")
		assert.NotContains(t, e.Counts, "collections", "a push that changed nothing is no news")
	}
	code, _ := read(t, "member", "?project_id="+env.feeds)
	assert.Equal(t, http.StatusNotFound, code, "a project the caller may not view")
	code, _ = read(t, "owner", "?kind=nonsense")
	assert.Equal(t, http.StatusBadRequest, code)
	code, _ = read(t, "owner", "?cursor=nonsense")
	assert.Equal(t, http.StatusBadRequest, code)
}

// Where drafting stands still is told for the projects in view, on the stream
// they open with, and a reader learns whether they may send documents back.
func TestStoppedDrafting(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	ctx, srv := t.Context(), env.srv
	runs := bstore.NewConvergenceRunStore(srv.ContentStore.(*bstore.PostgresStore).SQLDB())
	srv.ConvergenceRunStore = runs
	archived := mustCreateProject(t, srv, "Archived", env.wsID).ID
	require.NoError(t, runs.HoldWork(ctx, archived, "main", "fr", []string{"a.json"}, StallNeedsCredits))
	require.NoError(t, srv.ContentStore.ArchiveProject(ctx, archived))
	require.NoError(t, runs.HoldWork(ctx, env.feeds, "main", "fr", []string{"a.json"}, StallNeedsCredits))
	require.NoError(t, runs.HoldWork(ctx, env.pid, "feature", "fr", []string{"a.json"}, StallNeedsCredits))
	for _, item := range []string{"b.json", "a.json"} {
		for range bstore.MaxDraftAttempts {
			_, err := runs.RecordDraftAttempt(ctx, env.pid, "main", item, "fr", 0, true)
			require.NoError(t, err)
		}
	}

	read := func(t *testing.T, who, query string) []StoppedDrafting {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, "/drafting"+query, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out StoppedDraftingResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.NotNil(t, out.Stopped)
		return out.Stopped
	}
	of := func(t *testing.T, stopped []StoppedDrafting, project string) StoppedDrafting {
		t.Helper()
		i := slices.IndexFunc(stopped, func(s StoppedDrafting) bool { return s.Project.ID == project })
		require.GreaterOrEqual(t, i, 0, "%s is in the answer", project)
		return stopped[i]
	}

	all := read(t, "owner", "")
	require.Len(t, all, 2)
	guide := of(t, all, env.pid)
	assert.Equal(t, StallNeedsPerson, guide.Reason)
	assert.Equal(t, "main", guide.Stream)
	assert.Equal(t, []StoppedDocument{{Name: "a.json", Locale: "fr"}, {Name: "b.json", Locale: "fr"}}, guide.Documents)
	assert.True(t, guide.MayTryAgain)
	credits := of(t, all, env.feeds)
	assert.Equal(t, StallNeedsCredits, credits.Reason)
	assert.Empty(t, credits.Documents, "a pause of the whole project names no document")

	mine := read(t, "member", "")
	require.Len(t, mine, 1, "the member may not view the feeds")
	assert.Equal(t, env.pid, mine[0].Project.ID)
	guests := read(t, "guest", "")
	require.Len(t, guests, 1)
	assert.False(t, guests[0].MayTryAgain, "a guest may not manage the project")

	// A source text that is not approved holds a document once, whatever its
	// languages, and names who may approve it.
	ids := []string{"g.json", "f.json", "e.json", "d.json", "c.json", "b.json", "a.json"}
	for _, locale := range []string{"fr", "de"} {
		require.NoError(t, runs.HoldWork(ctx, env.pid, "review", locale, ids, convergence.StallSourceNotReady))
	}
	for who, may := range map[string]bool{"owner": true, "guest": false} {
		waits := read(t, who, "?project_id="+env.pid+"&stream=review")
		require.Len(t, waits, 1)
		assert.Equal(t, convergence.StallSourceNotReady, waits[0].Reason)
		assert.Equal(t, []StoppedDocument{{Name: "a.json"}, {Name: "b.json"}, {Name: "c.json"}, {Name: "d.json"}, {Name: "e.json"}},
			waits[0].Documents)
		assert.Equal(t, 2, waits[0].MoreDocuments)
		assert.Equal(t, may, waits[0].MayApprove, who)
	}

	// Files that wait for credits before they are read, one of them in a project
	// that the guest may not view.
	reading, err := jobs.NewExtractionJobStore(srv.ContentStore.(*bstore.PostgresStore).DB())
	require.NoError(t, err)
	srv.ExtractionJobStore = reading
	for item, project := range map[string]string{"a.json": env.pid, "b.json": env.pid, "c.json": env.feeds} {
		_, err := reading.(jobs.HeldExtractionStore).HoldExtractionJob(ctx, &jobs.ExtractionJob{
			ID: item, WorkspaceID: env.wsID, ProjectID: project, ItemName: item, Locale: "en", WaitsFor: jobs.WaitsForCredits,
		})
		require.NoError(t, err)
	}
	unread := func(who, query string) map[string]int {
		files := map[string]int{}
		for _, s := range read(t, who, query) {
			if s.Reason == stallReadingNeedsCredits {
				files[s.Project.ID] = s.Files
			}
		}
		return files
	}
	assert.Equal(t, map[string]int{env.pid: 2, env.feeds: 1}, unread("owner", ""))
	assert.Equal(t, map[string]int{env.pid: 2}, unread("guest", ""))
	assert.Equal(t, map[string]int{env.feeds: 1}, unread("owner", "?project_id="+env.feeds))
	srv.ExtractionJobStore = nil

	on := read(t, "owner", "?project_id="+env.pid+"&stream=feature")
	require.Len(t, on, 1)
	assert.Equal(t, StallNeedsCredits, on[0].Reason)
	rec := env.ask(t, "member", http.MethodGet, "/drafting?project_id="+env.feeds, "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// A save of a voice profile names the profile.
func TestFeed_NamesTheVoiceProfile(t *testing.T) {
	env := newThingsEnv(t)
	counts := platev.ContextCounts{}
	counts.Add(platev.ContextItemVoiceProfile, platev.ContextOpEdit, 1)
	require.NoError(t, env.srv.ActivityStore.Create(t.Context(), &bstore.Activity{
		WorkspaceID: env.wsID, Type: bstore.ActivityContextChanged, Kind: bstore.FeedKindContextChange,
		Data: platev.ContextChange{
			ItemID: "docs-voice", Counts: counts, Extra: map[string]string{"name": "Docs"},
		}.Data(),
	}))
	rec := env.ask(t, "owner", http.MethodGet, "/feed?kind=context_change", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var out FeedResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Entries, 1)
	assert.Equal(t, []platev.ContextSample{{
		Kind: platev.ContextItemVoiceProfile, Operation: platev.ContextOpEdit, Term: "Docs",
	}}, out.Entries[0].Samples)
}

// An entry about a decision says what it led to in the projects the caller may
// view, and each number lists its texts there.
func TestFeed_SaysWhatADecisionLedTo(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	env.ofTheGuide(t)
	ctx, srv, cs := t.Context(), env.srv, env.srv.ContentStore.(*bstore.PostgresStore)
	runs := srv.ConvergenceRunStore
	entry := func(a bstore.Activity) string {
		t.Helper()
		a.WorkspaceID = env.wsID
		require.NoError(t, srv.ActivityStore.Create(ctx, &a))
		return a.ID
	}
	set := bstore.Activity{Type: bstore.ActivityReviewDecided, Kind: bstore.FeedKindChangeSet, EntityID: "cs-1"}
	approved, merged := set, set
	approved.Data, merged.Data = map[string]string{"state": "approved"}, map[string]string{"state": "merged"}
	entry(approved)
	put := entry(merged)
	voice := entry(bstore.Activity{EventID: "ev-voice", Type: bstore.ActivityContextChanged, Kind: bstore.FeedKindContextChange})
	quiet := entry(bstore.Activity{EventID: "ev-quiet", Type: bstore.ActivityContextChanged, Kind: bstore.FeedKindContextChange})
	for _, project := range []string{env.pid, env.feeds} {
		proj, err := cs.GetProject(ctx, project)
		require.NoError(t, err)
		proj.TargetLanguages = []model.LocaleID{"nb"}
		require.NoError(t, cs.UpdateProject(ctx, proj))
		var blocks []*model.Block
		for _, text := range []string{"One", "Two"} {
			b := model.NewBlock(text, text)
			b.SetTargetText("nb", text+" på norsk")
			b.StampTargetProvenance("nb", model.TargetStatusTranslated, model.Origin{Kind: model.OriginAI})
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreItem(ctx, project, "main", &platstore.Item{Name: "led.txt", Format: "txt"}))
		require.NoError(t, cs.StoreBlocksForItem(ctx, project, "main", "led.txt", blocks))
		require.NoError(t, cs.SetBlockOrder(ctx, project, "main", "led.txt", []string{"One", "Two"}))
		rows, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: project, Stream: "main", ItemName: "led.txt"})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		slices.SortFunc(rows, func(a, b *venue.StoredBlock) int { return cmp.Compare(a.SourceID, b.SourceID) })
		var refs []bstore.TranslationRef
		for _, r := range rows {
			refs = append(refs, bstore.TranslationRef{BlockID: r.Block.ID, Locale: "nb"})
		}
		require.NoError(t, runs.AskForDecisions(ctx, project, "main", []bstore.Decision{{ID: "ev-voice", Everything: true, At: time.Now()}, {ID: "cs-1", Concepts: []string{"c"}, At: time.Now()}}))
		require.NoError(t, runs.RecordFailedFor(ctx, project, "main", "cs-1", refs))
		require.NoError(t, runs.RecordFailedFor(ctx, project, "main", "ev-voice", refs[:1]))
		require.NoError(t, runs.RecordDraftedAgain(ctx, project, "main", "nb", []string{refs[1].BlockID}))
		require.NoError(t, runs.FinishDecisions(ctx, project, "main", []bstore.DecisionRun{
			{Decision: "ev-voice", Checked: 2, Texts: refs}, {Decision: "cs-1", Checked: 2, Texts: refs},
		}))
	}

	numbers := func(who, query string) map[string]*bstore.LedTo {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, "/feed?kind=context_change,change_set&limit=50"+query, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out FeedResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		got := map[string]*bstore.LedTo{}
		for _, e := range out.Entries {
			if e.LedTo != nil {
				got[e.ID] = e.LedTo
			}
		}
		return got
	}
	assert.Equal(t, map[string]*bstore.LedTo{voice: {Checked: 4, Waiting: 2}, put: {Checked: 4, Drafted: 2, Waiting: 2}}, numbers("owner", ""),
		"the entry of a change set's approval, and a decision nothing was checked for, say nothing")
	one := map[string]*bstore.LedTo{voice: {Checked: 2, Waiting: 1}, put: {Checked: 2, Drafted: 1, Waiting: 1}}
	assert.Equal(t, one, numbers("owner", "&project_id="+env.feeds))
	assert.Equal(t, one, numbers("member", ""), "a project the caller may not view does not count")
	assert.Empty(t, numbers("guest", ""), "an entry of the workspace is not for who sees one project")

	list := func(who, id, query string) (int, FeedLedToResponse) {
		t.Helper()
		rec := env.ask(t, who, http.MethodGet, "/feed/"+id+"/led-to"+query, "")
		var out FeedLedToResponse
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		}
		return rec.Code, out
	}
	said := func(out FeedLedToResponse) (texts []string) {
		for _, x := range out.Items {
			assert.NotEmpty(t, x.Project.Name)
			assert.Equal(t, "led.txt", x.Place.Doc)
			texts = append(texts, model.RunsText(x.Text))
		}
		return texts
	}
	code, all := list("owner", put, "?limit=3")
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, 4, all.Total)
	assert.Equal(t, bstore.LedTo{Checked: 4, Drafted: 2, Waiting: 2}, all.LedTo)
	assert.Equal(t, []string{"One på norsk", "Two på norsk", "One på norsk"}, said(all))
	_, rest := list("owner", put, "?limit=3&offset=3")
	assert.Equal(t, []string{"Two på norsk"}, said(rest))
	_, drafted := list("member", put, "?show=drafted")
	assert.Equal(t, 1, drafted.Total)
	require.Equal(t, []string{"Two på norsk"}, said(drafted))
	assert.Equal(t, env.pid, drafted.Items[0].Project.ID)
	_, waiting := list("owner", voice, "?show=waiting&project_id="+env.feeds)
	assert.Equal(t, []string{"One på norsk"}, said(waiting))
	_, none := list("owner", quiet, "")
	assert.Zero(t, none.Total)
	code, _ = list("owner", put, "?show=all")
	assert.Equal(t, http.StatusBadRequest, code)
	for who, id := range map[string]string{"guest": put, "owner": env.activity, "member": "nothing"} {
		code, _ = list(who, id, "")
		assert.Equal(t, http.StatusNotFound, code, who)
	}
}

// An entry about somebody's work on texts shows the last texts with what they
// said before, and counts each text once.
func TestFeed_ShowsTheTextsSomebodyChanged(t *testing.T) {
	srv, token, stop := feedServer(t)
	ctx, cs := t.Context(), srv.ContentStore.(*bstore.PostgresStore)
	var blocks []*model.Block
	for id, nb := range map[string]string{"Hello": "Hallo", "Goodbye": "Adjø", "Yes": "Ja"} {
		b := &model.Block{ID: id, Translatable: true}
		b.SetSourceText(id)
		b.SetTargetText("nb", nb)
		blocks = append(blocks, b)
	}
	require.NoError(t, cs.StoreItem(ctx, "p-feed", "main", &platstore.Item{Name: "a.txt", Format: "txt", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p-feed", "main", "a.txt", blocks))
	stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p-feed", Stream: "main", ItemName: "a.txt"})
	require.NoError(t, err)
	ids := map[string]string{}
	for _, sb := range stored {
		ids[sb.Block.SourceText()] = sb.Block.ID
	}
	bob := &platauth.User{ID: "bob", Email: "bob@example.com", Name: "Bob"}
	require.NoError(t, srv.AuthStore.CreateUser(ctx, bob))
	require.NoError(t, srv.AuthStore.AddMember(ctx, "test-ws", bob.ID, platauth.RoleOwner))
	bobs, err := platauth.GenerateToken(bob, "test-secret", time.Hour)
	require.NoError(t, err)

	send := func(who, source, locale string, op func(change.Ref, string) change.Op) {
		t.Helper()
		sb, err := cs.GetBlock(ctx, "p-feed", "main", ids[source])
		require.NoError(t, err)
		sb.Block.SourceLocale = "en"
		ref := at("a.txt", ids[source], locale)
		rec := serve(t, srv, http.MethodPost, "/api/v1/test/projects/p-feed/streams/main/changes", who,
			change.Set{Ops: []change.Op{op(ref, model.EditionRevision(sb.Block, ref.Edition))}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var res change.Result
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
		require.Equal(t, change.SetApplied, res.Status, rec.Body.String())
	}
	write := func(text string) func(change.Ref, string) change.Op {
		return func(ref change.Ref, rev string) change.Op { return setText(ref, rev, text) }
	}
	send(bobs, "Hello", "nb", write("Hei"))
	send(token, "Hello", "nb", write("Heisann"))
	send(token, "Hello", "nb", write("God dag"))
	approve := func(ref change.Ref, rev string) change.Op { return decide(ref, rev, change.OutcomeEstablish) }
	send(token, "Yes", "nb", approve)
	send(token, "Hello", "nb", approve)
	stop()

	var mine, others FeedEntry
	for _, e := range workspaceFeed(t, srv, token, "?kind="+string(bstore.FeedKindReviewSummary)).Entries {
		require.NotNil(t, e.Project)
		assert.Equal(t, "Docs", e.Project.Name)
		if e.Actor.Viewer {
			mine = e
		} else {
			others = e
		}
	}
	assert.Equal(t, map[string]int{"edited": 1, "approved": 2}, mine.Counts, "a text saved twice is changed once")
	require.Len(t, mine.Texts, 2)
	assert.Equal(t, 2, mine.TextCount, "a text changed and then approved is one text")
	assert.Equal(t, 1, others.TextCount)
	code, ofProject := getFeed(t, srv, token, "p-feed", nil)
	require.Equal(t, http.StatusOK, code)
	for _, e := range entriesByKind(ofProject)[string(bstore.FeedKindReviewSummary)] {
		assert.Equal(t, map[string]int{mine.ID: 2, others.ID: 1}[e.ID], e.TextCount, "the feed of a project counts alike")
	}
	assert.Equal(t, map[string]int{"edited": 1}, others.Counts)
	require.Len(t, others.Texts, 1)

	texts := map[string]FeedText{}
	for _, x := range mine.Texts {
		texts[model.RunsText(x.Source)] = x
	}
	hello := texts["Hello"]
	assert.Equal(t, "Hei", model.RunsText(hello.Was), "what it said before the reader's own first change")
	assert.Equal(t, "God dag", model.RunsText(hello.Text), "what their last change left")
	assert.Equal(t, "a.txt", hello.Place.Doc)
	assert.Equal(t, "nb", hello.Locale)
	assert.Empty(t, texts["Yes"].Was, "a decision changes no words")
	assert.Equal(t, "Ja", model.RunsText(texts["Yes"].Text))
	assert.Equal(t, "Hallo", model.RunsText(others.Texts[0].Was))
	assert.Equal(t, "Hei", model.RunsText(others.Texts[0].Text), "another person's later change is not theirs")
}

// Somebody's change of the source text shows what it said before.
func TestFeed_ShowsTheSourceSomebodyChanged(t *testing.T) {
	srv, token, stop := feedServer(t)
	ctx, cs := t.Context(), srv.ContentStore
	require.NoError(t, cs.StoreItem(ctx, "p-feed", "main", &platstore.Item{Name: "a.txt", Format: "txt", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, "p-feed", "main", "a.txt", []*model.Block{model.NewBlock("one", "Hello")}))
	for _, text := range []string{"Hello there", "Hello again"} {
		stored, err := cs.GetBlocks(ctx, platstore.BlockQuery{ProjectID: "p-feed", Stream: "main", ItemName: "a.txt"})
		require.NoError(t, err)
		b := stored[0].Block
		b.SourceLocale = "en"
		ref := at("a.txt", b.ID, "")
		rec := serve(t, srv, http.MethodPost, "/api/v1/test/projects/p-feed/streams/main/changes", token,
			change.Set{Ops: []change.Op{setText(ref, model.EditionRevision(b, ref.Edition), text)}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	stop()
	entries := workspaceFeed(t, srv, token, "?kind="+string(bstore.FeedKindReviewSummary)).Entries
	require.Len(t, entries, 1)
	require.Len(t, entries[0].Texts, 1)
	assert.Equal(t, "Hello again", model.RunsText(entries[0].Texts[0].Source))
	assert.Equal(t, "Hello", model.RunsText(entries[0].Texts[0].Was))
	assert.Nil(t, entries[0].Texts[0].Text)
}

// Somebody's own change of a term is in the feed with its words, and so is a
// change set with what it changes. The change set's merge does not tell of the
// same terms once more.
func TestFeed_ShowsWhatHappenedToTerms(t *testing.T) {
	p := proposedTermOn(t, platauth.SoDOff)
	srv := p.s
	both := termtypes.Concept{ID: "c-both", Terms: []termtypes.Term{{Text: "crane", Locale: "en", Status: model.TermApproved}}}
	termscope.Limit(&both, p.f.A, p.f.B)
	p.seedConcept(t, p.f, reachShared, both)
	srv.ActivityStore = bstore.NewActivityStore(p.cs.SQLDB())
	recorder := bevent.NewActivityRecorder(srv.ActivityStore, srv.EventBus,
		bevent.WithProjectWorkspaces(&contentStoreWorkspaceResolver{store: srv.ContentStore}))
	t.Cleanup(recorder.Close)

	add := func(who principalKind, project, text string) {
		t.Helper()
		p.ask(t, who, p.f, http.MethodPost, "/concepts", AddConceptRequest{
			ProjectID: project, Terms: []TermInfoResponse{{Text: text, Locale: "en", Status: string(model.TermApproved)}},
		}, nil)
	}
	add(pOwner, p.f.A, "berth")
	add(pOwner, "", "quay")
	add(pTranslator, p.f.A, "hawser")
	p.ask(t, pTranslator, p.f, http.MethodPost, "/concepts/"+p.conceptIDWithTerm(t, "berth")+"/widen", nil, nil)
	p.editConcept(t, pOwner, p.f, "berth", func(cp *termtypes.Concept) { cp.Definition = "where a ship lies" })
	p.editConcept(t, pOwner, p.f, "crane", func(cp *termtypes.Concept) { cp.Definition = "it lifts" })
	p.mergeOps(t, pOwner, pAdmin, p.f, map[string]any{"op": knowledge.OpTermAdd, "payload": forbids(p.cid, "warning").Payload})
	recorder.Close()

	type told struct {
		project string
		sample  platev.ContextSample
	}
	var terms []told
	var sets []FeedEntry
	for _, e := range workspaceFeed(t, srv, p.owner, "?limit=100").Entries {
		switch e.Kind {
		case string(bstore.FeedKindContextChange):
			line := told{}
			if e.Project != nil {
				line.project = e.Project.ID
			}
			if e.Samples != nil {
				line.sample = e.Samples[0]
			}
			terms = append(terms, line)
		case string(bstore.FeedKindChangeSet):
			sets = append(sets, e)
		}
	}
	term := func(op platev.ContextOperation, text string) platev.ContextSample {
		return platev.ContextSample{Kind: platev.ContextItemTerm, Operation: op, Term: text}
	}
	assert.ElementsMatch(t, []told{
		{p.f.A, term(platev.ContextOpAdd, "berth")},
		{p.f.A, term(platev.ContextOpEdit, "berth")},
		{"", term(platev.ContextOpAdd, "quay")},
		{p.f.A, term(platev.ContextOpPropose, "hawser")},
		{p.f.A, term(platev.ContextOpPropose, "berth")},
		{"", platev.ContextSample{}},
	}, terms, "a term of two projects is filed under neither and is not named")

	require.NotEmpty(t, sets)
	for _, e := range sets {
		assert.NotEqual(t, "created", e.State)
		require.NotNil(t, e.Change, e.State)
		require.Len(t, e.Change.Ops, 1)
		assert.Equal(t, knowledge.OpTermAdd, e.Change.Ops[0].Op)
		assert.Contains(t, string(e.Change.Ops[0].Payload), "warning")
		assert.Equal(t, map[string]string{p.cid: "alert"}, e.Change.ConceptNames)
	}
}

// An entry shows the first few rules a push brought, and says that there are
// more.
func TestFirstOfRelease(t *testing.T) {
	release := func(n int) knowledge.ChangeSetOp {
		p := knowledge.LogReleasePayload{ProjectID: "a", Ops: []string{"op"}}
		for range n {
			p.Changes = append(p.Changes, knowledge.LogReleaseChange{Kind: "term", Text: "x"})
		}
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		return knowledge.ChangeSetOp{Op: knowledge.OpLogRelease, Payload: raw}
	}
	got, more := firstOfRelease(release(feedChangeParts))
	assert.False(t, more)
	assert.Equal(t, release(feedChangeParts), got)
	got, more = firstOfRelease(release(feedChangeParts + 5))
	assert.True(t, more)
	var p knowledge.LogReleasePayload
	require.NoError(t, json.Unmarshal(got.Payload, &p))
	assert.Len(t, p.Changes, feedChangeParts)
	other := knowledge.ChangeSetOp{Op: knowledge.OpTermAdd, Payload: json.RawMessage(`{}`)}
	got, more = firstOfRelease(other)
	assert.False(t, more)
	assert.Equal(t, other, got)
}

// The feed reads a concept that forbids a term as a word rule, and any other as
// the term to write.
func TestRuleSample(t *testing.T) {
	term := func(text string, locale model.LocaleID, status model.TermStatus) termtypes.Term {
		return termtypes.Term{Text: text, Locale: locale, Status: status}
	}
	for name, tt := range map[string]struct {
		terms []termtypes.Term
		want  platev.ContextSample
	}{
		"no terms": {},
		"a term": {
			[]termtypes.Term{term("invoice", "en", model.TermApproved), term("Rechnung", "de", model.TermPreferred)},
			platev.ContextSample{Kind: platev.ContextItemTerm, Term: "invoice"},
		},
		"one to avoid": {
			[]termtypes.Term{term("bill", "en", model.TermForbidden)},
			platev.ContextSample{Kind: platev.ContextItemTermRule, Term: "bill"},
		},
		"one to write for another": {
			[]termtypes.Term{term("invoice", "en", model.TermPreferred), term("bill", "en", model.TermForbidden)},
			platev.ContextSample{Kind: platev.ContextItemTermRule, Term: "bill", Replacement: "invoice"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, ruleSample(termtypes.Concept{Terms: tt.terms}))
		})
	}
}

// An entry about a push shows the first of its texts, the changed ones before the
// new ones, each as the push left it with what it said before.
func TestFeed_ShowsTheTextsOfAPush(t *testing.T) {
	srv, token, _ := feedServer(t)
	cs, ctx, pid := srv.ContentStore, t.Context(), "p-feed"
	require.NoError(t, cs.StoreItem(ctx, pid, "main", &platstore.Item{Name: "page.txt", Format: "txt"}))
	push := func(id string, texts [][3]string) FeedEntry {
		t.Helper()
		var blocks []*model.Block
		for _, x := range texts {
			b := model.NewBlock(x[0], x[1])
			if x[2] != "" {
				b.SetTargetText("fr", x[2])
			}
			blocks = append(blocks, b)
		}
		require.NoError(t, cs.StoreBlocksForItem(bstore.WithChangeContext(ctx, bstore.ChangeContext{CorrelationID: id}), pid, "main", "page.txt", blocks))
		require.NoError(t, srv.ActivityStore.Create(ctx, &bstore.Activity{
			ID: "e-" + id, WorkspaceID: "test-ws", ProjectID: pid, Stream: "main", Type: bstore.ActivityItemPushed, Kind: bstore.FeedKindPush,
			Data: map[string]string{"correlation_id": id},
		}))
		return FeedEntry{ID: "e-" + id}
	}
	shown := func(e FeedEntry) (out []string) {
		t.Helper()
		for _, got := range workspaceFeed(t, srv, token, "").Entries {
			if got.ID == e.ID {
				for _, x := range got.Texts {
					line := x.Place.Block + " " + x.Locale + ": " + model.RunsText(x.Source)
					if x.Text != nil {
						line += " = " + model.RunsText(x.Text)
					}
					if x.Was != nil {
						line += " (was " + model.RunsText(x.Was) + ")"
					}
					out = append(out, line)
				}
			}
		}
		return out
	}

	first := push("p1", [][3]string{{"a", "Alpha", "Un"}, {"b", "Beta", ""}, {"c", "Gamma", ""}, {"d", "Delta", ""}})
	assert.Equal(t, []string{"a en: Alpha", "b en: Beta", "c en: Gamma"}, shown(first), "a new text comes once, as its source")
	second := push("p2", [][3]string{{"new", "New", ""}, {"a", "Alpha", "Une"}, {"b", "Beta two", ""}, {"c", "Gamma", ""}, {"d", "Delta", "Quatre"}})
	assert.Equal(t, []string{"b en: Beta two (was Beta)", "a fr: Alpha = Une (was Un)", "new en: New"}, shown(second))
	assert.Equal(t, []string{"a en: Alpha", "b en: Beta", "c en: Gamma"}, shown(first), "an entry says what its own push wrote")
	third := push("p3", [][3]string{{"b", "Beta three", ""}})
	assert.Equal(t, []string{"b en: Beta three (was Beta two)"}, shown(third))
	assert.Equal(t, "b en: Beta two (was Beta)", shown(second)[0])

	// The earlier wordings go with the document.
	replaced := func() (n int) {
		t.Helper()
		require.NoError(t, cs.(*bstore.PostgresStore).SQLDB().QueryRowContext(ctx,
			`SELECT count(*) FROM block_history WHERE project_id = $1 AND coded_text LIKE '%Beta%'`, pid).Scan(&n))
		return n
	}
	assert.Equal(t, 2, replaced())
	require.NoError(t, cs.DeleteProject(ctx, pid))
	assert.Zero(t, replaced())
}
