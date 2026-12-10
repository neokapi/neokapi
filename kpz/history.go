package kpz

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// HistoryEvent records a workspace action in the optional history.jsonl member.
type HistoryEvent struct {
	// Timestamp is an RFC3339 time the caller supplies (the kpz package
	// takes no clock, keeping it deterministic for tests).
	Timestamp string `json:"ts,omitempty"`
	// Event is the verb: "open", "step", "finish", "no-op", …
	Event string `json:"event"`
	// Step is the tool/node the event concerns, when applicable.
	Step string `json:"step,omitempty"`
	// Note is free-form detail.
	Note string `json:"note,omitempty"`
	// Prev is the Hash of the previous event, linking the log into a
	// tamper-evident chain ("" for the genesis line).
	Prev string `json:"prev,omitempty"`
	// Hash is the SHA-256 digest of Prev, Timestamp, Event, Step and Note.
	Hash string `json:"hash,omitempty"`
}

// historyDigest computes an event's chain hash over its content + the prior
// hash. Excludes the Hash field itself. The field order is fixed so the
// digest is deterministic across builds.
func historyDigest(prev, ts, event, step, note string) string {
	h := sha256.New()
	for _, f := range []string{prev, ts, event, step, note} {
		// Length-prefix each field so no field-boundary ambiguity exists
		// (e.g. step="a",note="b" must not collide with step="",note="ab").
		fmt.Fprintf(h, "%d:%s", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// AppendHistory returns a new log with ev linked to the last event in existing.
// It preserves the existing bytes, including whitespace between records.
func AppendHistory(existing []byte, ev HistoryEvent) []byte {
	// A filename in Step or Note can contain invalid UTF-8. Hash the text
	// that VerifyHistory will see after the JSON round trip.
	ev.Timestamp = toValidUTF8(ev.Timestamp)
	ev.Event = toValidUTF8(ev.Event)
	ev.Step = toValidUTF8(ev.Step)
	ev.Note = toValidUTF8(ev.Note)

	ev.Prev = lastHistoryHash(existing)
	ev.Hash = historyDigest(ev.Prev, ev.Timestamp, ev.Event, ev.Step, ev.Note)
	line, _ := json.Marshal(ev)
	out := make([]byte, 0, len(existing)+len(line)+2)
	out = append(out, existing...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, line...)
	out = append(out, '\n')
	return out
}

// toValidUTF8 replaces runs of invalid UTF-8 before hashing and encoding.
func toValidUTF8(s string) string { return strings.ToValidUTF8(s, "�") }

// lastHistoryHash returns the Hash of the final event in a log, or "" when
// the log is empty/unparseable (a new chain starts).
func lastHistoryHash(existing []byte) string {
	trimmed := bytes.TrimSpace(existing)
	if len(trimmed) == 0 {
		return ""
	}
	if i := bytes.LastIndexByte(trimmed, '\n'); i >= 0 {
		trimmed = trimmed[i+1:]
	}
	var ev HistoryEvent
	if err := json.Unmarshal(trimmed, &ev); err != nil {
		return ""
	}
	return ev.Hash
}

// VerifyHistory walks a hash-chained history log and reports the first line
// whose chain is broken — a recomputed hash mismatch (the line was edited)
// or a Prev that doesn't link to the previous line's Hash (a line was
// inserted, removed, or reordered). Returns nil for an empty or fully
// intact log.
func VerifyHistory(data []byte) error {
	prev := ""
	for i, raw := range bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n")) {
		if len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		var ev HistoryEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("history line %d: not valid JSON: %w", i+1, err)
		}
		if ev.Prev != prev {
			return fmt.Errorf("history line %d: broken chain (prev %q, expected %q)", i+1, ev.Prev, prev)
		}
		want := historyDigest(ev.Prev, ev.Timestamp, ev.Event, ev.Step, ev.Note)
		if ev.Hash != want {
			return fmt.Errorf("history line %d: tampered (hash %q, recomputed %q)", i+1, ev.Hash, want)
		}
		prev = ev.Hash
	}
	return nil
}
