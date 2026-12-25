package jobs

import (
	"cmp"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// yes is a text that a document repeats, with the translation it has.
func yes(unit string, status model.TargetStatus) *model.Block {
	return reviewedBlock(unit, "Yes", "fr", "Oui", status)
}

// yesRecord is a decision on the text at unit, made at a time.
func yesRecord(unit, state, at string) venue.UnitDecision {
	status := model.TargetStatusTranslated
	if state == venue.ReviewStateApproved {
		status = model.TargetStatusEstablished
	}
	return venue.UnitDecision{ItemName: "page.md", Unit: unit, Variant: "fr", Status: string(status), ReviewState: state,
		Revision: frRevision("Oui"), Basis: srcRevision("Yes"), DecidedBy: "u-reviewer", DecidedAt: at, Updated: at}
}

// A producer that does not know the document its decisions were made in, as a
// fresh clone does not, can file one under another text with the same words.
// The venue takes no decision on more texts than had it, and none in place of
// another verdict on the same words.
func TestADecisionIsNotRepeatedOnAnEqualText(t *testing.T) {
	const approved, rejected = venue.ReviewStateApproved, venue.ReviewStateRejected
	const first, second, third = "2026-12-01T10:00:00Z", "2026-12-02T10:00:00Z", "2026-12-03T10:00:00Z"
	noBasis := func(d venue.UnitDecision) venue.UnitDecision { d.Basis = ""; return d }
	noRevision := func(d venue.UnitDecision) venue.UnitDecision { d.Revision = ""; return d }
	for name, tc := range map[string]struct {
		before  []string // the units of the document
		decided []venue.UnitDecision
		stored  []venue.UnitDecision // records the ledger has from before it asked for a source and a translation
		after   []string
		push    []venue.UnitDecision
		want    map[string]string // the verdict of each unit of the document
		refused []string
		held    bool     // the venue sends its own verdict with the refusal
		also    int      // the texts the report names a rejection on beside its own
		kept    []string // the units whose record is as it was, time and person included
	}{
		"one approval, a second text": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("b", approved, first)},
			want: map[string]string{"a": approved}, refused: []string{"b"},
		},
		"one approval, a text the push adds": {
			before: []string{"a"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			after: []string{"n", "a"}, push: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("n", approved, first)},
			want: map[string]string{"a": approved}, refused: []string{"n"},
		},
		"the text it was made on is gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			after: []string{"b"}, push: []venue.UnitDecision{yesRecord("b", approved, first)},
			want: map[string]string{"b": approved},
		},
		"two of one time, one of them gone, two more": {
			before: []string{"a", "b", "c", "d"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, first)},
			after: []string{"b", "c", "d"}, push: []venue.UnitDecision{yesRecord("d", approved, first), yesRecord("c", approved, first)},
			want: map[string]string{"b": approved, "c": approved}, refused: []string{"d"},
		},
		"two texts with different verdicts, both gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", rejected, second)},
			after: []string{"c", "d", "e"}, push: []venue.UnitDecision{yesRecord("c", approved, first)},
			want: map[string]string{}, refused: []string{"c"},
		},
		"a decided text and an undecided one, both gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			after: []string{"c"}, push: []venue.UnitDecision{yesRecord("c", approved, first)},
			want: map[string]string{}, refused: []string{"c"},
		},
		"two texts with one verdict, both gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, second)},
			after: []string{"c", "d", "e"}, push: []venue.UnitDecision{yesRecord("c", approved, first), yesRecord("d", approved, second)},
			want: map[string]string{"c": approved, "d": approved},
		},
		"two approvals of their own, swapped": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, second)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("a", approved, second), yesRecord("b", approved, first)},
			want: map[string]string{"a": approved, "b": approved}, kept: []string{"a", "b"},
		},
		"two approvals of their own, swapped and sent from the last": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, second), yesRecord("b", approved, first)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("b", approved, second), yesRecord("a", approved, first)},
			want: map[string]string{"a": approved, "b": approved}, kept: []string{"a", "b"},
		},
		"three approvals of their own, each on the next text": {
			before: []string{"a", "b", "c"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, second), yesRecord("c", approved, third)},
			after: []string{"a", "b", "c"}, push: []venue.UnitDecision{yesRecord("b", approved, first), yesRecord("c", approved, second), yesRecord("a", approved, third)},
			want: map[string]string{"a": approved, "b": approved, "c": approved}, kept: []string{"a", "b", "c"},
		},
		"two approvals, sent one text further": {
			before: []string{"a", "b", "c"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, second)},
			after: []string{"a", "b", "c"}, push: []venue.UnitDecision{yesRecord("b", approved, first), yesRecord("c", approved, second)},
			want: map[string]string{"a": approved, "b": approved}, kept: []string{"a", "b"}, refused: []string{"c"},
		},
		"an approval and a rejection, swapped": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", rejected, second)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("a", rejected, second), yesRecord("b", approved, first)},
			want: map[string]string{"a": approved, "b": rejected}, kept: []string{"a", "b"}, refused: []string{"a", "b"}, held: true,
		},
		"an approval over a rejection that names no source": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			stored: []venue.UnitDecision{noBasis(yesRecord("b", rejected, second))},
			after:  []string{"b"}, push: []venue.UnitDecision{yesRecord("b", approved, first)},
			want: map[string]string{"b": rejected}, kept: []string{"b"}, refused: []string{"b"}, held: true,
		},
		"an approval over a rejection that names no translation": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			stored: []venue.UnitDecision{noRevision(yesRecord("b", rejected, second))},
			after:  []string{"b"}, push: []venue.UnitDecision{yesRecord("b", approved, first)},
			want: map[string]string{"b": rejected}, kept: []string{"b"}, refused: []string{"b"}, held: true,
		},
		"a rejection that names no translation over an approval": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("b", approved, second)},
			stored: []venue.UnitDecision{noRevision(yesRecord("a", rejected, first))},
			after:  []string{"b"}, push: []venue.UnitDecision{noRevision(yesRecord("b", rejected, first))},
			want: map[string]string{"b": approved}, kept: []string{"b"}, refused: []string{"b"}, held: true,
		},
		"an approval and a rejection that names no source, both gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			stored: []venue.UnitDecision{noBasis(yesRecord("b", rejected, second))},
			after:  []string{"c"}, push: []venue.UnitDecision{yesRecord("c", approved, first)},
			want: map[string]string{}, refused: []string{"c"},
		},
		"a decision of its own": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("b", approved, second)},
			want: map[string]string{"a": approved, "b": approved},
		},
		"two approvals the venue has not seen": {
			before: []string{"a", "b"}, after: []string{"a", "b"},
			push: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", approved, first)},
			want: map[string]string{"a": approved, "b": approved},
		},
		"a rejection where the venue holds an approval": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", rejected, first), yesRecord("b", approved, second)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("b", rejected, first)},
			want: map[string]string{"a": rejected, "b": approved}, refused: []string{"b"}, held: true,
		},
		"an approval where the venue holds a rejection, its own text gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", rejected, second)},
			after: []string{"b"}, push: []venue.UnitDecision{yesRecord("b", approved, first)},
			want: map[string]string{"b": rejected}, refused: []string{"b"}, held: true,
		},
		"one rejection, a second text": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", rejected, first)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("a", rejected, first), yesRecord("b", rejected, first)},
			want: map[string]string{"a": rejected, "b": rejected}, also: 1,
		},
		"a rejection whose text is gone": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", rejected, first)},
			after: []string{"b"}, push: []venue.UnitDecision{yesRecord("b", rejected, first)},
			want: map[string]string{"b": rejected},
		},
		"a rejection taken back by a person": {
			before: []string{"a", "b"}, decided: []venue.UnitDecision{yesRecord("a", approved, first), yesRecord("b", rejected, second)},
			after: []string{"a", "b"}, push: []venue.UnitDecision{yesRecord("b", approved, third)},
			want: map[string]string{"a": approved, "b": approved},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := &movedProject{deps: newTestWorkerDeps(t)}
			require.NoError(t, p.deps.ContentStore.CreateProject(t.Context(),
				&store.Project{ID: movedPID, Name: "Moved", DefaultSourceLanguage: "en"}))
			push := func(units []string, held map[string]venue.UnitDecision, decisions []venue.UnitDecision) venue.PushGovernance {
				says := maps.Clone(held) // a text the push says nothing of is as the venue has it
				for _, d := range decisions {
					says[d.Unit] = d
				}
				var blocks []*model.Block
				for _, unit := range units {
					blocks = append(blocks, yes(unit, cmp.Or(model.TargetStatus(says[unit].Status), model.TargetStatusTranslated)))
				}
				return p.push(t, treePush{actor: "u-reviewer", mayReview: true, send: []string{"page.md"},
					files: map[string][]*model.Block{"page.md": blocks}, decisions: decisions})
			}
			ledger := func() map[string]venue.UnitDecision {
				held, err := p.deps.ContentStore.(store.DecisionStore).ListUnitDecisions(t.Context(), movedPID, "main")
				require.NoError(t, err)
				out := map[string]venue.UnitDecision{}
				for _, d := range held {
					out[d.Unit] = d
				}
				return out
			}
			require.Empty(t, push(tc.before, map[string]venue.UnitDecision{}, tc.decided).Refusals)
			if len(tc.stored) > 0 {
				_, err := p.deps.ContentStore.(store.DecisionStore).UpsertUnitDecisions(t.Context(), movedPID, "main", tc.stored)
				require.NoError(t, err)
			}
			held := ledger()
			for _, d := range tc.stored {
				require.Equal(t, [2]string{d.Basis, d.Revision}, [2]string{held[d.Unit].Basis, held[d.Unit].Revision})
			}
			for i, d := range tc.push {
				tc.push[i].VerdictAt = held[d.Unit].VerdictAt // the producer has read what the venue holds
			}

			report := push(tc.after, held, tc.push)

			var refused []string
			for _, u := range report.Units {
				assert.Equal(t, venue.RefusedRepeatedVerdict, u.Reason)
				refused = append(refused, u.Unit)
				if assert.Equal(t, tc.held, u.Held != nil) && tc.held {
					assert.Equal(t, tc.want[u.Unit], u.Held.ReviewState)
				}
			}
			assert.Equal(t, tc.refused, refused)
			var also []venue.RepeatedRejections
			if tc.also > 0 {
				also = []venue.RepeatedRejections{{ItemName: "page.md", Variant: "fr", Count: tc.also}}
			}
			assert.Equal(t, also, report.Repeated)
			says := map[string]string{}
			for unit, d := range ledger() {
				if slices.Contains(tc.after, unit) {
					says[unit] = d.ReviewState
				}
			}
			assert.Equal(t, tc.want, says)
			for _, unit := range tc.kept {
				assert.Equal(t, held[unit], ledger()[unit], unit)
			}
			for _, unit := range tc.after {
				assert.Equal(t, tc.want[unit] == approved, p.status(t, "page.md", unit) == model.TargetStatusEstablished, unit)
			}
			assert.Subset(t, tc.after, slices.Collect(maps.Keys(says)))
		})
	}
}
