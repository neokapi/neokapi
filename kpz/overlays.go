package kpz

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/neokapi/neokapi/core/schemaversion"
)

// OverlaySetVersion is the overlays.json schema version (MAJOR.MINOR, same
// forward-compatibility contract as the rest of the Kapi format family).
const OverlaySetVersion = "1.0"

// OverlaySetKind is the magic string on the overlay-set envelope.
const OverlaySetKind = "kapi-overlay-set"

// overlaySet is the on-disk envelope for the overlays.json member.
type overlaySet struct {
	SchemaVersion string       `json:"schemaVersion"`
	Kind          string       `json:"kind"`
	Overlays      []OverlayDoc `json:"overlays"`
}

// marshalOverlaySet orders overlays by source, kind and block hash and
// normalizes payload spacing and key order for a reproducible archive.
func marshalOverlaySet(overlays []OverlayDoc) ([]byte, error) {
	sorted := make([]OverlayDoc, len(overlays))
	for i, o := range overlays {
		payload, err := canonicalJSON(o.Payload)
		if err != nil {
			return nil, fmt.Errorf("overlay %q/%q: %w", o.Kind, o.BlockHash, err)
		}
		sorted[i] = OverlayDoc{Source: o.Source, Kind: o.Kind, BlockHash: o.BlockHash, Payload: payload}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Source != sorted[j].Source {
			return sorted[i].Source < sorted[j].Source
		}
		if sorted[i].Kind != sorted[j].Kind {
			return sorted[i].Kind < sorted[j].Kind
		}
		return sorted[i].BlockHash < sorted[j].BlockHash
	})

	set := overlaySet{SchemaVersion: OverlaySetVersion, Kind: OverlaySetKind, Overlays: sorted}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(&set); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// unmarshalOverlaySet parses an overlays.json member, validating the
// envelope with the reject-unknown-major / accept-unknown-minor contract.
func unmarshalOverlaySet(data []byte) ([]OverlayDoc, error) {
	var set overlaySet
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("decode overlay set: %w", err)
	}
	if set.Kind != OverlaySetKind {
		return nil, fmt.Errorf("unexpected kind %q (expected %q)", set.Kind, OverlaySetKind)
	}
	if _, err := schemaversion.Check("overlay set", set.SchemaVersion, OverlaySetVersion); err != nil {
		return nil, err
	}
	return set.Overlays, nil
}

// canonicalJSON sorts object keys and removes insignificant whitespace. It
// preserves number literals because overlay payloads can hold exact decimals
// and integers beyond the precision of float64.
func canonicalJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage("null"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("canonicalize payload: %w", err)
	}
	if len(bytes.Trim(raw[dec.InputOffset():], " \t\r\n")) != 0 {
		return nil, errors.New("canonicalize payload: unexpected data after JSON value")
	}
	return json.Marshal(v)
}
