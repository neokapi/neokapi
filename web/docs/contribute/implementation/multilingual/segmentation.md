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
idempotent path for plugin-provided engines. The host re-scans those engines
whenever the installed plugin set changes. A re-scan must never overwrite a
built-in engine or panic on a repeat scan.

Building an engine that no linked package registered returns
`ErrEngineUnavailable`, listing the names that are available.

## Provider, key and side effects {#provider-key-and-side-effects}

`EngineDescriptor.Requires` lists what the host has to supply. The `llm` engine
requires credentials, so the host fills in the default provider and the key
before it builds the tool, and stops with an error when it finds no key.

`EngineDescriptor.Handles` lists the config keys under which a host puts live
values, such as a provider it has built or an observer that counts calls. The
tool removes them from the config before it decodes its own settings, and gives
them only to the engine that lists them.

`EngineDescriptor.SideEffects` states what the engine does outside kapi. The SaT
manifest states an empty list, because the model runs in the plugin.

## The SaT plugin build {#sat-plugin-build}

The plugin is a separate Go module, so its native dependencies never enter
another module's build graph. It builds in two ways from one source tree. The
**default build** links no native libraries and is safe on any machine. The
daemon still serves, the handshake and capability probing still work, and a
segment request reports the build limitation instead of crashing. The **ONNX
build** links the tokenizer archive and loads the ONNX Runtime shared library at
runtime. Release archives ship this configuration. Because the
inference algorithm (the block/recombine windowing, the half-precision
conversion, the rune mapping) is pure Go, its tests build and run with no
native dependency.

Models are **not bundled**. The manifest pins each model's files by URL and
SHA-256. The host's model-asset code downloads them into a shared cache on first
use. A model is therefore fetched once and verified before it is used. The ONNX
Runtime shared library *is* shipped beside the binary and loaded from there, so
an installed plugin needs no environment configuration.

The manifest also sets `capabilities.selfcheck`. This enables the standard
self-check that `kapi plugin doctor` runs. The self-check constructs the engine
and lists the models it supports. A plugin that is installed but has no
working ONNX backend is therefore reported by the doctor, before the first
segment request fails.
