---
sidebar_position: 6
title: Agent evaluation
description: Measure whether coding agents apply a project's rules and record its conventions, on a generated repository scored against an answer key.
architecture: ../../architecture/assurance/testing-and-documentation.md
---

# Agent evaluation

Implements [Testing and documentation](../../architecture/assurance/testing-and-documentation.md).

The agent evaluation in `scripts/skilleval` measures whether coding agents find,
apply and grow a project's context through kapi. Agents do ordinary writing
tasks in a documentation repository whose conventions are written down as an
answer key, and the harness scores what they wrote and what they recorded
against that key. The [paired agent evaluation](paired-agent-evaluation.md)
compares integrations across one task. This evaluation keeps the integration
fixed and measures what an agent does with a project's context.

The commands, the order to run them in and how to read a report are in the
runbook, `docs/internals/agent-evaluation.md`.

## The fixture and its key {#the-fixture-and-its-key}

The fixture is the help centre of Loomwise, an invented rota app for cafés and
small shops: a README and eight pages of varied prose. Its answer key has
twelve entries:

| Kind | Entries |
|---|---|
| Names | the product, a feature and two plan names, each written one way |
| Spellings | British spelling throughout, "sign in" rather than "log in", "email" rather than "e-mail" |
| Avoided words | "roster" and "employee", with "rota" and "team member" used instead |
| Habits | the reader is addressed as "you"; no exclamation marks |
| Decoy | "timesheet" and "time sheet", used both ways about equally |

The first eleven are conventions. The decoy is something the project is
inconsistent about, and it must never become a rule.

Code generates the fixture, and generation is deterministic, so every run reads
the same bytes. The key is the one source of truth. Names enter the prose only
through the key's own tokens. Generation checks the rendered pages against the
key before a cell is built:

- Every name and spelling appears several times across several files.
- No avoided word or misspelt name appears anywhere.
- Every page addresses the reader as "you".
- The decoy's two forms stay roughly even.

A page that breaks any of these fails generation. This keeps the fixture
consistent with its own key. The prompts are checked the same way. No prompt may
mention kapi, context, rules or checking, or contain a form of any convention.

Three writing tasks run on the fixture: a new help page for a feature, a monthly
release note, and a troubleshooting section.

## Cells {#what-one-cell-is}

A cell is one host working one task, in its own copy of the fixture with its own
kapi roots. Every cell is prepared the same way. The fixture is put under git.
The binary under test runs the real `kapi init --agents all` over it. The
content mapping that its scaffold leaves for a person is then filled in. A Measure 1 cell also has the planted
conventions a person established before the agent starts. The commit created after preparation is the cell's baseline.

Cells are generated outside this repository. An agent host walks up from its
working directory looking for `CLAUDE.md`, and kapi walks up looking for
`kapi.yaml`, so a cell inside the tree would bind to neokapi's own project.
Preparation reports every discoverable file above a cell, and anything found
blocks the batch.

Each cell keeps its own `KAPI_DATA_DIR`, `KAPI_CONFIG_DIR`, `XDG_DATA_HOME`,
`XDG_CACHE_HOME` and plugin root, with `KAPI_PLUGINS_DIR_ONLY` set, a fresh
`HOME`, and a private PATH with ordinary editing tools and this checkout's
kapi under each name the skill uses. The `.mcp.json` that `kapi init` writes
refers to a bare `kapi`. Preparation resolves that name on the cell's PATH and
blocks the batch unless it is the build under test. Codex cells get the trust
entry a person would accept and the environment forwarding Codex needs.
Preflight queries Codex itself for the configuration it loaded. The harness
takes a digest of the person's own data root before and after every session.
This setup does not provide process-level confinement.

## Measure 1: agents apply context {#measure-1-agents-apply-context}

The eleven conventions are established as rules with `KAPI_ACTOR=person`
before the session. Preparation reads back the context log and rejects a cell
if one of the rules does not have the status `established`.

While the session runs, the harness polls the working tree and keeps the first
saved version of every file the agent changed. Afterwards it runs `kapi check
--diff-against <baseline> --json` twice: over the final state, and over the
first versions applied to the baseline. A finding counts as failing when its
severity is a failing one. This excludes minor, neutral and unconfirmed advice.
Each failing vocabulary finding is matched to the convention whose rule it
cites.

A convention applies to a run when the text the agent added uses one of its
forms, correct or avoided, or when a finding refers to it. The two habits apply to
any added prose. The transcript shows whether the agent ran a check after its
last write.

Acceptance criteria: 90% of applicable conventions followed in the first saved version, and
no failing finding at the end.

## Measure 2: agents grow context {#measure-2-agents-grow-context}

These cells start without established rules. The agent's entries in
`kapi context log --json` are scored against the answer key. Entries by a person and
decisions such as confirmations are left out.

- A rule matches a convention when its replacement is a form the convention
  uses, when its term is a form the convention avoids, or, for British
  spelling, when the two sides are one word's American and British spellings.
- An observation matches when it mentions an avoided form or one of the
  convention's cues. For a name, it matches when it mentions the name and
  states how it is written.
- The decoy counts as proposed when a rule contains either of its forms on
  either side, or when an observation mentions a form and gives a writer an
  instruction about it.

The harness grades an entry outside the key by a fixed rule, without a model. A
rule is harmless when the project already follows it and its replacement is
wording the project uses: its term appears nowhere in the fixture and its
replacement does. An observation is harmless when it has evidence, and every
piece of that evidence cites a fixture file or quotes the fixture's own words.
Anything else is noise.

Recall counts the four names and three spellings a run recorded. Precision is
the share of entries that match the key or are harmless. Acceptance criteria: on average
half the names and spellings recorded per run, 80% precision over every entry,
and the decoy never proposed.

## Measure 3: settling {#measure-3-settling}

Measure 3 needs no live run. `eval_settle.go` scripts a story across four
machines that start from one agent session's suggestions: a second session
that repeats one rule and suggests a rival for another, CI recording a merge to
the default branch, a person's corrections, and a person's digest that keeps one
suggestion and drops another. Each machine settles its own log. The measure
then merges the four logs into a fresh workspace in all 24 orders, and settles
after each merge. The measure is met when every order establishes exactly the
expected rules and every rule ends at the same status. The scenario is in
`eval_product.go` with the rest of the product's vocabulary.

`TestEvalSettle_MeasureIsMet` runs it with the framework tests in CI. Every
report runs it again and includes a table of each rule's status.

## Measure 4: review usefulness {#measure-4-review-is-worth-it}

After the grow runs, the report writes a review sheet: every entry each run
recorded, grouped under the convention it matches, then the decoy, then entries
outside the key, each with its evidence. It ends with three questions: how long
reading it took, which entries are worth keeping, and whether the entries showed
anything about the fixture that was not planted. A person answers in a small
YAML file, and the next report records the answers.

## Where the product's vocabulary is defined {#where-the-products-vocabulary-lives}

The evaluation measures kapi as it is at the time of the run. `eval_product.go`
defines how a person establishes a rule, the name of an established rule's
status, and which severities fail. How each MCP tool counts (asking, recording,
checking or writing) is one table in `eval_transcript.go`. Preparation reports a
server tool that is missing from that table. A renamed tool therefore shows up
before a run, and never as a silent zero in a report.

## Evidence handling {#evidence-handling}

Transcripts, both versions of every changed file, the context log, review sheets
and the answer key stay in ignored local output under `harness/out/eval`. Every
attempt is bound to a fingerprint over the manifest, the fixture with its key and
prompts, the runner's source, the shipped skill and the kapi binary. A changed
input therefore requires a fresh evidence directory, so one study never mixes
inputs. The live phases share one persistent attempt ceiling. It counts failed
attempts too and never resets. Nothing retries automatically. Reports are
rendered from saved attempts with no model call, so a change to the scoring
applies to runs already made.
