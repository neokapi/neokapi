package state_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/state"
)

// The first of two equal texts has the key that the second had, and its decision was
// filed there or made there, but the checkout hasn't written its record out. The
// committed record then changes, as `git pull` does it, and has another person's decision
// on the text. The later of the two stands, and the next write leaves that line in the
// file as it is. It is the same where another checkout has that decision, under the key
// the text had.
func TestAnImportOverADecisionNotWrittenOut(t *testing.T) {
	const mid = "2026-03-04T10:00:00Z"
	welcome, open := texts("Welcome", "Velkommen"), texts("Open", "Åpen")
	before, after := document(open, open), document(welcome, open, open)
	line := func(doc state.Document, i int, verdict, by, when string) state.UnitState {
		u := at(decided(doc, i, verdict), verdict, when)
		u.Decision.By = by
		return u
	}
	opposite := map[string]string{"approved": "rejected", "rejected": "approved"}
	for _, mine := range []string{"approved", "rejected"} {
		for _, when := range []string{"2026-03-09T10:00:00Z", "2026-03-02T10:00:00Z"} {
			for _, how := range []string{"filed", "made there", "filed, known", "made there, known"} {
				if how == "filed, known" && when < mid {
					continue // Ada's would be the later one, and the ledger would have it first.
				}
				for name, shared := range ledgers(t) {
					t.Run(mine+"/"+when[:10]+"/"+how+"/"+name, func(t *testing.T) {
						here := shared.checkout("here")
						if strings.HasPrefix(how, "filed") {
							require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
								line(before, 0, mine, "ada", mid), line(before, 1, opposite[mine], "bo", mid),
							}))
							moved := after
							moved.Written = written(before)
							refiled(t, here, moved)
						} else {
							require.NoError(t, here.PutAll(t.Context(), []state.UnitState{
								line(after, 1, mine, "ada", mid), line(after, 2, opposite[mine], "bo", mid),
							}))
						}
						now := after
						now.Written = written(after)
						require.Equal(t, []string{"", mine, opposite[mine]}, verdicts(t, here, now))
						if strings.HasSuffix(how, "known") {
							require.NoError(t, shared.checkout("there").Put(t.Context(), line(before, 0, opposite[mine], "cy", when)))
						}

						theirs := line(after, 1, opposite[mine], "cy", when)
						lines := []state.UnitState{theirs, line(after, 2, opposite[mine], "bo", mid)}
						require.NoError(t, state.WriteCommitted(shared.committed("here"), slices.Clone(lines)))
						pulled := readShards(t, shared.committed("here"))
						require.NoError(t, here.Import(t.Context()))

						want, by := opposite[mine], "cy"
						if when < mid {
							want, by = mine, "ada"
						}
						for _, step := range []string{"imported", "written out", "imported again"} {
							switch step {
							case "written out":
								require.NoError(t, here.Commit(t.Context()))
								if by == "cy" {
									assert.Equal(t, pulled, readShards(t, shared.committed("here")), "the pulled file stays as it is")
								}
							case "imported again":
								require.NoError(t, here.Import(t.Context()))
							}
							assert.Equal(t, []string{"", want, opposite[mine]}, verdicts(t, here, now), step)
							u, ok := here.Get(t.Context(), theirs.Key())
							assert.True(t, ok, step)
							assert.Equal(t, by, u.Decision.By, step)
						}
					})
				}
			}
		}
	}
}

// readShards returns the committed files of a checkout by name.
func readShards(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	out := map[string]string{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		out[filepath.Base(f)] = string(raw)
	}
	return out
}
