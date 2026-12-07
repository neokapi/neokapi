package admission_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

func TestMain(m *testing.M) {
	pgtest.UseTemplate(func(db *storage.PgDB) error { return migrations.Apply(db, nil) })
	os.Exit(m.Run())
}

// store is a content store whose context objects admission writes through.
type store interface {
	platstore.ContextObjectStore
	platstore.ContextTxStore
	CreateProject(ctx context.Context, p *platstore.Project) error
}

// backends returns a fresh store of each kind the server runs on.
func backends(t *testing.T) map[string]func(t *testing.T) store {
	return map[string]func(t *testing.T) store{
		"postgres": func(t *testing.T) store {
			s, err := bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
			require.NoError(t, err)
			return s
		},
		"sqlite": func(t *testing.T) store {
			s, err := sqlitestore.NewSQLiteStore(filepath.Join(t.TempDir(), "store.db"))
			require.NoError(t, err)
			t.Cleanup(func() { _ = s.Close() })
			return s
		},
	}
}

const key workspace.ProjectKey = "k1_admission"

// project creates a project bound to key.
func project(t *testing.T, s store) admission.Project {
	t.Helper()
	p := &platstore.Project{Name: "Admitted", DefaultSourceLanguage: model.LocaleEnglish}
	require.NoError(t, s.CreateProject(t.Context(), p))
	_, err := s.BindContextKey(t.Context(), p.ID, string(key))
	require.NoError(t, err)
	return admission.Project{ID: p.ID, Key: key}
}

const manage = platauth.PermViewContent | platauth.PermTranslate | platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory | platauth.PermManageProject

func person(projectID string, perms platauth.Permission) principal.Principal {
	return principal.Principal{Kind: principal.Person, UserID: "ada", ProjectID: projectID, Project: perms, Workspace: perms}
}

var at = time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)

// termsOp is a terms write putting a concept.
func termsOp(t *testing.T, conceptID string) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "test"}, projector.TermsChange{
		PutConcepts: []terms.Concept{{ID: conceptID}},
	})
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

// admit runs Admit on one transaction of s.
func admit(t *testing.T, s store, p principal.Principal, proj admission.Project, b admission.Batch) (contextop.Judged, error) {
	t.Helper()
	var judged contextop.Judged
	err := s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		var err error
		judged, err = admission.Admit(ctx, tx, p, proj, b)
		return err
	})
	return judged, err
}

// gated reads the project's log the way every reader does.
func gated(t *testing.T, s store, proj admission.Project) *termslog.Readable {
	t.Helper()
	rd, err := termslog.ReadGated(t.Context(), s, &termslog.Gate{}, proj.ID, proj.Key)
	require.NoError(t, err)
	return rd
}

func ids(entries []termslog.Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Op.ID)
	}
	return out
}

func opIDs(ops []workspace.Op) []string {
	var out []string
	for _, op := range ops {
		out = append(out, op.ID)
	}
	return out
}

func TestAdmit_RecordsTheJudgementWithTheWrite(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			cases := map[string]struct {
				p    func(projectID string) principal.Principal
				want contextop.Outcome
			}{
				"manager": {func(id string) principal.Principal { return person(id, manage) }, contextop.Admitted},
				"translator": {func(id string) principal.Principal {
					return person(id, platauth.PermViewContent|platauth.PermTranslate)
				}, contextop.Suggested},
				"tool": {func(id string) principal.Principal {
					p := person(id, manage)
					p.Kind, p.Tool, p.TokenID = principal.Tool, "ci", "tok"
					return p
				}, contextop.Suggested},
			}
			for who, tc := range cases {
				t.Run(who, func(t *testing.T) {
					s := open(t)
					proj := project(t, s)
					op := termsOp(t, "c1")
					judged, err := admit(t, s, tc.p(proj.ID), proj, admission.Batch{Ops: []workspace.Op{op}})
					require.NoError(t, err)
					got, _ := judged.Outcome(op.ID)
					assert.Equal(t, tc.want, got)

					rd := gated(t, s, proj)
					if tc.want == contextop.Admitted {
						assert.Contains(t, ids(rd.Admitted), op.ID, "readers apply the judgement")
						assert.Empty(t, rd.Suggestions)
					} else {
						assert.NotContains(t, ids(rd.Admitted), op.ID)
						assert.Equal(t, []string{op.ID}, opIDs(rd.Suggestions), "readers apply the verdict")
					}
					entries, err := admission.ReadProjectLog(t.Context(), s, proj.ID, proj.Key)
					require.NoError(t, err)
					for _, e := range entries {
						if e.Op.ID == op.ID {
							assert.Equal(t, tc.p(proj.ID).Pusher(), e.PushedBy, "the write carries its principal's stamp")
						}
					}
				})
			}
		})
	}
}

func TestAdmit_RefusedAppendWritesNothing(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			unknown := termsOp(t, "c2")
			unknown.Kind = "nothing.write"
			for why, tc := range map[string]struct {
				p   principal.Principal
				ops []workspace.Op
			}{
				"viewer":       {person(proj.ID, platauth.PermViewContent), []workspace.Op{termsOp(t, "c1")}},
				"unattributed": {principal.Principal{Kind: principal.Person, ProjectID: proj.ID, Project: manage}, []workspace.Op{termsOp(t, "c1")}},
				"unknown kind": {person(proj.ID, manage), []workspace.Op{termsOp(t, "c1"), unknown}},
			} {
				t.Run(why, func(t *testing.T) {
					_, err := admit(t, s, tc.p, proj, admission.Batch{Ops: tc.ops})
					require.ErrorIs(t, err, contextop.ErrRefused)
					names, err := s.ListContextObjects(t.Context(), proj.ID, workspace.RemoteLogDir)
					require.NoError(t, err)
					assert.Empty(t, names)
				})
			}
		})
	}
}

func TestAdmit_StoresAPushAsItCame(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			op := termsOp(t, "c1")
			data, err := workspace.EncodeSegment([]workspace.Op{op})
			require.NoError(t, err)
			seg := platstore.ContextObject{Name: workspace.SegmentName("w1", op.ID), Data: data}
			blob := []byte("blob")
			obj := platstore.ContextObject{Name: workspace.BlobObjectName(workspace.BlobAddress(blob)), Data: blob}
			p := person(proj.ID, platauth.PermViewContent|platauth.PermTranslate|platauth.PermManageTerms)
			judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}, Objects: []platstore.ContextObject{seg, obj}, Pushed: true})
			require.NoError(t, err)
			assert.Equal(t, []string{op.ID}, judged.IDs(contextop.Admitted))

			held, err := s.GetContextObject(t.Context(), proj.ID, seg.Name)
			require.NoError(t, err)
			assert.Equal(t, p.Pusher(), held.PushedBy)
			_, err = s.GetContextObject(t.Context(), proj.ID, obj.Name)
			require.NoError(t, err)

			// The same push again changes nothing and judges nothing.
			again, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}, Objects: []platstore.ContextObject{seg, obj}, Pushed: true})
			require.NoError(t, err)
			assert.Equal(t, []string{op.ID}, again.Held)
			assert.Empty(t, again.Ops)
			judgedIDs, err := admission.ReadJudged(t.Context(), s, proj.ID)
			require.NoError(t, err)
			assert.Equal(t, map[string]bool{op.ID: true}, judgedIDs)
		})
	}
}

func TestAdmit_TransactionRollsBackWithTheCaller(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			later := errors.New("a later write of the same transaction failed")
			err := s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				if _, err := admission.Admit(ctx, tx, person(proj.ID, platauth.PermViewContent|platauth.PermTranslate), proj,
					admission.Batch{Ops: []workspace.Op{termsOp(t, "c1")}}); err != nil {
					return err
				}
				return later
			})
			require.ErrorIs(t, err, later)
			for _, dir := range []string{workspace.RemoteLogDir, bstore.JudgedDir} {
				names, err := s.ListContextObjects(t.Context(), proj.ID, dir)
				require.NoError(t, err)
				assert.Empty(t, names, "neither the write nor its verdict survives under %s", dir)
			}
		})
	}
}

// reach is a workspace of two bound projects where concept c-shared applies
// in both.
type reach struct{ projects []string }

func (r reach) Bound(context.Context) ([]string, error) { return r.projects, nil }

func (r reach) ConceptProjects(_ context.Context, id string) ([]string, error) {
	if id == "c-shared" {
		return r.projects, nil
	}
	return nil, nil
}

func TestAdmit_JudgesWhereTheEffectLands(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			proj.Reach = reach{projects: []string{proj.ID, "other-project"}}
			// A manager of this project only: on any other project the
			// principal holds no more than its workspace role.
			p := person(proj.ID, manage)
			p.Workspace = platauth.PermViewContent | platauth.PermTranslate

			own := termsOp(t, "c-own")
			shared := termsOp(t, "c-shared")
			judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{own, shared}})
			require.NoError(t, err)
			got, _ := judged.Outcome(own.ID)
			assert.Equal(t, contextop.Admitted, got)
			got, _ = judged.Outcome(shared.ID)
			assert.Equal(t, contextop.Suggested, got, "a concept another project holds needs the permission there too")

			at = at.Add(time.Second)
			voice := workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: projector.KindVoice, Payload: []byte(`{}`), At: at}
			judged, err = admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{voice}})
			require.NoError(t, err)
			got, _ = judged.Outcome(voice.ID)
			assert.Equal(t, contextop.Suggested, got, "a voice write lands in the whole workspace")
		})
	}
}
