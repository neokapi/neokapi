---
id: testing-and-documentation
sidebar_position: 1
title: "Testing and documentation"
description: "A three-tier test pyramid: table-driven unit tests, format round-trips and flow integration, and a build-tagged CLI end-to-end suite. Evals in three bands, grouped by what they test. A single Docusaurus site, built end to end in its pseudo-locale, with demo assets generated from real runs and not written by hand."
keywords: [testing, documentation, testify, roundtrip, end-to-end, evals, Docusaurus, walkthrough, harness, architecture decision, neokapi]
---

import { LanesDiagram } from "@neokapi/docs-shared";

# Testing and documentation

## Summary {#summary}

Testing is a three-tier pyramid:

1. table-driven unit tests with testify;
2. integration tests for format round-trips and whole flows;
3. a build-tagged end-to-end suite that runs the real `kapi` binary on real
   files.

Above the pyramid are the evals. They are split into three bands by what they
test: kapi's own code, a model's output, and an agent's behaviour.

Documentation is a Docusaurus 3 site. One deployment serves user docs,
architecture decisions, and implementation notes. The site is translated through
the dogfood loop, and every page is available in a pseudo locale. Demo assets
come from two pipelines. One compiles an authored walkthrough into an in-browser
embed that runs the real CLI as WebAssembly. The other is the harness, which
renders a narrated explainer. Both run against real systems.

## Context {#context}

The framework has a library surface, a CLI, and a desktop app, so there is a lot
to test. Fast unit tests protect refactors. Round-trip tests protect format
fidelity. End-to-end tests protect user workflows. Documentation must match
actual behaviour. A recording that shows a removed command is useless.

Demo assets run real commands, so testing and documentation are closely linked.
A recording is both a regression signal and user-facing content. Demos run
against real infrastructure, so they show the behaviour users will see.

The documentation has two audiences. **End users** (translators, content and
language engineers) need quickstarts, command references, and workflow
tutorials. **Contributors** who implement formats, tools, plugins, and
connectors need architecture documentation, interface specifications, and
testing guides. One site with navigation per audience serves both and keeps
deployment simple.

## Decision {#decision}

### The test pyramid {#the-test-pyramid}

<LanesDiagram
  caption="Three tiers, each testing a different scope. Further down the list, each test costs more and there are fewer of them."
  handoff="widens scope"
  lanes={[
    {
      title: "Unit",
      sub: "testify · table-driven",
      role: "tool",
      steps: [
        "colocated *_test.go",
        "fresh state per test",
        "runs under -short",
      ],
    },
    {
      title: "Integration",
      sub: "real tools, real files",
      role: "annotate",
      steps: [
        "format round-trips: read → write → compare",
        "whole flows with real tools",
        "block store and project store",
      ],
    },
    {
      title: "End-to-end",
      sub: "build tag e2e",
      role: "qa",
      steps: [
        "builds the kapi binary",
        "runs complete user stories",
        "isolated from the developer's environment",
      ],
    },
  ]}
/>

**Unit tests** use `github.com/stretchr/testify` (`assert` and `require`).
Table-driven tests are the standard pattern. Test files sit next to the
implementation as `*_test.go`. Each test starts from fresh state, with no shared
mutable fixtures. [The testing and docs pipeline note](/contribute/implementation/assurance/testing-and-docs-pipeline#table-driven-pattern)
shows the pattern.

**Integration tests** check format round-trips (read, write, compare), whole
flows with real tools, and store operations. They run as part of `make test`
without the `-short` flag.

**End-to-end tests** are in `kapi/e2e`, behind the `e2e` build tag. `TestMain`
builds the `kapi` binary from the current source tree. Each test runs a complete
user story against real files and checks the input and output of the commands.

Every in-repo run of `kapi` that is not the dogfood workflow must isolate itself.
The end-to-end suite does this. `TestMain` sets a throwaway config, data, and
cache home, turns off project discovery, and restricts plugin discovery. Without
this, a suite run from inside the tree would find the repository's own recipe by
walking up from the working directory, and would act on it.

**Frontend tests** run under the workspace runner from a single root install.
Desktop frontend packages have their own unit suites. Ordinary colocated Go
tests cover the desktop's Go backend.

**Face parity** checks the CLI, the MCP server and the desktop against one
committed set of expected results. `host/facetest` writes one fixture from one
description and embeds one set of expected replies. Each face's own suite builds
the fixture, calls its own entry point, and compares. The entry points are the
cobra verb, the MCP tool or resource through a real server session, and the
desktop backend method. `make face-parity` runs all three. A known gap between
two faces is pinned by a test that asserts the gap. When the gap is closed, that
test fails.

`make help` is the catalog of test targets. It is generated from the Makefile,
so it stays current. When iterating, run a single test directly: `go test
./core/flow/ -run TestExecutorCancellation -v`.

### Eval bands {#evals-three-bands}

An eval measures something a unit test cannot assert. Examples: how well a model
translates with kapi's context, whether an agent uses kapi at all, and whether a
converter keeps the text. What its numbers mean depends on what it tests. So the
evals are split into three bands by subject. Within each band, an eval sits next
to the AD series that describes what it measures.

| Band | Subject | What the numbers can do |
| --- | --- | --- |
| **Engine** | kapi's own code, deterministic | gate a build |
| **Model** | a model's output, sampled | be tracked over time |
| **Agent** | an agent's behaviour, scored per scenario | be read with its transcript, on a maintainer's machine |

Each eval is a small program under `scripts/`. It has a make target, a
`-publish` variant where a run costs calls, and a committed dataset that the site
renders. [The testing and docs pipeline note](/contribute/implementation/assurance/testing-and-docs-pipeline#eval-programs)
lists the evals, their targets and the cover page.

Published measurements follow these rules:

- **A sampled eval is reproducible.** The evals that spend model calls set the
  temperature to 0 and record it in the dataset. A test checks that every
  provider sends the temperature it was given. A judged score is published only
  after the judge has been validated against human labels
  (`make judge-label`, `make context-eval-validate`).
- **The whole transcript is published, per pass.** An agent eval records every
  message, tool call and tool result of every pass under
  `web/static/skill-eval/transcripts/`. The site fetches the transcript when a
  reader opens a row. The recorder removes workspace and home paths.
  `make check-eval-publishable` rejects a transcript that contains something
  shaped like a credential.
- **An agent is confined.** Each scenario runs in a throwaway workspace with
  only the project's own settings. A maintainer's installed skills and servers
  therefore cannot affect the measurement. The subject checkout is extracted
  fresh for each run, because an agent changes the tree it reads.

No agent or model eval runs in CI. They run real models and real agents and need
local credentials. A build reads only the committed dataset. The dashboards are
published under the site's **Tests & Evals** navigation.

### Check coverage and workflow evidence {#check-coverage-and-workflow-evidence}

A recorded check result contains:

- the input;
- the effective guidance;
- the source and binary identity;
- analyzer coverage;
- the raw findings.

A score is a roll-up of the findings written. A result with zero findings does
not show that an analysis ran. Malformed model output and failures in the
governing context are reported as operational errors. They are never reported as
successful empty reports.

Source-only content is checked as authored content. This also applies in
projects that have translated targets. A source file passed by name and a source
file selected through the project get the same content checks. Translation
checks apply to target content that is declared or explicitly requested. They
also apply to each translation stored in a bilingual file beside its source.

Release-gate evidence records what was measured, including empty scopes.
Per-input context evidence records:

- the effective voice selection and project channel;
- explicit overrides;
- whether terms were supplied.

This evidence comes from the resolution the checker used. It is not
reconstructed from a passing result.

A rule demonstration is development evidence for that rule. Quality evaluation
uses separate document families and clean counterexamples. Semantic and
reader-facing judgments have independent labels. An experiment meant to show the
checker's value does not use the product's own checker as its only judge.

Agent comparisons keep the task, model, relevant guidance and resource limits
the same. They counterbalance order and keep failed and capped runs. Fewer edits
or tool calls do not show better quality. Reports separate consequential errors,
human acceptance, actual review time, latency and cost. They state uncertainty
and list outcomes that were not measured.

Paired agent studies compare four conditions:

- ordinary file tools;
- the shipped skill with CLI access;
- MCP access without the skill;
- the edit commands alone, with no project.

Each agent host runs the same content tasks in all conditions. Model identity
and effort are fixed within a comparison. Results from different models are kept
separate. The source guidance is equally available in every condition.
Independent validators inspect the output artifacts. Semantic acceptance and
reviewer time need human evidence. They stay unmeasured until that review
happens.

The paired runner prepares workspaces without model calls. Before any
inference, it reads each cell's surface through the agent host. A cell is not run
if it exposes another condition's integration, or the developer's own skills,
plugins or MCP servers. Live runs use an explicit session allowance. Started and
failed attempts are kept across resumes. Subscription usage is reported
separately from API-equivalent cost. Raw study records stay local until they are
reviewed for publication. Pilot documents are used to develop the harness.
Scored evaluations use separate document families.

MCP preparation records server capabilities through protocol discovery. Three
kinds of evidence are kept separate: the server is ready, the host exposes it,
and an agent was seen using it. A ready server alone shows neither of the other
two.

Assigned conditions keep attempts that never use the integration. Observed use
and resolved check scope are reported next to artifact validity. So a completed
task alone does not count as successful context retrieval or checking.

Explicitly instructed diagnostics test host exposure and execution separately
from natural discovery. They share the persistent session allowance with
ordinary tasks and have their own phase in saved reports.

See [Paired agent evaluation](../../implementation/assurance/paired-agent-evaluation.md)
for the manifest, execution stages and evidence records.

The agent evaluation keeps the integration fixed. It measures what agents do
with a project's context: whether they follow the rules a person set, and whether
what they record matches the project's conventions. It runs on a generated
repository. The repository's conventions are written down as an answer key,
together with one habit the project is inconsistent about. Generation rejects
pages that contradict the key. Scoring is deterministic and defined in code. A
person's review of what agents recorded is collected as answers; it is never
inferred. Each part that refers to product vocabulary is in one place. See
[Agent evaluation](../../implementation/assurance/agent-evaluation.md).

Performance measurements separate CLI work in a fresh process from persistent
sessions. They also separate cold initialization from warm operation. Raw
samples state their hardware, corpus, cache conditions and phase boundaries.
Host timings exclude process startup and encoding unless these are measured
explicitly. A fresh process does not mean a cold operating-system page cache.

Illustrations and recorded playback are labeled where the reader sees them.
Demo scripts and narration disclose prepared repairs. A script is an instruction
for a future capture. It does not show that the capture exists.

### The documentation site {#the-documentation-site}

The site at `web/` uses [Docusaurus](https://docusaurus.io/) 3 with React 19.
[The testing and docs pipeline note](/contribute/implementation/assurance/testing-and-docs-pipeline#site-layout)
describes its layout.

A single content-docs instance serves everything from `web/docs/` with
`routeBasePath: "/"`. Audiences are separated by top-level section. There are
no separate plugin instances. User-facing docs are under `kapi/`, `framework/`,
`react/`, `toolbox/`, and `reference/`. Contributor docs are under
`contribute/architecture/` and `contribute/implementation/`.

The site is itself a kapi project. The dogfood recipe reads `web/docs/` as a
collection. It writes each target locale under `web/i18n/<locale>/`. That
directory is gitignored and regenerated by the loop, and is never edited by
hand. Every page, the sidebar labels, the React pages and the site chrome are
available in the pseudo locale (`qps`). A string that was missed by extraction
therefore appears as plain English on a page where everything else is marked. A
language switcher lists the locales the site builds. The source locale builds
strictly: a broken link fails the build. A target locale only warns, because a
translation that is behind is pending work and not a defect.

Architecture decisions are grouped by concern. When a subsystem changes, its
decision is **updated in place**; new decisions are not appended by date. Each
one describes the current state of its subsystem. The history is in version
control. Implementation notes contain tactical detail (schemas, algorithms,
routes) that would make a decision document too long.

Production is hosted on GitHub Pages and deployed on push to the main branch.
Large assets (videos, screenshots, ML models, the WebAssembly engine) are served
from a CDN and are not committed. So `static/video/` and `static/wasm/` are
build outputs and are not in version control. This decision does not cover that
delivery detail; see [CDN assets](/contribute/implementation/repo/cdn-assets).

### The walkthrough pipeline {#the-walkthrough-pipeline}

Demo assets for the site come from one authored unit, compiled into two
artifacts:

1. **The walkthrough prompt** is written by a person. It has an ordered scene
   list whose `smoke_contract` lists the commands to re-run for regression. Its
   prose is the source of truth for everything on the published page.
2. **The interactive embed** is generated deterministically from the companion
   scene file and committed. The browser renders it live against the CLI
   compiled to WebAssembly.
3. **The published page** combines the prompt's prose with the embed. Where a
   narrated explainer exists, the page also includes a themed video.

[The testing and docs pipeline note](/contribute/implementation/assurance/testing-and-docs-pipeline#walkthrough-pipeline)
lists the file locations, the generator and its commands, and the page markup.

The site generates no screenshots of its own. `web/static/img/` contains logos
and favicons, plus any image set staged from the assets bundle.

### Real systems {#real-systems}

Demo assets run against real infrastructure. The embeds run the real CLI,
compiled to WebAssembly, against fixtures under the scene directory. No command
is mocked. Harness recordings run real binaries, a real identity provider, and a
real database suited to the surface: SQLite for local stores and PostgreSQL for
server-backed workflows. Third-party services outside this project (translation
providers, external model APIs) may be mocked for isolation. Nothing else may be
mocked.

`make docs-verify-snippets` re-runs the `smoke_contract` of each prompt with the
WebAssembly CLI. This confirms that the documented commands still pass. A
behaviour change that breaks a documented command fails the contract.

### Asset generation and staging {#asset-generation-and-staging}

Videos, screenshots, and ML models are produced on a developer machine and
published to the CDN. CI does not produce them. The site refers to them by URL.
[The testing and docs pipeline note](/contribute/implementation/assurance/testing-and-docs-pipeline#asset-generation-targets)
lists the make targets.

CI does **not** record, render, or stage assets. The site builds with the CDN URL
set and refers to the assets there. CI builds the WebAssembly playground and
publishes it to the CDN by commit. A person who edits only documentation text
uses the live CDN assets. To preview without the CDN, they can stage assets on
the same origin on demand.

### Verification checklist for surface changes {#verification-checklist-for-surface-changes}

Before committing a change that affects documented behaviour:

1. Lint, format, and typecheck pass across the frontend.
2. Frontend unit tests pass.
3. Production builds succeed.
4. The Go build succeeds.
5. Affected `smoke_contract`s still pass under `make docs-verify-snippets`.
6. Affected embeds are regenerated. Where a demo video changed, it is
   re-rendered and republished.
7. The prose passes `make check-docs-prose`, which runs `kapi check` over the
   documentation under the project's own voice profile.
8. Every sidebar id resolves to a page (`scripts/check-sidebar-ids.sh`). The
   desktop's generated bindings are current when a bound Go type changed
   (`scripts/check-wails-bindings.mjs`).
9. The three faces still give the same results (`make face-parity`), and the
   desktop mentions no interchange format (`scripts/check-desktop-interchange.sh`).
10. The JSX translatability table and its Go copy match
    (`make check-translatability`).

## Consequences {#consequences}

- Documentation is stored with the code, so it changes with the feature.
- Separate sections for the two audiences give clear navigation without a second
  site.
- Architecture decisions and implementation notes can be read both in the
  repository and on the published site.
- Demo assets are generated from actual commands and interfaces. They cannot
  describe a removed version without anyone noticing.
- One authored walkthrough prompt produces both the generated embed and the
  published page. So a documented command and its in-browser playground always
  match.
- Recordings run against real systems. A breaking change in identity or an API
  therefore shows up as a recording failure, which is an early warning of
  integration regressions.
- The pyramid gives coverage at every level, each with a suitable trade-off of
  speed and cost. The build-tagged end-to-end suite stays out of the ordinary
  test run.
- An eval's band states what its number can be used for. A published number
  includes the temperature it ran at and the transcript behind it.
- The site is translated through the same loop it documents. A gap in extraction
  shows on the page before a user reports it.
- The library, CLI, and desktop share one documentation stack. The documentation
  has a single source, and no infrastructure is duplicated.

## See also {#see-also}

- [The framework and its modules](../foundations/framework-and-modules.md): the module layout the isolated builds check
- [Parity with the Okapi Framework](parity.md): the fidelity harness above the pyramid
- [Prompts and batching](../multilingual/prompts-and-batching.md): the batch eval and its kept record
- [The kapi CLI](../surfaces/kapi-cli.md): the surface the embeds run
- [Kapi Desktop](../surfaces/kapi-desktop.md): the desktop surface and its tests
- [Agent surfaces](../surfaces/agent-surfaces.md): the skill and MCP evals in the agent band
- [Testing guide](/contribute/testing): how to write tests for a new format or tool
- [CDN assets](/contribute/implementation/repo/cdn-assets): where the generated assets are stored

## Implementation notes {#implementation-notes}

- [Testing and documentation: suites, evals and the docs pipeline](../../implementation/assurance/testing-and-docs-pipeline.md): the test pattern, eval programs, site layout, walkthrough generator and asset targets
- [Agent evaluation](../../implementation/assurance/agent-evaluation.md): the context-use evaluation on a generated repository
- [Paired agent evaluation](../../implementation/assurance/paired-agent-evaluation.md): the integration comparison runner
- [CDN asset offloading](../../implementation/repo/cdn-assets.md): where large documentation assets are served from
- [Brand tokens and the documentation palette](../../implementation/repo/docs-palette.md): the palette the documentation site uses
