---
sidebar_position: 4
title: "Metadata catalogs: compiler and scope"
description: "How the metadata catalog compiler runs in the build (no bootstrap cycle, rewrite only on change, ahead of every target that embeds a catalog), and the two paths intentionally left out of the translated surface."
architecture: ../../architecture/multilingual/metadata-i18n.md
keywords: [metadata i18n, MO catalog, catalog compiler, go:embed, implementation note]
---

# Metadata catalogs: compiler and scope

Implements [Metadata in other languages](../../architecture/multilingual/metadata-i18n.md).

## Catalog compiler {#catalog-compiler}

The compiler imports neither of the packages it writes catalogs for. It
therefore builds and runs against an empty catalog directory, with no bootstrap
cycle and no kapi binary involved. It rewrites a catalog only when the bytes
change, so a repeat run invalidates nothing.

Compilation is a **build prerequisite** that runs automatically. The embed
directive resolves at compile time, so the catalog target runs before every
target that builds, tests, vets or lints the affected packages. A build that
skips it fails on the embed, so it cannot silently ship English only.

## Scope boundaries {#scope-boundaries}

The MO writer does not flatten placeholder runs. Metadata strings are plain
text, so placeholder handling would be dead code. Revisit this if a metadata
surface adds interpolation.

The desktop backend's raw schema accessor returns unprocessed JSON to preserve
schema extensions. Its output is not translated. The tool palette reads the
listing endpoint, which is translated.
