package admission_test

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// atBrand is a concept in the region of one brand.
func atBrand(id, brand string) termtypes.Concept {
	c := termtypes.Concept{ID: id}
	c.ScopeToPoint("", map[string]string{"brand": brand})
	return c
}

// The versions of several projects are the ones each project answers for each
// directory, on both stores.
func TestVersionsIn_IsWhatEachProjectAnswers(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			own, other := sharedWorkspace(t, s)
			blob := []byte("a payload")
			require.NoError(t, s.PutContextObjects(t.Context(), other, platstore.Member("seeder"),
				[]platstore.ContextObject{{Name: workspace.BlobObjectName(workspace.BlobAddress(blob)), Data: blob}}))
			empty := &platstore.Project{Name: "Empty", DefaultSourceLanguage: model.LocaleEnglish, WorkspaceID: "ws-shared"}
			require.NoError(t, s.CreateProject(t.Context(), empty))
			dirs := []string{workspace.RemoteLogDir, workspace.RemoteBlobDir}
			require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
				want := map[string]map[string]platstore.ObjectVersion{}
				for _, project := range []string{own.ID, other} {
					want[project] = map[string]platstore.ObjectVersion{}
					for _, dir := range dirs {
						versions, err := tx.ContextObjectVersions(ctx, project, dir)
						require.NoError(t, err)
						maps.Copy(want[project], versions)
					}
				}
				require.Len(t, want[other], 2, "a log and a blob")
				got, err := tx.VersionsIn(ctx, []string{own.ID, other, empty.ID, "nobody"}, dirs)
				require.NoError(t, err)
				assert.Equal(t, want, got)

				logs, err := tx.VersionsIn(ctx, []string{other}, dirs[:1])
				require.NoError(t, err)
				assert.Len(t, logs[other], 1, "one directory leaves the other out")
				none, err := tx.VersionsIn(ctx, nil, dirs)
				require.NoError(t, err)
				assert.Empty(t, none)
				_, err = tx.VersionsIn(ctx, []string{other}, []string{"log"})
				assert.Error(t, err, "only a directory of the layout is read")
				return nil
			}))
		})
	}
}

// Where a change lands is each project that holds what it touches, and each
// point: where a concept stands, where the change puts it, and for one that is
// not in force where the logs last put it. What no log holds any more counts
// as the whole project, beside points that are known and on its own.
func TestReading_WhereAChangeLands(t *testing.T) {
	acme, globex := map[string]string{"brand": "acme"}, map[string]string{"brand": "globex"}
	var everywhere map[string]string
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			// Its terms are in the logs and nobody admitted them, so each log
			// that holds one says where it is.
			own, other := sharedWorkspace(t, s)
			record := func(p platauth.Permission, want contextop.Outcome, change projector.TermsChange) {
				t.Helper()
				op := changeOp(t, change)
				judged, err := admit(t, s, person(own.ID, p), own, admission.Batch{Ops: []workspace.Op{op}, Pushed: true})
				require.NoError(t, err)
				require.Equal(t, []string{op.ID}, judged.IDs(want))
			}
			record(platauth.PermAll, contextop.Admitted, projector.TermsChange{PutConcepts: []termtypes.Concept{atBrand("c-acme", "acme")}})
			translate := platauth.PermViewContent | platauth.PermTranslate
			record(translate, contextop.Suggested, projector.TermsChange{
				PutConcepts:  []termtypes.Concept{atBrand("c-idea", "globex"), atBrand("c-dropped", "acme")},
				PutRelations: []termtypes.ConceptRelation{{ID: "r-dropped", SourceID: "c-acme", TargetID: "c-idea"}},
			})
			// Both are in a suggestion alone, and this one takes them out of it.
			record(translate, contextop.Suggested, projector.TermsChange{
				DeleteConcepts: []string{"c-dropped"}, DeleteRelations: []string{"r-dropped"},
			})

			link := func(id, from, to string) []termtypes.ConceptRelation {
				return []termtypes.ConceptRelation{{ID: id, SourceID: from, TargetID: to}}
			}
			for name, tc := range map[string]struct {
				change   projector.TermsChange
				projects []string
				points   []map[string]string
			}{
				"a new term":         {projector.TermsChange{PutConcepts: []termtypes.Concept{atBrand("c-new", "acme")}}, []string{own.ID}, []map[string]string{acme}},
				"a term that moves":  {projector.TermsChange{PutConcepts: []termtypes.Concept{atBrand("c-acme", "globex")}}, []string{own.ID}, []map[string]string{globex, acme}},
				"a term of both":     {projector.TermsChange{DeleteConcepts: []string{"c-shared"}}, []string{own.ID, other}, []map[string]string{everywhere, everywhere}},
				"a link":             {projector.TermsChange{PutRelations: link("r-new", "c-acme", "c-idea")}, []string{own.ID}, []map[string]string{acme, globex}},
				"a link taken out":   {projector.TermsChange{DeleteRelations: []string{"r-cross"}}, []string{own.ID, other}, []map[string]string{everywhere, everywhere, everywhere}},
				"one gone of two":    {projector.TermsChange{PutConcepts: []termtypes.Concept{atBrand("c-acme", "acme")}, DeleteConcepts: []string{"c-dropped"}}, []string{own.ID}, []map[string]string{acme, acme, everywhere}},
				"a link to one gone": {projector.TermsChange{PutRelations: link("r-new", "c-acme", "c-dropped")}, []string{own.ID}, []map[string]string{acme, everywhere}},
				"a term gone":        {projector.TermsChange{DeleteConcepts: []string{"c-dropped"}}, []string{own.ID}, []map[string]string{everywhere}},
				"a link gone":        {projector.TermsChange{DeleteRelations: []string{"r-dropped"}}, []string{own.ID}, []map[string]string{everywhere}},
			} {
				t.Run(name, func(t *testing.T) {
					require.NoError(t, s.InContextTx(t.Context(), func(ctx context.Context, tx platstore.ContextTx) error {
						read, err := admission.ReadWorkspace(ctx, tx, own)
						if err != nil {
							return err
						}
						projects, points, err := read.Lands(ctx, own.ID, tc.change)
						assert.ElementsMatch(t, tc.projects, projects)
						assert.ElementsMatch(t, tc.points, points)
						return err
					}))
				})
			}
		})
	}
}

// A suggestion is settled by an admitted keep or drop of its own kind. One of
// another kind settles nothing, and leaves an answer that waits beside the
// suggestion waiting.
func TestGate_AnAnswerIsOfItsSuggestionsKind(t *testing.T) {
	at := time.Now()
	answers := func(kind string) (admitted []admission.Entry, open []workspace.Op) {
		suggestion := workspace.Op{ID: workspace.NewOpID(at, "a"), Kind: projector.KindTerms, Payload: []byte("{}")}
		waits, err := projector.DropSuggestion(suggestion, at)
		require.NoError(t, err)
		waits.ID = workspace.NewOpID(at, "b")
		answer := waits
		answer.ID, answer.Kind = workspace.NewOpID(at, "c"), kind
		return (&admission.Gate{}).Admit([]admission.Entry{{Op: suggestion}, {Op: waits}, {Op: answer}}, map[string]bool{answer.ID: true})
	}
	for _, kind := range []string{projector.KindSettings, projector.KindGovernance, projector.KindVoice, projector.KindRules} {
		admitted, open := answers(kind)
		assert.Len(t, admitted, 1, kind)
		assert.Len(t, open, 2, kind)
	}
	admitted, open := answers(projector.KindTerms)
	assert.Len(t, admitted, 1)
	assert.Empty(t, open)
}
