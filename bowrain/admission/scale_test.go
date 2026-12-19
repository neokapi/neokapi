package admission_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// scaled is a workspace of projects whose logs hold size operations together,
// half of them in the first project.
func scaled(tb testing.TB, s store, projects, size int) []admission.Project {
	tb.Helper()
	ctx := tb.Context()
	out := make([]admission.Project, projects)
	for i := range out {
		p := &platstore.Project{Name: fmt.Sprintf("P%d", i), WorkspaceID: "ws-scale", DefaultSourceLanguage: model.LocaleEnglish}
		require.NoError(tb, s.CreateProject(ctx, p))
		k := workspace.ProjectKey(fmt.Sprintf("k1_scale%d", i))
		_, err := s.BindContextKey(ctx, p.ID, string(k))
		require.NoError(tb, err)
		out[i] = admission.Project{ID: p.ID, Key: k}
		n := size / 2
		if i > 0 && size > 0 {
			n = size / 2 / (projects - 1)
		}
		for start := 0; start < n; start += 500 {
			var ops []workspace.Op
			for j := start; j < min(n, start+500); j++ {
				ops = append(ops, scaleOp(tb, k, fmt.Sprintf("c%d-%d", i, j), model.TermForbidden, ""))
			}
			admitScaled(tb, s, out[i], ops)
		}
	}
	return out
}

func scaleOp(tb testing.TB, k workspace.ProjectKey, id string, status model.TermStatus, definition string) workspace.Op {
	tb.Helper()
	at = at.Add(time.Millisecond)
	op, err := projector.TermsWrite(k, at, projector.Origin{By: "test"}, projector.TermsChange{
		PutConcepts: []termtypes.Concept{{ID: id, Definition: definition, Terms: []termtypes.Term{
			{Text: "word " + id, Locale: "en", Status: status}, {Text: "ord " + id, Locale: "nb", Status: model.TermApproved},
		}}},
	})
	require.NoError(tb, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

// managerOf is a person who may manage everything in a project.
func managerOf(projectID string) principal.Principal {
	return principal.Principal{Kind: principal.Person, UserID: "ada", ProjectID: projectID, Project: manage, Workspace: manage}
}

// openPostgres is a fresh PostgreSQL store.
func openPostgres(t *testing.T) (store, error) {
	return bstore.NewPostgresStoreFromDB(pgtest.NewTestDB(t))
}

func admitScaled(tb testing.TB, s store, p admission.Project, ops []workspace.Op) {
	tb.Helper()
	who := managerOf(p.ID)
	require.NoError(tb, s.InContextTx(tb.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
		_, err := admission.Admit(ctx, tx, who, p, admission.Batch{Ops: ops, Pushed: true})
		return err
	}))
}

func TestScaleTimes(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			ps := scaled(t, s, 20, 5000)
			for _, n := range []int{1, 300} {
				for _, kind := range []string{"ordinary", "governed", "correct"} {
					var best time.Duration
					for run := range 3 {
						var ops []workspace.Op
						for j := range n {
							switch kind {
							case "ordinary":
								ops = append(ops, scaleOp(t, ps[0].Key, fmt.Sprintf("c0-%d", j), model.TermForbidden, fmt.Sprint("d", run)))
							case "governed":
								ops = append(ops, scaleOp(t, ps[0].Key, fmt.Sprintf("n%d-%d-%d", n, run, j), model.TermForbidden, ""))
							case "correct":
								at = at.Add(time.Millisecond)
								ops = append(ops, workspace.Op{ID: workspace.NewOpID(at, ""), Project: ps[0].Key, Kind: "memory.write", At: at, Payload: []byte(`{}`)})
							}
						}
						start := time.Now()
						admitScaled(t, s, ps[0], ops)
						if d := time.Since(start); best == 0 || d < best {
							best = d
						}
					}
					t.Logf("%s push of %d: %v", kind, n, best.Round(time.Microsecond))
				}
			}
		})
	}
}
