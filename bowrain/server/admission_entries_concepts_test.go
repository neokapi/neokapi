package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// conceptEntries are the routes that change a concept the workspace already
// holds: an edit, a relation added or removed, and the deletions the direct
// path refuses. A concept limited to some projects is changed where it
// applies, so the write needs manage_terms on each of them.
func conceptEntries() []matrixEntry {
	pg := []matrixBackend{backendPostgres}
	reaches := []effectReach{reachOwn, reachOther, reachShared}
	return []matrixEntry{
		{
			ID: "S5.update", Routes: []string{"PUT /api/v1/:ws/concepts/:cid"},
			Writes: "an edit to a concept", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: reaches, Backends: pg,
			Drive: driveS5Update,
		},
		{
			ID: "S5.relate", Routes: []string{"POST /api/v1/:ws/concepts/:cid/relations"},
			Writes: "a relation between two concepts", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: reaches, Backends: pg,
			Drive: driveS5Relate,
		},
		{
			ID: "S5.unrelate", Routes: []string{"DELETE /api/v1/:ws/concepts/:cid/relations/:rid"},
			Writes: "a relation removed", Submit: platauth.PermManageTerms, Govern: platauth.PermManageTerms,
			Reaches: reaches, Backends: pg,
			Drive: driveS5Unrelate,
		},
		{
			ID: "S5.delete", Routes: []string{"DELETE /api/v1/:ws/concepts/:cid", "POST /api/v1/:ws/concepts/bulk-delete"},
			Writes: "a concept deleted outside a change-set", Refuses: true,
			Reaches: reaches, Backends: pg,
			Drive: driveS5Delete,
		},
	}
}

// seedConcept puts a concept into the logs of the projects the reach names,
// as the workspace owner, so it applies in those projects only.
func (env *matrixEnv) seedConcept(t *testing.T, f *matrixFixture, r effectReach, cp termtypes.Concept, rels ...termtypes.ConceptRelation) {
	t.Helper()
	type at struct {
		pid string
		key workspace.ProjectKey
	}
	var where []at
	switch r {
	case reachOwn:
		where = []at{{f.A, f.KeyA}}
	case reachOther:
		where = []at{{f.B, f.KeyB}}
	case reachShared:
		where = []at{{f.A, f.KeyA}, {f.B, f.KeyB}}
		f.shared = append(f.shared, cp.ID)
	}
	for _, w := range where {
		env.pushAsOwner(t, f, w.pid, newOp(t)(projector.TermsWrite(w.key, time.Now(), projector.Origin{By: "apply"},
			projector.TermsChange{PutConcepts: []termtypes.Concept{cp}, PutRelations: rels})))
	}
	f.concepts = append(f.concepts, cp.ID)
}

// conceptRow reads a concept as the store holds it.
func (env *matrixEnv) conceptRow(t *testing.T, id string) (termtypes.Concept, string, bool) {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	cp, rev, ok, err := tb.GetConceptAt(t.Context(), id)
	require.NoError(t, err)
	return cp, rev, ok
}

// relationHeld reports whether the store holds a relation.
func (env *matrixEnv) relationHeld(t *testing.T, source, rid string) bool {
	t.Helper()
	tb, err := env.s.wsStores.getTerms(t.Context(), "test")
	require.NoError(t, err)
	rels, err := tb.RelationsOf(t.Context(), source, nil)
	require.NoError(t, err)
	return slices.ContainsFunc(rels, func(r termtypes.ConceptRelation) bool { return r.ID == rid })
}

// driveS5Update edits a concept limited to project A, to B, or to both.
func driveS5Update(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-u-" + env.cellSuffix()
	env.seedConcept(t, f, c.Reach, mxConcept(id, "original"))
	_, rev, ok := env.conceptRow(t, id)
	require.True(t, ok)

	status, _ := env.send(t, c.Principal, f, http.MethodPut, "/api/v1/test/concepts/"+id, UpdateConceptRequest{
		Definition:   "edited",
		Terms:        []TermInfoResponse{{Text: id, Locale: "en", Status: string(model.TermApproved)}},
		BaseRevision: rev,
	})
	out := routeOutcome(status)
	row, _, _ := env.conceptRow(t, id)
	if out == outAdmitted && row.Definition != "edited" {
		out = outSuggested
	}
	return env.result(t, f, out)
}

// driveS5Relate relates two concepts that apply where the reach names.
func driveS5Relate(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	n := env.cellSuffix()
	source, target := "mx-rs-"+n, "mx-rt-"+n
	env.seedConcept(t, f, c.Reach, mxConcept(source, "source"))
	env.seedConcept(t, f, c.Reach, mxConcept(target, "target"))

	status, raw := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/concepts/"+source+"/relations",
		AddConceptRelationRequest{TargetID: target, RelationType: graph.LabelRelated})
	out := routeOutcome(status)
	if out == outAdmitted {
		var rel termtypes.ConceptRelation
		require.NoError(t, json.Unmarshal(raw, &rel))
		if !env.relationHeld(t, source, rel.ID) {
			out = outSuggested
		}
	}
	return env.result(t, f, out)
}

// driveS5Unrelate removes a relation between two concepts that apply where
// the reach names.
func driveS5Unrelate(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	n := env.cellSuffix()
	source, target, rid := "mx-us-"+n, "mx-ut-"+n, "mx-ur-"+n
	env.seedConcept(t, f, c.Reach, mxConcept(target, "target"))
	env.seedConcept(t, f, c.Reach, mxConcept(source, "source"),
		termtypes.ConceptRelation{ID: rid, SourceID: source, TargetID: target, RelationType: graph.LabelRelated})
	require.True(t, env.relationHeld(t, source, rid))

	status, _ := env.send(t, c.Principal, f, http.MethodDelete, "/api/v1/test/concepts/"+source+"/relations/"+rid, nil)
	out := routeOutcome(status)
	if out == outAdmitted && env.relationHeld(t, source, rid) {
		out = outSuggested
	}
	return env.result(t, f, out)
}

// driveS5Delete deletes a concept through the direct route and the bulk
// route, which both refuse it: a deletion travels through a change-set.
func driveS5Delete(t *testing.T, env *matrixEnv, c matrixCell) cellResult {
	f := env.fixture(t)
	id := "mx-d-" + env.cellSuffix()
	env.seedConcept(t, f, c.Reach, mxConcept(id, "original"))

	direct, _ := env.send(t, c.Principal, f, http.MethodDelete, "/api/v1/test/concepts/"+id, nil)
	bulk, _ := env.send(t, c.Principal, f, http.MethodPost, "/api/v1/test/concepts/bulk-delete", BulkDeleteRequest{IDs: []string{id}})
	_, _, held := env.conceptRow(t, id)
	out := outRefused
	switch {
	case !held:
		out = outAdmitted
	case routeOutcome(direct) != outRefused || routeOutcome(bulk) != outRefused:
		out = outSuggested
	}
	return env.result(t, f, out)
}
