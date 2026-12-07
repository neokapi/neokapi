package server

import (
	"net/http"
	"regexp"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contextWriteRoute matches the paths of the route families that write
// context state: terms, voice profiles, the context log and its pinned
// collections, suggestions, rules and the push commit.
var contextWriteRoute = regexp.MustCompile(`/concepts|/voice-profiles|/context/|/terms/suggestions|/voice/suggestions|/voice/|/rules/|/push/commit`)

// matrixReadOnlyRoutes match contextWriteRoute and write no context state.
var matrixReadOnlyRoutes = map[string]string{
	"POST /api/v1/:ws/voice-profiles/:id/check":   "scores a text against a profile",
	"POST /api/v1/:ws/:id/voice/:ref/drift-check": "reads the profile's score trends",
}

// matrixRoutesWithoutRow are the context-writing routes the matrix has no
// row for yet, with the entry point (#4112) whose admission each passes
// through. Like matrixGaps, the list only shrinks: a new route gets a row.
var matrixRoutesWithoutRow = map[string]string{
	"DELETE /api/v1/:ws/concepts/:cid":                      "S5: termslog.RecordTerms",
	"PUT /api/v1/:ws/concepts/:cid":                         "S5: termslog.RecordTerms",
	"POST /api/v1/:ws/concepts/:cid/relations":              "S5: termslog.RecordTerms",
	"DELETE /api/v1/:ws/concepts/:cid/relations/:rid":       "S5: termslog.RecordTerms",
	"POST /api/v1/:ws/concepts/bulk-delete":                 "S5: termslog.RecordTerms",
	"POST /api/v1/:ws/concepts/import/csv":                  "S5: termslog.RecordTerms",
	"POST /api/v1/:ws/concepts/import/json":                 "S5: termslog.RecordTerms",
	"POST /api/v1/:ws/concepts/rebuild":                     "S5: termslog rebuild from the logs",
	"POST /api/v1/:ws/concepts/:cid/observations":           "S5: the knowledge store beside the terms",
	"DELETE /api/v1/:ws/concepts/:cid/observations/:oid":    "S5: the knowledge store beside the terms",
	"POST /api/v1/:ws/concepts/:cid/comments":               "S5: the knowledge store beside the terms",
	"POST /api/v1/:ws/concepts/:cid/comments/:id/resolve":   "S5: the knowledge store beside the terms",
	"DELETE /api/v1/:ws/concepts/:cid/comments/:id":         "S5: the knowledge store beside the terms",
	"PUT /api/v1/:ws/voice-profiles/:id":                    "S6: voicewrite.Apply",
	"DELETE /api/v1/:ws/voice-profiles/:id":                 "S6: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/upsert":                "S6: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/from-starter":          "S6: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/rebuild":               "S6: voicelog rebuild from the logs",
	"POST /api/v1/:ws/voice-profiles/:id/promote-rule":      "S6/S11: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/:id/demote-rule":       "S6: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/:id/reject-rule":       "S6: voicewrite.Apply",
	"POST /api/v1/:ws/voice-profiles/:id/evaluate-rule":     "S6: the voice loop",
	"POST /api/v1/:ws/:id/voice/:ref/corrections":           "S6: the voice loop",
	"POST /api/v1/:ws/context/channel-proposals/judge":      "S7: contextLog.Record",
	"POST /api/v1/:ws/:id/terms/suggestions/:op/drop":       "S8: contextLog.Record",
	"POST /api/v1/:ws/:id/voice/suggestions/:op/drop":       "S8: contextLog.Record",
	"PATCH /api/v1/:ws/:id/context/pinned/:cid":             "S9: contextLog.Record",
	"DELETE /api/v1/:ws/:id/context/pinned/:cid":            "S9: contextLog.Record",
	"POST /api/v1/:ws/:id/context/pinned/:cid/items":        "S9: contextLog.Record",
	"POST /api/v1/:ws/:id/context/pinned/:cid/items/remove": "S9: contextLog.Record",
	"POST /api/v1/:ws/:id/context/redraft":                  "S7: contextLog.Record",
	"POST /api/v1/:ws/:id/context/sessions":                 "S7: contextLog.Record",
	"POST /api/v1/:ws/:id/context/sessions/:sid/end":        "S7: contextLog.Record",
	"POST /api/v1/:ws/:id/context/term-proposals":           "S7: contextLog.Record",
	"POST /api/v1/:ws/:id/rules/:ref/assign":                "S7: contextLog.Record",
}

// matrixRoutesWithoutRowCeiling is the size of matrixRoutesWithoutRow. It
// only falls.
const matrixRoutesWithoutRowCeiling = 35

// Every route that writes context state has a row in the matrix, or is
// listed as one awaiting a row. A route added to a context-writing family
// fails here until it gets one.
func TestAdmissionMatrix_EveryWriteRouteHasARow(t *testing.T) {
	srv, _ := newTestServer(t)
	rows := map[string][]string{}
	for _, e := range matrixEntries() {
		for _, r := range e.Routes {
			rows[r] = append(rows[r], e.ID)
		}
	}
	var missing []string
	routed := map[string]bool{}
	for _, r := range srv.GetEcho().Router().Routes() {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || !contextWriteRoute.MatchString(r.Path) {
			continue
		}
		key := r.Method + " " + r.Path
		routed[key] = true
		_, readOnly := matrixReadOnlyRoutes[key]
		_, awaiting := matrixRoutesWithoutRow[key]
		_, driven := rows[key]
		switch {
		case driven && awaiting:
			t.Errorf("%s has a row (%v): delete it from matrixRoutesWithoutRow", key, rows[key])
		case !driven && !awaiting && !readOnly:
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	assert.Empty(t, missing, "these routes write context state and have no row in the authorization matrix: add an entry to matrixEntries")
	for key := range matrixRoutesWithoutRow {
		assert.True(t, routed[key], "matrixRoutesWithoutRow lists %s, which the server no longer routes", key)
	}
	for key := range matrixReadOnlyRoutes {
		assert.True(t, routed[key], "matrixReadOnlyRoutes lists %s, which the server no longer routes", key)
	}
	require.LessOrEqual(t, len(matrixRoutesWithoutRow), matrixRoutesWithoutRowCeiling, "a route was listed instead of given a row")
	if len(matrixRoutesWithoutRow) < matrixRoutesWithoutRowCeiling {
		t.Errorf("lower matrixRoutesWithoutRowCeiling to %d", len(matrixRoutesWithoutRow))
	}
}
