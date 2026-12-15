package xliff

import "github.com/neokapi/neokapi/core/model"

// NativeContent is the xliff-native representation of a <source>,
// <target>, or <seg-source> body. It preserves every inline element
// and attribute so the writer can emit byte-faithful output even when
// the model.Run downconversion (consumed by generic tools) would lose
// detail like ctype, xid, crc, or pos.
//
// The xliff reader attaches a *NativeContent for each segment of a
// Block via a per-span SegmentNativeAnnotation keyed on the segment's
// span id (see segNativeKey / targetSegNativeKey). The writer prefers
// the native content over the generic Runs when present, filling text
// positions from the (possibly tool-modified) Runs in order so
// pseudo-translate wrapping and AI-translated text still propagate.
type NativeContent struct {
	Inlines []Inline
}

// SegmentNativeAnnotation wraps a NativeContent so it can ride on
// model.Block.Annotations alongside other block-level data. Because the
// Run-based content model has no per-segment annotation slot, the
// reader stores one of these per source/target segment under a span-
// keyed block annotation (segNativeKey for source, targetSegNativeKey
// for a target locale). The segmentation overlay defines the span ids.
type SegmentNativeAnnotation struct {
	Content *NativeContent
}

// AnnotationType identifies the annotation key.
func (a *SegmentNativeAnnotation) TypeName() string { return "xliff:native" }

// SourceBodyNativeAnnotation rides on model.Block.Annotations and
// captures the full <source> body, including any <mrk mtype="seg">
// segmentation wrappers and the raw text between mrks. The writer
// walks this tree to reconstruct the body, substituting text inside
// each mrk from the runs of the matching source segment (the i-th
// span of the source segmentation overlay).
type SourceBodyNativeAnnotation struct {
	Content *NativeContent

	// SourceAsRead is the block's source at the moment Content was captured,
	// as witness text (model.RunsWitnessText): its words with each inline code
	// as a placeholder, so a code that moves or leaves changes it as a word
	// does. The annotation is stored, so its form never changes. The writer
	// writes Content's bytes as they are only while the block's source still
	// reads the same. Comparing with the block's own source cannot decide that:
	// after an edit the block's source is the new text (#1473).
	//
	// Content cannot stand in for it. A segmented trans-unit's source runs
	// come from <seg-source> and leave out the white space between mrks, so
	// the <source> body ("t1. t2") and the block's source ("t1.t2") differ
	// from the start. Only a snapshot tells an edit from that difference.
	//
	// An annotation with no witness, such as one the payload factory
	// rebuilt, proves nothing, and the writer renders from the runs.
	SourceAsRead string

	// ReadWhole says the runs the reader gave for the source write Content
	// back as it was read (sourceReadsWhole), so they hold everything it
	// holds. It is false for a unit with text between its segments or codes
	// around them, and for an annotation rebuilt without it. The writer
	// writes an edit from the runs only when it is true.
	ReadWhole bool
}

// AnnotationType identifies the annotation key.
func (a *SourceBodyNativeAnnotation) TypeName() string { return "xliff:source-body" }

// SegSourceBodyNativeAnnotation captures the full <seg-source> body native
// IR: its <mrk mtype="seg"> markers and the content between them. The writer
// writes an edit of the source into it, segment by segment, beside the
// <source> body. Whether the source is as read is SourceBodyNativeAnnotation's
// witness, which both bodies share.
type SegSourceBodyNativeAnnotation struct {
	Content *NativeContent
	// ReadWhole says the source segments as the reader gave them write
	// Content back as it was read (SourceBodyNativeAnnotation.ReadWhole).
	ReadWhole bool
}

// AnnotationType identifies the annotation key.
func (a *SegSourceBodyNativeAnnotation) TypeName() string { return "xliff:seg-source-body" }

// TargetBodyNativeAnnotation captures the full <target> body native IR
// for one locale, parallel to SourceBodyNativeAnnotation.
type TargetBodyNativeAnnotation struct {
	Locale  model.LocaleID
	Content *NativeContent
	// TargetAsRead is the translation as the reader gave it, as witness text.
	// While the block's translation still reads so, the writer writes
	// Content's bytes as they are (SourceBodyNativeAnnotation.SourceAsRead).
	TargetAsRead string
	// ReadWhole says the runs the reader gave for the translation write
	// Content back as it was read, segment by segment
	// (SourceBodyNativeAnnotation.ReadWhole).
	ReadWhole bool
}

// AnnotationType identifies the annotation key.
func (a *TargetBodyNativeAnnotation) TypeName() string { return "xliff:target-body" }

// TargetAttrsAnnotation carries the source <target> element's
// attributes (state, state-qualifier, xml:lang, custom-namespace)
// so the writer can rebuild the entire element verbatim instead of
// just injecting inner content. Crucial for empty/self-closing
// <target/> in source: inner-content injection lands outside the
// element, so we replace the whole element instead.
type TargetAttrsAnnotation struct {
	Attrs []Attr
	// Open and Close are the element's start and end tags as read, so an
	// edited target keeps its qualified name (`<xlf:target>`) and the
	// spelling of its attributes. Close is empty for a self-closing target.
	Open  string `json:",omitempty"`
	Close string `json:",omitempty"`
}

// AnnotationType identifies the annotation key.
func (a *TargetAttrsAnnotation) TypeName() string { return "xliff:target-attrs" }

// DivergentSegSourceAnnotation marks a Block whose `<seg-source>` content
// disagreed with `<source>` content at read time and was discarded under
// okapi-compat (XLIFFFilter.java:2278). The writer post-process consults
// this marker to drop the literal seg-source bytes that come through from
// the skeleton, matching okapi's "log error and use un-segmented source"
// branch. No payload: presence is the signal.
type DivergentSegSourceAnnotation struct{}

// AnnotationType identifies the annotation key.
func (a *DivergentSegSourceAnnotation) TypeName() string { return "xliff:divergent-segsource" }

func init() {
	model.RegisterPayload("xliff:native", func() model.Payload {
		return &SegmentNativeAnnotation{Content: &NativeContent{}}
	})
	model.RegisterPayload("xliff:source-body", func() model.Payload {
		return &SourceBodyNativeAnnotation{Content: &NativeContent{}}
	})
	model.RegisterPayload("xliff:seg-source-body", func() model.Payload {
		return &SegSourceBodyNativeAnnotation{Content: &NativeContent{}}
	})
	model.RegisterPayload("xliff:target-body", func() model.Payload {
		return &TargetBodyNativeAnnotation{Content: &NativeContent{}}
	})
	model.RegisterPayload("xliff:target-attrs", func() model.Payload {
		return &TargetAttrsAnnotation{}
	})
	model.RegisterPayload("xliff:divergent-segsource", func() model.Payload {
		return &DivergentSegSourceAnnotation{}
	})
}

// Inline is one element in a <source> / <target> / <seg-source> body.
// Exactly one of the pointer fields is set per node: the discriminant
// is "whichever non-nil field you find."
type Inline struct {
	Text *Text
	G    *G
	X    *X
	Bx   *Bx
	Ex   *Ex
	Bpt  *Bpt
	Ept  *Ept
	Ph   *Ph
	It   *It
	Mrk  *Mrk
	Sub  *Sub
}

// Attr is one XML attribute on an inline element. Stored verbatim
// (including namespace prefix) so the writer round-trips unknown
// attributes, e.g. custom CMS namespaces, that the semantic fields
// don't surface.
type Attr struct {
	Space string
	Local string
	Value string
}

// Text is a plain text node. Content is the unescaped text.
type Text struct {
	Content string
	// Raw is the node's bytes as read (entity and character references,
	// CDATA sections, comments), when they decode to Content. The writer
	// writes the parts of Raw an edit left unchanged (respell), so a
	// reference the document used is not respelled. Empty when the reader
	// kept no spelling, and the text is then escaped.
	Raw string `json:",omitempty"`
}

// Spelling holds an element's start and end tags as the reader read them:
// its qualified name, its attributes with their quotes and the white space
// between them. Close is empty for a self-closing element. The zero value
// says the reader kept no spelling, and the writer renders the tags from
// the element's name and attributes.
type Spelling struct {
	Open  string `json:",omitempty"`
	Close string `json:",omitempty"`
}

// G is the <g> generic group element. Wraps inline children.
type G struct {
	Attrs    []Attr
	Tag      Spelling `json:",omitzero"`
	Children []Inline
}

// X is the standalone <x> placeholder (no children, no data).
type X struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
}

// Bx is the begin-half of a paired placeholder with no data content.
type Bx struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
}

// Ex is the end-half of a paired placeholder with no data content.
type Ex struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
}

// Bpt is the begin-half of a paired placeholder. Inner contains the
// native code bytes (e.g. "<b>") and may include nested <sub> for
// translatable sub-flows.
type Bpt struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
	Inner []Inline
}

// Ept is the end-half of a paired placeholder.
type Ept struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
	Inner []Inline
}

// Ph is the standalone placeholder with native code data inside.
type Ph struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
	Inner []Inline
}

// It is an isolated tag: a begin or end half of a paired code where
// the other half lives in a different segment.
type It struct {
	Attrs []Attr
	Tag   Spelling `json:",omitzero"`
	Inner []Inline
}

// Mrk is the <mrk> annotation marker.
type Mrk struct {
	Attrs    []Attr
	Tag      Spelling `json:",omitzero"`
	Children []Inline
}

// Sub is a translatable sub-flow nested inside an inline code.
type Sub struct {
	Attrs    []Attr
	Tag      Spelling `json:",omitzero"`
	Children []Inline
}

// AttrLookup returns the value of the named attribute (matching by
// local name, ignoring namespace prefix), or "" if not present.
func AttrLookup(attrs []Attr, name string) string {
	for _, a := range attrs {
		if a.Local == name {
			return a.Value
		}
	}
	return ""
}

// Walk visits every Inline in tree order. The callback may return
// false to abort traversal (early-exit propagates upward).
func Walk(inls []Inline, fn func(*Inline) bool) bool {
	for i := range inls {
		in := &inls[i]
		if !fn(in) {
			return false
		}
		switch {
		case in.G != nil:
			if !Walk(in.G.Children, fn) {
				return false
			}
		case in.Bpt != nil:
			if !Walk(in.Bpt.Inner, fn) {
				return false
			}
		case in.Ept != nil:
			if !Walk(in.Ept.Inner, fn) {
				return false
			}
		case in.Ph != nil:
			if !Walk(in.Ph.Inner, fn) {
				return false
			}
		case in.It != nil:
			if !Walk(in.It.Inner, fn) {
				return false
			}
		case in.Mrk != nil:
			if !Walk(in.Mrk.Children, fn) {
				return false
			}
		case in.Sub != nil:
			if !Walk(in.Sub.Children, fn) {
				return false
			}
		}
	}
	return true
}
