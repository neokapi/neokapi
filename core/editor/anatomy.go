package editor

import (
	"fmt"
	"path"
	"slices"
	"sort"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projection"
)

// ContentTree is a hierarchical, JSON-serializable view of a document's Part
// stream, purpose-built for the "Anatomy" learning explorer in the docs site
// and the shared visual-editor preview kit (see AD-027: Visual Editor Data
// Model & Round-Trip). It shows how a format reader decomposes raw bytes into
// the content model: nested Layers and Groups containing Blocks (with their run
// sequences), Data (non-translatable skeleton structure) and Media.
//
// Unlike [BlockIndex] — which flattens a Block's source to plain strings for
// reconstruction — ContentTree preserves the run sequence so a reader can see
// where inline placeholders, paired codes and plurals live. The Block atom is
// the run sequence ([]model.Run, via Block.SourceRuns / TargetRuns), matching
// the run-native content model (RFC 0001). Segment boundaries are exposed only
// as a secondary overlay view ([]SegmentSpan, by run-index range), sourced from
// the Block's stand-off segmentation overlay (AD-002).
//
// ContentTree is a PROJECTION, not a wire contract (AD-034): a purpose-built,
// lossy view for explorers and previews. Its run payloads serialize with the
// model's canonical Run JSON (model.Run.MarshalJSON — the RFC 0001
// discriminated union, with flat `{"text":"…"}` text runs), but the node
// envelope around them is this package's own shape and may evolve with the
// editor. The canonical serialization of the content model is the
// neokapi.content.v1 schema (core/proto/content/v1) and its protojson form.
type ContentTree struct {
	Format string         `json:"format"`
	Root   []*ContentNode `json:"root"`
	Stats  ContentStats   `json:"stats"`
	// Render is the normalized generative-projection render AST for the same
	// Part stream (core/projection): roles + inline runs + table topology + list
	// nesting, built once in Go. The preview kit renders this directly — inline
	// formatting and reconstructed tables — instead of re-deriving structure from
	// Root in TypeScript (see strategy/preview-fidelity #5). Root stays the raw
	// anatomy view for the inspector; Render is the renderable projection.
	Render *projection.RenderNode `json:"render,omitempty"`
}

// ContentStats are document-wide counts, handy for a learner's at-a-glance
// "what's in this file" summary.
type ContentStats struct {
	Layers int `json:"layers"`
	Groups int `json:"groups"`
	Blocks int `json:"blocks"`
	Data   int `json:"data"`
	Media  int `json:"media"`
	Runs   int `json:"runs"`
}

// ContentNode is one node in a ContentTree. Kind discriminates: container
// kinds ("layer", "group") carry Children; leaf kinds ("block", "data",
// "media") carry their own payload.
type ContentNode struct {
	Kind       string            `json:"kind"` // layer | group | block | data | media
	ID         string            `json:"id"`
	Name       string            `json:"name,omitempty"`
	Properties map[string]string `json:"properties,omitempty"`

	// Layer fields.
	Format   string `json:"format,omitempty"`
	Locale   string `json:"locale,omitempty"`
	ParentID string `json:"parentId,omitempty"`

	// Block fields. Source/Targets are flattened run sequences (the Block
	// atom); Segments is the run-index boundary overlay view.
	Type         string                 `json:"type,omitempty"`
	Translatable bool                   `json:"translatable,omitempty"`
	SourceLocale string                 `json:"sourceLocale,omitempty"`
	Source       []model.Run            `json:"source,omitempty"`
	Targets      map[string][]model.Run `json:"targets,omitempty"`
	// TargetMeta carries each variant's lifecycle status and provenance,
	// keyed identically to Targets.
	TargetMeta map[string]*TargetMeta `json:"targetMeta,omitempty"`
	Segments   []SegmentSpan          `json:"segments,omitempty"`
	// Overlays are the block's stand-off interpretations (segmentation, terms,
	// entities, check findings, alignment), each with its spans' extracted text.
	Overlays []OverlayView `json:"overlays,omitempty"`
	// Annotations are block-level metadata (alt-translations, notes, generic).
	Annotations []AnnotationView `json:"annotations,omitempty"`
	// Structure and Geometry are the WS1 structural layer, surfaced as
	// first-class fields (not generic annotations) so the editor's structure
	// and layout views render them directly.
	Structure *StructureView `json:"structure,omitempty"`
	Geometry  *GeometryView  `json:"geometry,omitempty"`
	// Timing is the block's temporal anchor (timed media: audio/video/subtitles),
	// surfaced as a first-class field so the editor's timeline view can place the
	// block on a media track. Sourced from the block's TimingAnnotation.
	Timing             *TimingView    `json:"timing,omitempty"`
	Relations          []RelationView `json:"relations,omitempty"`
	HasSkeleton        bool           `json:"hasSkeleton,omitempty"`
	IsReferent         bool           `json:"isReferent,omitempty"`
	PreserveWhitespace bool           `json:"preserveWhitespace,omitempty"`
	Identity           string         `json:"identity,omitempty"`

	// Leaf summary (data / media): a short human-readable label.
	MimeType string `json:"mimeType,omitempty"`
	Summary  string `json:"summary,omitempty"`
	// Media is the structured view of a Media leaf (kind=="media"): the binary
	// asset's storage handles (uri/blobKey/inline-data) and metadata, so the
	// editor can preview or download the asset. MimeType above is kept for
	// back-compat; Media.MimeType mirrors it.
	Media *MediaView `json:"media,omitempty"`

	// Container children (layer / group).
	Children []*ContentNode `json:"children,omitempty"`
}

// SegmentSpan is the overlay view of a Block's segment boundaries, expressed as
// a half-open run-index range [Start, End) over the flattened Source runs,
// derived from the Block's stand-off segmentation overlay (AD-002).
type SegmentSpan struct {
	ID    string `json:"id"`
	Start int    `json:"start"` // first run index, inclusive
	End   int    `json:"end"`   // one past the last run index
}

// TargetMeta is the lifecycle + provenance view of one committed target variant.
type TargetMeta struct {
	Status  string      `json:"status,omitempty"`
	Score   float64     `json:"score,omitempty"`
	Origin  *OriginView `json:"origin,omitempty"`
	Tone    string      `json:"tone,omitempty"`
	Channel string      `json:"channel,omitempty"`
}

// OriginView mirrors model.Origin for the wire.
type OriginView struct {
	Kind      string `json:"kind,omitempty"`
	Engine    string `json:"engine,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Reference string `json:"reference,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	// Profile and ProfileVersion carry the context that governed production, so
	// a reviewer looking at a target can see which profile it was written under
	// rather than inferring it from the timestamp.
	Profile        string `json:"profile,omitempty"`
	ProfileVersion string `json:"profile_version,omitempty"`
	// ContextFingerprint lets a surface mark a target stale against a context
	// that has moved since it was produced.
	ContextFingerprint string `json:"context_fingerprint,omitempty"`
}

// OverlaySpanView is one run-anchored span of an overlay with its extracted text.
type OverlaySpanView struct {
	ID        string            `json:"id,omitempty"`
	Range     model.Anchor      `json:"range"`
	Props     map[string]string `json:"props,omitempty"`
	Text      string            `json:"text,omitempty"`
	Ignorable bool              `json:"ignorable,omitempty"`
}

// OverlayView is the wire view of a stand-off overlay over one side of a block.
type OverlayView struct {
	Type  string            `json:"type"`
	Side  string            `json:"side"` // "source" or a variant key
	Layer string            `json:"layer,omitempty"`
	Spans []OverlaySpanView `json:"spans,omitempty"`
}

// AnnotationView is the wire view of a block-level annotation.
type AnnotationView struct {
	Key     string         `json:"key"`
	Type    string         `json:"type"`
	Summary string         `json:"summary,omitempty"`
	Fields  map[string]any `json:"fields,omitempty"`
}

// StructureView is the wire view of a block's structural role (the WS1 layer:
// semantic role, layout layer, heading/nesting level, reading order). Surfaced
// as a first-class node field so the editor's structure/outline view renders it
// directly rather than parsing a generic annotation.
type StructureView struct {
	Role         string `json:"role,omitempty"`
	Layer        string `json:"layer,omitempty"`
	Visibility   string `json:"visibility,omitempty"`
	Level        int    `json:"level,omitempty"`
	Marker       string `json:"marker,omitempty"`
	ReadingOrder int    `json:"readingOrder,omitempty"`
}

// RelationView is the wire view of a single cross-block edge (caption-of /
// footnote-of / label-for / triggers / references), surfaced so the editor can
// draw relationships the containment tree can't express.
type RelationView struct {
	Type   string `json:"type"`
	Target string `json:"target"`
}

// GeometryView is the wire view of a block's page geometry (the WS1 layer:
// page number + bounding box). Surfaced as a first-class node field so the
// editor's spatial layout view can position the block on a page image.
type GeometryView struct {
	Page       int     `json:"page,omitempty"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Resolution int     `json:"resolution,omitempty"`
	Origin     string  `json:"origin,omitempty"`
	Z          int     `json:"z,omitempty"`
	// Glyphs is optional per-character geometry within the block (same space as
	// X/Y/W/H), present only when the reader was asked for glyph-level geometry.
	Glyphs []GlyphView `json:"glyphs,omitempty"`
}

// GlyphView is the wire view of one character's box (GeometryView.Glyphs).
type GlyphView struct {
	Text string  `json:"text,omitempty"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

// TimingView is the wire view of a block's temporal anchor (the WS1 timing
// facet: a millisecond span on a media track), sourced from the block's
// TimingAnnotation. Surfaced as a first-class node field so the editor's
// timeline view can position the block in timed media.
type TimingView struct {
	StartMS   int64  `json:"startMs"`
	EndMS     int64  `json:"endMs"`
	SourceRef string `json:"sourceRef,omitempty"`
}

// MediaView is the wire view of a Media leaf: the binary asset's storage handles
// (precedence BlobKey > URI > inline Data, mirrored by HasData) plus its
// metadata, so the editor can preview or download the asset without the bytes
// riding the tree.
type MediaView struct {
	MimeType string `json:"mimeType,omitempty"`
	Filename string `json:"filename,omitempty"`
	URI      string `json:"uri,omitempty"`
	BlobKey  string `json:"blobKey,omitempty"`
	HasData  bool   `json:"hasData,omitempty"`
	Size     int64  `json:"size,omitempty"`
}

// BuildContentTree walks a Part stream (in document order, as emitted by a
// format reader) and assembles the hierarchical ContentTree. LayerStart and
// GroupStart open containers; their matching End parts close them; Block, Data
// and Media attach to the innermost open container (or the root when none is
// open). Malformed (unbalanced) streams are tolerated: an End with no matching
// open container is ignored rather than panicking.
func BuildContentTree(parts []*model.Part, format string) *ContentTree {
	tree := &ContentTree{Format: format, Root: []*ContentNode{}}

	// stack holds the currently-open container nodes. attach appends a node
	// to the innermost open container, or to the root when the stack is empty.
	var stack []*ContentNode
	attach := func(n *ContentNode) {
		if len(stack) == 0 {
			tree.Root = append(tree.Root, n)
			return
		}
		top := stack[len(stack)-1]
		top.Children = append(top.Children, n)
	}
	// popKind closes the innermost open container if it matches kind.
	popKind := func(kind string) {
		if len(stack) > 0 && stack[len(stack)-1].Kind == kind {
			stack = stack[:len(stack)-1]
		}
	}

	for _, p := range parts {
		if p == nil || p.Resource == nil {
			continue
		}
		switch p.Type {
		case model.PartLayerStart:
			l, ok := p.Resource.(*model.Layer)
			if !ok {
				continue
			}
			n := &ContentNode{
				Kind:       "layer",
				ID:         l.ID,
				Name:       l.Name,
				Format:     l.Format,
				Locale:     string(l.Locale),
				ParentID:   l.ParentID,
				Properties: nonEmptyProps(l.Properties),
			}
			attach(n)
			stack = append(stack, n)
			tree.Stats.Layers++

		case model.PartLayerEnd:
			popKind("layer")

		case model.PartGroupStart:
			g, ok := p.Resource.(*model.GroupStart)
			if !ok {
				continue
			}
			n := &ContentNode{
				Kind:       "group",
				ID:         g.ID,
				Name:       g.Name,
				Properties: nonEmptyProps(g.Properties),
			}
			attach(n)
			stack = append(stack, n)
			tree.Stats.Groups++

		case model.PartGroupEnd:
			popKind("group")

		case model.PartBlock:
			b, ok := p.Resource.(*model.Block)
			if !ok {
				continue
			}
			n := blockNode(b)
			// A block's own SourceLocale is an override for the rare case where
			// its language genuinely differs from its layer's (a mixed-locale
			// bundle); ordinarily no reader sets it, and the language lives
			// where meta.language maps it — Layer.Locale (constructs.yaml). Every
			// consumer of this tree that derives writing direction or `lang`
			// reads the block's own field (never the layer's), so leaving it
			// unset here silently defaults every document to LTR regardless of
			// its actual language.
			if n.SourceLocale == "" {
				n.SourceLocale = enclosingLayerLocale(stack)
			}
			attach(n)
			tree.Stats.Blocks++
			tree.Stats.Runs += len(b.SourceRuns())

		case model.PartData:
			d, ok := p.Resource.(*model.Data)
			if !ok {
				continue
			}
			attach(&ContentNode{
				Kind:        "data",
				ID:          d.ID,
				Name:        d.Name,
				Properties:  nonEmptyProps(d.Properties),
				HasSkeleton: d.Skeleton != nil,
				Summary:     orFallback(d.Name, "structural data"),
			})
			tree.Stats.Data++

		case model.PartMedia:
			m, ok := p.Resource.(*model.Media)
			if !ok {
				continue
			}
			attach(&ContentNode{
				Kind:       "media",
				ID:         m.ID,
				MimeType:   m.MimeType,
				Properties: nonEmptyProps(m.Properties),
				Summary:    mediaSummary(m),
				Media:      mediaView(m),
			})
			tree.Stats.Media++
		}
	}

	// The generative-projection render AST for the same stream, so the preview
	// renders inline runs + reconstructed tables from one Go-built tree.
	tree.Render = projection.ProjectStream(parts)

	return tree
}

// enclosingLayerLocale returns the Locale of the innermost open layer on
// stack, seeing past any group containers nested between it and the block.
func enclosingLayerLocale(stack []*ContentNode) string {
	for _, s := range slices.Backward(stack) {
		if s.Kind == "layer" {
			return s.Locale
		}
	}
	return ""
}

// blockNode builds the leaf node for a translatable Block, capturing its run
// sequence, every committed target variant (with lifecycle + provenance), the
// segment boundary overlay, all stand-off overlays (with extracted span text)
// and block-level annotations — the full content-model view of the part.
func blockNode(b *model.Block) *ContentNode {
	n := &ContentNode{
		Kind:               "block",
		ID:                 b.ID,
		Name:               b.Name,
		Type:               b.Type,
		Translatable:       b.Translatable,
		SourceLocale:       string(b.SourceLocale),
		Properties:         nonEmptyProps(b.Properties),
		HasSkeleton:        b.Skeleton != nil,
		IsReferent:         b.IsReferent,
		PreserveWhitespace: b.PreserveWhitespace,
		Source:             b.SourceRuns(),
		Segments:           segmentSpans(b),
		Overlays:           overlayViews(b),
		Annotations:        annotationViews(b),
	}
	if b.Identity != nil {
		n.Identity = b.Identity.ContentHash
	}
	if s, ok := b.Structure(); ok && s != nil && (s.Role != "" || s.Layer != "" || s.Visibility != "" || s.Level != 0 || s.ReadingOrder != 0) {
		n.Structure = &StructureView{Role: s.Role, Layer: s.Layer, Visibility: s.Visibility, Level: s.Level, Marker: b.ListMarker(), ReadingOrder: s.ReadingOrder}
	}
	if g, ok := b.Geometry(); ok && g != nil {
		gv := &GeometryView{
			Page: g.Page, X: g.BBox.X, Y: g.BBox.Y, W: g.BBox.W, H: g.BBox.H,
			Resolution: g.Resolution, Origin: g.Origin, Z: g.Z,
		}
		if len(g.Glyphs) > 0 {
			gv.Glyphs = make([]GlyphView, len(g.Glyphs))
			for i, gl := range g.Glyphs {
				gv.Glyphs[i] = GlyphView{Text: gl.Text, X: gl.BBox.X, Y: gl.BBox.Y, W: gl.BBox.W, H: gl.BBox.H}
			}
		}
		n.Geometry = gv
	}
	if tm, ok := b.Timing(); ok && tm != nil {
		n.Timing = &TimingView{StartMS: tm.StartMS, EndMS: tm.EndMS, SourceRef: tm.SourceRef}
	}
	if rel, ok := b.Relations(); ok && rel != nil && len(rel.Relations) > 0 {
		n.Relations = make([]RelationView, 0, len(rel.Relations))
		for _, e := range rel.Relations {
			n.Relations = append(n.Relations, RelationView{Type: e.Type, Target: e.Target})
		}
	}
	// Every edition but the authoritative one is a target, in the order of
	// its text form so the serialized view is deterministic. Editions can list
	// a key that Edition does not reach (a target stored under a non-canonical
	// key); the view leaves that edition out rather than show it empty.
	auth := b.Authoritative(model.AuthorityPolicy{})
	for _, key := range b.EditionKeys() {
		if key == auth {
			continue
		}
		e, ok := b.Edition(key)
		if !ok {
			continue
		}
		if n.Targets == nil {
			n.Targets = make(map[string][]model.Run)
			n.TargetMeta = make(map[string]*TargetMeta)
		}
		label := variantLabel(key)
		n.Targets[label] = e.Runs
		n.TargetMeta[label] = targetMeta(key, e)
	}
	return n
}

// variantLabel renders an EditionKey as its wire/text form (locale, or
// "locale;tone=…;channel=…"), matching the key used for Targets/TargetMeta.
func variantLabel(k model.EditionKey) string {
	b, err := k.MarshalText()
	if err != nil {
		return string(k.Locale)
	}
	return string(b)
}

func targetMeta(key model.EditionKey, e model.Edition) *TargetMeta {
	m := &TargetMeta{Status: string(e.Status), Score: e.Score, Tone: key.Tone, Channel: key.Channel}
	if o := e.Origin; o != (model.Origin{}) {
		m.Origin = &OriginView{
			Kind:               o.Kind,
			Engine:             o.Engine,
			Tool:               o.Tool,
			Reference:          o.Reference,
			Timestamp:          o.Timestamp,
			Profile:            o.Profile,
			ProfileVersion:     o.ProfileVersion,
			ContextFingerprint: o.ContextFingerprint,
		}
	}
	return m
}

// overlayViews serializes every stand-off overlay on the block.
func overlayViews(b *model.Block) []OverlayView {
	return OverlayViewsOf(b, b.Overlays)
}

// OverlayViewsOf serializes overlays over the editions of b, resolving each
// span's covered text from the edition it annotates (source or a target
// variant). A surface that computes overlays for a block without recording them
// on it, such as a check's spans for one response, serializes them with this.
func OverlayViewsOf(b *model.Block, overlays []model.Overlay) []OverlayView {
	if len(overlays) == 0 {
		return nil
	}
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	out := make([]OverlayView, 0, len(overlays))
	for i := range overlays {
		o := &overlays[i]
		// Overlays are positional by construction; block-scoped annotations are
		// rendered separately by annotationViews via AnnoMap.
		side := "source"
		runs := src.Runs
		if !o.Edition.IsZero() {
			side = variantLabel(o.Edition)
			if e, ok := b.Edition(o.Edition); ok {
				runs = e.Runs
			}
		}
		spans := make([]OverlaySpanView, 0, len(o.Spans))
		for _, s := range o.Spans {
			spans = append(spans, OverlaySpanView{
				ID:        s.ID,
				Range:     s.Range,
				Props:     nonEmptyProps(s.Props),
				Text:      s.Range.TextIn(runs),
				Ignorable: s.Ignorable(),
			})
		}
		out = append(out, OverlayView{Type: string(o.Type), Side: side, Layer: o.Layer, Spans: spans})
	}
	return out
}

// annotationViews serializes the block's annotations, summarising the well-known
// kinds (alt-translation, note) and passing generic ones through as fields.
func annotationViews(b *model.Block) []AnnotationView {
	annos := b.AnnoMap()
	if len(annos) == 0 {
		return nil
	}
	keys := make([]string, 0, len(annos))
	for k := range annos {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]AnnotationView, 0, len(keys))
	for _, k := range keys {
		// The WS1 structural layer is surfaced as first-class node fields
		// (Structure / Geometry / Relations), not generic annotation rows.
		if k == model.AnnoStructure || k == model.AnnoGeometry || k == model.AnnoRelations {
			continue
		}
		// Collection annotations expand to one view per item so each renders
		// individually (keyed "alt-translation[i]" / "note[i]").
		if alts, ok := annos[k].(*model.AltTranslations); ok {
			for i, alt := range alts.Items {
				out = append(out, altTranslationView(fmt.Sprintf("%s[%d]", k, i), alt))
			}
			continue
		}
		if notes, ok := annos[k].(*model.Notes); ok {
			for i, n := range notes.Items {
				out = append(out, AnnotationView{
					Key:     fmt.Sprintf("%s[%d]", k, i),
					Type:    "note",
					Summary: n.Text,
					Fields:  map[string]any{"from": n.From, "priority": n.Priority, "annotates": n.Annotates},
				})
			}
			continue
		}
		out = append(out, annotationView(k, annos[k]))
	}
	return out
}

// altTranslationView renders a single alt-translation candidate.
func altTranslationView(key string, t *model.AltTranslation) AnnotationView {
	return AnnotationView{
		Key:     key,
		Type:    "alt-translation",
		Summary: model.RunsText(t.Target),
		Fields: map[string]any{
			"locale":    string(t.Locale),
			"matchType": string(t.MatchType),
			"score":     t.Score,
			"origin":    t.Origin,
			"engine":    t.Engine,
			"source":    model.RunsText(t.Source),
		},
	}
}

func annotationView(key string, a any) AnnotationView {
	v := AnnotationView{Key: key}
	if at, ok := a.(interface{ TypeName() string }); ok {
		v.Type = at.TypeName()
	}
	switch t := a.(type) {
	case *model.NoteAnnotation:
		v.Summary = t.Text
		v.Fields = map[string]any{"from": t.From, "priority": t.Priority, "annotates": t.Annotates}
	case *model.GenericAnnotation:
		v.Type = t.Kind
		v.Fields = t.Fields
	}
	return v
}

// segmentSpans derives the run-index boundary spans from a Block's source
// segmentation overlay (AD-002). With no overlay (or a single span) there is no
// meaningful boundary, so it returns nil — the learner sees just the run
// sequence.
func segmentSpans(b *model.Block) []SegmentSpan {
	seg := b.SourceSegmentation()
	if seg == nil || len(seg.Spans) <= 1 {
		return nil
	}
	spans := make([]SegmentSpan, 0, len(seg.Spans))
	for _, s := range seg.Spans {
		spans = append(spans, SegmentSpan{ID: s.ID, Start: s.Range.Start.Run, End: s.Range.End.Run})
	}
	return spans
}

// mediaView builds the structured view of a Media leaf from its storage handles
// and metadata (the bytes themselves never ride the tree — HasData just records
// that this process can read them, inline or deferred).
func mediaView(m *model.Media) *MediaView {
	return &MediaView{
		MimeType: m.MimeType,
		Filename: m.Filename,
		URI:      m.URI,
		BlobKey:  m.BlobKey,
		HasData:  m.HasContent(),
		Size:     m.Size,
	}
}

// mediaSummary produces a short label for a Media leaf.
func mediaSummary(m *model.Media) string {
	if p, ok := m.Picture(); ok {
		if p.Part == "" {
			return "linked picture"
		}
		return path.Base(p.Part)
	}
	switch {
	case m.Filename != "":
		return m.Filename
	case m.MimeType != "":
		return m.MimeType
	default:
		return "media"
	}
}

// nonEmptyProps returns props unchanged, or nil when empty, so the JSON omits
// the field rather than emitting an empty object.
func nonEmptyProps(props map[string]string) map[string]string {
	if len(props) == 0 {
		return nil
	}
	return props
}

// orFallback returns s, or fallback when s is empty.
func orFallback(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
