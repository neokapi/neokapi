package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// OpGateVerdict records a hosted venue's review gate refusing operations of a
// project: an edit whose recorded actor may not make it there. The venue
// writes one in its own segment, in the transaction that accepted the
// operations it names, and every reader of the log treats each operation it
// names as a suggestion. The context ledger reads such a write as suggested,
// and the projector applies none of it.
//
// A verdict comes only from the venue that judged the operations. The venue
// refuses one in a push, and a workspace merges one only from a remote that
// judges what it holds (RemoteDescriptor.Governed), so a checkout with no
// hosted project never receives one.
const OpGateVerdict = "gate.verdict"

// gateVerdictPayload is a verdict's payload: the operations it demotes.
type gateVerdictPayload struct {
	Demoted []string `json:"demoted"`
}

// GateVerdict returns the verdict of project key that demotes the operations
// named, as recorded at at. The caller assigns its id.
func GateVerdict(key ProjectKey, at time.Time, demoted []string) (Op, error) {
	if len(demoted) == 0 {
		return Op{}, errors.New("workspace: a verdict names the operations it demotes")
	}
	ids := slices.Clone(demoted)
	slices.Sort(ids)
	body, err := json.Marshal(gateVerdictPayload{Demoted: slices.Compact(ids)})
	if err != nil {
		return Op{}, fmt.Errorf("workspace: encode a verdict: %w", err)
	}
	return Op{Project: key, Kind: OpGateVerdict, Payload: body, At: at.UTC()}, nil
}

// VerdictDemotes reads the operations a verdict names, nil when op is not a
// verdict or names none.
func VerdictDemotes(op Op) []string {
	if op.Kind != OpGateVerdict || len(op.Payload) == 0 {
		return nil
	}
	var body gateVerdictPayload
	if json.Unmarshal(op.Payload, &body) != nil {
		return nil
	}
	return body.Demoted
}

// Demoted reports, by id, the operations the verdicts among ops name.
// Operations of other kinds name nothing. ops need not be sorted.
func Demoted(ops []Op) map[string]bool {
	out := map[string]bool{}
	for _, op := range ops {
		for _, id := range VerdictDemotes(op) {
			out[id] = true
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
