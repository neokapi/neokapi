---
sidebar_position: 2
title: "MCP Tools Reference"
description: "Where the kapi MCP server's tool handlers are, how a tool is registered with the server, how the surface is curated into sets, and what shape a result takes. The tool list itself is generated onto the MCP reference page."
keywords: [MCP tools, kapi mcp, tool handlers, JSON-RPC, MCP server, implementation note, neokapi]
architecture: ../../architecture/surfaces/agent-surfaces.md
---

# MCP Tools Reference

Implements [Agent surfaces: MCP and skills](../../architecture/surfaces/agent-surfaces.md).

**The tool list is generated.** A running server generates the tool names,
descriptions, input schemas, the surface of each tool, and the resource
addresses it serves reads from. They are published on
[the MCP reference page](/reference/mcp). A CI drift gate keeps that page in
step with the server. This note covers what a generated table cannot show:
where the handlers are and how a tool gets registered.

## How a tool is registered with the server {#how-a-tool-reaches-the-server}

`kapi mcp` (`cli/mcp.go`) starts an `mcp.Server` over stdio and calls
`host.ApplyMCPToolFactories`. Every factory registered through
`host.RegisterMCPToolFactory` (`host/mcpregistry.go`) is invoked with the
server and the `*host.App`, and adds its tools. Registration happens in
`init()`, so linking a package exposes its tools. For this reason the kapi
porcelain is in an importable package and not in `package main`.

`App.MCPSurface` is set from the `--tools`, `--all-tools`, `--all-flows` and
`--all` flags and never from the environment, because the surface depends on
how the server was started. The factories read `AllTools` and `AllFlows` to
determine what to add. `Sets` is the tool-set selection. After every factory has
run, `ApplyMCPToolFactories` removes each tool and resource template whose set
is not selected. The sets are one table, `mcpToolSets` in `host/mcp_sets.go`.
A tool on no list (a widened registry tool, a flow verb, a plugin's tool) is
served whichever sets are selected. `ParseMCPToolSets` reads the flag and
serves `writing` when the flag is absent. `MCPInstructionsFor` sends the
server's instructions only when the writing set is served, because the
instructions refer to its tools.
The surface snapshot test (`kapi/cmd/kapi/mcp_snapshot_test.go`) fails when a
tool on the default server belongs to no set.
`App.ResolveMCPProject` accepts `-p` / `--project` through the CLI's project
flag convention and otherwise runs the shared upward walk. `KAPI_NO_PROJECT=1`
disables implicit discovery, but an explicit project manifest still takes precedence.
The resolver stores the exact path of the project manifest and source language before it serves
tools. If the project fails to load, it returns an error. `check_file` and a
scoped `check_text` pass that path into their synthetic host commands. Profile
and terms resolution therefore uses the bound project even when implicit
discovery is disabled. Custom project manifest filenames are kept as they are.

The `context://` resources, `context_read` and `context_search` also use the server's bound
project manifest. Resource locations resolve relative to that project manifest's root, including
when the server runs from a subdirectory or outside the project. Explicit
standalone store inputs on `context_search` still override `kapi.yaml`.

`check_text.context_path` sets a project-relative destination. The file need
not exist yet. The tool resolves the destination's voice channel and terms
without extracting a file. The path requires a bound project and cannot be
combined with `profile_file` or `profile_pack`. Unscoped snippets can still use
those explicit profile options. An invalid path or a context-resolution error
fails the operation. The tool never drops the requested scope silently.

A scoped draft report keeps `target.kind: "text"` and records the destination in
`target.context_path`. Its findings and analyzer entries have no file location,
because they describe the supplied snippet. `check_file` is the post-save check
for document extraction, structure and block locations.

`check_file` with `diff` (unified diff text) or `diff_against` (a git revision)
runs the same diff-scoped check as `kapi check --diff-file` and
`--diff-against`, through `runDiffCheck` in `host/check_diff.go`. With a diff,
`file` is optional and narrows the scope, and the report includes `scope`.
Voice resolves per changed file unless the call sets a profile. `target` and
`validate` are rejected with a diff.

For project-scoped `check_file`, omit `profile_file` and `profile_pack` so the
file's voice channel resolves from the project. Either explicit option replaces
that voice selection. Loading the project's profile YAML directly skips the
file's channel. Project terms still resolve for the file. Record the arguments
and `execution.contexts` when you assess check coverage. Context entries record
the effective voice selection, the loaded profile source, the project profile
and channel, and whether terms were supplied. A file-scoped voice resolution
returns the composed profile and its metadata together, and the check uses that
same profile. Explicit overrides are marked `override` and have no inferred
project channel. Terms resolve independently of a voice override. The tool name
alone does not show which voice applied to the check.

The canonical CLI/MCP check report includes optional `execution.analyzers` and
phase timings. An absent inventory means unreported coverage. Applicable
semantic guidance has an explicit `unsupported` entry in a deterministic run.
You cannot infer its presence from the score. When requested analysis or
context fails, the tool returns the existing operation-error transport. See the
[checks documentation](/framework/checks)
for analyzer scope and timing boundaries.

| Handlers | Where |
| --- | --- |
| `context_search`, `context_read`, the `context://` resources | `host/mcp_context.go` |
| `context_note`, `context_session_summary` | `host/mcp_grow.go` (each wraps host calls in `host/contextops.go`) |
| `up`, `up_plan` | `host/mcp_up.go` |
| `check_text`, `check_file` | `host/mcp_check.go` |
| `read_blocks`, `apply_edits`, `describe_format` | `host/mcp_edit.go`, over the change service `App.ChangeService` builds (`host/changes.go`) |
| `stats` | `host/mcp_stats.go` |
| `voice_check`, `voice_rewrite` | `host/mcp_voice.go` |
| Curated framework tools (`translate`, `term-check`, `redact`) | `host/mcp_tools.go` |
| `detect_format`, the listing and flow verbs | `kapi/mcptools/tools.go` |
| `review_queue`, `review_block` | `kapi/mcptools/review.go`, with the read in `host/reviewblock.go` |

## Curation {#curation}

`host/mcp_tools.go` projects registry tools into MCP tools by rendering their
`ComponentSchema` as the input schema, plus a required `text` and an optional
`target_lang`. By default, the server lists only the tools in
`agentFacingTools`.

Most of the unfiltered surface was written as pipeline steps, with no assistant
in mind. Tools with a porcelain equivalent are left out on purpose too. With two
names for one job, a caller often picks the wrong one. `up` already runs
`recycle` and `diff-leverage` for you.

`neverAgentFacing` is stricter. `external-command` and `script` execute
caller-supplied commands and JavaScript, so the server withholds them even under
`--all-tools`. Showing every tool and letting a caller run arbitrary code are
separate choices. If one flag covered both, a request for every tool would also
allow arbitrary code without a notice. `host/mcp_tools_curation_test.go`
asserts this.

## Resources {#resources-as-well-as-tools}

`registerContextResources` (`host/mcp_context.go`) registers the two
`context://` addresses as **resource templates**, with one handler for both.
The handler reads the address form from the URI itself, so dispatch never
depends on which template the SDK matched. Both templates match
`context://profile/x`, so a template-based dispatch would pick one arbitrarily.

A client lists no resources from a template, so an agent that works from its
tool list never finds these addresses. `context_read` provides the same read as
a tool. Its handler builds the `context://<path>` URI from `path`, `format` and
`project` and returns exactly the text the resource returns.

The handler splits the URI by hand instead of with `url.Parse`. Under
`context://`, `url.Parse` would read the first path segment as an authority and
lowercase it. That would silently rename a location on a case-sensitive
filesystem.

Surface widening does not apply to resources. `--all-tools` and `--all-flows`
control which tools a caller may *run*. They do not control what it may *read*.
The tool sets do control reads. The two templates belong to the writing set, so
a server without that set serves no `context://` read.

## Result shapes {#result-shapes}

Handlers return typed Go structs, which the SDK serializes into the result's
`structuredContent` and mirrors as JSON text content. The struct is the schema,
so read the struct for the exact shape.

| Result | Type |
| --- | --- |
| `read_blocks` | `change.Page` |
| `apply_edits` | `change.Result`, a `kapi.change-result/v1` document |
| `describe_format` | `change.Description` |
| `detect_format` | `mcptools.DetectFormatOutput` |
| `run_flow`, `pseudo_translate` | `mcptools.RunFlowOutput` |
| `list_formats`, `list_flows`, `list_tools` | `mcptools.ListFormatsOutput`, `ListFlowsOutput`, `ListToolsOutput` |
| Review tools | `mcptools.ReviewQueueOutput` (each row with the `ref` that review_block takes), `mcptools.ReviewBlockOutput` (the `ref` and `rev` of the edition under review and, under `block`, the `host.ReviewUnitInfo` with its review context) |
| `check_text`, `check_file` | a `kapi.check/v2` Report; see [the JSON contract](/reference/cli-contract) |
| `context_note` | `host.contextRecordOutput`: the operation id, its kind (`observe`, `correct` or `withdraw`) and status (`suggested` or `contested`, with `contested_by` identifying the other side), the session, what was recorded, the command that reviews it, and what happens to it next |
| `context_session_summary` | `host.contextSessionOutput`: the counts `observed`, `corrected`, `suggested`, `contested`, `established`, `withdrawn`, `dropped` and `reset`; the Stop hook's outcomes `checked`, `failing`, `caught` and `files`, read through `host.SessionOutcomes` and present at zero; the sentence to end a report on; and the `kapi context review --session <id>` command a person uses to review the session's suggestions. With no `session`, `host.App.LatestContextSession` picks the session with the project's latest check run (`contextop.KindCheck`). If there is none, it picks the session that recorded last in any operation. `chosen` identifies that session, the rule that applied and when it last recorded. For a log with no session, the result contains `report` alone |
| `stats` | the same document `kapi inspect --stats --json` emits |
| A curated framework tool | `host.frameworkToolOutput`: target translations, rewritten source, properties, overlays, and annotations for the one processed block |

`read_blocks`, `apply_edits` and `describe_format` build their results
themselves instead of using the SDK's typed path. Each result is encoded once,
with HTML escaping off, and set as both the structured content and the text
content. The `<x id="…"/>` placeholders in a block's text therefore reach the
client as written. `read_blocks` and `describe_format` declare their output
schemas as envelopes (`readBlocksOutputSchema`, `describeFormatOutputSchema`),
because the run model nests and the tool descriptions refer to a page's fields.
`apply_edits` declares the generated result schema,
`changeschema.ResultSchema()`.

`apply_edits` registers through `Server.AddTool` and reads the raw arguments.
Its input schema is `changeschema.Schema()` with `project` added; the handler
removes `project` and decodes the rest with `change.Decode`. A change set that
does not decode is rejected with the contract's `invalid` code and the JSON
pointer of the error, instead of the SDK's validation message. The actor is the
calling agent: kind `agent`, the client's `initialize` name, and
`MCPSessionID()`. A rejected or partial change set returns an error result that
contains the `kapi.change-result/v1` result. Some rejections have no operation
to attach to, such as a change set that does not decode or a read the service
rejects. These return an error result with `change.ErrorResult`: the same
result with `status: "refused"`, `record: null`, empty `docs` and `ops`, and
`error` with the reason. After a change set is applied, the handler collects
the wording that each applied `set_content` and `replace_text` wrote into a
document's own edition, under the canonical reference in the result. It passes
that wording to `noteAgentEdits` (`host/contextusage.go`). Translated wording is
left out, because the preferred form in a suggestion is source-language
wording.

Each call builds the change service for its project (`mcpChangeService`). It
uses `kapi.yaml` that the `project` argument resolves to. Without one, it uses
`kapi.yaml` the server started with. Without either, it uses no `kapi.yaml`, and the
documents are those under the server's working directory. The service takes the
call's source language from `mcpCallSourceLocale`. That function loads
`kapi.yaml` and ranks it against the language given when the server started. Every
host function that resolves a project rewrites `App.SourceLang`, so the service
does not use it.

Building the service reads `kapi.yaml` and writes nothing. A reference to a
source file resolves through `ProjectContext.ResolvePaths` alone. The content
patterns are expanded only for a reference without a source file (the file of a
translation). The project's state directory is created at the first commit.
`review_block` reads the block through the same service, in the project's own
source language. It reports the canonical reference and the revision of the
edition under review. It then returns `ReviewUnitWithContext`, which addresses
the block by the file that `kapi.yaml` writes that edition to.

A pre-review is stored through `RecordAIReviews`, under `agent/<client>`. It
requires a score. If the review queue has no row for the pre-review, it is
rejected as `not_found` after the content beside it was written. The change set
is then `partial`.

The tool sets are `mcpToolSets` in `host/mcp_sets.go`. `pruneMCPToolSets`
removes each tool that no selected set lists, so `apply_edits`, which the
writing and review sets both list, is served when either is.

## Surface stability {#the-surface-is-a-contract}

`kapi/cmd/kapi/mcp_snapshot_test.go` snapshots every tool name and input schema
to `testdata/mcp_tools.golden.json`, and every resource address and mime type to
`testdata/mcp_resources.golden.json`. Descriptions may change freely. Names,
input schemas and addresses may only be extended. Renaming a tool, removing one,
changing a field's type, or moving an address breaks agent integrations already
in use. Such a change needs an explicit decision: regenerate with
`KAPI_UPDATE_GOLDEN=1` and record the change in
[the CLI contract](/reference/cli-contract). A second test,
`TestMCPToolSurfaceExtendsFrozen`, compares the tools with
`testdata/mcp_tools.frozen.json`. That file was frozen with kapi.change/v1 for a
release and is never regenerated. The test allows a new tool and an extended
input schema. It fails on a removed or renamed tool or field, a changed type,
or a newly required field.
