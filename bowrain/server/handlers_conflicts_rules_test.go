package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// sourceEditor gives the workspace's members the permission to edit the source
// and no other beside reading, and returns the token of one.
func (p *conflictProject) sourceEditor() string {
	p.t.Helper()
	require.NoError(p.t, p.srv.AuthStore.SetWorkspaceRoleOverride(p.t.Context(), p.wsID, platauth.RoleMember,
		platauth.PermViewContent|platauth.PermEditSource))
	return p.byRole[platauth.RoleMember]
}

// edits counts the changes of a block's source in the stream's change log.
func (p *conflictProject) edits(blockID string) int {
	p.t.Helper()
	cs, ok := p.srv.ContentStore.(interface{ DB() *storage.PgDB })
	require.True(p.t, ok)
	var n int
	require.NoError(p.t, cs.DB().QueryRowContext(p.t.Context(),
		`SELECT COUNT(*) FROM change_log WHERE project_id = $1 AND block_id = $2 AND change_type = 'source_modified'`,
		p.pid, blockID).Scan(&n))
	return n
}

// A project whose content a member may not view shows them no conflict: not in
// the queue, not in its counts, and not in the answer to a decision. The
// conflicts of the other projects stay.
func TestReviewQueue_ShowsNoConflictOfAProjectOutOfView(t *testing.T) {
	p := newConflictProject(t)
	hidden := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
	other := &platstore.Project{Name: "Beta", WorkspaceID: p.wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, p.srv.ContentStore.CreateProject(t.Context(), other))
	shown := leaveConflict(t, p.srv.ContentStore, other.ID, "intro", textRuns("Good day"), textRuns("Good morning"), "user-member")

	queue := func() (ids []string, counted int, body string) {
		rec := p.do(t, http.MethodGet, "/api/v1/policy/review/queue", p.byRole[platauth.RoleOwner], "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var out queueResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		require.NotNil(t, out.Counts)
		for _, e := range out.Entries {
			if e.Kind == queueConflict {
				ids = append(ids, e.ID)
			}
		}
		for _, k := range out.Counts.Kinds {
			if k.Kind == queueConflict {
				counted = k.Waiting
			}
		}
		return ids, counted, rec.Body.String()
	}
	ids, counted, _ := queue()
	assert.ElementsMatch(t, []string{hidden, shown}, ids)
	assert.Equal(t, 2, counted)

	require.NoError(t, p.srv.AuthStore.CreateDenyRule(t.Context(), &platauth.DenyRule{
		WorkspaceID: p.wsID, ProjectID: p.pid, SubjectType: platauth.DenySubjectUser, SubjectID: p.ownerID,
		DeniedPerms: platauth.PermViewContent,
	}, nil))
	ids, counted, body := queue()
	assert.Equal(t, []string{shown}, ids)
	assert.Equal(t, 1, counted)
	assert.NotContains(t, body, "Hello there")

	code, answer := p.decide(p.byRole[platauth.RoleOwner], hidden, DecideConflictRequest{Answer: platstore.AnswerServer, Shown: "older"})
	assert.Equal(t, http.StatusForbidden, code, string(answer))
	assert.NotContains(t, string(answer), "Hello there")
}

// An answer is held to the rules an edit of the source is: a published block
// takes a project manager, a restricted one its owner or a reviewer. That holds
// for the removal of a block as for a new text, and a refusal leaves the
// conflict open. The answer that keeps the server's text is held to them too,
// because it discards what the file says of the block.
func TestDecideConflict_HoldsAnAnswerToTheBlocksAccess(t *testing.T) {
	for name, tt := range map[string]struct {
		pushed []model.Run
		req    DecideConflictRequest
	}{
		"source kept":    {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerServer}},
		"source taken":   {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerPushed}},
		"source written": {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerText, Runs: textRuns("Hey there")}},
		"written as is":  {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerText, Runs: textRuns("Hello there")}},
		"block kept":     {nil, DecideConflictRequest{Answer: platstore.AnswerServer}},
		"block removed":  {nil, DecideConflictRequest{Answer: platstore.AnswerPushed}},
	} {
		for _, access := range []string{bstore.BlockAccessPublished, bstore.BlockAccessRestricted} {
			t.Run(name+" "+access, func(t *testing.T) {
				p := newConflictProject(t)
				editor := p.sourceEditor()
				id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), tt.pushed, "user-member")
				block := p.held()[0].ID
				p.access(block, access, "")
				tt.req.Shown = p.queue()[0].Conflict.Revision

				code, body := p.decide(editor, id, tt.req)
				require.Equal(t, http.StatusForbidden, code, string(body))
				assert.Equal(t, textRuns("Hello there"), p.source(block))
				require.Len(t, p.queue(), 1)
				assert.Equal(t, id, p.held()[0].Conflict)

				p.access(block, bstore.BlockAccessOpen, "")
				code, body = p.decide(editor, id, tt.req)
				require.Equal(t, http.StatusOK, code, string(body))
				assert.Empty(t, p.queue())
			})
		}
	}
}

// An answer is judged by the access of the conflict's own block, whatever the
// other blocks of the document are named. A refusal holds neither text, for a
// request that read older ones too.
func TestDecideConflict_JudgesTheConflictsOwnBlock(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "zz-last", textRuns("Hello there"), textRuns("Hi"), "user-owner")
			block := p.held()[0].ID
			namesake := model.NewRunsBlock("aa-first", textRuns("Hello there"))
			namesake.Name, namesake.Translatable = block, true
			require.NoError(t, p.srv.ContentStore.StoreBlocksForItem(t.Context(), p.pid, "main", conflictDoc, []*model.Block{namesake}))
			p.access(block, bstore.BlockAccessPublished, "")
			editor := p.sourceEditor()

			for _, shown := range []string{p.queueRevision(id), "older"} {
				tt.req.Shown = shown
				code, body := p.decide(editor, id, tt.req)
				require.Equal(t, http.StatusForbidden, code, string(body))
				assert.Contains(t, string(body), "manage_project")
				assert.NotContains(t, string(body), "Hello there")
			}
			for _, h := range p.held() {
				assert.Equal(t, textRuns("Hello there"), p.source(h.ID), h.Key())
			}
			assert.Len(t, p.queue(), 1)
		})
	}
}

// The transaction that settles a conflict judges the answer again, so a block
// published in the middle of it takes no answer from a source editor.
func TestDecideConflict_ABlockPublishedInTheMiddle(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-owner")
			block := p.held()[0].ID
			tt.req.Shown = p.queueRevision(id)
			editor := p.sourceEditor()

			p.between(func() { p.access(block, bstore.BlockAccessPublished, "") })
			code, body := p.decide(editor, id, tt.req)
			require.Equal(t, http.StatusForbidden, code, string(body))
			assert.Contains(t, string(body), "manage_project")
			assert.Equal(t, textRuns("Hello there"), p.source(block))
			assert.Zero(t, p.edits(block))
			assert.Len(t, p.queue(), 1)
		})
	}
}

// access sets the access state of a block, and its owner when there is one.
func (p *conflictProject) access(block, state, owner string) {
	p.t.Helper()
	as, ok := platstore.Capability[platstore.BlockAccessStore](p.srv.ContentStore)
	require.True(p.t, ok)
	require.NoError(p.t, as.SetBlockAccess(p.t.Context(), p.pid, "main", block, state, owner))
}

// The queue counts and lists the conflicts a member can answer, and pages over
// the others: a published block's for who manages the project, and a
// restricted one's for its owner and who reviews the source language.
func TestReviewQueue_ShowsTheConflictsAMemberCanAnswer(t *testing.T) {
	p := newConflictProject(t)
	byUnit := map[string]string{}
	for _, unit := range []string{"published", "restricted", "owned", "open", "open-too"} {
		byUnit[unit] = leaveConflict(t, p.srv.ContentStore, p.pid, unit, textRuns("Hello there"), textRuns("Hi"), "user-owner")
	}
	for _, h := range p.held() {
		switch h.Key() {
		case "published":
			p.access(h.ID, bstore.BlockAccessPublished, "user-member")
		case "restricted":
			p.access(h.ID, bstore.BlockAccessRestricted, p.ownerID)
		case "owned":
			p.access(h.ID, bstore.BlockAccessRestricted, "user-member")
		}
	}
	// queue reads every page, one entry at a time.
	queue := func(bearer string) (units []string, counted int) {
		names := map[string]string{}
		for unit, id := range byUnit {
			names[id] = unit
		}
		for cursor := ""; ; {
			rec := p.do(t, http.MethodGet, "/api/v1/policy/review/queue?kind=conflict&limit=1&cursor="+url.QueryEscape(cursor), bearer, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var out queueResponse
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
			for _, e := range out.Entries {
				units = append(units, names[e.ID])
			}
			if out.Counts != nil {
				for _, k := range out.Counts.Kinds {
					if k.Kind == queueConflict {
						counted = k.Waiting
					}
				}
			}
			if cursor = out.Next; cursor == "" {
				return units, counted
			}
		}
	}

	units, counted := queue(p.byRole[platauth.RoleOwner])
	assert.Equal(t, []string{"published", "restricted", "owned", "open", "open-too"}, units, "who manages the project answers all of them")
	assert.Equal(t, 5, counted)

	units, counted = queue(p.sourceEditor())
	assert.Equal(t, []string{"owned", "open", "open-too"}, units)
	assert.Equal(t, 3, counted)

	require.NoError(t, p.srv.AuthStore.SetWorkspaceRoleOverride(t.Context(), p.wsID, platauth.RoleMember,
		platauth.PermViewContent|platauth.PermEditSource|platauth.PermReview))
	units, counted = queue(p.byRole[platauth.RoleMember])
	assert.Equal(t, []string{"restricted", "owned", "open", "open-too"}, units, "a reviewer")
	assert.Equal(t, 4, counted)
}

// A source that a recipe's collection holds is edited in the repository, and a
// conflict comes from exactly such a push. Every answer to it is taken.
func TestDecideConflict_AnswersWhereTheRepositoryHoldsTheSource(t *testing.T) {
	for name, tt := range map[string]struct {
		pushed []model.Run
		req    DecideConflictRequest
	}{
		"server":  {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerServer}},
		"pushed":  {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerPushed}},
		"text":    {textRuns("Hi"), DecideConflictRequest{Answer: platstore.AnswerText, Runs: textRuns("Hey there")}},
		"removal": {nil, DecideConflictRequest{Answer: platstore.AnswerPushed}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			docs := seedOwnedCollection(t, p.srv, p.pid, "docs", venue.ContextOwnerRecipe)
			require.NoError(t, p.srv.ContentStore.StoreItem(t.Context(), p.pid, "main",
				&platstore.Item{Name: conflictDoc, Format: "markdown", ItemType: "file", CollectionID: docs.ID}))
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), tt.pushed, "user-member")

			edit, err := json.Marshal(change.Set{Ops: []change.Op{{
				Kind: change.KindSetContent, At: change.Ref{Doc: conflictDoc, Block: "intro"},
				IfMatch: sourceRevisionOf(textRuns("Hello there")), Body: &change.SetContent{Runs: textRuns("Hey")},
			}}})
			require.NoError(t, err)
			rec := p.do(t, http.MethodPost, "/api/v1/policy/projects/"+p.pid+"/streams/main/changes", p.byRole[platauth.RoleOwner], string(edit))
			require.Equal(t, http.StatusForbidden, rec.Code, "an edit of the source is refused here: %s", rec.Body.String())

			tt.req.Shown = p.queue()[0].Conflict.Revision
			code, body := p.decide(p.sourceEditor(), id, tt.req)
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Empty(t, p.queue())
		})
	}
}

// The file's text lands with its findings, as a push of it does. A text the
// member writes is held to the checks, and a refusal leaves the conflict open.
func TestDecideConflict_HoldsAWrittenTextToTheChecks(t *testing.T) {
	p := newConflictProject(t)
	voices, err := voice.NewPostgresVoiceStore(p.srv.ContentStore.(*bstore.PostgresStore).DB())
	require.NoError(t, err)
	p.srv.VoiceStore = voices
	house := &coreprofile.VoiceProfile{Name: "House", Scope: p.wsID}
	require.NoError(t, voices.CreateProfile(t.Context(), house))
	proj, err := p.srv.ContentStore.GetProject(t.Context(), p.pid)
	require.NoError(t, err)
	proj.Properties = map[string]string{coreprofile.PropertyProfileID: house.ID}
	require.NoError(t, p.srv.ContentStore.UpdateProject(t.Context(), proj))
	words, err := p.srv.wsStores.getTerms(t.Context(), p.slug)
	require.NoError(t, err)
	require.NoError(t, words.AddConcept(t.Context(), termtypes.Concept{ID: "c-affordable", Terms: []termtypes.Term{
		{Text: "affordable", Locale: "en", Status: model.TermPreferred}, {Text: "cheap", Locale: "en", Status: model.TermForbidden},
	}}))
	id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("The affordable plan"), textRuns("The cheap plan"), "user-member")
	block, shown := p.held()[0].ID, p.queue()[0].Conflict.Revision

	code, body := p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{
		Answer: platstore.AnswerText, Runs: textRuns("Our cheap plan"), Shown: shown})
	require.Equal(t, change.CodeGateFailed.HTTPStatus(), code, string(body))
	assert.Equal(t, textRuns("The affordable plan"), p.source(block))
	require.Len(t, p.queue(), 1)

	code, body = p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{Answer: platstore.AnswerPushed, Shown: shown})
	require.Equal(t, http.StatusOK, code, string(body))
	assert.Equal(t, textRuns("The cheap plan"), p.source(block))
}

// A text that is the server's already settles the conflict and is no edit. It
// is on record as the server's, so the same two texts are not asked about
// again.
func TestDecideConflict_TheServersOwnTextIsNoEdit(t *testing.T) {
	p := newConflictProject(t)
	id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", greeting("Hello there, "), textRuns("Hi"), "user-member")
	block := p.held()[0].ID
	code, body := p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{
		Answer: platstore.AnswerText, Runs: greeting("Hello there, "), Shown: p.queue()[0].Conflict.Revision})
	require.Equal(t, http.StatusOK, code, string(body))
	assert.JSONEq(t, `{"ok":true,"run_started":false}`, string(body))
	assert.Empty(t, p.queue())
	assert.Zero(t, p.edits(block))

	apply, _ := platstore.Capability[platstore.PushApplyStore](p.srv.ContentStore)
	require.NoError(t, apply.ApplyPush(t.Context(), func(tx platstore.PushApplier) error {
		answered, err := tx.AnsweredConflicts(t.Context(), p.pid, "main", []string{block})
		assert.Equal(t, map[platstore.AnsweredConflict]bool{{
			BlockID: block, ServerRevision: sourceRevisionOf(greeting("Hello there, ")), PushedRevision: sourceRevisionOf(textRuns("Hi")),
		}: true}, answered)
		return err
	}))
}

// afterRead runs then once, after a request read the conflict and before it
// writes its answer.
type afterRead struct {
	*bstore.PostgresStore
	then func()
}

func (s *afterRead) GetOpenConflict(ctx context.Context, projectID, conflictID string, by platstore.SourceEditor) (*platstore.OpenConflict, error) {
	c, err := s.PostgresStore.GetOpenConflict(ctx, projectID, conflictID, by)
	if then := s.then; then != nil {
		s.then = nil
		then()
	}
	return c, err
}

// between makes then happen in the middle of the next answer.
func (p *conflictProject) between(then func()) {
	p.t.Helper()
	cs, ok := p.srv.ContentStore.(*bstore.PostgresStore)
	require.True(p.t, ok)
	p.srv.ContentStore = &afterRead{PostgresStore: cs, then: then}
}

// pushAgain is what a further push of the document leaves of the open
// conflict: the file holds pushed.
func (p *conflictProject) pushAgain(block string, pushed []model.Run) {
	p.t.Helper()
	apply, _ := platstore.Capability[platstore.PushApplyStore](p.srv.ContentStore)
	require.NoError(p.t, apply.ApplyPush(p.t.Context(), func(tx platstore.PushApplier) error {
		_, err := tx.OpenConflicts(p.t.Context(), p.pid, "main", "user-member", "push-2", []platstore.PushConflict{{
			BlockID: block, Field: platstore.ConflictSource, ServerRevision: sourceRevisionOf(textRuns("Hello there")),
			PushedRevision: sourceRevisionOf(pushed), PushedSource: pushed, PushedContentHash: model.ComputeContentHash(model.RunsText(pushed)),
		}})
		return err
	}))
}

// answers are the three answers to a conflict between "Hello there" on the
// server and "Hi" in the file, with the text each leaves.
var answers = map[string]struct {
	req  DecideConflictRequest
	want string
}{
	"server": {DecideConflictRequest{Answer: platstore.AnswerServer}, "Hello there"},
	"pushed": {DecideConflictRequest{Answer: platstore.AnswerPushed}, "Hi"},
	"text":   {DecideConflictRequest{Answer: platstore.AnswerText, Runs: textRuns("Hey there")}, "Hey there"},
}

// A push that lands in the middle of an answer comes before all of it. When it
// brings the text the member read, the answer holds. When it brings another,
// the answer is refused with that text, and nothing of it is written.
func TestDecideConflict_APushInTheMiddle(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
			block := p.held()[0].ID
			tt.req.Shown = p.queue()[0].Conflict.Revision

			p.between(func() { p.pushAgain(block, textRuns("Good day")) })
			code, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusConflict, code, string(body))
			var moved ConflictMovedResponse
			require.NoError(t, json.Unmarshal(body, &moved))
			assert.Equal(t, textRuns("Good day"), moved.Entry.Conflict.PushedRuns)
			assert.Equal(t, textRuns("Hello there"), p.source(block))
			assert.Zero(t, p.edits(block))
			require.Len(t, p.queue(), 1)

			p.pushAgain(block, textRuns("Hi"))
			p.srv.ContentStore.(*afterRead).then = func() { p.pushAgain(block, textRuns("Hi")) }
			tt.req.Shown = p.queueRevision(id)
			code, body = p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Equal(t, textRuns(tt.want), p.source(block))
			assert.Empty(t, p.queue())
		})
	}
}

func (p *conflictProject) queueRevision(id string) string {
	p.t.Helper()
	for _, e := range p.queue() {
		if e.ID == id {
			return e.Conflict.Revision
		}
	}
	require.Fail(p.t, "conflict "+id+" is not in the queue")
	return ""
}

// An answer waits for a push that is being applied, and one that waited too
// long is refused with nothing written. It holds once the push has ended.
func TestDecideConflict_WaitsForAPushBeingApplied(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			p.srv.streamWait = 200 * time.Millisecond
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
			block := p.held()[0].ID
			tt.req.Shown = p.queue()[0].Conflict.Revision

			end := pushApplying(t, p.srv.ContentStore.(*bstore.PostgresStore), p.pid)
			code, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusServiceUnavailable, code, string(body))
			end()
			assert.Equal(t, textRuns("Hello there"), p.source(block))
			require.Len(t, p.queue(), 1)

			code, body = p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Equal(t, textRuns(tt.want), p.source(block))
		})
	}
}

// The same answer sent twice at once counts once: the second finds the
// conflict settled, and writes nothing.
func TestDecideConflict_TheSameAnswerTwice(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
			block := p.held()[0].ID
			tt.req.Shown = p.queue()[0].Conflict.Revision

			var first int
			p.between(func() { first, _ = p.decide(p.byRole[platauth.RoleOwner], id, tt.req) })
			second, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			assert.Equal(t, http.StatusOK, first)
			require.Equal(t, http.StatusNotFound, second, string(body))
			assert.Contains(t, string(body), codeConflictEnded)
			assert.Equal(t, textRuns(tt.want), p.source(block))
			want := 1
			if name == "server" {
				want = 0
			}
			assert.Equal(t, want, p.edits(block))
		})
	}
}

// An answer that gives the block the wording somebody suggested settles the
// suggestion as the member's who answered, in the write that settles the
// conflict. When that write fails as it commits, the text, the conflict and the
// suggestion are what they were, and the same answer holds later. A suggestion
// of another wording stays open.
func TestDecideConflict_SettlesTheSuggestionItCarriesOut(t *testing.T) {
	for name, tt := range answers {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			db := p.srv.ContentStore.(*bstore.PostgresStore).SQLDB()
			p.srv.SourceProposalStore = bstore.NewSourceProposalStore(db)
			settled := &eventLog{}
			p.srv.EventBus.Subscribe(platev.EventSourceProposalSettled, settled.add)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
			block := p.held()[0].ID
			tt.req.Shown = p.queue()[0].Conflict.Revision
			suggested := map[string]string{}
			for _, wording := range []string{"Hi", "Hey there"} {
				s := &bstore.ProposedSourceChange{
					WorkspaceID: p.wsID, ProjectID: p.pid, Stream: "main", ItemName: conflictDoc, BlockID: block,
					Kind: bstore.SourceProposalTextFix, OriginalSource: "Hello there", ProposedSource: wording, FinderUser: "user-member",
				}
				require.NoError(t, p.srv.SourceProposalStore.Create(t.Context(), s))
				suggested[wording] = s.ID
			}
			open := func() (out []string) {
				for wording, id := range suggested {
					got, err := p.srv.SourceProposalStore.Get(t.Context(), id)
					require.NoError(t, err)
					if got.Status == bstore.SourceProposalOpen {
						out = append(out, wording)
						continue
					}
					assert.Equal(t, bstore.SourceProposalSettled, got.Status, wording)
					assert.Equal(t, p.ownerID, got.DecidedBy, wording)
				}
				return out
			}

			if tt.req.Answer != platstore.AnswerServer {
				// Deferred, so the write fails after all of it was made.
				_, err := db.ExecContext(t.Context(), `
					CREATE FUNCTION server_stopped() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'the server stopped here'; END $$;
					CREATE CONSTRAINT TRIGGER server_stopped AFTER UPDATE ON blocks
					DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION server_stopped()`)
				require.NoError(t, err)
				code, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
				require.Equal(t, http.StatusInternalServerError, code, string(body))
				assert.Equal(t, textRuns("Hello there"), p.source(block))
				assert.Equal(t, id, p.held()[0].Conflict)
				assert.Len(t, open(), 2)
				assert.Empty(t, settled.of(platev.EventSourceProposalSettled))
				_, err = db.ExecContext(t.Context(), `DROP TRIGGER server_stopped ON blocks`)
				require.NoError(t, err)
			}

			code, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Equal(t, textRuns(tt.want), p.source(block))
			if tt.req.Answer == platstore.AnswerServer {
				assert.Len(t, open(), 2, "nobody wrote either wording")
				return
			}
			assert.Len(t, open(), 1)
			assert.NotContains(t, open(), tt.want)
			event := settled.wait(t, platev.EventSourceProposalSettled, 1)[0]
			assert.Equal(t, p.ownerID, event.Actor)
			assert.Equal(t, suggested[tt.want], event.Data["proposal_id"])
		})
	}
}
