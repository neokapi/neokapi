package kmb

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/schemaversion"
	"github.com/neokapi/neokapi/memory"
)

// Unmarshal decodes a kmb payload into a File, rejecting an unknown kind or
// major schema version (unknown minors of a known major are accepted).
func Unmarshal(data []byte) (*File, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("kmb: decode: %w", err)
	}
	if err := checkEnvelope(&f); err != nil {
		return nil, err
	}
	return &f, nil
}

// Decode streams a kmb payload from r.
func Decode(r io.Reader) (*File, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("kmb: read: %w", err)
	}
	return Unmarshal(data)
}

func checkEnvelope(f *File) error {
	if f.Kind == "" {
		return fmt.Errorf("kmb: missing kind (expected %q)", Kind)
	}
	if f.Kind != Kind {
		return fmt.Errorf("kmb: unexpected kind %q (expected %q)", f.Kind, Kind)
	}
	_, err := schemaversion.Check("kmb", f.SchemaVersion, SchemaVersion)
	return err
}

// ModelEntries converts the file's wire entries back to memory.Entry values.
func (f *File) ModelEntries() []memory.Entry {
	out := make([]memory.Entry, 0, len(f.Entries))
	for i := range f.Entries {
		out = append(out, entryToModel(&f.Entries[i]))
	}
	return out
}

// ModelImportSessions converts the file's wire import sessions back to model.
func (f *File) ModelImportSessions() []memory.ImportSession {
	out := make([]memory.ImportSession, 0, len(f.ImportSessions))
	for i := range f.ImportSessions {
		out = append(out, sessionToModel(&f.ImportSessions[i]))
	}
	return out
}

func entryToModel(e *Entry) memory.Entry {
	out := memory.Entry{
		ID:          e.ID,
		ProjectID:   e.ProjectID,
		HintSrcLang: model.LocaleID(e.HintSrcLang),
		Point:       e.Point,
		Unit:        e.Unit,
		Properties:  e.Properties,
		Note:        e.Note,
		CreatedAt:   parseTime(e.Created),
		UpdatedAt:   parseTime(e.Updated),
	}
	if len(e.Variants) > 0 {
		out.Variants = make(map[model.LocaleID][]model.Run, len(e.Variants))
		for loc, runs := range e.Variants {
			out.Variants[model.LocaleID(loc)] = runs
		}
	}
	for i := range e.Entities {
		out.Entities = append(out.Entities, entityToModel(&e.Entities[i]))
	}
	for i := range e.Origins {
		out.Origins = append(out.Origins, originToModel(&e.Origins[i]))
	}
	for _, d := range e.Decisions {
		out.Decisions = append(out.Decisions, memory.Decision{
			Locale:    model.LocaleID(d.Locale),
			Action:    d.Action,
			DecidedBy: d.DecidedBy,
			DecidedAt: parseTime(d.DecidedAt),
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

func entityToModel(em *EntityMapping) memory.EntityMapping {
	out := memory.EntityMapping{
		PlaceholderID: em.PlaceholderID,
		Type:          model.EntityType(em.Type),
		ConceptID:     em.ConceptID,
	}
	if len(em.Values) > 0 {
		out.Values = make(map[model.LocaleID]memory.EntityValue, len(em.Values))
		for loc, v := range em.Values {
			out.Values[model.LocaleID(loc)] = memory.EntityValue{Text: v.Text, Start: v.Start, End: v.End}
		}
	}
	return out
}

func originToModel(o *Origin) memory.Origin {
	return memory.Origin{
		Source:             o.Source,
		Key:                o.Key,
		Reference:          o.Reference,
		AddedAt:            parseTime(o.AddedAt),
		AddedBy:            o.AddedBy,
		SessionID:          o.SessionID,
		ContextFingerprint: o.ContextFP,
		TargetKind:         o.TargetKind,
		ItemPath:           o.ItemPath,
		Locale:             model.LocaleID(o.Locale),
		ProjectID:          o.ProjectID,
		Point:              o.Point,
		Unit:               o.Unit,
	}
}

func sessionToModel(s *ImportSession) memory.ImportSession {
	return memory.ImportSession{
		ID:               s.ID,
		FileKey:          s.FileKey,
		FileHash:         s.FileHash,
		FileSizeBytes:    s.FileSizeBytes,
		ImportedAt:       parseTime(s.ImportedAt),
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

// parseTime parses an RFC 3339 timestamp, returning the zero time for "" or an
// unparseable value (the wire form is always UTC RFC 3339 from formatTime).
func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
