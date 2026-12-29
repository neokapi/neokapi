package client

import (
	"encoding/json"
	"strconv"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// Wire-segment property keys carrying Target metadata across the JSON sync
// protocol so the round-trip of status/origin/score stays lossless.
const (
	propTargetStatus = "__status"
	propTargetScore  = "__score"
	propOriginKind   = "__origin_kind"
	propOriginEngine = "__origin_engine"
	propOriginTool   = "__origin_tool"
	propOriginRef    = "__origin_reference"
	propOriginTime   = "__origin_timestamp"
	propOriginConf   = "__origin_confidence"
	propOriginProf   = "__origin_profile"
	propOriginProfV  = "__origin_profile_version"
	propOriginCtxFP  = "__origin_context_fingerprint"
	propOriginPrompt = "__origin_prompt_contract"
	propOriginVoiceL = "__origin_voice_locale"
	// The basis a derived edition records (model.Edition.Derived): the key of
	// the edition it was made from, in text form, and that edition's revision.
	// Both are written when the edition records one, the key even when it is
	// "" (the edition a document is written in), so the presence of
	// propDerivedRev is what says a basis was recorded.
	propDerivedFrom = "__derived_from"
	propDerivedRev  = "__derived_rev"
)

// StoredBlockToSyncBlock converts a StoredBlock to the JSON wire type.
func StoredBlockToSyncBlock(sb *venue.StoredBlock) SyncBlock {
	b := sb.Block
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	sync := SyncBlock{
		ID:                 b.ID,
		ItemName:           sb.ItemName,
		Name:               b.Name,
		Unit:               b.Key,
		Type:               b.Type,
		MimeType:           b.MimeType,
		Translatable:       b.Translatable,
		SourceLocale:       string(b.SourceLocale),
		SourceStatus:       string(src.Status),
		SourceText:         b.SourceText(),
		PreserveWhitespace: b.PreserveWhitespace,
		IsReferent:         b.IsReferent,
		Properties:         b.Properties,
		ContentHash:        sb.ContentHash,
	}

	// Source content: the flat run sequence rides as a single wire segment.
	if len(src.Runs) > 0 {
		sync.Source = []SyncSegment{runsToWireSegment(src.Runs)}
	}

	// Targets per variant. The variant key serializes to its text form
	// ("fr-FR" or "fr-FR;tone=…"); the run sequence rides as a single wire
	// segment whose properties carry any target status/origin/score.
	for key, target := range b.EachTargetEdition {
		keyText, err := key.MarshalText()
		if err != nil {
			continue
		}
		if sync.Targets == nil {
			sync.Targets = map[string][]SyncSegment{}
		}
		sync.Targets[string(keyText)] = []SyncSegment{targetToWireSegment(target)}
	}

	// Annotations.
	if am := b.AnnoMap(); len(am) > 0 {
		data, _ := json.Marshal(am)
		sync.Annotations = data
	}

	// Overlays: the positional, run-anchored stand-off layers. Carried via the
	// canonical overlay JSON codec so a term/entity/segmentation marked in kapi
	// survives the pull, the overlays on the translation filed under no
	// language (carried under the empty target key above) included. Only
	// emitted when present (nil/empty encode to "[]", which we drop to keep the
	// wire lean).
	if len(b.Overlays) > 0 || len(b.UnlabelledOverlays()) > 0 {
		if data, err := venue.MarshalBlockOverlays(b); err == nil {
			sync.Overlays = data
		}
	}

	// Skeleton (polymorphic parts ride a discriminated codec so they survive).
	if b.Skeleton != nil {
		if data, err := venue.MarshalSkeleton(b.Skeleton); err == nil {
			sync.Skeleton = data
		}
	}

	// Display hint.
	if b.DisplayHint != nil {
		data, _ := json.Marshal(b.DisplayHint)
		sync.DisplayHint = data
	}

	// Content ref.
	if b.ContentRef != nil {
		data, _ := json.Marshal(b.ContentRef)
		sync.ContentRef = data
	}

	return sync
}

// BlockToSyncBlock converts a model.Block and item name to the JSON wire type.
func BlockToSyncBlock(b *model.Block, itemName string) SyncBlock {
	sb := &venue.StoredBlock{
		Block:    b,
		ItemName: itemName,
	}
	identity := model.ComputeIdentity(b)
	sb.ContentHash = identity.ContentHash
	return StoredBlockToSyncBlock(sb)
}

// AssetToSyncMedia converts a venue.Asset to the JSON wire type.
func AssetToSyncMedia(a *venue.Asset) SyncMedia {
	return SyncMedia{
		ID:         a.ID,
		ItemName:   a.ItemName,
		MimeType:   a.MimeType,
		Filename:   a.Filename,
		AltText:    a.AltText,
		SizeBytes:  a.SizeBytes,
		BlobKey:    a.BlobKey,
		SourceID:   a.SourceID,
		Properties: a.Properties,
	}
}

// runsToWireSegment wraps a flat run sequence in a single wire segment.
func runsToWireSegment(runs []model.Run) SyncSegment {
	return SyncSegment{Runs: modelRunsToSync(runs)}
}

// targetToWireSegment encodes a committed target as a single wire segment,
// stashing status/origin/score and the derivation in segment properties so the protocol shape is
// unchanged while the round-trip remains lossless.
func targetToWireSegment(t model.Edition) SyncSegment {
	props := map[string]string{}
	if t.Status != "" {
		props[propTargetStatus] = string(t.Status)
	}
	if t.Score != 0 {
		props[propTargetScore] = strconv.FormatFloat(t.Score, 'g', -1, 64)
	}
	if t.Origin.Kind != "" {
		props[propOriginKind] = t.Origin.Kind
	}
	if t.Origin.Engine != "" {
		props[propOriginEngine] = t.Origin.Engine
	}
	if t.Origin.Tool != "" {
		props[propOriginTool] = t.Origin.Tool
	}
	if t.Origin.Reference != "" {
		props[propOriginRef] = t.Origin.Reference
	}
	if t.Origin.Timestamp != "" {
		props[propOriginTime] = t.Origin.Timestamp
	}
	if t.Origin.Confidence != 0 {
		props[propOriginConf] = strconv.FormatFloat(t.Origin.Confidence, 'g', -1, 64)
	}
	if t.Origin.Profile != "" {
		props[propOriginProf] = t.Origin.Profile
	}
	if t.Origin.ProfileVersion != "" {
		props[propOriginProfV] = t.Origin.ProfileVersion
	}
	if t.Origin.ContextFingerprint != "" {
		props[propOriginCtxFP] = t.Origin.ContextFingerprint
	}
	if t.Origin.PromptContract != 0 {
		props[propOriginPrompt] = strconv.Itoa(t.Origin.PromptContract)
	}
	if t.Origin.VoiceLocale != "" {
		props[propOriginVoiceL] = string(t.Origin.VoiceLocale)
	}
	if t.Derived != nil {
		if from, err := t.Derived.From.MarshalText(); err == nil {
			props[propDerivedFrom] = string(from)
			props[propDerivedRev] = t.Derived.Rev
		}
	}
	if len(props) == 0 {
		props = nil
	}
	return SyncSegment{Runs: modelRunsToSync(t.Runs), Properties: props}
}

// SyncBlockToBlock converts a SyncBlock wire type back to a model.Block.
func SyncBlockToBlock(sb SyncBlock) *model.Block {
	b := &model.Block{
		ID:                 sb.ID,
		Name:               sb.Name,
		Key:                sb.Unit,
		Type:               sb.Type,
		MimeType:           sb.MimeType,
		Translatable:       sb.Translatable,
		PreserveWhitespace: sb.PreserveWhitespace,
		IsReferent:         sb.IsReferent,
		SourceLocale:       model.LocaleID(sb.SourceLocale),
		Properties:         sb.Properties,
	}

	// Source content: concatenate the runs of every wire segment back into the
	// block's flat run sequence.
	var source []model.Run
	for _, seg := range sb.Source {
		source = append(source, syncRunsToModel(seg.Runs)...)
	}

	// If no structured source but source_text is set, create a simple run.
	if len(source) == 0 && sb.SourceText != "" {
		b.SetSourceText(sb.SourceText)
	} else {
		b.SetSourceRuns(source)
	}

	// Targets: one target per variant, runs concatenated from the wire
	// segments, status/origin/score restored from the first segment's props.
	// Each is filed as a target, so a target in the source language stays one.
	for keyText, segs := range sb.Targets {
		var key model.EditionKey
		if err := key.UnmarshalText([]byte(keyText)); err != nil {
			continue
		}
		var runs []model.Run
		var first *SyncSegment
		for i := range segs {
			if first == nil {
				first = &segs[i]
			}
			runs = append(runs, syncRunsToModel(segs[i].Runs)...)
		}
		b.SetTargetEdition(key, wireSegmentToTarget(runs, first))
	}
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(sb.SourceStatus))

	// Annotations: rehydrate each typed payload by its key (the annotation type
	// name), falling back to a GenericAnnotation for unregistered types.
	if len(sb.Annotations) > 0 {
		raw := map[string]json.RawMessage{}
		if json.Unmarshal(sb.Annotations, &raw) == nil {
			for k, data := range raw {
				p, ok := model.NewPayload(k)
				if !ok || json.Unmarshal(data, p) != nil {
					var fields map[string]any
					_ = json.Unmarshal(data, &fields)
					p = &model.GenericAnnotation{Kind: k, Fields: fields}
				}
				b.SetAnno(k, p)
			}
		}
	}

	// Overlays: rehydrate the positional stand-off layers via the canonical
	// overlay JSON codec (typed span values through the payload registry;
	// unknown kinds degrade to a GenericAnnotation), those on the translation
	// filed under no language included.
	if len(sb.Overlays) > 0 {
		_ = venue.UnmarshalBlockOverlays(b, sb.Overlays)
	}

	// Skeleton (discriminated codec; see venue.MarshalSkeleton).
	if len(sb.Skeleton) > 0 {
		if skel, err := venue.UnmarshalSkeleton(sb.Skeleton); err == nil {
			b.Skeleton = skel
		}
	}

	// Display hint.
	if len(sb.DisplayHint) > 0 {
		b.DisplayHint = &model.DisplayHint{}
		_ = json.Unmarshal(sb.DisplayHint, b.DisplayHint)
	}

	// Content ref.
	if len(sb.ContentRef) > 0 {
		b.ContentRef = &model.ContentRef{}
		_ = json.Unmarshal(sb.ContentRef, b.ContentRef)
	}

	return b
}

// wireSegmentToTarget rebuilds a target from concatenated runs plus the first
// wire segment's metadata properties.
func wireSegmentToTarget(runs []model.Run, first *SyncSegment) model.Edition {
	t := model.Edition{Runs: runs}
	if first == nil || first.Properties == nil {
		return t
	}
	props := first.Properties
	t.Status = model.Status(props[propTargetStatus])
	if s := props[propTargetScore]; s != "" {
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			t.Score = v
		}
	}
	t.Origin = model.Origin{
		Kind:               props[propOriginKind],
		Engine:             props[propOriginEngine],
		Tool:               props[propOriginTool],
		Reference:          props[propOriginRef],
		Timestamp:          props[propOriginTime],
		Profile:            props[propOriginProf],
		ProfileVersion:     props[propOriginProfV],
		ContextFingerprint: props[propOriginCtxFP],
		VoiceLocale:        model.LocaleID(props[propOriginVoiceL]),
	}
	if s := props[propOriginConf]; s != "" {
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			t.Origin.Confidence = v
		}
	}
	if s := props[propOriginPrompt]; s != "" {
		if v, err := strconv.Atoi(s); err == nil {
			t.Origin.PromptContract = v
		}
	}
	if rev, ok := props[propDerivedRev]; ok {
		var from model.EditionKey
		if err := from.UnmarshalText([]byte(props[propDerivedFrom])); err == nil {
			t.Derived = &model.Derivation{From: from, Rev: rev}
		}
	}
	return t
}

func modelRunsToSync(runs []model.Run) []SyncRun {
	return model.BuildRuns[SyncRun, []SyncRun](runs, syncRunBuilder{})
}

func syncRunsToModel(runs []SyncRun) []model.Run {
	return model.ParseRuns[SyncRun, []SyncRun](runs, syncRunParser{})
}

// syncRunBuilder maps model runs onto the JSON sync SyncRun structs. The wire
// "run list" is just []SyncRun, so List is the identity. The discriminator
// dispatch and the Plural/Select recursion live in model.BuildRun.
type syncRunBuilder struct{}

func (syncRunBuilder) Text(t *model.TextRun) SyncRun {
	return SyncRun{Text: &SyncTextRun{Text: t.Text, NoTranslate: t.NoTranslate}}
}

func (syncRunBuilder) Ph(p *model.PlaceholderRun) SyncRun {
	return SyncRun{Ph: &SyncPlaceholderRun{
		ID: p.ID, Type: p.Type, SubType: p.SubType,
		Data: p.Data, Equiv: p.Equiv, Disp: p.Disp,
		Attrs:       p.Attrs,
		Constraints: modelRunConstraintsToSync(p.Constraints),
	}}
}

func (syncRunBuilder) PcOpen(p *model.PcOpenRun) SyncRun {
	return SyncRun{PcOpen: &SyncPcOpenRun{
		ID: p.ID, Type: p.Type, SubType: p.SubType,
		Data: p.Data, Equiv: p.Equiv, Disp: p.Disp,
		Attrs:       p.Attrs,
		Constraints: modelRunConstraintsToSync(p.Constraints),
	}}
}

func (syncRunBuilder) PcClose(p *model.PcCloseRun) SyncRun {
	return SyncRun{PcClose: &SyncPcCloseRun{
		ID: p.ID, Type: p.Type, SubType: p.SubType,
		Data: p.Data, Equiv: p.Equiv,
	}}
}

func (syncRunBuilder) Sub(s *model.SubRun) SyncRun {
	return SyncRun{Sub: &SyncSubRun{ID: s.ID, Ref: s.Ref, Equiv: s.Equiv}}
}

func (syncRunBuilder) Plural(pivot string, forms map[string][]SyncRun) SyncRun {
	return SyncRun{Plural: &SyncPluralRun{Pivot: pivot, Forms: forms}}
}

func (syncRunBuilder) Select(pivot string, cases map[string][]SyncRun) SyncRun {
	return SyncRun{Select: &SyncSelectRun{Pivot: pivot, Cases: cases}}
}

func (syncRunBuilder) List(runs []SyncRun) []SyncRun { return runs }
func (syncRunBuilder) Zero() SyncRun                 { return SyncRun{} }

// syncRunParser is the reverse of syncRunBuilder.
type syncRunParser struct{}

func (syncRunParser) Text(r SyncRun) (*model.TextRun, bool) {
	if r.Text != nil {
		return &model.TextRun{Text: r.Text.Text, NoTranslate: r.Text.NoTranslate}, true
	}
	return nil, false
}

func (syncRunParser) Ph(r SyncRun) (*model.PlaceholderRun, bool) {
	if r.Ph != nil {
		return &model.PlaceholderRun{
			ID: r.Ph.ID, Type: r.Ph.Type, SubType: r.Ph.SubType,
			Data: r.Ph.Data, Equiv: r.Ph.Equiv, Disp: r.Ph.Disp,
			Attrs:       syncAttrsToModel(r.Ph.Attrs),
			Constraints: syncRunConstraintsToModel(r.Ph.Constraints),
		}, true
	}
	return nil, false
}

func (syncRunParser) PcOpen(r SyncRun) (*model.PcOpenRun, bool) {
	if r.PcOpen != nil {
		return &model.PcOpenRun{
			ID: r.PcOpen.ID, Type: r.PcOpen.Type, SubType: r.PcOpen.SubType,
			Data: r.PcOpen.Data, Equiv: r.PcOpen.Equiv, Disp: r.PcOpen.Disp,
			Attrs:       syncAttrsToModel(r.PcOpen.Attrs),
			Constraints: syncRunConstraintsToModel(r.PcOpen.Constraints),
		}, true
	}
	return nil, false
}

// syncAttrsToModel normalizes a decoded attrs map to the model's nil-when-empty
// convention, matching the model's omitempty JSON semantics (nil and empty Attrs
// are equivalent).
func syncAttrsToModel(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func (syncRunParser) PcClose(r SyncRun) (*model.PcCloseRun, bool) {
	if r.PcClose != nil {
		return &model.PcCloseRun{
			ID: r.PcClose.ID, Type: r.PcClose.Type, SubType: r.PcClose.SubType,
			Data: r.PcClose.Data, Equiv: r.PcClose.Equiv,
		}, true
	}
	return nil, false
}

func (syncRunParser) Sub(r SyncRun) (*model.SubRun, bool) {
	if r.Sub != nil {
		return &model.SubRun{ID: r.Sub.ID, Ref: r.Sub.Ref, Equiv: r.Sub.Equiv}, true
	}
	return nil, false
}

func (syncRunParser) Plural(r SyncRun) (string, map[string][]SyncRun, bool) {
	if r.Plural != nil {
		return r.Plural.Pivot, r.Plural.Forms, true
	}
	return "", nil, false
}

func (syncRunParser) Select(r SyncRun) (string, map[string][]SyncRun, bool) {
	if r.Select != nil {
		return r.Select.Pivot, r.Select.Cases, true
	}
	return "", nil, false
}

func (syncRunParser) ListRuns(l []SyncRun) []SyncRun { return l }

func modelRunConstraintsToSync(c *model.RunConstraints) *SyncRunConstraints {
	if c == nil {
		return nil
	}
	return &SyncRunConstraints{Deletable: c.Deletable, Cloneable: c.Cloneable, Reorderable: c.Reorderable}
}

func syncRunConstraintsToModel(c *SyncRunConstraints) *model.RunConstraints {
	if c == nil {
		return nil
	}
	return &model.RunConstraints{Deletable: c.Deletable, Cloneable: c.Cloneable, Reorderable: c.Reorderable}
}
