package event

import (
	"encoding/json"
	"maps"
	"strconv"
)

// SourceApprovalBatch is how many proposed source approvals one
// source.approval.proposed or source.approval.lapsed event names at most.
const SourceApprovalBatch = 200

// SourceApprovalRef is one proposed source approval a source.approval.proposed
// or source.approval.lapsed event names.
type SourceApprovalRef struct {
	ProposalID string `json:"proposal_id"`
	BlockID    string `json:"block_id,omitempty"`
	Item       string `json:"item,omitempty"`
	Unit       string `json:"unit,omitempty"`
	// Revision is the revision of the source the approval blessed.
	Revision string `json:"revision,omitempty"`
	// Current is the revision a write stored, on a lapse.
	Current  string `json:"current,omitempty"`
	Proposer string `json:"proposer,omitempty"`
	// WroteSource reports that the push that proposed the approval also wrote
	// the source's wording.
	WroteSource bool `json:"wrote_source,omitempty"`
	// New reports that no open proposal stood for the unit and revision, so
	// the proposal needs a review task.
	New bool `json:"new,omitempty"`
}

// SourceApprovals lists the proposed approvals an event names: every entry of
// its proposals data (a JSON list), or the one approval its flat fields
// describe. A push that proposes or lapses many approvals announces them in
// batches under proposals; a reviewer's decision names one in the flat fields.
func SourceApprovals(ev Event) []SourceApprovalRef {
	if raw := ev.Data["proposals"]; raw != "" {
		var refs []SourceApprovalRef
		if err := json.Unmarshal([]byte(raw), &refs); err == nil {
			return refs
		}
	}
	id := ev.Data["proposal_id"]
	if id == "" {
		return nil
	}
	return []SourceApprovalRef{{
		ProposalID:  id,
		BlockID:     ev.Data["block_id"],
		Item:        ev.Data["item"],
		Unit:        ev.Data["unit"],
		Revision:    ev.Data["revision"],
		Current:     ev.Data["current"],
		Proposer:    ev.Data["proposer"],
		WroteSource: ev.Data["wrote_source"] == "true",
		New:         ev.Data["new"] == "true",
	}}
}

// SourceApprovalEvents is what one write that proposed or lapsed many
// approvals announces: a copy of base per SourceApprovalBatch approvals,
// rather than one per approval. Each names its approvals in proposals (a JSON
// list) and how many in proposal_count. An event for a single approval also
// carries the flat fields and the proposal as its resource, as the events of a
// reviewer's decision do.
func SourceApprovalEvents(base Event, refs []SourceApprovalRef) []Event {
	evs := make([]Event, 0, (len(refs)+SourceApprovalBatch-1)/SourceApprovalBatch)
	for start := 0; start < len(refs); start += SourceApprovalBatch {
		chunk := refs[start:min(start+SourceApprovalBatch, len(refs))]
		encoded, _ := json.Marshal(chunk) // a list of string and bool fields always encodes
		data := make(map[string]string, len(base.Data)+11)
		maps.Copy(data, base.Data)
		data["proposals"] = string(encoded)
		data["proposal_count"] = strconv.Itoa(len(chunk))
		ev := base
		ev.ResourceType = "source_proposal"
		ev.ResourceID = ""
		if len(chunk) == 1 {
			flattenSourceApproval(ev.Type, data, chunk[0])
			ev.ResourceID = chunk[0].ProposalID
		}
		ev.Data = data
		evs = append(evs, ev)
	}
	return evs
}

// flattenSourceApproval writes ref into the flat fields a one-approval event
// carries.
func flattenSourceApproval(typ EventType, data map[string]string, ref SourceApprovalRef) {
	data["proposal_id"] = ref.ProposalID
	data["block_id"] = ref.BlockID
	data["item"] = ref.Item
	data["unit"] = ref.Unit
	data["revision"] = ref.Revision
	if ref.Current != "" {
		data["current"] = ref.Current
	}
	if ref.Proposer != "" {
		data["proposer"] = ref.Proposer
	}
	if typ == EventSourceApprovalProposed {
		data["wrote_source"] = strconv.FormatBool(ref.WroteSource)
		data["new"] = strconv.FormatBool(ref.New)
	}
}
