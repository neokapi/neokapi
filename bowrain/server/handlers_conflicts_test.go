package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
)

const conflictDoc = "conflict.md"

func textRuns(text string) []model.Run { return []model.Run{{Text: &model.TextRun{Text: text}}} }

// greeting is a source with an inline code.
func greeting(before string) []model.Run {
	return append(textRuns(before), model.Run{Ph: &model.PlaceholderRun{ID: "1", Type: "code:variable", Data: "{name}", Equiv: "name"}})
}

func sourceRevisionOf(runs []model.Run) string { return model.RunsRevision(model.Variant("en"), runs) }

// leaveConflict stores a paragraph and the conflict a push of it left: the
// file holds pushed, or no longer holds the paragraph when pushed is nil. It
// returns the conflict's id.
func leaveConflict(t *testing.T, cs platstore.ContentStore, pid, unit string, server, pushed []model.Run, by string) string {
	t.Helper()
	ctx := t.Context()
	block := model.NewRunsBlock(unit, server)
	block.Translatable = true
	require.NoError(t, cs.StoreBlocksForItem(ctx, pid, "main", conflictDoc, []*model.Block{block}))
	apply, ok := platstore.Capability[platstore.PushApplyStore](cs)
	require.True(t, ok)
	conflict := platstore.PushConflict{BlockID: block.ID, Field: platstore.ConflictRemoved, ServerRevision: sourceRevisionOf(server)}
	if pushed != nil {
		conflict.Field = platstore.ConflictSource
		conflict.PushedRevision, conflict.PushedSource = sourceRevisionOf(pushed), pushed
		conflict.PushedContentHash = model.ComputeContentHash(model.RunsText(pushed))
	}
	var id string
	require.NoError(t, apply.ApplyPush(ctx, func(tx platstore.PushApplier) error {
		opened, err := tx.OpenConflicts(ctx, pid, "main", by, "push-1", []platstore.PushConflict{conflict})
		id = opened[block.ID]
		return err
	}))
	require.NotEmpty(t, id)
	return id
}

// conflictProject is a project with one document, and the member who pushed.
type conflictProject struct {
	*policyWorkspace
	t   *testing.T
	pid string
}

func newConflictProject(t *testing.T) *conflictProject {
	t.Helper()
	pw := newPolicyWorkspace(t)
	proj := &platstore.Project{Name: "Alpha", WorkspaceID: pw.wsID, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"}}
	require.NoError(t, pw.srv.ContentStore.CreateProject(t.Context(), proj))
	return &conflictProject{policyWorkspace: pw, t: t, pid: proj.ID}
}

func (p *conflictProject) queue() []queueEntry {
	p.t.Helper()
	rec := p.do(p.t, http.MethodGet, "/api/v1/policy/review/queue?kind=conflict", p.byRole[platauth.RoleOwner], "")
	require.Equal(p.t, http.StatusOK, rec.Code, rec.Body.String())
	var out queueResponse
	require.NoError(p.t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.Entries
}

// decide answers a conflict and returns the status and the body.
func (p *conflictProject) decide(bearer, conflict string, req DecideConflictRequest) (int, []byte) {
	p.t.Helper()
	body, err := json.Marshal(req)
	require.NoError(p.t, err)
	rec := p.do(p.t, http.MethodPost, "/api/v1/policy/"+p.pid+"/conflicts/"+conflict+"/decide", bearer, string(body))
	return rec.Code, rec.Body.Bytes()
}

// held is what the server stores of the document, with what its file last
// pushed.
func (p *conflictProject) held() []platstore.HeldSource {
	p.t.Helper()
	rows, err := p.srv.ContentStore.ListBlockHashes(p.t.Context(), p.pid, "main")
	require.NoError(p.t, err)
	every := make([]string, len(rows))
	for i, r := range rows {
		every[i] = r.ID
	}
	apply, _ := platstore.Capability[platstore.PushApplyStore](p.srv.ContentStore)
	var out []platstore.HeldSource
	require.NoError(p.t, apply.ApplyPush(p.t.Context(), func(tx platstore.PushApplier) error {
		var err error
		out, err = tx.HeldSources(p.t.Context(), p.pid, "main", []string{conflictDoc}, every)
		return err
	}))
	return out
}

func (p *conflictProject) source(blockID string) []model.Run {
	p.t.Helper()
	sb, err := p.srv.ContentStore.GetBlock(p.t.Context(), p.pid, "main", blockID)
	require.NoError(p.t, err)
	return sb.Block.SourceRuns()
}

func TestReviewQueue_ShowsBothTextsOfAConflict(t *testing.T) {
	p := newConflictProject(t)
	id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", greeting("Hello there, "), greeting("Hi, "), "user-member")
	entries := p.queue()
	require.Len(t, entries, 1)
	e := entries[0]
	assert.Equal(t, id, e.ID)
	assert.Equal(t, "Hi, {name}", e.Line, "the text that waits, with its code")
	require.NotNil(t, e.Place)
	assert.Equal(t, conflictDoc, e.Place.Doc)
	require.NotNil(t, e.Conflict)
	assert.Equal(t, platstore.ConflictSource, e.Conflict.Field)
	assert.Equal(t, greeting("Hello there, "), e.Conflict.ServerRuns)
	assert.Equal(t, greeting("Hi, "), e.Conflict.PushedRuns)
	assert.Equal(t, &queuePerson{ID: "user-member", Name: "user-member"}, e.Conflict.By)
	assert.NotEmpty(t, e.Conflict.Revision)
}

// Each answer leaves the text it names, closes the conflict, and records the
// file's version as answered, so a push that repeats it asks nobody.
func TestDecideConflict_EachAnswer(t *testing.T) {
	server, pushed := textRuns("Hello there"), greeting("Hi, ")
	for name, tt := range map[string]struct {
		req  DecideConflictRequest
		want []model.Run
	}{
		"server": {DecideConflictRequest{Answer: platstore.AnswerServer}, server},
		"pushed": {DecideConflictRequest{Answer: platstore.AnswerPushed}, pushed},
		// The member names the file's code by its id, and what the request
		// says the code is written as counts for nothing.
		"text": {DecideConflictRequest{Answer: platstore.AnswerText, Runs: []model.Run{
			{Text: &model.TextRun{Text: "Hello there, "}}, {Ph: &model.PlaceholderRun{ID: "1", Data: "{{evil}}"}},
		}}, greeting("Hello there, ")},
	} {
		t.Run(name, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", server, pushed, "user-member")
			tt.req.Shown = p.queue()[0].Conflict.Revision
			code, body := p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			require.Equal(t, http.StatusOK, code, string(body))

			held := p.held()
			require.Len(t, held, 1)
			assert.Equal(t, tt.want, p.source(held[0].ID))
			require.NotNil(t, held[0].Pushed)
			assert.Equal(t, sourceRevisionOf(pushed), held[0].Pushed.SourceRevision)
			assert.Empty(t, held[0].Conflict)
			assert.Empty(t, p.queue())

			code, body = p.decide(p.byRole[platauth.RoleOwner], id, tt.req)
			assert.Equal(t, http.StatusNotFound, code)
			assert.Contains(t, string(body), codeConflictEnded)
		})
	}
}

// A block its file dropped stays, or goes, by the answer.
func TestDecideConflict_RemovedBlock(t *testing.T) {
	for answer, blocks := range map[string]int{platstore.AnswerServer: 1, platstore.AnswerPushed: 0} {
		t.Run(answer, func(t *testing.T) {
			p := newConflictProject(t)
			id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), nil, "user-member")
			entry := p.queue()[0]
			assert.Equal(t, platstore.ConflictRemoved, entry.Conflict.Field)
			assert.Equal(t, "Hello there", entry.Line)
			assert.Nil(t, entry.Conflict.PushedRuns)

			code, _ := p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{
				Answer: platstore.AnswerText, Runs: textRuns("Hi"), Shown: entry.Conflict.Revision})
			assert.Equal(t, http.StatusBadRequest, code)
			code, body := p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{Answer: answer, Shown: entry.Conflict.Revision})
			require.Equal(t, http.StatusOK, code, string(body))
			assert.Len(t, p.held(), blocks)
			assert.Empty(t, p.queue())
		})
	}
}

// An answer holds for the two texts the member read. When one changed since,
// it is refused with the conflict as it reads now, and nothing is written.
func TestDecideConflict_RefusesAnAnswerToOlderTexts(t *testing.T) {
	p := newConflictProject(t)
	id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
	shown := p.queue()[0].Conflict.Revision
	require.NoError(t, p.srv.ContentStore.StoreBlocksForItem(t.Context(), p.pid, "main", conflictDoc,
		[]*model.Block{func() *model.Block {
			b := model.NewRunsBlock("intro", textRuns("Good day"))
			b.Translatable = true
			return b
		}()}))
	for _, answer := range []string{platstore.AnswerServer, platstore.AnswerPushed} {
		code, body := p.decide(p.byRole[platauth.RoleOwner], id, DecideConflictRequest{Answer: answer, Shown: shown})
		require.Equal(t, http.StatusConflict, code, string(body))
		var moved ConflictMovedResponse
		require.NoError(t, json.Unmarshal(body, &moved))
		assert.Equal(t, codeConflictMoved, moved.Code)
		assert.Equal(t, textRuns("Good day"), moved.Entry.Conflict.ServerRuns)
		assert.NotEqual(t, shown, moved.Entry.Conflict.Revision)
	}
	require.Len(t, p.queue(), 1)
	assert.Equal(t, textRuns("Good day"), p.source(p.held()[0].ID))
}

// An answer changes the source, so it takes the permission to edit it.
func TestDecideConflict_TakesThePermissionToEditTheSource(t *testing.T) {
	p := newConflictProject(t)
	id := leaveConflict(t, p.srv.ContentStore, p.pid, "intro", textRuns("Hello there"), textRuns("Hi"), "user-member")
	shown := p.queue()[0].Conflict.Revision
	addInboxUser(t, p.srv, p.wsID, "reviewer", platauth.RoleMember)
	grantProjectRole(t, p.srv, p.wsID, p.pid, "reviewer", "reviewer", nil)
	reviewer, err := platauth.GenerateToken(&platauth.User{ID: "reviewer", Email: "reviewer@rc.test"}, "test-secret", 3600e9)
	require.NoError(t, err)
	for _, bearer := range []string{reviewer, p.outsider} {
		code, _ := p.decide(bearer, id, DecideConflictRequest{Answer: platstore.AnswerServer, Shown: shown})
		assert.Contains(t, []int{http.StatusForbidden, http.StatusNotFound}, code)
	}
	assert.Len(t, p.queue(), 1)
}
