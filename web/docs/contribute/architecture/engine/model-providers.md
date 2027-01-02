---
id: model-providers
sidebar_position: 7
title: "Model and translation providers"
description: "Language models plug in through an LLMProvider interface in providers/ai, and machine-translation engines through a smaller MTProvider interface in providers/mt. Ordinary tools call both, and both use one credential resolver."
keywords: [neokapi, architecture decision, LLMProvider, MTProvider, model catalog, multimodal, streaming, credentials, batching, providers]
---

import { PipelineDiagram } from "@neokapi/docs-shared";

# Model and translation providers

## Summary {#summary}

The framework's tools use two provider interfaces, in two packages:
`providers/ai` (package `aiprovider`) for language models, and `providers/mt`
(package `mtprovider`) for machine-translation engines. Both use the same
calling tools, the same credential resolver, and the same registration
pattern. Their interfaces differ in size, because tools use an LLM and an MT
engine for different tasks.

`LLMProvider` supports translation, chat, and structured output constrained by
a schema. Its messages are **multimodal**: content is an ordered list of text,
image, audio, or video parts. An optional streaming extension reports live
thinking progress. `MTProvider` has one method: plain text in, plain text out.
The framework includes built-in LLM backends and **no** classic MT engines.
The translation core is built around LLMs. MT engines come from plugins that
register a config factory. On the CLI there is one `translate` command for
every backend, selected with `--provider`, and one `qa` command. Its `--mode`
selects the rule checks or the AI review.

## Context {#context}

Modern language models translate, review, and extract terms well. A separate
service for them would lose the composability of the streaming pipeline.
Model-backed tools should run in the same flow as memory reuse, term
enforcement, and checks.

Model APIs have practical limits: rate limits, cost per token, transient
failures, and variable latency. The framework keeps the provider interface thin.
The calling tool sets how much work goes into one request and how many requests
run in parallel. Orchestration at workspace scale (asynchronous job queues,
multi-tenant quotas) belongs to a platform layer and stays out of the framework
primitives.

Providers also use different mechanisms for structured output. Some use a
`response_format` or `output_config.format` JSON schema, some a `format: json`
switch, and some a response-schema hint. They also accept different parts of
JSON Schema, so a provider adapts the schema it is given to the rules of its API.
One interface must hide these details and give tools a predictable contract.

Machine translation has a different shape. An MT engine is a deterministic
translation service with a minimal interface (source text, source locale,
target locale, translated text). It has no concept of terminology context,
format hints, or surrounding blocks. If both went through `LLMProvider`, MT
would receive parameters it cannot use, and the difference would be hidden.

## Decision {#decision}

### The LLM provider interface {#the-llm-provider-interface}

```go
type LLMProvider interface {
    Name() ProviderID
    InputModalities() []Modality // non-text inputs accepted; text always
    Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error)
    Chat(ctx context.Context, messages []Message) (*ChatResponse, error)
    ChatStructured(ctx context.Context, messages []Message,
        schema JSONSchema) (*ChatResponse, error)
    Close() error
}
```

`ChatStructured` extends `Chat` with a JSON Schema constraint, so the provider
must return structured output. The `JSONSchema` type has `Name`,
`Description`, `Schema`, and a `Strict` flag for providers that support strict
validation.

Provider configuration comes from a schema. `schema.FromStruct()` generates CLI
flags from the fields in a model-backed tool's config, so you do not register
flags by hand ([the tool system](tool-system.md)).

#### Multimodal content {#multimodal-content}

The [message contract](https://github.com/neokapi/neokapi/blob/main/providers/ai/provider.go)
contains a role and an ordered sequence of `ContentPart` values. A message
from a prompt builder can also include `Sections`, which record where the text
came from. Providers send the parts. The sections stay with the caller.

A part contains text or a reference to image, audio or video content.
A provider that needs bytes requires a readable payload. A caller with
only a blob key must materialize the slice before the call. See
[media resolution](../../implementation/engine/model-provider-internals.md#media-resolution).

A text-only message is a single `text` part. Translation, check, and term tools
use the interface with no media parts, so the common path has no media
overhead. Image, audio, and video parts bring a Block's media anchor into the
prompt. The multimodal refinement tier sends these parts
([Multimodal content](../multilingual/multimodal-content.md)).

Backends accept different input modalities. `InputModalities()` reports which
ones a provider accepts. `Modality` is the image/audio/video subset of
`ContentKind`, and text is always accepted. A caller picks a provider that
fits before the call, and does not find the limit at call time. The current set
for each provider is on the generated [AI Models reference](/models).

#### Built-in LLM providers {#built-in-llm-providers}

The framework registers backends for Anthropic, OpenAI, Azure OpenAI, Gemini,
and Ollama. It also registers two providers that use no network. A mock
provider supports deterministic tests. A `demo` provider returns sample output,
so the browser playground can run model-backed commands with no API keys. A
`claude-code` provider runs prompts through a locally installed Claude Code
CLI. It bills the user's subscription instead of an API key. It needs no key,
but it is not local, because content still goes to the vendor.

Ollama is the on-device backend. It drives a local runtime over HTTP with no
key, and you manage it with `kapi models ollama`. `aiprovider.IsLocalProvider`
is set at *registration*, and there is no hardcoded list. A provider sets it
when it registers, so plugin-registered providers mark themselves local the
same way the built-ins do. The transformer placement pass
([the tool system](tool-system.md)) can then remove the remote-egress effect for
them.

Cost is also a registration property. A provider that simulates its replies in
process and reaches no network (`pseudo-ai`, `demo`) registers as free, and
`aiprovider.IsMetered` returns false for it. A provider that can reach an
endpoint is metered. Ollama is metered too: it takes any base URL, and the cap
also bounds abuse of a host's workers. A host that counts AI spend against a
usage cap or a credit balance reads this property in both places. It does not
record a free provider's tokens, and it does not reject its calls when the cap
is spent. A provider that declares nothing, or an unregistered id, is metered.

Plugins register more providers at runtime. The current provider set is
whatever `aiprovider.Providers()` returns. It appears as the `provider` option
in the [`translate` reference](/reference/tools/translate). This page does not
list default models, because they change with every model generation. The
model catalog, below, lists them.

Each provider takes a `Config` struct with API key, base URL, model name, and
generation parameters. Azure also accepts a `TokenProvider` function for
passwordless access through Managed Identity.

#### The model catalog {#the-model-catalog}

One file describes the models kapi supports: `providers/ai/models.json`. It is
a curated catalog, embedded into the framework and read as
`aiprovider.Models()`. It is the single source of truth, and everything else
is derived from it.

**Why data, and why curated.** The catalog replaces model knowledge spread
across a default-model constant per provider, a prefix-to-ceilings map, and a
separate price table. None of those showed what users need to know: *is this
model current, superseded, or retired, and since when?* The catalog stores the
defaults and the ceilings as well as the lifecycle. `LimitsForModel` resolves
through it, and a test checks that every provider default is in the catalog and
marked as that provider's default. The catalog is **data** because a model list
hardcoded in Go goes stale without notice. It is **curated** because vendor
APIs return only a flat list of the ids live today. They do not report when a
model entered neokapi, what replaced it, or when it retires. Those are facts
about *our* support. Only a person, or an agent reading a model card, can
supply them.

**Each entry** contains the model's provider, label, aliases, output and
context ceilings, and its lifecycle: `status` (`active` | `superseded`),
`introduced`, `superseded_by`, and `retirement_date`. There is no `retired`
status. When the provider stops serving a model, it is **removed** from the
catalog and not kept as a tombstone. The catalog is the list of models kapi
supports, and kapi cannot support a model that no longer runs. A planned
*future* retirement is a date on a live entry, shown as a warning. A model can
be one provider's current default and superseded elsewhere. The catalog
records that case as it is, and both `kapi models list` and the `/models` page
show it.

**Reasoning effort.** Some models reason before they reply, and the provider
bills the reasoning as output. An entry can have a `reasoning_effort`, one of the
values that its provider lists for the model. kapi then sends it with each
request to that model. An entry without one leaves the effort to the provider,
which is the case for a model whose results at another effort have not been
compared. `Config.ReasoningEffort` overrides the entry for one provider instance.
The effort is not a part of the reuse key, so a new value drafts nothing again.
OpenAI is the only provider that takes the effort from here. Where a provider
reports the reasoning tokens of a reply, `TokenUsage.ReasoningTokens` contains
them. They are a part of the output tokens.

**Recommended vs known.** The catalog describes models and is not an
allowlist. kapi never rejects a model the catalog does not list. It sends the
string to the provider API as given, and `LimitsForModel` falls back to a
conservative batch size until an entry exists. The catalog therefore serves two
audiences, and a `recommended` flag (absent = yes) separates them. The flag is
true for the models most projects should use. It is false for a model that is
fully supported but a poor default: capable but expensive, more than faithful
content work needs, or tuned for a different task. A non-recommended model
keeps its ceilings and you can still call it by name. It is listed under
"Advanced" on the `/models` page, outside the primary list. The page sorts
models as Recommended → Advanced → Legacy (superseded). An *active default*
can never be non-recommended, and a test enforces this.

**Catalog validation.** A check reports catalogued models that a provider has
stopped serving. On request, it also reports served models missing from the
catalog. The `/models` page is generated from the catalog and cannot describe
a model missing from it ([the checks](../../implementation/engine/model-provider-internals.md#catalog-validation)).

#### StreamingLLMProvider {#streamingllmprovider}

An optional extension interface reports live progress events for providers
that support them:

```go
type StreamingLLMProvider interface {
    LLMProvider
    ChatStream(ctx context.Context, messages []Message,
        onEvent func(ChatStreamEvent)) (*ChatResponse, error)
    ChatStructuredStream(ctx context.Context, messages []Message,
        schema JSONSchema, onEvent func(ChatStreamEvent)) (*ChatResponse, error)
}

type ChatStreamEvent struct {
    Type    StreamEventType // thinking | content | done
    Content string          // text chunk (thinking summary or output content)
    Usage   TokenUsage      // cumulative usage; populated on done
    Model   string          // model name; populated on done
}
```

The streaming methods send progress events through an `onEvent` callback and
return the final aggregated `*ChatResponse`. They do not expose a channel. UIs
and CLI tools can display progress from providers that support it.
Callbacks run synchronously and must return promptly. You
can still use a provider that does not implement `StreamingLLMProvider`.
Callers that need streaming check for the extension with a type assertion.

#### Concurrency model {#concurrency-model}

Model-backed tools call the provider directly: `Translate()` for a single
block, `ChatStructured()` for a batch. The framework has no worker pool, rate
limiter, or circuit breaker between them. Throughput depends on the tool's own
configuration. `translate` (`core/ai/tools/translate.go`) shows how:

- **A batching mode instead of a fixed number.** The user-facing setting is
  `--batching`, with two values. `auto`, the default, lets a packer size
  batches to fit the model's context and output ceilings from the catalog.
  `single` sends one block per call. An explicit `batch_size` in a flow step's
  config overrides both.
- **Two automatic switches to one block per call.** A *local* provider always
  uses `single`. A small on-device model often ignores the "return JSON"
  instruction and emits plain numbered text, and a very large prompt is a slow
  generation with no intermediate feedback. Do-not-translate enforcement and a
  `keep_span` rule also force `single`. Each protected span is masked with a
  sentinel that must survive one generation intact, and the batch path cannot
  track that for each span.
- **Bounded parallelism.** At most `BatchConcurrency` (default 1) calls for a
  document run at once.

Under a session, both the block-by-block path and the batched path skip Blocks
that an earlier run already translated. Both write each result back as an
overlay as soon as it is finished. The batched path writes all Parts downstream in their original order
([the two paths](../../implementation/engine/model-provider-internals.md#the-translate-tools-two-paths)).

Streaming mode is independent of this. When the provider implements
`StreamingLLMProvider` and the caller supplies a progress callback, the tool
sends calls through the streaming methods to show live thinking summaries.
Each provider implementation and its SDK handle transient failures (retry,
backoff). The framework sets no common retry policy.

The framework does add observation. `aiprovider.Traced` wraps a provider so
that each call opens one span on the observation interface
([the processing engine](processing-engine.md#observation-seam)) with GenAI attribute names.
The span records the model, token usage with the reasoning tokens, cost and truncation. It never records
prompt content. A host that needs a circuit breaker or a budget wraps the
provider outside the framework. Tracing goes outside the breaker, so a rejected
call is still measured.

This batching inside a tool is separate from the `ParallelBlockTool`
concurrency in [the processing engine](processing-engine.md). `ParallelBlockTool`
dispatches Parts in parallel across the pipeline. It does not group Blocks into
a single API call. Prompt construction and the structured batch contract are
described in [Prompts and batching](../multilingual/prompts-and-batching.md).

### The MT provider interface {#the-mt-provider-interface}

```go
type MTProvider interface {
    Name() ProviderID
    Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error)
    Close() error
}

type TranslateRequest struct {
    Source       string
    SourceLocale model.LocaleID
    TargetLocale model.LocaleID
}

type TranslateResponse struct {
    Translation string
}
```

The interface is minimal. It has one method, plain text in and out.
`LLMProvider` has translate, chat, structured chat, and a modality declaration.

**The framework includes no classic MT engines.** The translation core is
built around LLMs, and the only built-in `MTProvider` is the offline `demo`
provider. A plugin hosts each real MT engine. The plugin registers a
`ConfigFactory` with `mtprovider.RegisterConfigFactory(id, factory)` (and, for
an engine without credentials, a provider factory).
`mtprovider.NewProviderWithConfig(id, MTConfig{...})` builds an engine from a
generic config that includes credentials. The unified `translate` tool can
therefore build any registered engine from a flow or CLI config map without
any knowledge of it. `mttools.Providers` is the canonical list of engines you
can use through `kapi translate --provider <id>`. A plugin appends to it. That
makes the engine selectable and adds it to the tool's provider enum.

An MT provider converts locales from BCP-47 (the framework's canonical form) to
the codes it expects. It accepts a `BaseURL` for a self-hosted or
private-cloud endpoint. It returns structured errors that include the HTTP
status.

#### Pipeline integration {#pipeline-integration}

The pipeline calls an MT engine through `MTTranslateTool`. This tool embeds
`BaseTool` ([the tool system](tool-system.md)) and sets `Produce`. It skips
non-translatable blocks and blocks that already have a target for the
configured locale ([its steps](../../implementation/engine/model-provider-internals.md#the-mt-translate-tool)). The
tool only ever writes the target, so the source stays read-only by
construction, exactly as on the LLM translate path.

### Credential resolution {#credential-resolution}

Both provider families resolve credentials through one function,
`host/credentials.ResolveCredentials`. Highest precedence first:

1. A tool that does not declare `credentials` in `Requires` is returned
   unchanged.
2. An inline `api_key`: the `--api-key` flag, or a step's own config.
3. A saved credential selected with `--credential`.
4. Nothing at all, for a **keyless local provider** (Ollama, demo): a local run
   never fails because a saved credential is missing.
5. The provider's environment variable, injected as the API key.
6. Auto-detection from the store, when exactly one credential matches.

Keys never appear in flow definitions or project files.

**The endpoint is stored with the key.** `base_url` and the secret sent to it
belong together. kapi stores the endpoint with the credential (`kapi
credentials add --base-url`) and injects it during credential resolution. A
flow step's `config:` cannot set it. `ResolveCredentials` clears the key on the
way in, always, before every return. It sets the key again only from a
resolved credential.

**Custom endpoints.** A saved credential is the only way to set a custom
endpoint. The other ways to supply a key resolve before an endpoint could be
injected. An inline key returns at once. The environment fallback builds a
provider config that has no endpoint. A self-hosted endpoint combined with
`--api-key`, or with a provider environment variable set, therefore calls the
*public* host, whether or not a saved credential exists. This behaviour is
intended: the endpoint and the secret belong together, and only a saved
credential stores both. Users are likely to find it surprising, though, so
`kapi credentials add --base-url` mentions it, and
[Choose a translation provider](/kapi/recipes/choose-a-translation-provider)
describes it where a user chooses a provider.

The resolver enforces this. The tool's struct tags do not
([why](../../implementation/engine/model-provider-internals.md#why-the-resolver-clears-the-endpoint)).

### Default provider resolution {#default-provider-resolution}

*Which* provider a run uses when nothing specifies one is separate from *how it
authenticates*. It has exactly one resolver: `config.ResolveAIDefault`. It
returns the provider, the model, and **the source of the value** (`env` |
`config` | `none`). `config.SetAIDefault` and `config.ClearAIDefault` are the
matching single write path.

Precedence, for every step of every flow a run executes (`kapi up`, `kapi run`,
`kapi translate`, a `kapi.yaml` flow, a flow file and the built-in default alike):

1. a key the step's own `config:` sets,
2. the run flag (`--provider`, `--model`, `--credential`, `--api-key`,
   `--instruction`, `--context`, `--batching`),
3. the project manifest's tool presets, `defaults.locales.<lang>.tools` and then
   `defaults.tools`,
4. `KAPI_AI_PROVIDER` / `KAPI_AI_MODEL`, then the stored `ai.provider` /
   `ai.model`,
5. the tool's own default.

A step that sets its own provider keeps it, so a flow that compares two
providers still compares them. The run prints a note for each flag that a step
overrode with its own value. `host.seedRunConfig` applies the rule in one
place. `ResolveProjectFlow` and the flow of `kapi up` resolve through it. The
AI-setup check (`ProjectFlowNeedsAISetup`) uses the same run configuration, so
kapi never prompts you to set up a provider when you passed `--provider`. The
desktop passes no run flags. A run on the server uses the provider configured
for its workspace, so `kapi up` rejects a run flag there and suggests
`--local`.

There is one resolver instead of six places that read the setting. Six
separate readers gave no shared view of what was configured and where it came
from, so a scope bug in the reader went unnoticed in all of them at once. The
resolver reports the *source* with the value. A diagnostic can then point to
the file or environment variable to change, and does not just report that
nothing is configured.

The app config file has one fixed path and is never found through a search
path. A project manifest, also named `kapi.yaml`, is therefore never loaded as
the app config ([the paths](../../implementation/engine/model-provider-internals.md#the-app-config-file)).

### The tools that call them {#the-tools-that-call-them}

Both families enter the pipeline as ordinary tools
([the tool system](tool-system.md)). On the CLI, translation is a single
`translate` command for every backend, and quality is a single `qa` command.
You select the backend with `--provider`. The two provider interfaces stay
separate underneath. `review`, `term-extract`, `entity-extract`,
`voice-check`, `voice-infer`, and `media-refine` are the other model-backed
tools. The full list is in the [Tool Reference](/tools).

Because they are ordinary tools, they compose like any other:

<PipelineDiagram
  stages={[
    { label: "source", sub: "binding", role: "io" },
    { label: "recycle", sub: "memory", role: "translate" },
    { label: "translate", sub: "--provider", role: "translate" },
    { label: "review", role: "qa" },
    { label: "qa", role: "qa" },
    { label: "sink", sub: "binding", role: "io" },
  ]}
/>

- `recycle` fills exact and generalized matches from the content memory at
  almost no cost.
- `translate` translates the rest through the backend selected by
  `--provider`.
- `review` adds a review assessment as an annotation. It uses model reasoning
  with term and memory context and leaves the target unchanged.
- `qa` validates the result before it is written.

To switch backends, you change one `--provider` value. The rest of the flow
stays the same.

Model-backed tools receive terminology context from earlier stages: matched
terms and their preferred translations, identified entities with their
do-not-translate flags and locale formatting hints, and a separate
term-constraint section for the current Block's coordinates. Terminology is
therefore both a check after translation and a guide for the generation from
the start ([Terms](../context/terms.md)).

### Scope boundary {#scope-boundary}

The framework covers the provider interfaces and the pipeline tools that call
them. A platform layer handles server-side asynchronous job queues,
multi-tenant quota enforcement, rate-limit budgets, and translation
orchestration at workspace scale. It builds on these framework primitives.

## Consequences {#consequences}

- Translation is a pipeline tool inside the engine. It composes with all other
  tools without special orchestration.
- Order matters. Memory reuse before generation avoids translating exact
  matches again, which reduces cost.
- Term and entity context moves through the pipeline in overlays, so
  model-backed tools produce consistent terminology from the start.
- You tune throughput on the tool. A caller sets a batching mode and a batch
  concurrency, with no worker pool to configure. Where correctness and batch
  savings conflict, the two automatic switches favour correctness.
- `ChatStructured` gives tools a reliable JSON contract across providers with
  very different structured-output mechanisms.
- The provider abstraction supports cost choices: a local runtime for
  development, a hosted model for production, and an MT engine where the
  content does not need model-level context.
- The mock and demo providers make deterministic tests and a browser
  playground without keys possible, with no API calls.
- Azure Managed Identity removes API-key management for that deployment. The
  same interface still supports key-based auth elsewhere.
- MT engines stay out of the framework. The default binary therefore contains
  no vendor API clients or their credentials, and adding an engine is a plugin
  change that leaves the framework as it is.

## Related {#related}

- [The content model](../foundations/content-model.md): overlays on Blocks; the media anchor in a multimodal message
- [The processing engine](processing-engine.md): flow execution and `ParallelBlockTool`
- [The tool system](tool-system.md): the tool pattern, provider injection, and the remote-egress side effect
- [The plugin system](plugin-system.md): how a plugin registers a provider
- [Multimodal content](../multilingual/multimodal-content.md): the refinement tier that sends image, audio, and video parts
- [Prompts and batching](../multilingual/prompts-and-batching.md): prompt templates and the structured batch contract
- [Content memory](../context/content-memory.md): `recycle` runs before generation and supplies it with context
- [Terms](../context/terms.md): term context goes into the prompt and the post-check
- [The kapi CLI](../surfaces/kapi-cli.md): the credential store

## Implementation notes {#implementation-notes}

- [Model provider internals (providers/ai, providers/mt)](../../implementation/engine/model-provider-internals.md): catalog checks, the translate tool's paths, the MT tool, the endpoint rule and the app config file
