package termslog_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

const (
	keyA = workspace.ProjectKey("prj_termslogaaaaaaaaaaaaaaaaaaaa")
	keyB = workspace.ProjectKey("prj_termslogbbbbbbbbbbbbbbbbbbbb")
)

// fixture is a workspace "harbour" with two bound projects, and its terms
// store recording into their logs.
func fixture(t *testing.T) (*bstore.PostgresStore, *sqlterms.PostgresStore) {
	t.Helper()
	ctx := managerCtx(t)
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	as, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, as.CreateWorkspace(ctx, &platauth.Workspace{ID: "ws-harbour", Name: "Harbour", Slug: "harbour", Type: platauth.WorkspaceTypeTeam}))
	// The log removes what the server proposed for a concept it drops.
	_, err = termproposal.NewStore(ctx, db)
	require.NoError(t, err)
	for id, key := range map[string]workspace.ProjectKey{"p-a": keyA, "p-b": keyB} {
		require.NoError(t, cs.CreateProject(ctx, &platstore.Project{
			ID: id, Name: id, DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"nb"},
			WorkspaceID: "ws-harbour", Properties: map[string]string{},
		}))
		_, err := cs.BindContextKey(ctx, id, string(key))
		require.NoError(t, err)
	}
	opened, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, "harbour"))
	require.NoError(t, err)
	return cs, opened.WithRecorder(&termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Principals: principalsFor(rolePermissions, workspacePermissions)})
}

// rolePermissions gives "ann" every permission, "vi" the view permission
// alone, and anyone else none.
func rolePermissions(_ context.Context, _ string, by platstore.Pusher) (platauth.Permission, error) {
	switch by.UserID {
	case "ann", "pm":
		return platauth.PermAll, nil
	case "vi":
		return platauth.PermViewContent, nil
	case "tr":
		return platauth.PermViewContent | platauth.PermTranslate, nil
	}
	return 0, nil
}

// workspacePermissions gives "ann" every permission on the workspace, and
// anyone else none: "pm" manages terms in the projects, not the workspace.
func workspacePermissions(_ context.Context, by platstore.Pusher) (platauth.Permission, error) {
	if by.UserID == "ann" {
		return platauth.PermAll, nil
	}
	return 0, nil
}

// principalsFor resolves a stamp to a principal holding what project
// resolves on each project and ws on the workspace (termslog.Principals), as
// bowrain/principal's resolver does from a member's roles.
func principalsFor(project func(ctx context.Context, projectID string, by platstore.Pusher) (platauth.Permission, error), ws func(ctx context.Context, by platstore.Pusher) (platauth.Permission, error)) termslog.Principals {
	return func(ctx context.Context, by platstore.Pusher) (func(projectID string) (principal.Principal, error), error) {
		return func(projectID string) (principal.Principal, error) {
			p := principal.Principal{Kind: principal.Person, UserID: by.UserID, Tool: by.Tool, TokenID: by.TokenID, ProjectID: projectID}
			if by.Tool != "" {
				p.Kind = principal.Tool
			}
			var err error
			if p.Workspace, err = ws(ctx, by); err != nil {
				return p, err
			}
			p.Project = p.Workspace
			if projectID != "" {
				p.Project, err = project(ctx, projectID, by)
			}
			return p, err
		}, nil
	}
}

// managerCtx is a context whose terms writes are "ann"'s, who manages terms.
func managerCtx(t *testing.T) context.Context {
	return termslog.WithWriter(t.Context(), platstore.Pusher{UserID: "ann"})
}

// logOf reads a project's log as segments of its key.
type logOf struct {
	cs  *bstore.PostgresStore
	pid string
	key workspace.ProjectKey
}

func (l logOf) Select(ctx context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	names, err := l.cs.ListContextObjects(ctx, l.pid, workspace.RemoteLogDir)
	if err != nil {
		return nil, err
	}
	var all []workspace.Op
	for _, name := range names {
		obj, err := l.cs.GetContextObject(ctx, l.pid, name)
		if err != nil {
			return nil, err
		}
		ops, err := workspace.DecodeSegment(obj.Data, l.key)
		if err != nil {
			return nil, err
		}
		all = append(all, ops...)
	}
	workspace.SortOps(all)
	out := all[:0]
	for i, op := range all {
		op.Seq = int64(i + 1)
		if q.KindPrefix == "" || strings.HasPrefix(op.Kind, q.KindPrefix) {
			out = append(out, op)
		}
	}
	return out, nil
}

func (logOf) Blob(context.Context, string) ([]byte, error) { return nil, workspace.ErrNoBlob }

func folded(t *testing.T, cs *bstore.PostgresStore, pid string, key workspace.ProjectKey) map[string]string {
	t.Helper()
	got, err := projector.ConceptsAsOf(t.Context(), logOf{cs, pid, key}, key, time.Time{})
	require.NoError(t, err)
	out := map[string]string{}
	for _, c := range got {
		out[c.ID] = c.Terms[0].Text
	}
	return out
}

func concept(id, text string) termtypes.Concept {
	return termtypes.Concept{ID: id, Terms: []termtypes.Term{{Text: text, Locale: "en", Status: model.TermApproved}}}
}

// Deletes, single and batched, and relations are recorded as a checkout's
// store records them; a relation reaches only a project where both of its
// concepts apply.
func TestRecordTerms_DeletesAndRelations(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)

	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "berth")))
	require.NoError(t, tb.AddConcept(ctx, concept("c-quay", "quay")))
	limited := concept("c-pier", "pier")
	termscope.Limit(&limited, "p-a")
	require.NoError(t, tb.AddConcept(ctx, limited))

	assert.Equal(t, map[string]string{"c-berth": "berth", "c-quay": "quay", "c-pier": "pier"}, folded(t, cs, "p-a", keyA))
	assert.Equal(t, map[string]string{"c-berth": "berth", "c-quay": "quay"}, folded(t, cs, "p-b", keyB))

	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r-1", SourceID: "c-berth", TargetID: "c-quay", RelationType: graph.LabelRelated}))
	require.NoError(t, tb.AddRelation(ctx, termtypes.ConceptRelation{ID: "r-2", SourceID: "c-berth", TargetID: "c-pier", RelationType: graph.LabelRelated}))
	relations := func(pid string, key workspace.ProjectKey) []string {
		t.Helper()
		ops, err := logOf{cs, pid, key}.Select(ctx, workspace.OpQuery{KindPrefix: projector.KindTerms})
		require.NoError(t, err)
		held := map[string]bool{}
		for _, op := range ops {
			var body struct {
				Steps []struct {
					Put []termtypes.ConceptRelation `json:"put_relations"`
					Del []string                    `json:"delete_relations"`
				} `json:"steps"`
			}
			require.NoError(t, json.Unmarshal(op.Payload, &body))
			for _, s := range body.Steps {
				for _, r := range s.Put {
					held[r.ID] = true
				}
				for _, id := range s.Del {
					delete(held, id)
				}
			}
		}
		var out []string
		for id := range held {
			out = append(out, id)
		}
		slices.Sort(out)
		return out
	}
	assert.Equal(t, []string{"r-1", "r-2"}, relations("p-a", keyA))
	assert.Equal(t, []string{"r-1"}, relations("p-b", keyB), "r-2 reaches a concept p-b does not hold")

	require.NoError(t, tb.DeleteRelation(ctx, "r-1"))
	assert.Equal(t, []string{"r-2"}, relations("p-a", keyA))

	_, rev, ok, err := tb.GetConceptAt(ctx, "c-quay")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, tb.DeleteConceptAt(ctx, "c-quay", rev))
	revs, err := tb.ConceptRevisions(ctx, []string{"c-berth", "c-pier"})
	require.NoError(t, err)
	require.NoError(t, tb.DeleteConceptsAt(ctx, revs))

	assert.Empty(t, folded(t, cs, "p-a", keyA))
	assert.Empty(t, folded(t, cs, "p-b", keyB))
}

// A write the store refuses records nothing: the record is on the write's
// transaction.
func TestRecordTerms_ARefusedWriteRecordsNothing(t *testing.T) {
	cs, tb := fixture(t)
	ctx := managerCtx(t)
	require.NoError(t, tb.AddConcept(ctx, concept("c-berth", "berth")))
	_, err := tb.UpdateConcept(ctx, concept("c-berth", "mooring"), "", "not-the-revision")
	require.Error(t, err)
	assert.Equal(t, map[string]string{"c-berth": "berth"}, folded(t, cs, "p-a", keyA))
	names, err := cs.ListContextObjects(ctx, "p-a", workspace.RemoteLogDir)
	require.NoError(t, err)
	assert.Len(t, names, 1)
}

// A write that the owner of the workspace decided alone is recorded as theirs in
// a log where it says only what they changed. In a log that lacks the version the
// row has, it brings that along, and so it does for a row that no log holds.
func TestRecordTerms_WhatTheOwnerDecidedAlone(t *testing.T) {
	boat := termtypes.Concept{ID: "c-boat", Terms: []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermApproved}}}
	defined := boat
	defined.Definition = "what somebody else wrote"
	for name, tc := range map[string]struct {
		before func(t *testing.T, tb *sqlterms.PostgresStore)
		alone  bool
	}{
		"a version the log holds": {func(t *testing.T, tb *sqlterms.PostgresStore) {
			require.NoError(t, tb.AddConcept(managerCtx(t), defined))
		}, true},
		"a row that no log holds": {func(t *testing.T, tb *sqlterms.PostgresStore) {
			require.NoError(t, tb.Replace(managerCtx(t), sqlterms.Projection{Concepts: []sqlterms.ProjectedConcept{{Concept: defined, Revision: "1"}}}))
		}, false},
		"a new term": {func(*testing.T, *sqlterms.PostgresStore) {}, true},
	} {
		t.Run(name, func(t *testing.T) {
			cs, tb := fixture(t)
			tc.before(t, tb)
			decided := defined
			decided.Terms = append(slices.Clone(decided.Terms), termtypes.Term{Text: "ship", Locale: "en", Status: model.TermForbidden})
			ctx := termslog.WithAlone(managerCtx(t))
			_, revision, held, err := tb.GetConceptAt(ctx, decided.ID)
			require.NoError(t, err)
			if held {
				_, err = tb.UpdateConcept(ctx, decided, "", revision)
			} else {
				err = tb.AddConcept(ctx, decided)
			}
			require.NoError(t, err)
			entries, err := admission.ReadProjectLog(t.Context(), cs, "p-a", keyA)
			require.NoError(t, err)
			last := slices.IndexFunc(entries, func(e admission.Entry) bool {
				return e.Op.Kind == projector.KindTerms && strings.Contains(string(e.Op.Payload), "ship")
			})
			require.GreaterOrEqual(t, last, 0)
			assert.Equal(t, tc.alone, admission.DecidedAlone(entries)[entries[last].Op.ID])
			origin, err := projector.OriginOf(entries[last].Op)
			require.NoError(t, err)
			assert.Equal(t, tc.alone, origin.Cause == "", "a write that brings another version says where it comes from")
		})
	}
}
