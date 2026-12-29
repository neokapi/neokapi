package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

func readAs[T any](t *testing.T, env *thingsEnv, who, path string) T {
	t.Helper()
	var out T
	rec := env.ask(t, who, http.MethodGet, path, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

// The list of change-sets, their counts, the queue and a concept's story hold
// the change-sets whose every concept and project the caller may view.
func TestChangeSets_HoldWhatIsInView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	ctx, ks := t.Context(), env.srv.KnowledgeStore
	release, err := json.Marshal(knowledge.LogReleasePayload{ProjectID: env.feeds, Ops: []string{"op1"}, Digest: "d"})
	require.NoError(t, err)
	relation := []byte(`{"relation":{"id":"r","source_id":"c-open","target_id":"` + env.concept + `","relation_type":"RELATED"}}`)
	open := env.propose(t, "Of the guide", "someone", env.addsTerm(t, "c-open", "manual"))
	env.propose(t, "Of both", "someone", env.addsTerm(t, "c-open", "manual"), knowledge.ChangeSetOp{Op: knowledge.OpRelationAdd, Payload: relation})
	env.propose(t, "Of the feed's log", "someone", knowledge.ChangeSetOp{Op: knowledge.OpLogRelease, Payload: release})
	require.NoError(t, ks.SetChangeSetStatus(ctx, env.wsID, open, knowledge.ChangeSetInReview))
	require.NoError(t, ks.SetChangeSetStatus(ctx, env.wsID, env.changeset, knowledge.ChangeSetInReview))
	// Ten digits, which no time in a response holds in a row.
	const impact = 9876543210
	require.NoError(t, ks.SetChangeSetImpact(ctx, env.wsID, open, &knowledge.ImpactSummary{TotalBlocks: impact}))

	inView, all := []string{"Of the guide"}, []string{"Of both", "Of the feed's log", "Of the guide", "Rename the feed term"}
	for who, want := range map[string][]string{"member": inView, "owner": all} {
		t.Run(who, func(t *testing.T) {
			names := func(path string) (out []string) {
				for _, cs := range readAs[[]knowledge.ChangeSetSummary](t, env, who, path) {
					out = append(out, cs.Name)
					assert.Positive(t, cs.OpsCount)
				}
				slices.Sort(out)
				return out
			}
			assert.Equal(t, want, names("/changesets"))
			reviews := slices.DeleteFunc(slices.Clone(want), func(n string) bool { return n == "Of both" || n == "Of the feed's log" })
			assert.Equal(t, reviews, names("/changesets?status=in_review"))

			var queued []string
			queue := readAs[struct {
				Entries []queueEntry `json:"entries"`
			}](t, env, who, "/review/queue?kind="+queueChange)
			for _, e := range queue.Entries {
				if e.Kind == queueChange {
					queued = append(queued, e.Line)
				}
			}
			slices.Sort(queued)
			assert.Equal(t, reviews, queued)

			var told []string
			for _, e := range readAs[ConceptStoryResponse](t, env, who, "/concepts/c-open/story").Entries {
				if e.Kind == "changeset" {
					told = append(told, e.Ref)
				}
			}
			assert.Len(t, told, map[string]int{"member": 1, "owner": 2}[who])
		})
	}

	// The stored impact counts every project's content.
	assert.NotNil(t, readAs[knowledge.ChangeSet](t, env, "owner", "/changesets/"+open).Impact)
	for _, path := range []string{"/changesets", "/changesets/" + open, "/changesets/" + open + "/blast-radius", "/concepts/c-open/story"} {
		assert.Contains(t, env.ask(t, "owner", http.MethodGet, path, "").Body.String(), strconv.Itoa(impact), path)
		assert.NotContains(t, env.ask(t, "member", http.MethodGet, path, "").Body.String(), strconv.Itoa(impact), path)
	}

	// A guest of the guide may not view the workspace's change-sets.
	env.ofTheGuide(t)
	for _, who := range []string{"guest", "token"} {
		for _, path := range []string{"/changesets", "/changesets/" + open} {
			assert.Equal(t, http.StatusForbidden, env.ask(t, who, http.MethodGet, path, "").Code, "%s %s", who, path)
		}
	}
}

// A concept's story holds what each change-set does to the concept, and a
// revision has the name of the change-set that made it, however the summary was
// stored. It has neither where the caller may not view the change-set.
func TestConceptStory_HoldsWhatAChangeSetDoes(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	ctx, ks := t.Context(), env.srv.KnowledgeStore
	forbids := knowledge.ChangeSetOp{Op: knowledge.OpTermStatus, Payload: []byte(`{"concept_id":"c-open","locale":"en","text":"guide","from":"admitted","to":"forbidden"}`)}
	name := `Mark "guide" (en) forbidden`
	open := env.propose(t, name, "someone", forbids)
	both := env.propose(t, "Of both", "someone", env.addsTerm(t, "c-open", "manual"), env.addsTerm(t, env.concept, "input"))
	for i, cs := range []string{open, both} {
		require.NoError(t, ks.AddRevision(ctx, &knowledge.ConceptRevision{
			WorkspaceID: env.wsID, ConceptID: "c-open", Rev: int64(i + 1), Snapshot: json.RawMessage(`{}`), Actor: "someone",
			Summary: fmt.Sprintf("merged change-set %q", map[string]string{open: name, both: "Of both"}[cs]), ChangesetID: cs, CreatedAt: time.Now(),
		}))
	}

	told := func(who string) (map[string]ConceptStoryEntry, ConceptStoryResponse) {
		story := readAs[ConceptStoryResponse](t, env, who, "/concepts/c-open/story")
		by := map[string]ConceptStoryEntry{}
		for _, e := range story.Entries {
			by[e.Kind+" "+e.Ref] = e
		}
		return by, story
	}
	kinds := func(ops []FeedChangeOp) (out []knowledge.OpType) {
		for _, op := range ops {
			out = append(out, op.Op)
		}
		return out
	}

	member, story := told("member")
	assert.Equal(t, name, member["revision 1"].Summary)
	assert.Equal(t, []knowledge.OpType{knowledge.OpTermStatus}, kinds(member["revision 1"].Ops))
	assert.Equal(t, member["revision 1"].Ops, member["changeset "+open].Ops)
	assert.Contains(t, story.ConceptNames, "c-open")
	assert.Empty(t, member["revision 2"].Summary)
	assert.Empty(t, member["revision 2"].Ops)
	assert.NotContains(t, env.ask(t, "member", http.MethodGet, "/concepts/c-open/story", "").Body.String(), "Of both")

	owner, _ := told("owner")
	assert.Equal(t, "Of both", owner["revision 2"].Summary)
	assert.Equal(t, []knowledge.OpType{knowledge.OpTermAdd}, kinds(owner["revision 2"].Ops), "the operation on another concept is not in the story")
}

func TestOpsOnConcept(t *testing.T) {
	for payload, on := range map[string]bool{
		`{"concept_id":"c"}`:                             true,
		`{"concept":{"id":"c"}}`:                         true,
		`{"relation":{"source_id":"c","target_id":"d"}}`: true,
		`{"relation":{"source_id":"d","target_id":"c"}}`: true,
		`{"concept_id":"d"}`:                             false,
		`{"relation_id":"r"}`:                            false,
		`{"project_id":"p","changes":[{"kind":"term"}]}`: false,
	} {
		ops := []*knowledge.ChangeSetOp{{Payload: json.RawMessage(payload)}}
		assert.Equal(t, on, len(opsOnConcept(ops, "c")) == 1, payload)
	}
}

// An operation that names what the caller may not view is refused as one that
// names what is not there, and a pilot in such a project is not listed.
func TestChangeSet_TakesWhatItsAuthorMayView(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	member := env.userID(t, "member")
	mine := env.propose(t, "Mine", member, env.addsTerm(t, "c-open", "manual"))
	add := func(who, op string) (int, string) {
		rec := env.ask(t, who, http.MethodPost, "/changesets/"+mine+"/ops", op)
		return rec.Code, rec.Body.String()
	}
	term := func(concept string) string {
		return `{"op":"term.add","payload":{"concept_id":"` + concept + `","term":{"text":"feed","locale":"en","status":"approved"}}}`
	}
	limit := func(project string) string {
		return `{"op":"concept.create","payload":{"concept":{"id":"c-new","properties":{"` + platstore.ProjectsProperty + `":"` + project + `"},"terms":[{"text":"feed","locale":"en"}]}}}`
	}
	for name, op := range map[string]string{
		"a hidden concept": term(env.concept), "an unknown concept": term(noSuchThing),
		"a deletion of a hidden concept":   `{"op":"concept.delete","payload":{"concept_id":"` + env.concept + `"}}`,
		"a deletion of an unknown concept": `{"op":"concept.delete","payload":{"concept_id":"` + noSuchThing + `"}}`,
		"a hidden project":                 limit(env.feeds), "an unknown project": limit(noSuchThing),
	} {
		code, body := add("member", op)
		assert.Equal(t, http.StatusNotFound, code, name)
		assert.JSONEq(t, `{"error":"the change refers to a concept or a project that was not found"}`, body, name)
	}
	for _, op := range []string{term("c-open"), limit(env.pid), term("c-new")} {
		code, body := add("member", op)
		assert.Equal(t, http.StatusCreated, code, body)
	}

	for _, project := range []string{env.pid, env.feeds} {
		require.NoError(t, env.srv.KnowledgeStore.AddPilot(t.Context(), &knowledge.Pilot{
			WorkspaceID: env.wsID, ChangesetID: mine, ProjectID: project, Stream: "main", CreatedBy: member,
		}))
	}
	for who, want := range map[string][]string{"member": {env.pid}, "owner": {env.pid, env.feeds}} {
		var got []string
		for _, p := range readAs[ChangeSetDetailResponse](t, env, who, "/changesets/"+mine).Pilots {
			got = append(got, p.ProjectID)
		}
		assert.ElementsMatch(t, want, got, who)
	}

	// One more operation takes the change-set out of its author's view.
	code, body := add("owner", term(env.concept))
	require.Equal(t, http.StatusCreated, code, body)
	assert.Equal(t, http.StatusNotFound, env.ask(t, "member", http.MethodGet, "/changesets/"+mine, "").Code)
	assert.Equal(t, http.StatusOK, env.ask(t, "owner", http.MethodGet, "/changesets/"+mine, "").Code)
}

// The members asked to review a change-set are those who may read it, and its
// task and its events are filed under the one project it is about. What several
// projects limit is not named in either. A digest goes out later, so it holds the
// request for the members who may still read the change-set then.
func TestChangeSetReview_ReachesWhoMayReadIt(t *testing.T) {
	env := newThingsEnv(t)
	env.shutOut(t)
	ctx, srv := t.Context(), env.srv
	member, admin, owner := env.userID(t, "member"), env.userID(t, "admin"), env.userID(t, "owner")
	db := srv.ContentStore.(*bstore.PostgresStore).SQLDB()
	srv.NotificationStore = bstore.NewNotificationStore(db)
	srv.NotificationDispatcher = event.NewNotificationDispatcher(event.NewChannelEventBus(), srv.NotificationStore, nil, nil)

	for _, tc := range []struct {
		name    string
		ops     []knowledge.ChangeSetOp
		asked   []string
		project string
		title   string
	}{
		{"Manual", []knowledge.ChangeSetOp{env.addsTerm(t, "c-open", "manual")}, []string{admin, member, owner}, env.pid, "Review “Manual” (1 change)"},
		{"Newsfeed", []knowledge.ChangeSetOp{env.addsTerm(t, env.concept, "newsfeed")}, []string{admin, owner}, env.feeds, "Review “Newsfeed” (1 change)"},
		{"Both", []knowledge.ChangeSetOp{env.addsTerm(t, "c-open", "manual"), env.addsTerm(t, env.concept, "newsfeed")}, []string{admin, owner}, "", "Review a change-set (2 changes)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := env.propose(t, tc.name, "someone", tc.ops...)
			cs, err := srv.KnowledgeStore.GetChangeSet(ctx, env.wsID, id)
			require.NoError(t, err)
			cs.Description = "About " + tc.name
			srv.summonChangeSetReviewersIn(ctx, env.ws, srv.ownOrigin(), cs, len(tc.ops), true)

			list, err := srv.TaskStore.List(ctx, bstore.TaskQuery{WorkspaceID: env.wsID, Type: string(bstore.TaskReviewTerms), Limit: 100})
			require.NoError(t, err)
			i := slices.IndexFunc(list.Tasks, func(task bstore.Task) bool { return task.Data["changeset_id"] == id })
			require.GreaterOrEqual(t, i, 0)
			task := list.Tasks[i]
			assert.Equal(t, tc.project, task.ProjectID)
			assert.Equal(t, tc.title, task.Title)
			assert.Equal(t, tc.project != "", strings.Contains(task.Description, "About "+tc.name))
			assert.Contains(t, tc.asked, task.AssigneeID)

			var told []string
			for _, userID := range []string{admin, member, owner} {
				notes, err := srv.NotificationStore.List(ctx, userID, 100, false)
				require.NoError(t, err)
				for _, n := range notes {
					if n.TaskID == task.ID {
						told = append(told, userID)
						assert.Contains(t, n.Title, tc.name, "whoever is asked may read the name")
					}
				}
			}
			assert.ElementsMatch(t, tc.asked, told)

			ev := knowledge.PlatformEvent(changesetEvent(knowledge.EventChangeSetSubmitted, env.wsID, id, owner),
				"knowledge", env.ws, owner, srv.changeSetDigest(ctx, env.ws, env.wsID, id), time.Now())
			assert.Equal(t, tc.project, ev.Data["project_id"])
			assert.Equal(t, map[bool]string{true: tc.name}[tc.project != ""], ev.Data["changeset_name"])
			assert.NotEmpty(t, ev.Data["changeset_ops"])
		})
	}
	ws, err := srv.AuthStore.GetWorkspace(ctx, env.wsID)
	require.NoError(t, err)
	inDigest := func(userID string) (titles []string) {
		notes, err := srv.NotificationStore.List(ctx, userID, 100, false)
		require.NoError(t, err)
		reads := srv.digestReader(userID, ws)
		for _, n := range notes {
			may, err := reads(ctx, &n)
			require.NoError(t, err)
			if may {
				titles = append(titles, n.Title)
			}
		}
		return titles
	}
	assert.Len(t, inDigest(admin), 3)
	assert.Len(t, inDigest(member), 1)
	assert.False(t, srv.changeSetInViewOf(ctx, ws, "gone", owner))

	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: env.wsID, ProjectID: env.feeds, SubjectType: platauth.DenySubjectUser, SubjectID: admin, DeniedPerms: platauth.PermAll,
	}, nil))
	assert.Equal(t, []string{"Review “Manual” (1 change)"}, inDigest(admin))
	assert.Equal(t, []string{owner}, srv.reviewersInView(ctx, env.wsID, knowledge.Audience{Unknown: true}, []string{admin, member, owner}),
		"what cannot be placed goes to members who may view every project")

	require.NoError(t, srv.AuthStore.CreateDenyRule(ctx, &platauth.DenyRule{
		WorkspaceID: env.wsID, SubjectType: platauth.DenySubjectUser, SubjectID: member, DeniedPerms: platauth.PermViewContent,
	}, nil))
	assert.Equal(t, []string{admin, owner}, srv.reviewersInView(ctx, env.wsID, knowledge.Audience{}, []string{admin, member, owner}),
		"a change set without a limit goes to members who may view the workspace")
	assert.Empty(t, inDigest(member))
	assert.Len(t, inDigest(owner), 3)
}
