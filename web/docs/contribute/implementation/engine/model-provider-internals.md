---
sidebar_position: 18
id: model-provider-internals
title: "Model provider internals (providers/ai, providers/mt)"
description: The model catalog checks, the parameters an OpenAI endpoint rejects, the block-by-block and batched paths of the translate tool, the steps of the MT translate tool, why the credential resolver clears the endpoint, and where the app config file is read from.
keywords: [model catalog, modelcheck, translate tool, batching, MTTranslateTool, credentials, base_url, app config, implementation note]
architecture: ../../architecture/engine/model-providers.md
---

# Model provider internals

Implements [Model and translation providers](../../architecture/engine/model-providers.md).

## Catalog validation {#catalog-validation}

**Catalog validation.** `make check-models` (`scripts/modelcheck`) lists the
models each provider serves. It reports catalogued models that the provider
does not serve. With `-candidates`, it also reports available models that are
missing from the catalog.

This live check needs provider credentials, so it runs manually or on a
schedule. A rate-limited provider must never be mistaken for a retired one.
The [batch eval](../multilingual/prompts-and-batching.md#batch-eval-record)
guards against the same false-cliff trap.

The check that needs no key verifies that every published price belongs to a
catalogued model. It is an ordinary unit test and runs in `make test`. The
`/models` page is generated from the catalog and checked by
`make check-reference-docs`, so it cannot describe a model that is missing
from the catalog.

## Parameters an OpenAI endpoint rejects {#rejected-parameters}

The OpenAI and the Azure OpenAI provider share one request path
(`providers/ai/openai_chat.go`). They differ in the address and the sign-in. Only the
OpenAI provider sends a reasoning effort, because the API version that the Azure
provider uses has no such parameter.

Reasoning models accept `max_completion_tokens` and reject `max_tokens`, while many
other endpoints accept only `max_tokens`. OpenAI's own address gets the first form, and
every other address gets the second. When an endpoint returns a 400 error that has the
name of a parameter in `param`, the provider repeats the request once in the other
form, or without the parameter for `temperature` and `reasoning_effort`. It keeps that
form for its later requests. A request with two rejected parameters fails, and the next
request succeeds.

`max_completion_tokens` limits the reasoning and the reply together, so the provider
adds room for the reasoning. An Azure deployment can have a name that is not in the
catalog. After it has rejected `max_tokens`, its limit is `NonStreamingMaxOutputTokens`.

## Media resolution {#media-resolution}

`providers/ai/content.go` defines the provider's ordered message parts.
`resolveMediaBytes` reads inline or deferred content through `Media.Bytes`
first. If no content is attached, the resolver can read a local URI. A
blob key alone or a remote URI alone cannot supply bytes to this helper.
Resolve the blob before the call or use a provider that accepts the URL.
Materializing a part reads its bytes into memory, so select the needed
slice first.

## The translate tool's two paths {#the-translate-tools-two-paths}

The block-by-block path makes one `Translate()` call per translatable Block.
Under a session it uses the sequential skip-and-hydrate path. It reads any
existing overlay, skips Blocks that are already translated, and writes the
result back.

The batched path groups the translatable Blocks while it reads the input, and
translates each group in a single `ChatStructured()` call. It writes the Parts
downstream in their original order, as soon as each and every Part before it are
finished. If an entry is missing from the structured response, the tool translates
that block with an individual call. The batched path uses the same session overlay
cache. A cached Block joins no group, and each new translation is written as an
overlay as soon as it is finished
([grouping](../multilingual/prompts-and-batching.md#grouping)).

## The MT translate tool {#the-mt-translate-tool}

The pipeline calls an MT engine through `MTTranslateTool`
(`core/mt/tools/translate.go`). The tool embeds `BaseTool`
([the tool system](../../architecture/engine/tool-system.md)) and sets `Produce`:

1. Receive a `*Part` from the input channel.
2. Extract translatable Blocks.
3. Skip non-translatable blocks (`Translatable == false`) and blocks that already
   have a target for the configured locale.
4. Call `provider.Translate()` with the block's source text.
5. Set the translation on the block's target locale.
6. Pass the updated Part downstream.

The tool only writes the target, so the source stays read-only by
construction. The LLM translate path works the same way.

## Why the resolver clears the endpoint {#why-the-resolver-clears-the-endpoint}

The resolver enforces this, and the tool's struct tags do not, because the two
kinds of tag have different effects. `schema:"-"` keeps a field off the CLI and
out of the generated form. `core/schema.ApplyConfig`, however, is a plain JSON
round-trip. A step's config map sets every field that has a `json` tag,
whatever its `schema` tag contains. Hiding a field from the form only affects
presentation. Stopping a `kapi.yaml` from setting the field needs separate code.

## The app config file {#the-app-config-file}

The app config file path is fixed to `config.GlobalConfigFilePath()`, the same
function the writers use. kapi never resolves it through a search path. A
`kapi.yaml` is project configuration, and app config is per-machine, so the working
directory is never a config location. The project manifest of a kapi project is also named
`kapi.yaml`. If a search path included the working directory, kapi would load
the *project manifest* as the app config inside any project, and every stored default
would read as empty.

kapi reads `$HOME/.config/kapi/kapi.yaml` and `/etc/kapi/kapi.yaml` as
lower-precedence layers beneath the fixed file, so a hand-written config works.
On Linux the first of those *is* the fixed path, because `os.UserConfigDir`
follows XDG. On macOS `os.UserConfigDir` resolves to
`~/Library/Application Support`, so the two paths differ.
