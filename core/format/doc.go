// Package format defines the interfaces for reading and writing document
// formats. A [DataFormatReader] parses a document into a stream of Parts, and a
// [DataFormatWriter] reconstructs a document from that stream. Concrete formats
// live in core/formats.
//
// Both interfaces are compositions of narrower facets: [FormatDescriptor],
// [Configurable] and [PartReader] for readers, [OutputSink] and [PartWriter] for
// writers. A consumer that needs one facet can depend on it alone.
//
// # Optional capability interfaces
//
// A format opts into extra behavior by implementing a capability interface,
// which the caller finds by type assertion. A format without it keeps the
// default path. A reader can implement:
//
//   - [StreamingReader]: reads its input incrementally, in bounded memory.
//   - [SkeletonStoreEmitter]: records the scaffolding of the document, so its
//     writer can reproduce the file byte for byte around the edited text.
//   - [SubfilterAware]: hands embedded content (HTML inside JSON) to another
//     format. A writer can implement it too.
//   - [DiagnosticReader]: records what validation finds during Read.
//   - [PreviewBuilder]: generates an HTML preview for the editor.
//
// A writer can implement:
//
//   - [StreamingWriter]: consumes the skeleton as a stream beside the Parts.
//   - [SkeletonStoreConsumer]: writes text back into a recorded skeleton.
//   - [OriginalContentSetter] and [SourcePathSetter]: need the original
//     document, as bytes or as a path.
//   - [SourceLocaleSetter]: needs the source locale beside the target locale.
//   - [WriterConfigurable] and [OutputConfigurable]: take options for the
//     format and for the bytes (BOM, newline style, charset).
//   - [GenerativeWriter]: serializes a complete document with no skeleton,
//     which makes the format a target for conversion.
//   - [InterchangeWriter]: writes a bilingual interchange format (XLIFF, PO).
//   - [MultilingualWriter]: writes a format whose one file holds a text in
//     every language (TMX, an Xcode string catalog).
package format
