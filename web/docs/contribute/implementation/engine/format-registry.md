---
sidebar_position: 15
id: format-registry
title: "Note: The format registry, output chain and KBF editions"
description: The FormatRegistry methods, the layout of a built-in format package, how the base writer applies the output options, and how the KBF bundle stores a block's editions.
keywords: [FormatRegistry, format package, output options, SplitOutputConfig, KBF, editions, implementation note]
architecture: ../../architecture/engine/format-system.md
---

# The format registry, output chain and KBF editions

Implements [the format system](../../architecture/engine/format-system.md).

## The registry API {#the-registry-api}

A single `*registry.FormatRegistry` exposes factory lookup. Names are the
`FormatID` string type; registration takes a factory plus static metadata, so no
reader instance is built at startup:

```go
func (r *FormatRegistry) RegisterReader(name FormatID, factory FormatReaderFactory, sig format.FormatSignature, displayName string)
func (r *FormatRegistry) RegisterWriter(name FormatID, factory FormatWriterFactory)
func (r *FormatRegistry) NewReader(name FormatID) (format.DataFormatReader, error)
func (r *FormatRegistry) NewWriter(name FormatID) (format.DataFormatWriter, error)
func (r *FormatRegistry) FormatInfos() []FormatInfo
func (r *FormatRegistry) Detect(path string, opts DetectOptions) (FormatID, error)
```

## Package layout {#package-layout}

A format package under `core/formats/<name>/` typically contains `reader.go`,
`writer.go`, and `config.go`; a read-only format has no writer.
`formats.RegisterAll(reg, opts...)` in `core/formats/register.go` registers
every built-in factory, and the host calls it when it builds its registry.

## The output chain {#the-output-chain}

`BaseFormatWriter` also owns the shared **byte-level output options**
(`format.OutputOptions`): `output.bom` (`add|remove|keep`), `output.newline`
(`lf|crlf|keep`), and `output.encoding` (any charset in `core/encoding`; an
explicit value wins over the run's encoding). Readers already normalize BOM and
newlines at parse time, so these exist only to control *output* style; they
are writer configuration rather than a pipeline stage. They are set under the
reserved `output` key of the ordinary per-format config
(`defaults.formats[<id>].config` in a `kapi.yaml` recipe);
`format.SplitOutputConfig` strips that key before per-format reader/writer config
is applied, and the base writer wraps its output stream with the post-encode chain
(newline conversion → BOM policy → charset encoding), so every writer that embeds
the base inherits the behaviour with no per-format code.

## Editions in KBF {#editions-in-kbf}

KBF, the content bundle, carries the editions themselves. Schema `2.0`
(`kbf.SchemaVersion`) gives each block an `editions` map keyed by the edition
key's text form (`fr`, `fr;tone=formal`, `en;channel=short`), with the
document's own edition under the empty key, and each edition holds its `runs`,
`status`, `origin`, `score` and `derived` (the edition it was made from and that
edition's revision). A translation a reader filed under no language rides
beside the map as `unlabelled`. The Go reader (`core/kbf`) and the TypeScript
reader (`@neokapi/kapi-format`) also read schema `1.0`, whose `source` runs and
`targets` map decode into the same editions, and both writers write `2.0`. The
[content bundle reference](/reference/serialization/content-bundle) is the
normative schema.
