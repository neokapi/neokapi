---
sidebar_position: 6
title: "Segmentation: registry and the SaT plugin"
description: "How segmentation engines are registered (Register, RegisterIfAbsent, ErrEngineUnavailable), and how the kapi-sat plugin is built, ships its ONNX runtime, fetches its models and reports through the plugin self-check."
architecture: ../../architecture/multilingual/segmentation.md
keywords: [segmentation, engine registry, kapi-sat, SaT, wtpsplit, ONNX Runtime, implementation note]
---

# Segmentation: registry and the SaT plugin

Implements [Segmentation](../../architecture/multilingual/segmentation.md).

## Engine registration {#engine-registration}

Registration comes in two flavours. `Register` panics on a duplicate, matching
the framework's other init-time registries. `RegisterIfAbsent` is the host's
idempotent path for plugin-provided engines, which are re-scanned whenever the
installed plugin set changes and must never clobber a built-in or panic on a
repeat scan.

Building an engine that no linked package registered returns
`ErrEngineUnavailable`, listing the names that are available.

## The SaT plugin build {#sat-plugin-build}

The plugin is its own Go module, isolated so its native dependencies never enter
another module's build graph, and it builds two ways from one source tree. The
**default build** links no native libraries and is safe on any machine: the
daemon still serves, the handshake and capability probing still answer, and a
segment request reports the build limitation instead of crashing. The **ONNX
build** links the tokenizer archive and loads the ONNX Runtime shared library at
runtime; that is the configuration shipped in release archives. Because the
inference algorithm (the block/recombine windowing, the half-precision
conversion, the rune mapping) is pure Go, its tests build and run with no
native dependency.

Models are **not bundled**. The manifest pins each model's files by URL and
SHA-256, and the host's model-asset machinery downloads them on first use into
a shared cache, so a model is fetched once and verified before it is used. The
ONNX Runtime shared library *is* shipped beside the binary and resolved from
there, so an installed plugin needs no environment configuration.

The manifest also sets `capabilities.selfcheck`, which advertises the standard
self-check that `kapi plugin doctor` runs: it constructs the engine and lists
the models it supports, so "installed but no working ONNX backend" is a
diagnosable state rather than a mystery at the first segment.
