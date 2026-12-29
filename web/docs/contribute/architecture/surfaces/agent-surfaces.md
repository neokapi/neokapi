---
id: agent-surfaces
sidebar_position: 3
title: "Agent surfaces: MCP and skills"
description: "An AI assistant uses kapi in two ways: a shipped Agent Skill that runs the CLI, and a curated MCP server for clients without a shell. Content and asset edits are kapi.change/v1 change sets that the change service applies whole or not at all. You send them with kapi apply on the command line or apply_edits over MCP, where an agent reads blocks with read_blocks and records a pre-review as a decide operation with outcome prereview."
keywords: [neokapi, architecture decision, agent skill, SKILL.md, MCP, model context protocol, kapi apply, apply_edits, change set, hooks, progressive disclosure]
---

import { CycleDiagram } from "@neokapi/docs-shared";

# Agent surfaces: MCP and skills

## Summary {#summary}

An AI assistant uses kapi through two surfaces that share one implementation.
The **Agent Skill** is one short `SKILL.md`, with its source at
`host/skills/data/kapi/`. It describes, for an assistant that runs shell
commands, *when* to use kapi and *which* verb to run. `kapi help <topic>` prints
the reference files stored beside it. The **MCP server** (`kapi mcp`) serves
clients that call tools. It exposes a curated set of tools plus the `context://`
resource space. On both surfaces the work is split the same way: **the assistant
writes the content, and kapi supplies the context, applies edits through
format-aware writers, and runs the configured checks.** On the command line,
content and asset edits are applied through `kapi apply` as a kapi.change/v1
change set ([the change contract](../engine/the-change-contract.md)). The change
service applies this contract for every surface. On the MCP server, an agent
reads a document's blocks with `read_blocks` and sends the same change set with
`apply_edits`. A pre-review is a `decide` operation with outcome `prereview` in
such a change set. Only a person can make a review decision.

## Context {#context}

The assistant already writes the prose and the code. It does not have the
project's own context: what a thing is called here, what wording is approved,
and what tone applies at this location. It also cannot write an edit back into a
`.docx` or an XLIFF file without corrupting it. kapi provides both.

In the attended workflow, the assistant writes the text and uses scoped findings
to fix it. Format readers and writers determine the supported round-trip
behavior, and you can review the resulting diff. Provider tools also support
unattended work. A completed check gate covers its configured analyzers. If
applicable guidance needs semantic judgment and no analyzer implements it, the
report marks it as unassessed.

The integration must use little of the assistant's context. An assistant's
context is limited, and a document that describes every kapi command would leave
less room for the task. The skill therefore stays small. The assistant requests
reference topics from the binary only when the task matches.

## Decision {#decision}

### Skill layout and source location {#a-skill-is-a-directory-and-its-source-lives-beside-the-cli}

The source tree contains `SKILL.md` and a `references/` folder of topics. Its
file layout is in [the agent skill note](/contribute/implementation/surfaces/agent-skill#layout).

`SKILL.md` describes **four habits** for an assistant to keep during other work.
It follows the rules kapi writes into `AGENTS.md` and `CLAUDE.md`. It records
what the project does consistently while it reads the files. It records the
wording the person changes. It checks what it changed before it reports the work
done, and it reports what the session recorded. For the first habit, the
assistant queries kapi only for a file that no section covers, or for the full
answer, with `kapi context <path>` or `context_read`. Each of the other habits
is a CLI command and an MCP tool: `kapi context note` and `context_note` for
both kinds of recording, and `kapi check` then `kapi context log --session this`,
or `check_file` then `context_session_summary`. The skill teaches only the verbs
that `kapi context` lists for assistants. Review, reset and sync are for a
person. An assistant can at most suggest that the person run
`kapi context review`. One line links the edit topic, `references/edit.md`
(`kapi help edit`), for an assistant that is about to change content inside a
file. The edit guidance is therefore one step from the skill. In a plugin
install the references folder ships with the skill. Where `kapi init` writes
only `SKILL.md`, `kapi help edit` prints the topic. A last line states that
`kapi help` lists the topics for everything else. The recording habit also lists
what to record (names as written, the spelling variety, a word chosen over a
common alternative). It also lists what to leave alone (a word the project
writes two ways, an interface label, the wording of the task). An assistant that
runs kapi from the shell reads the skill and no tool description, so the skill
must contain this. The skill's description stays under the 1,024 characters that
agent hosts load at startup. `host/skills/skills_test.go` enforces both limits.

The references contain the task detail, one file per concern, and the binary
serves them. `kapi help <topic>` prints one. Links between references are
rewritten as the `kapi help` command that prints each target
([the kapi CLI](kapi-cli.md)). A reference therefore always matches the binary
the assistant is running. Terminology is covered inside the voice and translate
references and has no reference of its own. You apply a term while you write or
translate. It is not a separate task.

The `growing-context` reference covers routine observations and dedicated
context discovery. Both record suggestions for a person to review
([Context operations](../context/context-operations.md)). During initial discovery, the
assistant proposes context from the user's material. During a refresh, it
compares new material with existing context and proposes changes. The user can
keep individual suggestions in `kapi context review` or approve a prepared
change set with `kapi apply refresh.jsonl`.

The `i18n` concern has its own tree. `references/i18n.md` detects the stack and
points to the right file in `references/i18n/`. A machine-readable framework
registry (`frameworks.yaml`) drives this. It contains detection signals, catalog
layouts, kapi presets, and a maintenance-cost grade for each framework.

The source is in `host/skills/data` because the skill refers to specific commands
and flags. A verb change and its skill update are then one reviewed change, and
the reviewer sees both.

Skill content is **agent-actionable only**: when to trigger, which command to
run, and which mistake to avoid. Architecture and implementation belong in these
documents. They do not belong in a file that an assistant loads into a live
context window.

### Skill distribution {#the-skill-is-a-copy-never-a-second-tree}

Several build targets distribute copies of one source tree: the Claude Code
plugin bundle and its marketplace mirror, the portable skill collection, the
repository's own dogfood copy, and the copy embedded in the binary for
`kapi init` and `kapi help`. The targets are listed in
[the agent skill note](/contribute/implementation/surfaces/agent-skill#distribution).

A release can guarantee only the embedded copy. A plugin cannot pin a CLI
version. If a marketplace skill referred to an unreleased command, an
up-to-date plugin would fail against a released binary. The embedded copy is the
skill that the running binary was built with, so every command and flag it
mentions exists in that binary.

The marketplace and collection repos are **generated distribution artifacts**,
like a package-manager tap. Nobody edits them by hand. They are published on a
kapi release, and not on merge.

### Agent setup with `kapi init` {#kapi-init-wires-an-agent-up}

A project can have a voice, terms and a check gate before any assistant is
configured to use them. The rules files describe them in the `AGENTS.md` and
`CLAUDE.md` that an agent loads before it reads anything else
([below](#the-rules-files)). `kapi init` registers kapi in the configuration
files of each agent host. An agent opened in the project then finds kapi with
nothing else installed:

| Host | What is written | Convention |
| --- | --- | --- |
| Claude Code | `.mcp.json` (`mcpServers`), `.claude/skills/kapi/SKILL.md` | [project MCP file](https://code.claude.com/docs/en/mcp), [project skills](https://code.claude.com/docs/en/skills) |
| Cursor | `.cursor/mcp.json` (`mcpServers`) | [Cursor MCP](https://cursor.com/docs/context/mcp) |
| VS Code | `.vscode/mcp.json` (`servers`) | [MCP configuration reference](https://code.visualstudio.com/docs/agents/reference/mcp-configuration) |
| Codex | `.codex/config.toml` (`mcp_servers`, with `env_vars` listing the variables kapi resolves its roots from, `host.RootEnvVars`) | read after the person trusts the repository; Codex starts a stdio server with a fixed environment and forwards other variables only by name |
| Cross-client | `.agents/skills/kapi/SKILL.md` | [Agent Skills client guide](https://agentskills.io/client-implementation/adding-skills-support) |

Host configuration follows each client's documented format.
`host/agentwiring_test.go` verifies differences such as the `servers` and
`mcpServers` keys.

`kapi init` always sets up Claude Code. Its MCP file is at the project root and
kapi creates its skills directory, so there is nothing to detect. The other
hosts are set up when the project already has their directory. `--agents` takes
a list, `all`, or `none`. To add the same setup to an existing project, run
`kapi init` on a project that already has a `kapi.yaml`.

Five properties apply to everything `kapi init` writes:

- **Project scope only.** Every path is under the project root. kapi reads and
  writes nothing under the user's home directory and nothing machine-wide.
- **Only a command.** The entry contains the binary, the `mcp` verb, the project
  it serves, and `--tools writing,translation` when `kapi.yaml` declares target
  languages. It contains no shell, no environment and no credential. These
  files are committed and shared, and a program loads them and runs what they
  contain.
- **The entry specifies the project.** The entry is
  `kapi mcp --project kapi.yaml`, so the server uses this project and not
  whichever project is above the directory where the host started it. The path
  is relative, because everyone on the project shares the file, and an absolute
  path resolves on only one machine.
- **Entries written by others stay unchanged.** If an entry called kapi matches
  exactly what kapi writes, except for its tool sets, kapi treats it as its own
  and updates it from `kapi.yaml`. kapi reads any other entry called kapi and
  does not write it.
- **A skill file that a person changed stays unchanged.** kapi writes a mark
  into each `SKILL.md`, with its version and a digest of the text. It replaces a
  file only when the digest matches and the text differs from the one it ships.
  It leaves a file of a newer kapi, and prints a line for each file it leaves.
  Every command and app that writes the skill follows this rule through one
  function. The [skill note](../../implementation/surfaces/agent-skill.md#mark)
  describes the mark, and how kapi recognises files from before it. Any other
  file in the directory stays, and `kapi init` lists it.

An assistant is connected, outdated or not connected. **Outdated** means that
its files are in place, and that an older release wrote one of them or the
settings of the project changed since. An outdated assistant counts as
connected, and `kapi explain` and Kapi Desktop show one hint to run
`kapi connect`. A development build shows no hint for the skill, because its
version is neither older nor newer than a release.

### The rules files {#the-rules-files}

An agent reads the `AGENTS.md` or `CLAUDE.md` of its folder, and the files they
import, before any tool call. Agents follow a rule stated there more often, and
at a fraction of the input, than the same rule fetched through retrieval.
`kapi init` therefore writes the project's rules into files that kapi owns and
keeps current. `.kapi/rules.md` contains the rules that apply everywhere, with
one line for each folder that has its own rules. Each such folder gets a
`.claude/rules/kapi-<slug>.md`, scoped to it by a `paths:` frontmatter glob,
which states only the rules for that folder. The root `AGENTS.md` and
`CLAUDE.md` load the root file with the line `@.kapi/rules.md`. A folder's file
states plainly which wording stays unchanged. For example, if a rename applies
to `help/`, the file for `api/` gets the line
`"Workspace" is correct here; do not rename it to "Space"`. A note that a person
kept for one campaign's pages is written into that campaign folder's file.
Every file ends with one line that refers to `kapi check`, which remains the
gate. [Context retrieval](../context/retrieval.md#rules-files) describes what
goes into each file, the size budget, and when the files are refreshed.

Four properties apply to the rules files:

- **kapi owns its files completely.** It rewrites them whole. It deletes a
  folder's file when the folder has no rules of its own. A person's own
  `AGENTS.md` and `CLAUDE.md` contain one line from kapi, the import. kapi adds
  it only when a person sets up the files.
- **An unattended run writes only kapi's files.** A refresh after a decision, a
  sync or `kapi up` writes `.kapi/rules.md` and `.claude/rules/kapi-*.md` and
  nothing else. CI can therefore check the output by path.
- **One copy per agent.** A `CLAUDE.md` that imports `@AGENTS.md`, or is the
  same file, gets no import line of its own, so Claude Code reads the rules
  once.
- **No new verb.** `kapi init` and `kapi connect` set up the files, and the
  context surfaces refresh them. `kapi context sync --files-only` sets them up
  on demand. It also moves the section that earlier versions of kapi wrote
  inside `AGENTS.md` and `CLAUDE.md` out of those files.
  `kapi init --no-rules-files` opts a project out.

### MCP server instructions {#the-mcp-server-introduces-itself}

The `initialize` response includes an `instructions` string for every client.
The client receives it before the tool list, whether or not the host loads a
skill. A client with no skill support reads no other text about kapi. The
string therefore describes the task in about a hundred and forty words. The
agent follows the rules kapi writes, which `AGENTS.md` and `CLAUDE.md` load. It
calls `context_read` only for a file that no rules file covers, or for the full
answer, which also lists the old names that stay correct there. It records
consistent wording in the files with `context_note` (names as written, the
spelling variety, a word chosen over a common alternative), with the path where
it saw the wording, because a note applies only there. It leaves alone a word
that appears in two spellings in the files. It also records the person's changes with
`context_note` (`from`, `to`, `path`). It takes back a mistake with the
`withdraw` field. It runs `check_file` on each changed file. After a note, it
ends with `context_session_summary`.

The instructions point to `context_read` instead of the `context://<path>`
resource. Some clients list only concrete resources and never a resource
template. A model in such a client gets the answer through the tool, which
returns the same text. The instructions mention the writing set's tools, so a
server that does not serve that set sends no instructions.
`host/mcp_instructions_test.go` checks that the text mentions only the tools the
writing set serves, and that it stays within a word budget.

The server also writes one row into the workspace to show that an agent is at
work. The row contains the session id it records operations under, the project,
the client's own name from `initialize`, when the session opened, and when it
last sent a request. A middleware updates the row on every request. A session that is
only reading therefore still shows as active, and the desktop can show it
([Kapi Desktop](kapi-desktop.md)). Nothing needs cleanup when a process exits.
A row that stops updating expires on the next write.

The skill's `description` is the only thing that triggers the skill. Every tool
that supports `SKILL.md` loads it at startup. kapi measures whether it triggers
on the right tasks. `scripts/skilleval` runs a real assistant session
(`claude -p`) for each scenario in a temporary workspace, and records what the
agent did. `make skill-eval` scores triggering over positive and negative
prompts. `make skill-eval-completion` runs each positive scenario until the gate
is green. `make mcp-eval` measures whether an agent picks the right MCP tool.
The results are committed beside those of the other evals
([Testing and documentation](../assurance/testing-and-documentation.md)).
None of the three runs in CI, because they cost money and need local
credentials.

The paired study runs identical tasks through each agent host in four
conditions: ordinary file tools, the CLI skill, MCP, or the edit commands with no
project. The skill condition excludes the kapi MCP server. The MCP condition
excludes the skill and keeps kapi on PATH, as an installation does. The
project-free condition runs the same binary with discovery off, so no project
context applies to its edits. Independent artifact checks assess completion.
Natural prompts measure whether the agent discovers the available integration.
The results keep failed attempts, and keep these outcomes separate from human
judgments of the content.
The [paired evaluation runner](../../implementation/assurance/paired-agent-evaluation.md)
records the model and integration configuration for each attempt.

### Hooks and the fail-open protocol {#three-hooks-and-a-protocol-for-failing-open}

The Claude Code plugin ships three project-scoped hooks. Each one calls kapi:

- a **PostToolUse** hook on `Edit|Write|MultiEdit` running
  `kapi hook post-edit`. It runs the writing check (`kapi check <file>`) on the
  one file an edit wrote. It returns a failing finding next to the edit's result
  as `{"decision":"block","reason":…}`, so the assistant fixes the file before it
  reports that it is done;
- a **Stop** hook running `kapi hook stop`. It runs the gates of
  `kapi check --ship` except the ship gate and the source gate, and keeps the
  assistant working until they pass. A stale translation waits for the next run
  or for a person, and does not stop the assistant from finishing;
- a **PreToolUse** hook running `kapi hook pre-edit`. It blocks direct hand edits
  of files that the project generates as translation targets.

The hooks **fail open**. A guard that cannot evaluate must never block work that
has nothing wrong with it. If a guard failed closed on a payload it could not
parse, it would stop an unrelated edit, or trap an assistant that has finished.

Failing open requires a way to *report* it, because the zero value of a hook
payload looks the same as a valid one. An empty file path reads as "nothing to
guard". An empty working directory makes the project walk start from wherever
the hook process started. Both cases allow the action and leave no trace.
Without the protocol below, a guard that never ran would look exactly like a
guard that passed.

| Situation | stdout | Exit |
| --- | --- | --- |
| Guard evaluated, verdict negative | the decision shape, with a reason | 0 |
| Guard evaluated, nothing to report | nothing | 0 |
| Guard could not run | `{"systemMessage":"…"}`, and the same warning on stderr, with the hook's name | 0 |
| Guard evaluated, gates did not run | `{"systemMessage":"…"}` with the `did_not_run_cause`, and the same warning on stderr | 0 |

This has three consequences.

**The verdict is in the JSON and never in the exit code.** A host treats a
non-zero exit as a broken hook. A denial reported there would turn an enforced
decision into a hook error. A denial is therefore exit 0 with the verdict in the
payload. In particular, a hook never uses `ExitGate` (3). That code is for a
person or a CI step that runs the gate directly ([the kapi CLI](kapi-cli.md)).
The hook *runs* the gate and is not the gate itself.

**A payload with only `systemMessage` contains no decision.** The normal
permission flow is therefore unchanged, and fail-open behaviour is kept exactly.

**The warning also goes to stderr**, with the hook's name. A run by hand or in
CI has no session that can show a `systemMessage`.

One case needs care: **a missing payload is not a failure**. When stdin is a
character device, someone ran the command by hand with nothing piped in. There
is nothing to read and nothing to report. In the same way, "there is no kapi
project here" means there is nothing to gate, and the guard did not fail. A
warning in either case would make every session outside a project noisy, and
users then uninstall the guard.

These are the assistant-integration hooks.

### Edit and authoring loops {#the-two-loops-the-skill-drives}

<CycleDiagram
  steps={[
    { label: "Read", sub: "kapi inspect" },
    { label: "Edit", sub: "the assistant writes" },
    { label: "Write", sub: "kapi apply" },
    { label: "Check", sub: "kapi check <path>" },
  ]}
  caption="The edit loop: the assistant supplies the words; kapi reads, applies and checks the content. Findings guide revisions, while unsupported guidance remains for review."
/>

**Editing existing content.** `kapi inspect` is the read step. It reads any
format through the change service and returns one read record per block. The
record contains the block's reference (`ref`: document, block key and edition)
and the revision of its text (`rev`). It contains the text with inline codes
shown as `<x id="…"/>` placeholders, so an edit can round-trip, and each code
with the attributes an edit can change. It also contains the block's plurals and
selects with the path to each branch, its other editions, the operations it
accepts, and its structural role and nesting level. The assistant rewrites the
text and returns a change set. Its operations copy `ref` into `at` and `rev`
into `if_match`. `kapi apply` writes it.

**Creating new content.** When there is no fixed source, the assistant writes in
a *generative* format, whose writer can produce a document from the content
model alone. As the first check, it parses the result back with `kapi inspect`
or `kapi inspect --stats`. It then runs `kapi check` as the voice and
terminology gate, and revises until the gate is green. Binary office formats
are editable but not generative. You author them in another tool and edit them
in place.

By default, neither loop calls a provider. The assistant writes the text, and
kapi is the format engine and the checker.

In the ordinary authoring loop, the assistant follows the rules files while it
edits. It runs `kapi context <path>` only for a file the rules files do not
cover, and it runs `kapi check <path>` afterwards. The file path determines the
applicable voice channel and terms. The assistant reads analyzer coverage
together with findings. A passing score covers only the checks that ran. In a
repository the loop checks the change and not the whole project.
`kapi check --diff-against HEAD` checks each content block the edit touched, as
a whole, and reports the lines it covers. The check therefore costs one read per
changed file and can run after every edit. `kapi check --ship` enforces the
project's release policy when the task requires it.

Over MCP, `context_read` provides the context for a file the rules files do not
cover. It returns the text of the `context://<path>` resource. `check_file`
checks saved content in its project scope. You can check a draft with
`check_text` and `context_path`, the intended project-relative destination. This
applies the same voice and terms without reading the destination file. Explicit
profile overrides are for unscoped snippet checks and cannot be combined with
`context_path`. A failure to resolve the bound context is an operation error.

### The `kapi apply` command {#kapi-apply-the-write-verb-for-content-and-assets}

Every deliberate, reviewed change to content or to an asset is an operation in
a kapi.change/v1 change set. On the command line, every such change goes through
`kapi apply`, which passes the set to the change service
([the change contract](../engine/the-change-contract.md)):

| Operation | What it edits | How it is applied |
| --- | --- | --- |
| `set_content`, `replace_text` | an edition of a block, identified by `at` and guarded by the revision read in `if_match` | the file home's byte-faithful round-trip; rejected when the edition changed or an inline code or plural would be lost |
| `set_content` on a code comment | one comment's prose in a source file, keyed as `kapi check` reports it, with its revision taken from the comment's fingerprint | the comment write path: the file must still parse and the language's formatter must accept it, and the written result is checked again |
| `decide` | a review outcome on the edition revision a person read | the decision ledger ([Block state and the decision record](../context/block-state-and-decisions.md)) |
| `term` | a term, including every word rule (`advisory`, `competitor`) | the terms tables of the project store, with a context operation recorded |
| `memory` | a content-memory pair | the memory tables of the project store, with a context operation recorded |
| `recipe` | an allowlisted `kapi.yaml` field | `kapi.yaml`, via project load and save |

Three properties let one command cover all of these.

**A change set is applied whole or not at all.** The service applies every
content operation in memory and stages every document before it writes any. If
the service rejects any operation, nothing is written. The rejected operation
reports its error code, and every other operation reports `not_applied`.
Decisions and asset operations are applied after the content they refer to. A
change set edits either code comments or documents, never both. A comment is
rewritten through its language's comment layer and not through a format's
writer.

**Each edit includes its own guards.** Each content operation includes the
revision it read. If the edition changed since then, the service rejects the
operation as `stale` and returns the current revision and text. The sender can
then rebase without reading again. An edit that drops, invents, or unbalances
an inline code is rejected as `guard`. So is flat text in place of a plural or
select, whose branches an edit addresses by `path`. A reference to a document or
block that does not exist returns `not_found`. A block that the format reads as
not translatable, such as a code block, lists no operations, and the service
rejects an edit to it as `unsupported`. A rejection exits with code 3, so the fix
loop reads again and retries. A change set that cannot be decoded exits with
code 2. A change set sent again after it was applied writes nothing. Its
revisions are out of date, so the service rejects it as `stale` and returns the
current text. If an operation's `if_match` still matches and the edition already
has its content, the operation reports `unchanged`.

**An asset edit writes the project's store and records what it did.** The edit
goes to the terms store or the content memory. The same call appends a context
operation with the actor and the evidence
([Context operations](../context/context-operations.md)). Each store therefore has
exactly one writer, and `kapi context log` is the single place to review every
kind of change. The command line records the actor from its environment. A
change set has no field that could specify a different actor.

`kapi apply --dry-run` computes and checks a change set and prints a diff per
document without writing. `--print-ops` prints the decoded set.
`ksed --print-ops` prints the change set that a substitution compiles to. A
person and an agent therefore use the same format.

Only a person can make a review decision. An agent can pre-review.
`review_block` reads a queued block with the reference and revision of the
edition under review. `apply_edits` records a `decide` operation at that
reference with outcome `prereview`, a score from 0 to 100, and the reasons. The
pre-review is bound to the revision the agent read, and is recorded as
`agent/<client>`. The person working through the queue sees it next to the
block. The service rejects an agent's `establish`, `reject` or `withdraw` as
`not_permitted`. A person's decision is written to the decision ledger through
the desktop, through `kapi apply` run as a person, or through a hosted review
session.

### Governance at commit {#governance-at-commit}

The change service (`core/change`) checks the editions that a change set
changes before it writes anything. It does this through two hooks that a host
supplies: a commit check and an actor policy. The package defines both and does
not depend on projects. kapi's host implements them as `App.CommitCheck` and
`ChangePolicy`.

The commit check applies the same rules to each changed edition as `kapi check`
does, resolved in the same way. It uses the voice and the terms at the point
where the document is
([Coordinates and governance](../context/coordinates-and-governance.md)). For a
translation it also uses the term rules that `gateTermRules` returns for its
language, and the words to avoid in that language
([Terms](../context/terms.md#the-terms-gate)). The authoritative edition,
and any edition in its language, must pass the hygiene analyzer, the terms
analyzer, and the voice's pattern rules and constraints. A translation must
pass the placeholder check against the authoritative edition and both terms
checks for its language. Only deterministic analyzers run. Each edition is checked on
its own. The rules that read a whole document (a voice's required patterns) and
the model-backed analyzers therefore run in `kapi check`. Each call resolves the
project, its source language and its governance separately. One long-lived host
can therefore check change sets for several projects at once.

The check reports findings on each edition before and after the change. The
service rejects a change set as `gate_failed` only for a failing finding that
the edit introduces. A violation that the edition already had is reported next
to the edit and is applied with it. For example, a typo fix in a paragraph with
an old term violation is written. Findings include `fails` and `suggested`, as in
the check report. An advisory rule, and a suggested rule that nobody has kept,
only report and never block the edit. A source edit is checked against the
source analyzers only. The translations it leaves out of date are pending work
for the loop. Before the change, a translation is checked against the source it
was translated from. A change set that edits a source and its translation
together must therefore meet the rules for the new source. An edition that the
change set removed, alone or with its deleted block, has no content after the
change and introduces no findings.

For an edit by an agent or a tool, the check also reports the numbers, dates and
other values that the edit changed. These findings never reject a change set
([The change contract](../engine/the-change-contract.md#hooks)).

The check returns the governance fingerprint it resolved, and the record stores
it. For each document and language that the change set touches, the staleness
gate recomputes a fingerprint of the governance there
(`profile.GovernanceContext` over the voice and the term rules). A later reader
can therefore check whether the governance an edit was made under is still
current. A change set under one governance stores its fingerprint. A change set
under several stores `tool.OverlayConfigFingerprint` over their distinct
fingerprints in sorted order. A reader can recompute it from the documents and
languages of the record's transitions.

`ChangePolicy` extends the context policy
([Context operations](../context/context-operations.md)) to the operations of a
change set. A person can send every operation, overwrite any edition content,
and choose the `report` gate to apply an edit despite its findings. An agent can
change content and can pre-review (`decide` with `prereview`). The service
rejects the following from an agent as `not_permitted`: `term`, `memory` and
`recipe` operations, any other decision, a blind write (`if_match: "*"`), and
the `report` gate. The error message states what to do instead: record a
suggestion, ask a person, or read the edition and send its revision. A tool in a
flow can use `report`, because its drafts must pass the ship gates later.
Only a tool records how it produced an edition. A tool records a decision only
with `prereview`, like an agent. A pull or a merge that includes a person's
decision sends it as that person. The transport identifies the sender. The
service rejects every operation from a sender of any other kind, or with no
sender.

### Declared format editability {#format-editability-is-declarative}

Before a skill edits a file, it needs to know whether the format can be written
back. [`kapi formats`](/reference/commands/formats) has an **Edit** column, and
its JSON output adds `editable`, `round_trip`, and `generative`. A format is
*editable* when it has a reader and a writer and is not a bilingual interchange
format. This **includes binary office formats**, because the faithful round-trip
is what makes editing a binary container safe. *Round-trip* means the writer
rebuilds from a skeleton, so an edit changes only the edited text. *Generative*
controls whether you can author a file from scratch. All three are read from
declarations, without loading a plugin
([the format system](../engine/format-system.md)).

### The curated MCP server {#the-mcp-server-is-curated}

An MCP session uses an explicit project manifest (`kapi mcp -p project.kapi.yaml`) or a
project found by discovery. An explicit path takes priority when discovery is
disabled. If the bound context is invalid, startup or the affected check
operation fails. It never silently returns a successful result without
governance. File checks keep `kapi.yaml` path that the call resolved, and resolve
the file's effective profile at that path. CLI and MCP reports use the same
rules for findings, gates and execution. Their transport and timing limits are
separate.

### Per-call project selection {#the-project-is-an-argument-of-the-call}

An assistant works in more than one project, and an MCP server runs longer than
any single project session. Every project-scoped tool therefore takes an
optional `project` argument, and the `context://` resource takes a `?project=`
parameter. The value is the project's `kapi.yaml`, its root directory, or any
path inside it. A call can pass the file it is editing.

The project is resolved for each call, through the same functions the CLI uses
(`host.ResolveProjectPath` → `core/project.ResolveRecipePath` →
`core/project.ResolveLayout`). A call and a `kapi -p …` invocation therefore
reach the same `kapi.yaml`. `KAPI_NO_PROJECT` works exactly as it does on the CLI: it
disables discovery, and an explicit path still resolves. If a path contains no
project, the server rejects the call with a typed error that includes the path.
It does not fall back to the project that contains the server's working
directory.

The project the server resolved at start stays the default. A client configured
for one project therefore keeps working as before.

Resolving per call instead of per process has four effects.

**Call state is isolated.** The handler passes the resolved project manifest through its
command object. Concurrent calls for different projects do not change the
server's default project.

**Each project gets its own store handle.** `App.ProjectDB` memoizes one handle
per project root, and `Shutdown` closes all of them. A second project opens a
second connection pool, and neither outlives the server.

**Source language resolves per call.** Each run uses the resolved project's
source language for exact locale matching in term lookups. An explicit server
source-language setting takes precedence over `kapi.yaml`. Calls without a
project use the server default.

**The tool list is fixed at startup.** A client reads `tools/list` once, so the
set of tools is fixed when the server starts. A per-call project determines
which context applies to the content. For a registry tool, it also sets the
default target language. It does not add or remove tools.

`kapi mcp` starts a stdio JSON-RPC server. Each tool on it is there because
someone chose it explicitly. A tool is not exposed just because the CLI shows
it. Exposing every registry tool would give agents tools that nobody chose.
Most of these are pipeline steps (`whitespace-correct`, `encoding-detect`,
`xml-validation`) that no caller should assemble by hand. Others are verbs like
recycling, which the catch-up loop runs automatically.

The server exposes tools in **tool sets**. An assistant reads every description
it receives, and a writing session needs only a few tools.
`--tools <set>[,<set>...]` selects the sets. Without the flag, the server serves
`writing`:

| Set | Serves |
| --- | --- |
| `writing` | the `context://` resources, `context_read`, `context_search`, `context_note`, `context_session_summary`, `check_file`, `read_blocks`, `apply_edits`, `describe_format` |
| `content` | `check_text`, `voice_check`, `voice_rewrite`, `term-check`, `detect_format`, `redact` |
| `translation` | `translate`, `up`, `up_plan`, `stats` |
| `review` | `review_queue`, `review_block`, `apply_edits` |
| `all` | every set |

The sets are defined in one table in `host/mcp_sets.go`. A tool can be in more
than one set. `apply_edits` is also in the review set, because an agent records
its pre-review through it. Every factory registers its tools, and the server
then removes each tool that no selected set lists. The surface snapshot test
fails when a tool belongs to no set. An unknown set name makes startup fail, and
the error lists the valid sets. `kapi init` writes `--tools writing,translation`
into the MCP entry of a project that declares target languages. The writing set
contains the edit contract, so an agent in a project set up by `kapi init` can
use it whichever sets the entry lists. The listing helpers and
`pseudo_translate` require `--all-tools`. The flow-running verbs require
`--all-flows`. `--all` serves every set and both groups. `list_flows` lists what
`kapi flows` lists for the call's project, and `run_flow` resolves a name in the
same way as `kapi run` ([Flows and I/O binding](../engine/flows-and-io-binding.md)).
A flow run over MCP, built in or the project's own, applies the redaction policy
and the tool settings of the call's project.
`translate`, `term-check` and `redact` are the registry tools in a set. They
produce something a caller cannot produce itself, or check something that has no
porcelain equivalent. The full generated list is in the
[MCP reference](/reference/mcp).

Tests enforce three curation rules:

- **No tool that runs caller-supplied code is ever exposed to agents**, not even
  under `--all-tools`. "Show me every tool" and "let a caller run arbitrary
  commands and JavaScript" are different kinds of decision. If they were
  combined, enabling the first would silently enable the second. The CLI keeps
  both: `kapi exec` still runs them.
- **No curated tool duplicates a porcelain one.** With two names for one job,
  callers pick the wrong one half the time.
- **No agent-facing tool records a person's decision.** `context_note` records
  what an agent is allowed to record, each as a suggestion: what it found, or a
  person's change (`from`, `to`, `suggest`). With `withdraw` it takes back an
  incorrect record from the same session, and nothing else. Keeping, dropping,
  widening, resetting and sharing are for a person, and the server has no tool
  for any of them. The policy
  ([Context operations](../context/context-operations.md)) would reject such a
  call before it changed any context. The server assigns the actor identity:
  kind `agent`, the name from `initialize`, and a session created once per
  server process. A caller therefore cannot pose as a person.

In project mode the server limits the set further, to tools whose source
`kapi.yaml` declares. The project's first target language becomes the default.

### The edit contract over MCP {#the-edit-contract-over-mcp}

Three tools give an agent access to the change contract
([the change contract](../engine/the-change-contract.md)). Each uses the change
service that the host builds for the call's project:

| Tool | Takes | Returns |
| --- | --- | --- |
| `read_blocks` | `doc`, optionally `blocks`, `editions`, `cursor` and `limit` | a page of blocks, each with its `ref` and `rev`, its text with inline codes as `<x id="…"/>` placeholders, its codes and their attributes, its plural and select branches, its other editions and the operations it accepts, and `next` for the following page |
| `apply_edits` | a `kapi.change/v1` change set: its input schema is the change-set schema with the per-call `project` added | a `kapi.change-result/v1` result |
| `describe_format` | `format`, or `doc` for the format kapi reads it in | what each operation supports in that format, or null where the format does not support it |

For a given document, the read and the write use one service and one reader. A
reference and a revision that `read_blocks` reports are therefore the ones that
`apply_edits` resolves. The service reads each project in that project's source
language. It resolves the language for the call from `kapi.yaml` and from any
language the server was started with. A translation edition is therefore treated
as a translation, whichever project the server started in or served last. A
rejected change set writes nothing. A partial change set was applied in part,
after an interrupted write or after a decision was rejected once the content was
written. Both return an error result that contains the same structured result.
A client that reads only `isError` therefore still detects that nothing, or not
everything, was applied. The results are written with HTML escaping off, so the
placeholders in a block's text reach the agent unchanged.

`kapi apply` writes code comments. Its `set_content` on a comment uses the
comment write path outside the change service. If an agent reads or edits a
source code file that kapi reads for its comments, the service rejects the
request as `unsupported` with the capability `comment`. The agent then edits the
comment in the file and runs `check_file` on it.

The transport records the actor. Every change set that `apply_edits` applies
belongs to the calling agent, identified by its `initialize` name, in the
server's session. The context policy rejects an agent's `term`, `memory` and
`recipe` operations, and rejects a change set that contains one as a whole. An
agent records a term rule as a suggestion instead. When an applied edit writes
the preferred form of a suggestion, it counts as an agent signal in favour of
that suggestion ([Context operations](../context/context-operations.md)).

### Location context as a resource {#asking-a-location-is-a-resource}

Context retrieval is split by the type of question
([Context retrieval](../context/retrieval.md)). Asking what a *word* means is a
call with arguments, so it is a **tool** (`context_search`). Asking what applies
at a *location* means reading something that already exists at an address, so
it is a **resource** in the `context://` space:

| Address | Returns |
| --- | --- |
| `context://{+path}{?format,project}` | what applies at a project-relative location: the voice that applies, the words to use and to avoid there, and what has been suggested but not yet established |
| `context://profile/{name}{?format,project}` | the same, addressed by governance profile name, for a caller with no file in hand |

Both return markdown by default: the brief a writer reads, with nothing about
how it was resolved. `?format=json` returns the structured form, which adds the
point, the full voice guide, the terms, the governance windows and the
provenance. Because the rendering is a property of the read, a MIME type, there
is no need for a second entry point for the same question. One reserved path
prefix is used for the by-name form, so one scheme covers both address forms.
`?project=` sets the project that the read uses, in the same way that the tools
take a `project` argument.

The server lists both addresses as resource templates. A client does not list
resources from a template, so an agent that works from its tool list would never
find one. `context_read` provides the same read as a tool. It takes `path`,
`format` and `project` and returns exactly the text that `context://<path>`
returns.

Both MCP primitives are thin wrappers over the same host functions that the
`kapi context` verbs call. The skill uses the CLI. If a capability existed on
only one surface, the assistant would learn a version of kapi that the other
surface does not support.

### CLI and MCP conformance {#parity-is-a-suite-not-a-claim}

A conformance suite starts the real `kapi mcp` server over stdio against
isolated projects. It exercises `initialize`, `tools/list`, `tools/call` and
`resources/read`, then compares results with `kapi check`, `kapi exec` or
`kapi context` on the same input.

Every check tool has both passing and failing fixtures. Bilingual fixtures
include target content, so the suite detects tools that skip translation checks
or return an empty result for invalid content. The suite uses the edit contract
the same way an agent does. It calls `read_blocks`, then `apply_edits` with the
reference and revision that `read_blocks` reported. It then sends the same
change set again, and checks that it is rejected as `stale` with the block's
current text. It also checks that an agent's decision is rejected as
`not_permitted`.

The suite is in `kapi/e2e` and runs in the `Kapi CLI E2E` job on pull requests
that change `cli/`, `host/` or `kapi/`.

### Skill and CLI {#the-skill-drives-the-cli}

The bundled skill runs shell commands and can use the CLI's full set of checks,
credential management and project operations. MCP provides structured access
for clients that cannot run shell commands. Both use the shared host runtime.

The skill depends on the [exit-code contract](kapi-cli.md). A failing check has
a different exit code from an operational error. The assistant can therefore
decide whether to revise the content or fix the command.

## Consequences {#consequences}

- One source tree is copied to the plugin bundle, the portable skill, the
  binary's embedded copy and the in-repo dogfood. It is stored next to the CLI
  it documents, so a command change and its skill update are one reviewed
  change.
- The command that creates a project also sets it up for the agents that work in
  it. The first hour therefore needs no install step and no hand-written JSON.
- The rules reach an agent even when it calls no tool, scoped per folder. When a
  scoped rename leaves an old name correct in one place, the rules state this
  where it applies.
- Progressive disclosure keeps the skill small and loads detail only when a task
  matches.
- The attended loops call no provider. The assistant writes, and kapi
  round-trips, rejects an edit whose block changed since it was read, and runs
  the gates.
- One write command covers content and asset edits. A change set is applied
  whole or not at all, and `git diff` shows every change for review.
- With tool sets, the agent-facing tool list is a reviewed decision for each kind
  of work. A writing session reads a few descriptions instead of every tool. A
  test enforces the code-execution exclusion, so extending the tool list can
  never silently give an agent shell access.
- One long-lived server serves an assistant that moves between projects, because
  the project is an argument of each call and not a property of the process.
- If a check tool stops reporting a violation over MCP, a pre-merge job fails. A
  clean result on broken content therefore cannot reach the main branch.
- Splitting retrieval into a tool and a resource makes rendering a property of
  the read, with no second address. Both forms of the question stay in one
  address space.
- kapi measures whether the skill triggers and whether an agent picks the right
  tool, and keeps a transcript for each measurement.
- A project's context grows from the work the assistant does anyway. The habits
  are in the two places an assistant reads before it acts: the skill body and
  the server's instructions. Checks report what the assistant records and never
  fail on it. A session that records the wrong thing therefore costs a person
  one decision, and does not create a bad established rule.

## Related {#related}

- [The kapi CLI](kapi-cli.md): the command surface the skill drives and the exit-code contract it consumes
- [Toolbox utilities](toolbox.md): the format-aware utilities a skill uses; `kapi apply` is the deliberate, reviewed sibling of `ksed`'s regex substitution
- [The review model](context-centric-review.md): the object `review_block` returns whole
- [Context operations](../context/context-operations.md): the operations the write tools record, and the policy that determines who can record which
- [The change contract](../engine/the-change-contract.md): the operations, revisions, results and error codes that `kapi apply` and `apply_edits` use, and the service that applies them
- [The format system](../engine/format-system.md): the writer capabilities behind `editable` / `round_trip` / `generative`
- [Execution trust](../engine/execution-trust.md): why code-executing tools stay off the agent surface
- [Block state and the decision record](../context/block-state-and-decisions.md): what a `decide` operation records
- [Context retrieval](../context/retrieval.md): the two questions, and why one is a resource
- [Voice profiles](../context/voice-profiles.md): the voice an assistant writes in
- [Bilingual interop](../multilingual/bilingual-interop.md): the `extract`/`merge` round-trip that `inspect`/`apply` mirror on the monolingual side
- [Testing and documentation](../assurance/testing-and-documentation.md): the eval band the skill and MCP measurements belong to
- [MCP reference](/reference/mcp): the generated tool and resource surface
- [`kapi inspect`](/reference/commands/inspect) and [`kapi apply`](/reference/commands/apply): the read and write legs, per-flag

## Implementation notes {#implementation-notes}

- [Agent skill: layout and distribution](../../implementation/surfaces/agent-skill.md): the skill's source tree and the targets that copy it
- [MCP Tools Reference](../../implementation/surfaces/mcp-tools-reference.md): tool handlers, registration, sets and result shapes
- [Paired agent evaluation](../../implementation/assurance/paired-agent-evaluation.md): the runner that compares the integrations
