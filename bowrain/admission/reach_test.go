package admission_test

import (
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

const otherKey workspace.ProjectKey = "k1_other"

// sharedWorkspace creates two bound projects of one workspace, and seeds
// their logs: c-own is held by the first alone, c-shared by both, and
// relation r-cross joins the two in the first.
func sharedWorkspace(t *testing.T, s store) (own admission.Project, other string) {
	t.Helper()
	ctx := t.Context()
	mk := func(k workspace.ProjectKey) string {
		p := &platstore.Project{Name: string(k), DefaultSourceLanguage: model.LocaleEnglish, WorkspaceID: "ws-shared"}
		require.NoError(t, s.CreateProject(ctx, p))
		_, err := s.BindContextKey(ctx, p.ID, string(k))
		require.NoError(t, err)
		return p.ID
	}
	ownID, otherID := mk(key), mk(otherKey)
	seed := func(projectID string, k workspace.ProjectKey, change projector.TermsChange) {
		at = at.Add(time.Second)
		op, err := projector.TermsWrite(k, at, projector.Origin{By: "seed"}, change)
		require.NoError(t, err)
		op.ID = workspace.NewOpID(at, "")
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		require.NoError(t, s.PutContextObjects(ctx, projectID, platstore.Member("seeder"),
			[]platstore.ContextObject{{Name: workspace.SegmentName("w1", op.ID), Data: data}}))
	}
	seed(ownID, key, projector.TermsChange{
		PutConcepts:  []termtypes.Concept{{ID: "c-own"}, {ID: "c-shared"}},
		PutRelations: []termtypes.ConceptRelation{{ID: "r-cross", SourceID: "c-own", TargetID: "c-shared"}},
	})
	seed(otherID, otherKey, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-shared"}}})
	return admission.Project{ID: ownID, Key: key}, otherID
}

// changeOp is a terms write applying change.
func changeOp(t *testing.T, change projector.TermsChange) workspace.Op {
	t.Helper()
	at = at.Add(time.Second)
	op, err := projector.TermsWrite(key, at, projector.Origin{By: "test"}, change)
	require.NoError(t, err)
	op.ID = workspace.NewOpID(at, "")
	return op
}

// A write is judged in every project it lands in, as the workspace's logs
// stand, on both stores.
func TestAdmit_JudgesWhereTheEffectLands(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			cases := map[string]struct {
				change projector.TermsChange
				want   contextop.Outcome
			}{
				"put of a concept held here":             {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-own"}}}, contextop.Admitted},
				"put of a new concept":                   {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-new"}}}, contextop.Admitted},
				"delete of a concept held here":          {projector.TermsChange{DeleteConcepts: []string{"c-own"}}, contextop.Admitted},
				"put of a shared concept":                {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-shared"}}}, contextop.Suggested},
				"delete of a shared concept":             {projector.TermsChange{DeleteConcepts: []string{"c-shared"}}, contextop.Suggested},
				"relation put onto a shared concept":     {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-shared"}}}, contextop.Suggested},
				"put of a relation that crosses":         {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-cross", SourceID: "c-own", TargetID: "c-own"}}}, contextop.Suggested},
				"delete of a relation that crosses":      {projector.TermsChange{DeleteRelations: []string{"r-cross"}}, contextop.Suggested},
				"relation between concepts held here":    {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-own"}}}, contextop.Admitted},
				"relation onto a concept the write puts": {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-new"}}, PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-new"}}}, contextop.Admitted},
			}
			for what, tc := range cases {
				t.Run(what, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					// A member who manages terms in this project only: on any
					// other project the principal holds no more than its
					// workspace role.
					p := person(proj.ID, manage)
					p.Workspace = platauth.PermViewContent | platauth.PermTranslate
					op := changeOp(t, tc.change)
					judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}})
					require.NoError(t, err)
					got, _ := judged.Outcome(op.ID)
					assert.Equal(t, tc.want, got)
				})
			}

			t.Run("a voice write lands in the whole workspace", func(t *testing.T) {
				s := open(t)
				proj, _ := sharedWorkspace(t, s)
				p := person(proj.ID, manage)
				p.Workspace = platauth.PermViewContent | platauth.PermTranslate
				at = at.Add(time.Second)
				voice := workspace.Op{ID: workspace.NewOpID(at, ""), Project: key, Kind: projector.KindVoice, Payload: []byte(`{}`), At: at}
				judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{voice}})
				require.NoError(t, err)
				got, _ := judged.Outcome(voice.ID)
				assert.Equal(t, contextop.Suggested, got)
			})
		})
	}
}

// A write whose landing cannot be read is refused: nothing defaults it to
// this project.
func TestAdmit_RefusesAWriteWhoseLandingCannotBeRead(t *testing.T) {
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for what, change := range map[string]projector.TermsChange{
				"delete of a concept no project holds":     {DeleteConcepts: []string{"c-gone"}},
				"delete of a relation no project holds":    {DeleteRelations: []string{"r-gone"}},
				"relation onto a concept no project holds": {PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: "c-own", TargetID: "c-gone"}}},
			} {
				t.Run(what, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{changeOp(t, change)}})
					var ae *contextop.AdmitError
					require.ErrorAs(t, err, &ae)
					assert.Equal(t, contextop.RefusedUnreadable, ae.Reason)
				})
			}
		})
	}
}

// A pushed operation names no reserved id and no date some time zone cannot
// write. The server's own terms writes put a pilot's copies under reserved
// ids, so they pass.
func TestAdmit_RefusesAPushedReservedIDOrDate(t *testing.T) {
	const pilot = terms.ShadowIDPrefix + "p:c"
	late, err := time.Parse(time.RFC3339, "9999-12-31T23:00:00-05:00")
	require.NoError(t, err)
	window := &graph.Validity{ValidTo: &late}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			for what, tc := range map[string]struct {
				change projector.TermsChange
				want   error
			}{
				"a concept":             {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: pilot}}}, termsinput.ErrReservedID},
				"a concept's removal":   {projector.TermsChange{DeleteConcepts: []string{pilot}}, termsinput.ErrReservedID},
				"a relation":            {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: pilot, SourceID: "c-own", TargetID: "c-shared"}}}, termsinput.ErrReservedID},
				"a relation's source":   {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r", SourceID: pilot, TargetID: "c-shared"}}}, termsinput.ErrReservedID},
				"a relation's target":   {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r", SourceID: "c-own", TargetID: pilot}}}, termsinput.ErrReservedID},
				"a relation's removal":  {projector.TermsChange{DeleteRelations: []string{pilot}}, termsinput.ErrReservedID},
				"a term's date":         {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c", Terms: []termtypes.Term{{Text: "x", Locale: "en", Validity: window}}}}}, termsinput.ErrDate},
				"a relation's date":     {projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r", SourceID: "c-own", TargetID: "c-shared", Validity: window}}}, termsinput.ErrDate},
				"a concept's timestamp": {projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c", CreatedAt: late}}}, termsinput.ErrDate},
			} {
				t.Run(what, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Pushed: true, Ops: []workspace.Op{changeOp(t, tc.change)}})
					require.ErrorIs(t, err, tc.want)
					var ae *contextop.AdmitError
					require.ErrorAs(t, err, &ae)
					assert.Equal(t, contextop.RefusedUnreadable, ae.Reason)
				})
			}
			t.Run("the server's write of a pilot's copy", func(t *testing.T) {
				s := open(t)
				proj, _ := sharedWorkspace(t, s)
				_, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{changeOp(t, projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: pilot}}})}})
				require.NoError(t, err)
			})
		})
	}
}

// An import records its concepts and the relations between them as separate
// operations, and a push carries them together. What an earlier operation of
// the push put counts as held where that operation lands, and nothing else
// does.
func TestAdmit_AnOperationBuildsOnEarlierOnesOfItsBatch(t *testing.T) {
	put := func(ids ...string) projector.TermsChange {
		var c projector.TermsChange
		for _, id := range ids {
			c.PutConcepts = append(c.PutConcepts, termtypes.Concept{ID: id})
		}
		return c
	}
	relate := func(source, target string) projector.TermsChange {
		return projector.TermsChange{PutRelations: []termtypes.ConceptRelation{{ID: "r-new", SourceID: source, TargetID: target}}}
	}
	const in, wait = contextop.Admitted, contextop.Suggested
	for what, tc := range map[string]struct {
		perms   platauth.Permission
		ops     []projector.TermsChange
		want    []contextop.Outcome
		refused bool
	}{
		"a relation between new concepts":           {manage, []projector.TermsChange{put("c-1", "c-2"), relate("c-1", "c-2")}, []contextop.Outcome{in, in}, false},
		"and its removal":                           {manage, []projector.TermsChange{put("c-1", "c-2"), relate("c-1", "c-2"), {DeleteRelations: []string{"r-new"}}}, []contextop.Outcome{in, in, in}, false},
		"a new concept and its removal":             {manage, []projector.TermsChange{put("c-1"), {DeleteConcepts: []string{"c-1"}}}, []contextop.Outcome{in, in}, false},
		"both put by someone who may only suggest":  {platauth.PermViewContent | platauth.PermTranslate, []projector.TermsChange{put("c-1", "c-2"), relate("c-1", "c-2")}, []contextop.Outcome{wait, wait}, false},
		"a concept whose put waits":                 {manage, []projector.TermsChange{put("c-1", "c-shared"), relate("c-1", "c-own")}, []contextop.Outcome{wait, wait}, false},
		"a relation whose put waits, removed":       {manage, []projector.TermsChange{put("c-1", "c-shared"), relate("c-1", "c-own"), {DeleteRelations: []string{"r-new"}}}, []contextop.Outcome{wait, wait, wait}, false},
		"a put waits and another concept does not":  {manage, []projector.TermsChange{put("c-1", "c-shared"), put("c-2"), relate("c-2", "c-own")}, []contextop.Outcome{wait, in, in}, false},
		"a relation onto a concept nobody holds":    {manage, []projector.TermsChange{put("c-1"), relate("c-1", "c-gone")}, nil, true},
		"a relation before the concept it joins":    {manage, []projector.TermsChange{relate("c-1", "c-own"), put("c-1")}, nil, true},
		"a relation onto a concept the batch drops": {manage, []projector.TermsChange{put("c-1"), {DeleteConcepts: []string{"c-1"}}, relate("c-1", "c-own")}, nil, true},
		"a removal of a relation nobody holds":      {manage, []projector.TermsChange{put("c-1"), {DeleteRelations: []string{"r-gone"}}}, nil, true},
		"a removal of a concept nobody holds":       {manage, []projector.TermsChange{put("c-1"), {DeleteConcepts: []string{"c-gone"}}}, nil, true},
	} {
		t.Run(what, func(t *testing.T) {
			for name, open := range backends(t) {
				t.Run(name, func(t *testing.T) {
					s := open(t)
					proj, _ := sharedWorkspace(t, s)
					p := person(proj.ID, tc.perms)
					p.Workspace = platauth.PermViewContent | platauth.PermTranslate
					batch := admission.Batch{Pushed: true}
					for _, c := range tc.ops {
						batch.Ops = append(batch.Ops, changeOp(t, c))
					}
					judged, err := admit(t, s, p, proj, batch)
					if tc.refused {
						var ae *contextop.AdmitError
						require.ErrorAs(t, err, &ae)
						assert.Equal(t, contextop.RefusedUnreadable, ae.Reason)
						return
					}
					require.NoError(t, err)
					for i, op := range batch.Ops {
						got, _ := judged.Outcome(op.ID)
						assert.Equal(t, tc.want[i], got, "operation %d", i+1)
					}
				})
			}
		})
	}
}

// A rule widened to the whole workspace takes effect in every project, so its
// author's grants have to reach the point it governs in each of them.
func TestAdmit_AWideningReachesEveryProjectItLandsIn(t *testing.T) {
	acme := map[string]string{"brand": "acme"}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			own, other := sharedWorkspace(t, s)
			for _, tc := range []struct {
				name  string
				reach platauth.CoordinateReach
				point map[string]string
				want  contextop.Outcome
			}{
				{"no limit", nil, nil, contextop.Admitted},
				{"a limit in the other project", platauth.CoordinateReach{acme}, nil, contextop.Suggested},
				{"a rule of the region they hold there", platauth.CoordinateReach{acme}, acme, contextop.Admitted},
				{"a rule of another region", platauth.CoordinateReach{acme}, map[string]string{"brand": "globex"}, contextop.Suggested},
			} {
				ada := person(own.ID, manage)
				ada.Elsewhere = map[string]principal.Standing{other: {Permissions: manage, Coordinates: tc.reach}}
				scope := map[string]any{"coordinates": tc.point}
				seen := ledgerOp(t, "ada", contextop.KindObserve, map[string]any{"scope": scope, "subject": map[string]any{
					"kind": "term", "term": profile.TermRule{Term: "boat " + tc.name, Replacement: "vessel"},
				}})
				widen := ledgerOp(t, "ada", contextop.KindWiden, map[string]any{"scope": scope, "target": seen.ID})
				judged, err := admit(t, s, ada, own, admission.Batch{Ops: []workspace.Op{seen, widen}, Pushed: true})
				require.NoError(t, err, tc.name)
				assert.Equal(t, tc.want, judged.Ops[1].Outcome, "%s: %s", tc.name, judged.Ops[1].Why)
			}
		})
	}
}

// A removal or a narrowing that somebody suggested took nothing out of force,
// so a concept still applies where it did. A member who manages terms in one
// project alone then changes no term of another, and the suggested removal
// itself can be kept.
func TestAdmit_ASuggestedRemovalLeavesWhereAConceptApplies(t *testing.T) {
	origin := projector.Origin{By: "test"}
	write := func(t *testing.T, op workspace.Op, err error) workspace.Op {
		t.Helper()
		require.NoError(t, err)
		at = at.Add(time.Second)
		op.ID, op.At = workspace.NewOpID(at, ""), at
		return op
	}
	change := func(t *testing.T, k workspace.ProjectKey, change projector.TermsChange) workspace.Op {
		t.Helper()
		op, err := projector.TermsWrite(k, at, origin, change)
		return write(t, op, err)
	}
	put := projector.TermsChange{PutConcepts: []termtypes.Concept{{ID: "c-1"}, {ID: "c-2"}}}
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			setup := func(t *testing.T) (s store, own, other admission.Project, outcome func(principal.Principal, admission.Project, workspace.Op) contextop.Outcome) {
				s = open(t)
				own, otherID := sharedWorkspace(t, s)
				return s, own, admission.Project{ID: otherID, Key: otherKey}, func(p principal.Principal, proj admission.Project, op workspace.Op) contextop.Outcome {
					t.Helper()
					judged, err := admit(t, s, p, proj, admission.Batch{Ops: []workspace.Op{op}})
					require.NoError(t, err)
					got, _ := judged.Outcome(op.ID)
					return got
				}
			}
			// in is a member who may manage terms in one project alone, and
			// suggests in it one who may not.
			in := func(p admission.Project, perms platauth.Permission) principal.Principal {
				who := person(p.ID, perms)
				who.Workspace = platauth.PermViewContent | platauth.PermTranslate
				return who
			}
			const suggests = platauth.PermViewContent | platauth.PermTranslate

			t.Run("a removal suggested in another project", func(t *testing.T) {
				_, own, other, outcome := setup(t)
				link := termtypes.ConceptRelation{ID: "r-1", SourceID: "c-1", TargetID: "c-2"}
				theirs := put
				theirs.PutRelations = []termtypes.ConceptRelation{link}
				require.Equal(t, contextop.Admitted, outcome(person(other.ID, manage), other, change(t, otherKey, theirs)))
				require.Equal(t, contextop.Suggested, outcome(in(other, suggests), other,
					change(t, otherKey, projector.TermsChange{DeleteConcepts: []string{"c-1"}, DeleteRelations: []string{"r-1"}})))
				for what, c := range map[string]projector.TermsChange{
					"the concept":  {PutConcepts: put.PutConcepts[:1]},
					"the relation": {PutRelations: []termtypes.ConceptRelation{{ID: "r-1", SourceID: "c-own", TargetID: "c-own"}}},
				} {
					assert.Equal(t, contextop.Suggested, outcome(in(own, manage), own, change(t, key, c)),
						"%s applies in the other project, where this member manages nothing", what)
				}
			})
			t.Run("a narrowing suggested here", func(t *testing.T) {
				_, own, _, outcome := setup(t)
				admin := person(own.ID, manage)
				require.Equal(t, contextop.Admitted, outcome(admin, own, change(t, key, put)))
				widen, err := projector.WidenConcept(key, at, origin, "c-1")
				require.Equal(t, contextop.Admitted, outcome(admin, own, write(t, widen, err)))
				narrow, err := projector.NarrowConcept(key, at, origin, "c-1")
				require.Equal(t, contextop.Suggested, outcome(in(own, manage), own, write(t, narrow, err)))
				assert.Equal(t, contextop.Suggested, outcome(in(own, manage), own, change(t, key, projector.TermsChange{PutConcepts: put.PutConcepts[:1]})),
					"the concept applies in every project")
			})
			t.Run("a suggested removal is kept", func(t *testing.T) {
				s, own, _, outcome := setup(t)
				require.Equal(t, contextop.Admitted, outcome(in(own, manage), own, change(t, key, put)))
				removal := change(t, key, projector.TermsChange{DeleteConcepts: []string{"c-1"}})
				require.Equal(t, contextop.Suggested, outcome(in(own, suggests), own, removal))
				keep, err := projector.KeepSuggestion(t.Context(), admission.ObjectBlobs{R: s, ProjectID: own.ID}, removal, at)
				assert.Equal(t, contextop.Admitted, outcome(in(own, manage), own, write(t, keep, err)))
			})
		})
	}
}
