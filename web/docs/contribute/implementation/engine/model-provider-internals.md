---
sidebar_position: 18
id: model-provider-internals
title: "Note: Model provider internals (providers/ai, providers/mt)"
description: The model catalog checks, the block-by-block and batched paths of the translate tool, the steps of the MT translate tool, why the credential resolver clears the endpoint, and where the app config file is read from.
keywords: [model catalog, modelcheck, translate tool, batching, MTTranslateTool, credentials, base_url, app config, implementation note]
architecture: ../../architecture/engine/model-providers.md
---

# Model provider internals

Implements [Model and translation providers](../../architecture/engine/model-providers.md).

## Catalog validation {#catalog-validation}

**Catalog validation.** `make check-models` (`scripts/modelcheck`) lists each
provider's available models and reports catalogued models that the provider does
not serve. With `-candidates`, it also reports available models missing from the catalog. The
live half needs provider credentials and stays a manual or scheduled tool: a
rate-limited provider must never be mistaken for a retired one, the same
false-cliff trap the [batch eval](/batch-eval) guards against. The keyless half
(every published price must be for a catalogued model) is an ordinary unit test,
so it runs in `make test`. The `/models` page is generated from the catalog and
gated by `make check-reference-docs`, so it cannot describe a model missing from the
catalog.

## The translate tool's two paths {#the-translate-tools-two-paths}

The block-by-block path drives one `Translate()` call per translatable Block;
under a session it uses the sequential skip-and-hydrate path, reading an existing
overlay to skip already-translated Blocks and writing the result back. The
batched path drains the input Parts, selects the translatable Blocks, groups them,
and translates each group in a single `ChatStructured()` call, then writes all
Parts downstream in their original order; entries missing from the structured
response fall back to individual per-block calls. The batched path honours the
same session overlay cache, pre-filtering cached Blocks and writing overlays on
the way out.

## The MT translate tool {#the-mt-translate-tool}

An MT engine is called from the pipeline through `MTTranslateTool`
(`core/mt/tools/translate.go`), which embeds `BaseTool`
([the tool system](../../architecture/engine/tool-system.md)) and sets `Produce`:

1. Receive a `*Part` from the input channel.
2. Extract translatable Blocks.
3. Skip non-translatable blocks (`Translatable == false`) and blocks that already
   have a target for the configured locale.
4. Call `provider.Translate()` with the block's source text.
5. Set the translation on the block's target locale.
6. Pass the updated Part downstream.

Because the tool only ever writes the target, source stays read-only by
construction, exactly like the LLM translate path.

## Why the resolver clears the endpoint {#why-the-resolver-clears-the-endpoint}

This is enforced in the resolver rather than by the tool's struct tags, because
the two kinds of tag mean different things. `schema:"-"` keeps a field off the
CLI and out of the generated form, but `core/schema.ApplyConfig` is a plain JSON
round-trip: a step's config map sets every field with a `json` tag, whatever
its `schema` tag specifies. Hiding a field from the form is a presentation choice;
keeping a recipe out of it is a separate act.

## The app config file {#the-app-config-file}

The app config file is pinned to `config.GlobalConfigFilePath()` (the same
function the writers use), and never resolved through a search path. A recipe is
project configuration and app config is per-machine, so the working directory is
not a config location: a search path reaching it would load the *recipe* as the
app config inside any project, since a kapi project's recipe is also named
`kapi.yaml`, and every stored default would read as empty.

`$HOME/.config/kapi/kapi.yaml` and `/etc/kapi/kapi.yaml` are read as
lower-precedence layers beneath the pinned file, so a hand-written config works.
On Linux the first of those *is* the pinned path, since `os.UserConfigDir`
honours XDG; on macOS it resolves to `~/Library/Application Support`, which is
why the two differ at all.
