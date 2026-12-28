---
sidebar_position: 15
id: format-registry
title: "The format registry, output chain and KBF editions"
description: The FormatRegistry methods, the layout of a built-in format package, how the base writer applies the output options, and how the KBF bundle stores a block's editions.
keywords: [FormatRegistry, format package, output options, SplitOutputConfig, KBF, editions, implementation note]
architecture: ../../architecture/engine/format-system.md
---

# The format registry, output chain and KBF editions

Implements [the format system](../../architecture/engine/format-system.md).

## The registry API {#the-registry-api}

A single `*registry.FormatRegistry` provides factory lookup. Names use the
`FormatID` string type. Registration takes a factory plus static metadata, so
no reader instance is built at startup:

```go
func (r *FormatRegistry) RegisterReader(name FormatID, factory FormatReaderFactory, sig format.FormatSignature, displayName string)
func (r *FormatRegistry) RegisterWriter(name FormatID, factory FormatWriterFactory)
func (r *FormatRegistry) NewReader(name FormatID) (format.DataFormatReader, error)
func (r *FormatRegistry) NewWriter(name FormatID) (format.DataFormatWriter, error)
func (r *FormatRegistry) InspectReader(name FormatID) (format.DataFormatReader, error)
func (r *FormatRegistry) SetOnUse(fn func(name FormatID, write bool))
func (r *FormatRegistry) FormatInfos() []FormatInfo
func (r *FormatRegistry) Detect(path string, opts DetectOptions) (FormatID, error)
```

## Package layout {#package-layout}

A format package under `core/formats/<name>/` usually contains `reader.go`,
`writer.go` and `config.go`. A read-only format has no writer.
`formats.RegisterAll(reg, opts...)` in `core/formats/register.go` registers
every built-in factory. The host calls it when it builds its registry.

## The output chain {#the-output-chain}

`BaseFormatWriter` also implements the shared **byte-level output options**
(`format.OutputOptions`):

- `output.bom` (`add|remove|keep`)
- `output.newline` (`lf|crlf|keep`)
- `output.encoding` (any charset in `core/encoding`). An explicit value
  overrides the run's encoding.

Readers already normalize BOM and newlines at parse time. These options only
control the style of the *output*. They are writer configuration, and they are
not a pipeline stage.

You set them under the reserved `output` key of the ordinary per-format config
(`defaults.formats[<id>].config` in a `kapi.yaml`).
`format.SplitOutputConfig` removes that key before the per-format reader and
writer config is applied. The base writer wraps its output stream with the
post-encode chain (newline conversion → BOM policy → charset encoding). Every
writer that embeds the base gets this behaviour with no per-format code.

## Editions in KBF {#editions-in-kbf}

KBF, the content bundle, stores the editions themselves. Schema `2.0`
(`kbf.SchemaVersion`) gives each block an `editions` map. The map is keyed by
the text form of the edition key (`fr`, `fr;tone=formal`, `en;channel=short`).
The document's own edition uses the empty key. Each edition contains its
`runs`, `status`, `origin`, `score` and `derived` (the edition it was made from,
and that edition's revision). A translation that a reader stored with no
language is kept beside the map as `unlabelled`.

The Go reader (`core/kbf`) and the TypeScript reader (`@neokapi/kapi-format`)
also read schema `1.0`. Its `source` runs and `targets` map decode into the same
editions. Both writers write `2.0`. The
[content bundle reference](/reference/serialization/content-bundle) is the
normative schema.
