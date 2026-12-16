---
sidebar_position: 4
title: "Metadata catalogs: compiler and scope"
description: "How the metadata catalog compiler runs in the build (no bootstrap cycle, rewrite only on change, ahead of every target that embeds a catalog), and the two paths deliberately left out of the translated surface."
architecture: ../../architecture/multilingual/metadata-i18n.md
keywords: [metadata i18n, MO catalog, catalog compiler, go:embed, implementation note]
---

# Metadata catalogs: compiler and scope

Implements [Metadata in other languages](../../architecture/multilingual/metadata-i18n.md).

## Catalog compiler {#catalog-compiler}

The compiler imports neither package it writes for, so it builds and runs
against an empty catalog directory: no bootstrap cycle, and no kapi binary in
the loop. It rewrites a catalog only when the bytes change, so a repeat run
invalidates nothing.

Compilation is a **build prerequisite**, not a step someone remembers: the embed
directive resolves at compile time, so the catalog target runs ahead of every
target that builds, tests, vets or lints the affected packages, and a build that
skipped it fails on the embed rather than silently shipping English.

## Scope boundaries {#scope-boundaries}

The MO writer does not flatten placeholder runs. Metadata strings are plain
text, so placeholder handling would be dead code; revisit if a metadata surface
grows interpolation.

The desktop backend's raw schema accessor, which returns unprocessed JSON to
preserve schema extensions, is not translated at that path; the tool palette
reads the listing endpoint, which is.
