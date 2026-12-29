package event

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// ContextActorKind is the class of actor behind a context change. It uses
// the vocabulary of optypes.ActorKind.
type ContextActorKind string

// The actor kinds a context change names.
const (
	ContextActorPerson ContextActorKind = "person"
	ContextActorAgent  ContextActorKind = "agent"
	ContextActorTool   ContextActorKind = "tool"
)

// worksForAMember reports whether an actor of this kind acts under the login of
// a member, who is then the event's Actor.
func (k ContextActorKind) worksForAMember() bool {
	return k == ContextActorAgent || k == ContextActorTool
}

// ContextItemKind names what a context change is about.
type ContextItemKind string

// The item kinds a context change names.
const (
	// ContextItemTerm is a concept or term in the terms store.
	ContextItemTerm ContextItemKind = "term"
	// ContextItemTermRule is a term rule in the context ledger.
	ContextItemTermRule ContextItemKind = "term_rule"
	// ContextItemVoiceRule is a rule promoted into, or declined for, a voice
	// profile.
	ContextItemVoiceRule ContextItemKind = "voice_rule"
	// ContextItemVoiceProfile is a whole voice profile.
	ContextItemVoiceProfile ContextItemKind = "voice_profile"
	// ContextItemDecision is a ledger operation with no subject of its own,
	// such as a reset.
	ContextItemDecision ContextItemKind = "decision"
	// ContextItemNote is a note in the context ledger.
	ContextItemNote ContextItemKind = "note"
	// ContextItemMemory is a source and target pair for the content memory.
	ContextItemMemory ContextItemKind = "memory"
	// ContextItemBinding is the binding of a project's context to a project
	// key, made by the first push that names one.
	ContextItemBinding ContextItemKind = "binding"
)

// ContextOperation is what a context change did to its items.
type ContextOperation string

// The operations a context change names.
const (
	ContextOpAdd    ContextOperation = "add"
	ContextOpEdit   ContextOperation = "edit"
	ContextOpRetire ContextOperation = "retire"
	ContextOpKeep   ContextOperation = "keep"
	ContextOpDrop   ContextOperation = "drop"
	// ContextOpPropose is an operation that waits for a decision: a change
	// to a governed rule held for review, or one its author may not make.
	// Whatever it would do, nothing is in force until a person approves it.
	ContextOpPropose ContextOperation = "propose"
	// ContextOpAttest is a person attesting that they reviewed an item,
	// which changes nothing in force.
	ContextOpAttest ContextOperation = "attest"
)

// ContextCounts counts the items of a context change by item kind and
// operation.
type ContextCounts map[ContextItemKind]map[ContextOperation]int

// Add counts n items of kind under op.
func (c ContextCounts) Add(kind ContextItemKind, op ContextOperation, n int) {
	if n <= 0 {
		return
	}
	if c[kind] == nil {
		c[kind] = map[ContextOperation]int{}
	}
	c[kind][op] += n
}

// Total is the number of items counted.
func (c ContextCounts) Total() int {
	total := 0
	for _, ops := range c {
		for _, n := range ops {
			total += n
		}
	}
	return total
}

// only returns the one item kind and the one operation every count shares,
// or empty strings when the counts hold more than one of either.
func (c ContextCounts) only() (ContextItemKind, ContextOperation) {
	if len(c) != 1 {
		return "", ""
	}
	for kind, ops := range c {
		if len(ops) != 1 {
			return kind, ""
		}
		for op := range ops {
			return kind, op
		}
	}
	return "", ""
}

// MaxContextSamples bounds the items a context change names.
const MaxContextSamples = 3

// maxSampleText bounds the length of a note's text in a sample, in runes.
const maxSampleText = 140

// ContextSample is one item a context change touched, as data: a term rule's
// term to avoid and the replacement to write, either of which may be all it
// states, or the start of a note.
type ContextSample struct {
	Kind        ContextItemKind  `json:"kind"`
	Operation   ContextOperation `json:"operation,omitempty"`
	Term        string           `json:"term,omitempty"`
	Replacement string           `json:"replacement,omitempty"`
	Text        string           `json:"text,omitempty"`
}

// AddSample appends s while fewer than MaxContextSamples are held. A note's
// text is cut to a bounded length.
func (c *ContextChange) AddSample(s ContextSample) {
	if len(c.Samples) >= MaxContextSamples {
		return
	}
	if s.Term == "" && s.Replacement == "" && s.Text == "" {
		return
	}
	if r := []rune(s.Text); len(r) > maxSampleText {
		s.Text = string(r[:maxSampleText]) + "…"
	}
	c.Samples = append(c.Samples, s)
}

// ContextChange is the typed payload of a context change event: who made the
// change, in which project, what it touched and how many items. Data and
// ParseContextChange convert it to and from an event's Data map, whose keys
// are snake_case.
type ContextChange struct {
	// WorkspaceSlug files the activity row under the workspace the feed
	// lists by.
	WorkspaceSlug string
	// ActorKind is person, agent or tool.
	ActorKind ContextActorKind
	// ActorName is the name the actor is shown by: an agent's or a tool's own
	// name, empty when it has none, and a person's name (BySignedIn). The
	// member an agent or a tool worked for is the event's Actor.
	ActorName string
	// Session is the agent session behind the change, when there is one.
	Session string
	// Source names the write path: "push", "decide" or "voice".
	Source string
	// ProposedBy are the user ids of the members who proposed what the actor
	// approved, the actor left out. It holds ids alone, never names: a
	// reader resolves them.
	ProposedBy []string
	// ReviewBasis is the ground of an approval that no peer is shown to give:
	// the actor approved their own work, alone in the workspace ("solo_owner")
	// or under a policy that lets them ("self_warned"), or an item that no
	// record names an author for ("unknown_author"). It is empty for any other
	// change.
	ReviewBasis string
	// ItemKind and Operation describe the change when every item shares
	// them. Data fills them from Counts when they are empty.
	ItemKind  ContextItemKind
	Operation ContextOperation
	// ItemID names the item when the change concerns one: the operation a
	// decision answered, a voice profile id, a rule's term.
	ItemID string
	// Profile is the id of the voice profile whose rule changed.
	Profile string
	// Note is the reason that the person who made the change wrote.
	Note string
	// Counts holds the number of items by kind and operation.
	Counts ContextCounts
	// Samples names the first few items the change touched, at most
	// MaxContextSamples, so a reader can see what changed without opening
	// the ledger. Counts holds the full number.
	Samples []ContextSample
	// Extra carries further event-specific detail, written beside the typed
	// fields.
	Extra map[string]string
}

// Merge adds what another change by the same actor did. The change then names no
// single item.
func (c *ContextChange) Merge(o ContextChange) {
	c.ItemKind, c.Operation, c.ItemID = "", "", ""
	if c.Counts == nil {
		c.Counts = ContextCounts{}
	}
	for kind, ops := range o.Counts {
		for op, n := range ops {
			c.Counts.Add(kind, op, n)
		}
	}
	for _, s := range o.Samples {
		c.AddSample(s)
	}
}

// BySignedIn gives the change of a person the name of the signed-in member. The
// change of an agent or a tool keeps the name it has, also an empty one.
func (c *ContextChange) BySignedIn(member string) {
	if c.ActorName == "" && !c.ActorKind.worksForAMember() {
		c.ActorName = member
	}
}

// Data renders the change as an event's Data map. The map of an agent's or a
// tool's change always has an actor_name, so that a publisher that fills in a
// missing one leaves the member's name out.
func (c ContextChange) Data() map[string]string {
	data := map[string]string{}
	maps.Copy(data, c.Extra)
	put := func(k, v string) {
		if v != "" {
			data[k] = v
		}
	}
	kind, op := c.ItemKind, c.Operation
	if kind == "" && op == "" {
		kind, op = c.Counts.only()
	}
	put("workspace_slug", c.WorkspaceSlug)
	put("actor_kind", string(c.ActorKind))
	put("actor_name", c.ActorName)
	if c.ActorKind.worksForAMember() {
		data["actor_name"] = c.ActorName
	}
	put("session", c.Session)
	put("source", c.Source)
	put("item_kind", string(kind))
	put("item_id", c.ItemID)
	put("profile_id", c.Profile)
	put("note", c.Note)
	put("operation", string(op))
	if total := c.Counts.Total(); total > 0 {
		data["count"] = strconv.Itoa(total)
		if raw, err := json.Marshal(c.Counts); err == nil {
			data["counts"] = string(raw)
		}
	}
	if len(c.Samples) > 0 {
		if raw, err := json.Marshal(c.Samples); err == nil {
			data["samples"] = string(raw)
		}
	}
	if len(c.ProposedBy) > 0 {
		if raw, err := json.Marshal(c.ProposedBy); err == nil {
			data["proposed_by"] = string(raw)
		}
	}
	if c.ReviewBasis != "" {
		data["review_basis"] = c.ReviewBasis
	}
	return data
}

// ParseContextChange reads a context change back from an event's Data map.
// A counts value that does not parse is read as no counts.
func ParseContextChange(data map[string]string) ContextChange {
	c := ContextChange{
		WorkspaceSlug: data["workspace_slug"],
		ActorKind:     ContextActorKind(data["actor_kind"]),
		ActorName:     data["actor_name"],
		Session:       data["session"],
		Source:        data["source"],
		ItemKind:      ContextItemKind(data["item_kind"]),
		ItemID:        data["item_id"],
		Operation:     ContextOperation(data["operation"]),
		ReviewBasis:   data["review_basis"],
		Profile:       data["profile_id"],
		Note:          data["note"],
		Counts:        ContextCounts{},
	}
	if raw := data["counts"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &c.Counts); err != nil {
			c.Counts = ContextCounts{}
		}
	}
	if raw := data["samples"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &c.Samples); err != nil || len(c.Samples) > MaxContextSamples {
			c.Samples = nil
		}
	}
	if raw := data["proposed_by"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &c.ProposedBy); err != nil {
			c.ProposedBy = nil
		}
	}
	return c
}

// Describe renders the counts as a short line, such as "kept 1 term rule ·
// dropped 2 notes", ordered by operation and then by item kind.
func (c ContextCounts) Describe() string {
	type entry struct {
		op   ContextOperation
		kind ContextItemKind
		n    int
	}
	var entries []entry
	for kind, ops := range c {
		for op, n := range ops {
			entries = append(entries, entry{op, kind, n})
		}
	}
	order := []ContextOperation{ContextOpAdd, ContextOpEdit, ContextOpKeep, ContextOpDrop, ContextOpRetire, ContextOpPropose, ContextOpAttest}
	slices.SortFunc(entries, func(a, b entry) int {
		if d := slices.Index(order, a.op) - slices.Index(order, b.op); d != 0 {
			return d
		}
		return strings.Compare(string(a.kind), string(b.kind))
	})
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, contextVerb(e.op)+" "+strconv.Itoa(e.n)+" "+contextNoun(e.kind, e.n))
	}
	return strings.Join(parts, " · ")
}

// contextVerb is the past tense of an operation.
func contextVerb(op ContextOperation) string {
	switch op {
	case ContextOpAdd:
		return "added"
	case ContextOpEdit:
		return "edited"
	case ContextOpKeep:
		return "kept"
	case ContextOpDrop:
		return "dropped"
	case ContextOpRetire:
		return "retired"
	case ContextOpPropose:
		return "proposed"
	case ContextOpAttest:
		return "reviewed"
	}
	return string(op)
}

// contextNoun names n items of kind.
func contextNoun(kind ContextItemKind, n int) string {
	noun := strings.ReplaceAll(string(kind), "_", " ")
	if kind == ContextItemMemory {
		noun = "memory pair"
	}
	if n != 1 {
		noun += "s"
	}
	return noun
}
