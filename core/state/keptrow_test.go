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

// A checkout has a decision on a text that it hasn't written out, or it reads in a
// snapshot beside what it has. The snapshot has another decision on the same text. The
// later one stands, whichever it is, and so do the decisions on the other text with the
// same words. It is the same after a second read, and the other checkout, where the text
// can have another key, shows what this one does. Only a rejection stays there where the
// approval of the text under its new key doesn't reach it.
func TestTheLaterOfALineAndADecisionMadeHereStands(t *testing.T) {
	const early, mid, late = "2026-03-01T10:00:00Z", "2026-03-04T10:00:00Z", "2026-03-09T10:00:00Z"
	welcome, open := texts("Welcome", "Velkommen"), texts("Open", "Åpen")
	before, after := document(open, open), document(welcome, open, open)
	line := func(doc state.Document, i int, verdict, by, when string) state.UnitState {
		u := at(decided(doc, i, verdict), verdict, when)
		u.Decision.By = by
		return u
	}
	type test struct {
		moved              bool // a paragraph was added, so the text has the key of the other one
		other              string
		mine, theirs, when string
		how                string
	}
	var tests []test
	for _, moved := range []bool{true, false} {
		for _, other := range []string{"", "approved", "rejected"} {
			for _, mine := range []string{"approved", "rejected"} {
				for _, theirs := range []string{"approved", "rejected"} {
					for _, when := range []string{early, late} {
						for _, how := range []string{"import", "read in"} {
							tests = append(tests, test{moved, other, mine, theirs, when, how})
						}
					}
				}
			}
		}
	}
	for _, tt := range tests {
		for name, shared := range ledgers(t) {
			what := map[bool]string{true: "moved", false: "in place"}[tt.moved]
			t.Run(what+"/other "+tt.other+"/mine "+tt.mine+"/theirs "+tt.theirs+" "+tt.when[:10]+"/"+tt.how+"/"+name, func(t *testing.T) {
				here, there := shared.checkout("here"), shared.checkout("there")
				for _, w := range []*state.WorkStore{here, there} {
					note(t, w, before, before)
				}
				given(t, before, 0, tt.mine, "ada", mid, here, there)
				given(t, before, 1, tt.other, "bo", "2026-03-05T10:00:00Z", here, there)
				doc, first := before, 0
				if tt.moved {
					doc, first = after, 1
					moved := after
					moved.Written = written(before)
					refiled(t, here, moved)
					note(t, here, after, after)
				}
				want := make([]string, len(doc.Units))
				want[first], want[first+1] = tt.mine, tt.other
				require.Equal(t, want, verdicts(t, here, asWritten(doc)))
				lines := []state.UnitState{line(doc, first, tt.theirs, "cy", tt.when)}
				if tt.other != "" {
					lines = append(lines, line(doc, first+1, tt.other, "bo", "2026-03-05T10:00:00Z"))
				}
				who, left := "cy", 0
				if tt.when == late {
					want[first] = tt.theirs
				} else {
					who, left = "ada", 1
				}
				for _, again := range []string{"once", "twice"} {
					if tt.how == "import" {
						require.NoError(t, state.WriteCommitted(shared.committed("here"), slices.Clone(lines)))
						require.NoError(t, here.Import(t.Context()))
					} else {
						n, err := here.ReadIn(t.Context(), slices.Clone(lines))
						require.NoError(t, err)
						assert.Equal(t, left, n, "left out")
					}
					assert.Equal(t, want, verdicts(t, here, asWritten(doc)), again)
					assert.Equal(t, who, decisionsOn(t, here, asWritten(doc))[first].By, again)
					assert.Empty(t, lost(t, here), again)
				}
				if tt.moved && tt.other == "" && tt.mine == "rejected" {
					want[first] = "rejected"
				}
				assert.Equal(t, want[first:], verdicts(t, there, before), "in the other checkout")
				assert.Empty(t, lost(t, there), "in the other checkout")
			})
		}
	}
}
