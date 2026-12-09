package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// OpGateVerdict records a hosted venue's review gate refusing operations of a
// project: an edit whose recorded actor may not make it there. The venue
// writes one in its own segment, in the transaction that accepted the
// operations it names, and every reader of the log treats each operation it
// names as a suggestion. The context ledger reads such a write as suggested,
// and the projector applies none of it.
//
// A later verdict can reinstate an operation an earlier one demoted, when
// the same operation arrives again from a principal who may make it: a
// judgement is upgraded, never downgraded. Readers apply verdicts in id
// order (Demoted).
//
// A verdict comes only from the log that judged the operations. A venue
// refuses one in a push, and a workspace merges one only from a remote that
// judges what it holds (RemoteDescriptor.Governed). A checkout records its
// own: beside what its admission keeps as a suggestion, and beside what it
// pulls from a remote that does not govern what it holds, judged by each
// operation's recorded actor (SyncOptions.Judge). Those stay on the machine.
const OpGateVerdict = "gate.verdict"

// gateVerdictPayload is a verdict's payload: the operations it demotes, and
// those it reinstates.
type gateVerdictPayload struct {
	Demoted    []string `json:"demoted,omitempty"`
	Reinstated []string `json:"reinstated,omitempty"`
	// ReinstatedBy is the member whose push reinstated the operations
	// Reinstated names: who decided them, where the first pusher only
	// recorded them.
	ReinstatedBy string `json:"reinstated_by,omitempty"`
}

// GateVerdict returns the verdict of project key that demotes the operations
// named, as recorded at at. The caller assigns its id.
func GateVerdict(key ProjectKey, at time.Time, demoted []string) (Op, error) {
	if len(demoted) == 0 {
		return Op{}, errors.New("workspace: a verdict names the operations it demotes")
	}
	return GateVerdictOf(key, at, demoted, nil)
}

// GateVerdictOf returns the verdict of project key that demotes the
// operations demoted names and reinstates those reinstated names, as
// recorded at at. The caller assigns its id.
func GateVerdictOf(key ProjectKey, at time.Time, demoted, reinstated []string) (Op, error) {
	return GateVerdictBy(key, at, demoted, reinstated, "")
}

// GateVerdictBy is GateVerdictOf naming the member by whose push reinstated
// the operations reinstated names.
func GateVerdictBy(key ProjectKey, at time.Time, demoted, reinstated []string, by string) (Op, error) {
	if len(demoted) == 0 && len(reinstated) == 0 {
		return Op{}, errors.New("workspace: a verdict names the operations it demotes or reinstates")
	}
	sorted := func(ids []string) []string {
		out := slices.Clone(ids)
		slices.Sort(out)
		return slices.Compact(out)
	}
	if len(reinstated) == 0 {
		by = ""
	}
	body, err := json.Marshal(gateVerdictPayload{Demoted: sorted(demoted), Reinstated: sorted(reinstated), ReinstatedBy: by})
	if err != nil {
		return Op{}, fmt.Errorf("workspace: encode a verdict: %w", err)
	}
	return Op{Project: key, Kind: OpGateVerdict, Payload: body, At: at.UTC()}, nil
}

// VerdictDemotes reads the operations a verdict demotes, nil when op is not
// a verdict or demotes none.
func VerdictDemotes(op Op) []string { return verdictPayload(op).Demoted }

// VerdictReinstates reads the operations a verdict reinstates, nil when op is
// not a verdict or reinstates none.
func VerdictReinstates(op Op) []string { return verdictPayload(op).Reinstated }

// VerdictReinstatedBy reads the member a verdict names as having reinstated
// the operations it reinstates, empty when it names none.
func VerdictReinstatedBy(op Op) string { return verdictPayload(op).ReinstatedBy }

func verdictPayload(op Op) gateVerdictPayload {
	var body gateVerdictPayload
	if op.Kind != OpGateVerdict || len(op.Payload) == 0 || json.Unmarshal(op.Payload, &body) != nil {
		return gateVerdictPayload{}
	}
	return body
}

// Demoted reports, by id, the operations the verdicts among ops leave
// demoted: each verdict applies in id order, demoting what it demotes and
// reinstating what it reinstates. Operations of other kinds name nothing.
// ops need not be sorted.
func Demoted(ops []Op) map[string]bool {
	verdicts := make([]Op, 0, len(ops))
	for _, op := range ops {
		if op.Kind == OpGateVerdict {
			verdicts = append(verdicts, op)
		}
	}
	slices.SortFunc(verdicts, func(a, b Op) int { return strings.Compare(a.ID, b.ID) })
	out := map[string]bool{}
	for _, op := range verdicts {
		body := verdictPayload(op)
		for _, id := range body.Demoted {
			out[id] = true
		}
		for _, id := range body.Reinstated {
			delete(out, id)
		}
	}
	return out
}

// WithoutDemoted returns ops less the operations demoted names, in their
// order. It returns ops itself when demoted names none of them.
func WithoutDemoted(ops []Op, demoted map[string]bool) []Op {
	if len(demoted) == 0 {
		return ops
	}
	out := make([]Op, 0, len(ops))
	for _, op := range ops {
		if !demoted[op.ID] {
			out = append(out, op)
		}
	}
	return out
}
