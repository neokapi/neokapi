package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	// ApprovedBy is the member who approved the operations Reinstated names
	// after they waited for review. The operations stay their authors': the
	// approval puts them in force and decides nothing else about them.
	ApprovedBy string `json:"approved_by,omitempty"`
	// Review names the operations of Demoted that wait for review: each
	// changes a governed rule, and takes effect when another member approves
	// it. The rest of Demoted are suggestions their principal may not make.
	Review []string `json:"review,omitempty"`
	// ReviewBy is the member whose push sent the operations Review names:
	// who decided them, pending another member's approval.
	ReviewBy string `json:"review_by,omitempty"`
	// Lapsed says, by operation, why one of Demoted that took effect until now
	// does so no more.
	Lapsed map[string]Lapse `json:"lapsed,omitempty"`
	// Alone names operations that took effect at once although each changes a
	// governed rule, because nobody but AloneBy, who sent them and owns the
	// workspace, could approve them then.
	Alone   []string `json:"alone,omitempty"`
	AloneBy string   `json:"alone_by,omitempty"`
}

// Verdict is what a venue decided about the operations of one push.
type Verdict struct {
	// Demoted stand as suggestions, and Review are those of them that wait for
	// another member's approval.
	Demoted, Review []string
	// Reinstated were demoted before, and take effect now.
	Reinstated []string
	// Alone took effect without another member's approval, because no other
	// member could give it.
	Alone []string
	// By is the member whose push it was.
	By string
}

// Empty reports a verdict that says nothing.
func (v Verdict) Empty() bool { return len(v.Demoted)+len(v.Reinstated)+len(v.Alone) == 0 }

// Lapse says why an operation that took effect does so no more.
type Lapse struct {
	// By is the member who put the operation in force, empty where the log
	// names none.
	By string `json:"by,omitempty"`
	// Why is one of the Lapse constants.
	Why string `json:"why"`
}

const (
	// LapseRights is why an operation lapses whose member may no longer make
	// it.
	LapseRights = "rights"
	// LapseToken is the same for an operation that an API token of the member
	// made: the token is gone, has expired, or may not make it.
	LapseToken = "token"
	// LapseTerms is why a decision about a rule lapses that the project's terms
	// say the opposite of.
	LapseTerms = "terms"
	// LapseDates is why a decision about a rule lapses whose dates the
	// project's terms cannot hold.
	LapseDates = "dates"
)

// GateVerdict returns the verdict of project key that demotes the operations
// named, as recorded at at. The caller assigns its id.
func GateVerdict(key ProjectKey, at time.Time, demoted []string) (Op, error) {
	if len(demoted) == 0 {
		return Op{}, errors.New("workspace: a verdict needs the operations it demotes")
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
	return GateVerdictOn(key, at, Verdict{Demoted: demoted, Reinstated: reinstated, By: by})
}

// VerdictDemotes reads the operations a verdict demotes, nil when op is not
// a verdict or demotes none.
func VerdictDemotes(op Op) []string { return verdictPayload(op).Demoted }

// VerdictReinstates reads the operations a verdict reinstates, nil when op is
// not a verdict or reinstates none.
func VerdictReinstates(op Op) []string { return verdictPayload(op).Reinstated }

// GateVerdictOn returns v as a verdict of project key, recorded at at. The
// caller assigns its id.
func GateVerdictOn(key ProjectKey, at time.Time, v Verdict) (Op, error) {
	if v.Empty() {
		return Op{}, errors.New("workspace: a verdict needs the operations it is about")
	}
	sorted := func(ids []string) []string { return slices.Compact(slices.Sorted(slices.Values(ids))) }
	body := gateVerdictPayload{Demoted: sorted(v.Demoted), Reinstated: sorted(v.Reinstated), Review: sorted(v.Review), Alone: sorted(v.Alone)}
	for _, id := range body.Review {
		if !slices.Contains(body.Demoted, id) {
			return Op{}, fmt.Errorf("workspace: a verdict lists %s as waiting for review without demoting it", id)
		}
	}
	for _, id := range body.Alone {
		if slices.Contains(body.Demoted, id) || v.By == "" {
			return Op{}, fmt.Errorf("workspace: a verdict lists %s as decided alone, and it demotes it or has no person", id)
		}
	}
	if len(body.Reinstated) > 0 {
		body.ReinstatedBy = v.By
	}
	if len(body.Review) > 0 {
		body.ReviewBy = v.By
	}
	if len(body.Alone) > 0 {
		body.AloneBy = v.By
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Op{}, fmt.Errorf("workspace: encode a verdict: %w", err)
	}
	return Op{Project: key, Kind: OpGateVerdict, Payload: raw, At: at.UTC()}, nil
}

// VerdictAlone reads the operations a verdict records as decided by one member
// alone, and that member.
func VerdictAlone(op Op) (ids []string, by string) {
	body := verdictPayload(op)
	return body.Alone, body.AloneBy
}

// Waiting reports, by id, the operations the verdicts among ops leave
// waiting for review: demoted by a verdict that names them for review, and
// neither demoted again nor reinstated by a later one. ops need not be
// sorted.
func Waiting(ops []Op) map[string]bool {
	out := map[string]bool{}
	for id := range WaitingBy(ops) {
		out[id] = true
	}
	return out
}

// WaitingBy is Waiting naming, for each operation that waits, the member
// whose push sent it for review.
func WaitingBy(ops []Op) map[string]string {
	out := map[string]string{}
	for _, op := range verdictsIn(ops) {
		body := verdictPayload(op)
		for _, id := range body.Demoted {
			if slices.Contains(body.Review, id) {
				out[id] = body.ReviewBy
			} else {
				delete(out, id)
			}
		}
		for _, id := range body.Reinstated {
			delete(out, id)
		}
	}
	return out
}

// GateApproval returns the verdict of project key that puts in force the
// operations reinstated names, which waited for review, as approvedBy
// approved them at at. The caller assigns its id.
func GateApproval(key ProjectKey, at time.Time, reinstated []string, approvedBy string) (Op, error) {
	if len(reinstated) == 0 || approvedBy == "" {
		return Op{}, errors.New("workspace: an approval needs the operations it puts in force and who approved them")
	}
	ids := slices.Clone(reinstated)
	slices.Sort(ids)
	body, err := json.Marshal(gateVerdictPayload{Reinstated: slices.Compact(ids), ApprovedBy: approvedBy})
	if err != nil {
		return Op{}, fmt.Errorf("workspace: encode a verdict: %w", err)
	}
	return Op{Project: key, Kind: OpGateVerdict, Payload: body, At: at.UTC()}, nil
}

// VerdictReview reads the operations a verdict names as waiting for review,
// and the member whose push sent them.
func VerdictReview(op Op) (ids []string, by string) {
	body := verdictPayload(op)
	return body.Review, body.ReviewBy
}

// GateLapse is the verdict that demotes operations which were in force, each
// with why.
func GateLapse(key ProjectKey, at time.Time, lapsed map[string]Lapse) (Op, error) {
	op, err := GateVerdictBy(key, at, slices.Collect(maps.Keys(lapsed)), nil, "")
	if err != nil {
		return op, err
	}
	body := verdictPayload(op)
	body.Lapsed = lapsed
	if op.Payload, err = json.Marshal(body); err != nil {
		return Op{}, fmt.Errorf("workspace: encode a verdict: %w", err)
	}
	return op, nil
}

// VerdictLapsed reads the operations a verdict took out of force, with why
// (GateLapse).
func VerdictLapsed(op Op) map[string]Lapse { return verdictPayload(op).Lapsed }

// VerdictApprovedBy reads the member a verdict names as having approved the
// operations it reinstates, empty when it names none.
func VerdictApprovedBy(op Op) string { return verdictPayload(op).ApprovedBy }

// VerdictReinstatedBy reads the member a verdict names as having reinstated
// the operations it reinstates, empty when it names none.
func VerdictReinstatedBy(op Op) string { return verdictPayload(op).ReinstatedBy }

// leftReview reports, by id, the operations that waited for review and do so no
// more, without an approval: a later verdict demotes them and names them for no
// review. Somebody withdrew or rejected the change, or ended the rule it is about.
func leftReview(ops []Op) map[string]bool {
	waits, left := map[string]bool{}, map[string]bool{}
	for _, op := range verdictsIn(ops) {
		body := verdictPayload(op)
		for _, id := range body.Demoted {
			if slices.Contains(body.Review, id) {
				waits[id] = true
				delete(left, id)
			} else if waits[id] {
				left[id] = true
				delete(waits, id)
			}
		}
		for _, id := range body.Reinstated {
			delete(waits, id)
			delete(left, id)
		}
	}
	return left
}

// verdictsIn returns the verdicts among ops in the order they apply in.
func verdictsIn(ops []Op) []Op {
	verdicts := make([]Op, 0, len(ops))
	for _, op := range ops {
		if op.Kind == OpGateVerdict {
			verdicts = append(verdicts, op)
		}
	}
	slices.SortFunc(verdicts, func(a, b Op) int { return strings.Compare(a.ID, b.ID) })
	return verdicts
}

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
	out := map[string]bool{}
	for _, op := range verdictsIn(ops) {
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

// HeldBack reports, by id, the operations that a verdict received after local
// position after demotes, and that no verdict before it had demoted: what a
// pull took out of force until somebody decides. An operation a verdict
// reinstated again is not among them, and neither is one that has left review
// (leftReview), as when one pull reads that a rule waits and that a reviewer
// dropped it. verdicts are the log's verdicts, in any order.
func HeldBack(verdicts []Op, after int64) map[string]bool {
	var older []Op
	for _, op := range verdicts {
		if op.Seq <= after {
			older = append(older, op)
		}
	}
	now, before, left, out := Demoted(verdicts), Demoted(older), leftReview(verdicts), map[string]bool{}
	for _, op := range verdicts {
		if op.Seq <= after {
			continue
		}
		for _, id := range VerdictDemotes(op) {
			if now[id] && !before[id] && !left[id] {
				out[id] = true
			}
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
