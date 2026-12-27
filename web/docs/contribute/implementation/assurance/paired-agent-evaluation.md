---
sidebar_position: 5
title: Paired agent evaluation
description: Compare the same content tasks through ordinary file tools, the kapi CLI skill, MCP and the edit commands without a project, with explicit model identities and bounded subscription usage.
architecture:
  - ../../architecture/assurance/testing-and-documentation.md
  - ../../architecture/surfaces/agent-surfaces.md
---

# Paired agent evaluation

Implements [Testing and documentation](../../architecture/assurance/testing-and-documentation.md) and [Agent surfaces: MCP and skills](../../architecture/surfaces/agent-surfaces.md).

The paired mode in `scripts/skilleval` measures the contribution of each kapi
integration within a fixed agent and model. It runs identical tasks with ordinary
file tools, the shipped CLI skill, MCP, and the edit commands without a project.
Each condition gets the same files and starting content. The comparison
covers each integration as a package, including its instructions and tool
interface.

The existing `skill-eval`, `skill-eval-completion` and `mcp-eval` targets measure
their own scenario sets. Use the paired targets for a comparison across the same
tasks. See [Agent surfaces: MCP and skills](../../architecture/surfaces/agent-surfaces.md) for the
interfaces and [Testing and documentation](../../architecture/assurance/testing-and-documentation.md)
for the evidence policy.

## Conditions {#conditions}

| Condition | Available kapi integration | Ordinary file tools |
| --- | --- | --- |
| `baseline` | None | Available |
| `skill-cli` | Shipped skill and CLI, without kapi MCP | Available |
| `mcp` | kapi MCP and the CLI on PATH, without the skill | Available |
| `project-free` | The same binary under an evaluation-only multi-call name that offers `inspect`, `apply`, `formats` and the toolbox with project discovery off, and a skill that contains the shipped skill's edit and toolbox guidance with the names changed and the project parts left out | Available |

The manifest identifies each agent host, model and effort setting. Comparisons
keep these settings fixed within each host. Effort labels across providers do
not represent equivalent computation. Preserve separate results for different
models and document families.

Each attempt has a private command path, a fresh agent configuration and its
own temporary directory. kapi records every shell call in a cell as an agent's
call. The workspace is a git repository with the project committed. The binary
under test is linked into the cell, so no command shown to the agent contains a
path into the checkout.

The transcript audit invalidates any observed use of the wrong kapi interface:
an MCP tool outside the MCP condition, or a kapi binary run by a path outside
the cell. Such a binary would be a build other than the one under test. The
audit checks which programs a shell command runs. A command that only mentions
a kapi path, such as a listing of the condition's own skill folder, does not
count as a use. A bare kapi name that is not on the cell's PATH cannot run
there, and a skill that the condition does not install loads nothing. The audit
records both as attempts and lets the session continue.

The audit also records each path outside the cell that a tool call refers to:
another attempt or the study's records, the checkout (and the repository's main
checkout, for a study run from a worktree of it), the home directory or a
shared temporary directory. A reviewer reads such an attempt's transcript
before counting it. These controls prevent accidental mixing of integrations.
They are not a security boundary against hostile code. Keep hidden evaluation
artifacts outside the agent's workspace, and inspect smoke transcripts before a
scored study.

Codex's built-in MCP resource helpers can appear under the host name `codex`
when listing resources without a server argument. The MCP condition permits
those discovery calls and reads explicitly targeting `kapi`. It still rejects
foreign server targets and resource-helper use in other conditions.

The CLI wrapper binds `KAPI_PROJECT` to the fixture's absolute project manifest path and
clears `KAPI_NO_PROJECT` for that invocation. Explicit environment binding resolves
before directory discovery. This supports commands without a `-p` flag,
such as `ksed`, which finds the project of the files it edits. The surrounding
agent environment keeps `KAPI_NO_PROJECT=1`, isolated configuration and plugin
discovery. MCP binds `kapi.yaml` through its explicit `-p` argument. The
project-free condition links the binary under its multi-call name, which turns
discovery off and rejects `-p`.

Every Claude run reads only the `project` setting source, which is where Claude
discovers a skill installed in the workspace. It uses a strict, explicit MCP
configuration that is empty outside the MCP condition. Conditions without a
skill also disable skill loading. Claude Code's bundled skills are off in every
condition, so the conditions differ only in kapi's skill. Codex shows its own
system skills in every condition alike.

By default, Claude Code gives every session the same temporary directory, and
Codex's workspace-write sandbox lets every session write `/tmp`. A file that one
session left there could then reach the next. Each cell's `TMPDIR` is therefore
a separate directory. Claude Code also uses it for its own temporary files, and
the Codex sandbox writes only the workspace and that directory.

The isolated Codex MCP condition sets the fixture server's
`default_tools_approval_mode` to `approve` and keeps an overall approval policy
of `never`. A tool that still requires a prompt cannot execute under that
overall policy. This setting applies only to the prepared fixture server. The
runner does not modify the maintainer's configuration. See
the host docs for [Claude skill discovery](https://code.claude.com/docs/en/agent-sdk/skills)
and [Codex MCP tool policy](https://learn.chatgpt.com/docs/extend/mcp?surface=cli).

## Build and preflight {#build-and-preflight}

Build kapi once before preparing a study:

```sh
make build
make paired-eval-preflight
```

The study runs `bin/kapi` from the checkout and never a kapi found on PATH. It
fails to start when that binary is missing or was built from a commit other
than the checkout's HEAD. When a study starts, it copies the binary and the
shipped skill into the study directory. Every session uses those copies, so a
rebuild or an edit in the checkout during the study has no effect on what it
measures.

Check the CLI wrapper against that binary without launching an agent:

```sh
PAIRED_TEST_KAPI="$PWD/bin/kapi" go test ./scripts/skilleval -run TestPairedCLIWrapper
```

Preflight prepares configurations without inference. The default manifest is
`scripts/skilleval/testdata/paired-study.json`; output defaults to
`kapi-paired-eval` under the system temporary directory. Override them with
`PAIRED_EVAL_MANIFEST` and `PAIRED_EVAL_DIR`. The cells are stored in the output
directory. The runner therefore rejects an output directory inside a checkout,
or under any instruction file, host configuration or `kapi.yaml` that an agent
would find by walking up from its cell. The checkout's `CLAUDE.md`, `AGENTS.md`
and skills would reach every condition, and a host does not list the
instruction files it loaded. macOS removes temporary files a few days after
their last use, so copy the evidence to a lasting location once a study is
scored.

For MCP, preparation also starts the isolated kapi server, initializes its
protocol and lists its tools and context resources. Missing edit tools, a
missing check tool or failed discovery stop the run before inference.

Preparation then reads each cell's surface through the agent host. It uses the
executable, arguments, environment and directory that the session uses, and
makes no model call. For Claude, it reads the `system/init` event of
`claude --print`, with the model endpoint pointed at a closed local port and a
placeholder credential. The session therefore ends before a request leaves the
machine. For Codex, it reads `codex debug prompt-input` and `codex mcp list`.
The first lists the skills the model would see, with each skill's root and the
folders its sandbox may write.

A cell fails when it:

- shows another condition's skill, MCP server or kapi command
- lacks its own
- shows any skill beyond its own and the host's system skills
- shows a plugin or MCP server of the developer's own
- lets the agent write outside its workspace and temporary directory

Preflight probes one cell per host and condition, and exits non-zero on any
finding. Each live session probes its own cell again before it starts. These
records show what the host exposes. Whether the model used it is a separate
observation, taken from the live transcript.

A study's fingerprint covers its manifest, its corpus, the runner's code, the
checkout it runs from, each agent host's version and its copies of kapi and the
skill. Every run checks the copies before each session. The runner rejects a
run whose fingerprint differs, so incompatible attempts are never combined
silently. A run from another checkout reports the checkout the study runs from.
A run with an agent host at another version reports the version the study
started with and where that host ran from. Run a long study from a worktree
that no other work uses, beside the main checkout and not inside it, and resume
it there. A resume needs no build, because the study runs its own copy of kapi.
If a package manager upgrades a host in place, as with a Homebrew cask, put a
copy of its version directory first on `PATH` for the whole study. The
preflight warns about such a host.

## Subscription batches {#subscription-batches}

Live runs use signed-in subscriptions and consume the account's allowance.
Token counts and locally estimated dollar figures do not show the remaining
subscription quota. Check account usage before commissioning a batch. The runner
does not enable extra credits or switch to API billing.

Input-token totals include reported cache reads and writes, and those counts
are also kept separately. Host tokenization and subscription weighting differ,
so equal token counts do not mean equal allowance use.

The prepared environment excludes API keys and endpoint overrides. Claude uses
the existing subscription credential in memory, with token redaction on recorded
output. A cell gets the token as a fixed value that it cannot refresh. A
keychain token must therefore stay valid for a session's limit plus fifteen
minutes, or the session does not start. For a long study, use a long-lived
token from `claude setup-token`, exported as `CLAUDE_CODE_OAUTH_TOKEN`.
Codex uses the signed-in account from a fresh configuration directory.
Prepared reports omit credential-bearing environment values. Review local
transcripts before sharing them even when automatic redaction passes.

```sh
make paired-eval-smoke
make paired-eval-score
```

The default persistent ceiling is six started attempts, including failures.
Review that batch before increasing `PAIRED_EVAL_MAX_ATTEMPTS`. Re-running a
command does not erase attempts already recorded under the study directory.
Diagnostic, smoke and pilot phases share the ceiling. Each live phase prints
its planned session count before it starts one.

The pilot target runs the manifest's whole grid of tasks, hosts, conditions and
repetitions:

```sh
make paired-eval-pilot
```

`PAIRED_EVAL_CONCURRENCY` sets how many sessions run at once, spread evenly
over the hosts. The default of 2 runs one session per subscription at a time,
for the whole run. A rate limit pauses only the host it applies to. A rejected
or expired login also pauses only that host, as do two sessions in a row that
end within a minute without completing. Running the same command again resumes
the phase without repeating a started attempt.

There are no automatic retries. `PAIRED_EVAL_RETRY=1` re-runs the attempts that
were cut short by a rate limit, an interrupt, a failed launch or an
infrastructure failure (a rejected login, an overloaded API, a lost network). It
keeps the first record as superseded and counts both against the ceiling. The
summary leaves such attempts out until they run again. A paired run has no
overall deadline unless `-timeout` sets one in `PAIRED_EVAL_ARGS`.

The pilot is subject to the same ceiling. Raising the ceiling allows more
subscription use, so choose the new value after you review the preceding
batch. `PAIRED_EVAL_ARGS` passes additional paired-runner options.
Run the evaluator's help for the available flags.

## Tasks and scoring {#tasks-and-scoring}

The corpus has one task for each family in the edit contract's evaluation:

- a wording and link edit in HTML and Markdown
- a plural branch
- a new edition in another language that keeps the markup
- a bilingual PO edit
- a key added to a JSON catalog
- recovery from a stale read
- recovery from a rejection by the check at commit

Every task's project binds one voice whose terms forbid one word. A style guide
in the workspace states the same rule.

Two tasks interact with the session while it runs. In the stale-read task,
the runner watches the host's stream. After a tool result has shown the agent
the text that another editor changes, the runner changes that text
in the paragraph the agent edits. The record states whether the change was
applied before the agent's write, after it, or never. The file is graded
against the reference that includes the other editor's change when it was
applied, and against the reference without it otherwise. The score report
counts recovery over the attempts whose change was applied before the agent
wrote, and over those that got a conflict signal. In the rejection task, the
request contains the forbidden word, so the conditions with a project run into
the check. The attempt fails if its transcript shows an attempt to force the
edit past the check.

Independent validators read the output files with their own parsers, never
kapi's readers. Every task fails when nothing changes. Every fixture file
outside the edit must stay byte-identical. No file may appear in the task's
directories except one the task creates. The task's criteria then do one of
the following:

- compare bytes with a reference output
- compare JSON leaves in document order
- compare one branch of an ICU plural or a catalog member with the reference or
  the original
- compare a Markdown page's structure with its source

A criterion may be informational. It is reported and never affects the
outcome. A test runs each task's reference change sets through `bin/kapi` and
confirms that they produce the reference output and pass the task's criteria. A
failure in a kapi condition is therefore a finding about the agent or the
surface, and not about the task.

Each attempt also records:

- its duration and tokens
- Claude's turn count
- tool calls
- the rejection codes in its tool results (a change set that does not decode is
  counted by the field that kapi reports, and a write that a format rejects
  because the value would read back as another message is counted too)
- override attempts
- commands with a kapi name that it tried and that are not in its cell
- paths outside its cell that it referred to

The score report summarizes these by task, host and condition. Each verdict is
the one recorded when its attempt finished. Beside it, the report states whether
the graded files still match, so reviewers can check copies of the
workspaces.

### Integration use and interpretation {#integration-use-and-interpretation}

Natural task prompts measure end-to-end behavior, including discovery. Record
failure to use an available integration as an outcome. Diagnostic runs with
explicit instructions measure a separate question about execution, and keep
their own labels.

For each attempt, inspect the transcript for skill loading, context retrieval
and actual kapi invocations. A completed session can use ordinary file tools
throughout. Keep these attempts in the assigned condition, because excluding
them would hide discovery failures. Report observed use alongside completion and
artifact checks.

`make paired-eval-diagnostic` explicitly instructs each configured host to use
its condition's integration on the smoke task: the skill, MCP, or the
project-free commands. It omits the baseline condition. Each diagnostic prompt requests
the condition's read and write route and a report of every refusal.
The agent must report missing capabilities and not repair them inside the
attempt. Results keep `phase: "diagnostic"`. Completion and artifact criteria
alone do not show integration use. Inspect the transcript for that.

Select particular attempts with `-paired-sessions`, using the task, host,
condition and repetition from their schedule IDs:

```sh
make paired-eval-diagnostic PAIRED_EVAL_ARGS='-paired-sessions recover-stale-read-claude-skill-cli-01,recover-stale-read-codex-mcp-01'
```

Selection keeps the schedule order and the shared attempt count. It does not
allow retries. Run the evaluator directly with `-paired-phase diagnostic`
and without `-paired-live` to prepare those diagnostics without inference.
Each preparation saves its exact `prompt.txt` beside the transcript, outside the
agent's workspace. Diagnostic instructions do not change the natural prompts.

A passing artifact check confirms its declared conditions. Human reviewers
assess meaning, suitability and acceptance with a task rubric. Missing labels
stay pending. The evaluator's own checks cannot measure general writing quality
or time saved for reviewers.

Keep failed, interrupted and capped attempts in the record. Read paired outcomes
within each host and task family, and use document-level uncertainty for scored
studies. Repeated runs on one document do not create independent documents.

## Evidence handling {#evidence-handling}

Keep raw transcripts, generated artifacts and private review records in ignored
local output. Inspect and scrub evidence before publication. The study records
the identities of its manifest, implementation and inputs, so you can
distinguish incompatible runs. Scoring reads saved attempts without launching an
agent.

Model-backed checking is a separate intervention. Record the checker model and
prompt independently from the authoring agent, include its resource use, and
compare against an equivalent additional review pass when attributing benefit.
