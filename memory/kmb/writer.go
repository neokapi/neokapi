package kmb

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
)

// FromModel builds a kmb File from a set of content-memory entries and the import
// sessions their origins reference. Pass the output of content memory.Entries() and
// content memory.ListImportSessions().
func FromModel(entries []memory.Entry, sessions []memory.ImportSession) *File {
	f := &File{SchemaVersion: SchemaVersion, Kind: Kind}
	f.Entries = make([]Entry, 0, len(entries))
	for i := range entries {
		f.Entries = append(f.Entries, entryFromModel(&entries[i]))
	}
	f.ImportSessions = make([]ImportSession, 0, len(sessions))
	for i := range sessions {
		f.ImportSessions = append(f.ImportSessions, sessionFromModel(&sessions[i]))
	}
	return f
}

// Marshal encodes a File to deterministic UTF-8 JSON: entries and sessions
// sorted by id, nested slices sorted, HTML escaping off, 2-space indent,
// trailing newline. Deterministic output is what makes kmb hashable and
// diffable, like core/kbf.
func Marshal(f *File) ([]byte, error) {
	if f == nil {
		return nil, errors.New("kmb: marshal nil file")
	}
	if f.SchemaVersion == "" {
		f.SchemaVersion = SchemaVersion
	}
	if f.Kind == "" {
		f.Kind = Kind
	}
	canonicalize(f)

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(f); err != nil {
		return nil, fmt.Errorf("kmb: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// canonicalize sorts every order-insensitive slice so Marshal is byte-stable.
func canonicalize(f *File) {
	sort.Slice(f.Entries, func(i, j int) bool { return f.Entries[i].ID < f.Entries[j].ID })
	sort.Slice(f.ImportSessions, func(i, j int) bool { return f.ImportSessions[i].ID < f.ImportSessions[j].ID })
	for i := range f.Entries {
		e := &f.Entries[i]
		sort.Slice(e.Entities, func(a, b int) bool { return e.Entities[a].PlaceholderID < e.Entities[b].PlaceholderID })
		slices.SortStableFunc(e.Origins, compareOrigins)
		slices.SortStableFunc(e.Decisions, compareDecisions)
	}
}

// compareDecisions orders a history by time, then by the rest of its key.
func compareDecisions(a, b Decision) int {
	return cmp.Or(
		strings.Compare(a.DecidedAt, b.DecidedAt),
		strings.Compare(a.Locale, b.Locale),
		strings.Compare(a.Unit, b.Unit),
		strings.Compare(a.Action, b.Action),
		strings.Compare(a.DecidedBy, b.DecidedBy),
	)
}

// compareOrigins orders origins by session, source, key, reference, time added,
// who added them and what they stand for, field by field.
func compareOrigins(a, b Origin) int {
	return cmp.Or(
		strings.Compare(a.SessionID, b.SessionID),
		strings.Compare(a.Source, b.Source),
		strings.Compare(a.Key, b.Key),
		strings.Compare(a.Reference, b.Reference),
		strings.Compare(a.AddedAt, b.AddedAt),
		strings.Compare(a.AddedBy, b.AddedBy),
		strings.Compare(a.Locale, b.Locale),
		strings.Compare(a.ProjectID, b.ProjectID),
		strings.Compare(a.Point, b.Point),
		strings.Compare(a.Unit, b.Unit),
	)
}

func entryFromModel(e *memory.Entry) Entry {
	out := Entry{
		ID:          e.ID,
		ProjectID:   e.ProjectID,
		HintSrcLang: string(e.HintSrcLang),
		Point:       e.Point,
		Unit:        e.Unit,
		Properties:  e.Properties,
		Note:        e.Note,
		Created:     formatTime(e.CreatedAt),
		Updated:     formatTime(e.UpdatedAt),
	}
	if len(e.Variants) > 0 {
		out.Variants = make(map[string][]model.Run, len(e.Variants))
		for loc, runs := range e.Variants {
			out.Variants[string(loc)] = runs
		}
	}
	for i := range e.Entities {
		out.Entities = append(out.Entities, entityFromModel(&e.Entities[i]))
	}
	for i := range e.Origins {
		out.Origins = append(out.Origins, originFromModel(&e.Origins[i]))
	}
	for _, d := range e.Decisions {
		out.Decisions = append(out.Decisions, Decision{
			Locale:    string(d.Locale),
			Action:    d.Action,
			DecidedBy: d.DecidedBy,
			DecidedAt: formatTime(d.DecidedAt),
			Note:      d.Note,
			Reasons:   d.Reasons,
			Unit:      d.Unit,
			ItemPath:  d.ItemPath,
			ProjectID: d.ProjectID,
			PairHash:  d.PairHash,

			Imported:   d.Imported,
			RecordedBy: d.RecordedBy,
		})
	}
	return out
}

func entityFromModel(m *memory.EntityMapping) EntityMapping {
	em := EntityMapping{PlaceholderID: m.PlaceholderID, Type: string(m.Type), ConceptID: m.ConceptID}
	if len(m.Values) > 0 {
		em.Values = make(map[string]EntityValue, len(m.Values))
		for loc, v := range m.Values {
			em.Values[string(loc)] = EntityValue{Text: v.Text, Start: v.Start, End: v.End}
		}
	}
	return em
}

func originFromModel(o *memory.Origin) Origin {
	return Origin{
		Source:     o.Source,
		Key:        o.Key,
		Reference:  o.Reference,
		AddedAt:    formatTime(o.AddedAt),
		AddedBy:    o.AddedBy,
		SessionID:  o.SessionID,
		ContextFP:  o.ContextFingerprint,
		TargetKind: o.TargetKind,
		ItemPath:   o.ItemPath,
		Locale:     string(o.Locale),
		ProjectID:  o.ProjectID,
		Point:      o.Point,
		Unit:       o.Unit,
	}
}

func sessionFromModel(s *memory.ImportSession) ImportSession {
	return ImportSession{
		ID:               s.ID,
		FileKey:          s.FileKey,
		FileHash:         s.FileHash,
		FileSizeBytes:    s.FileSizeBytes,
		ImportedAt:       formatTime(s.ImportedAt),
		ImportedBy:       s.ImportedBy,
		ToolName:         s.ToolName,
		ToolVersion:      s.ToolVersion,
		SegType:          s.SegType,
		AdminLang:        s.AdminLang,
		SrcLang:          s.SrcLang,
		DataType:         s.DataType,
		OriginalFormat:   s.OriginalFormat,
		OriginalEncoding: s.OriginalEncoding,
		EntryCount:       s.EntryCount,
		Properties:       s.Properties,
	}
}

// formatTime renders a time as RFC 3339 (nanosecond precision, UTC), or "" for
// the zero time so it is omitted from the wire form.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
