---
sidebar_position: 2
title: "Testing and documentation: suites, evals and the docs pipeline"
description: "The table-driven unit test pattern, the eval programs under scripts/ with their make targets, the documentation site's directory layout, the walkthrough generator and page markup, and the make targets that render and publish demo assets."
architecture: ../../architecture/assurance/testing-and-documentation.md
keywords: [testing, testify, evals, Docusaurus, walkthroughs, harness, CDN, implementation note]
---

# Testing and documentation: suites, evals and the docs pipeline

Implements [Testing and documentation](../../architecture/assurance/testing-and-documentation.md).

## The table-driven pattern {#table-driven-pattern}

Unit tests are table-driven with testify, each case a subtest:

```go
tests := []struct {
    name    string
    input   string
    want    string
    wantErr bool
}{
    {"simple", "hello", "HELLO", false},
    {"empty", "", "", false},
}
for _, tt := range tests {
    t.Run(tt.name, func(t *testing.T) {
        got, err := Upper(tt.input)
        if tt.wantErr {
            require.Error(t, err)
            return
        }
        require.NoError(t, err)
        assert.Equal(t, tt.want, got)
    })
}
```

## Eval programs and targets {#eval-programs}

The evals are under `scripts/` as small Go programs, one directory each:
`checkeval` (the content checks), `conversioneval` (converter text
completeness), `contexteval` (context-adherence lift), `batcheval` (the batch
ceiling, [Prompts and batching](../../architecture/multilingual/prompts-and-batching.md)), `priorabeval`
(the effect of a prior version), `authoringeval` (the voice checks and the
voice guide, with an authoring lab that reads a real, pinned repository and
infers its voice from its own docs), and `skilleval` (whether the Agent Skill
fires and whether an agent picks the right MCP tool,
[Agent surfaces: MCP and skills](../../architecture/surfaces/agent-surfaces.md)). Each has a make target of the
same name (`make check-eval`, `make conversion-eval`, `make context-eval`,
`make batch-eval`, `make authoring-eval`, `make skill-eval`, `make mcp-eval`),
a `-publish` variant where a run costs calls, and a committed dataset under
`bench/results/`. `make eval-index` rebuilds `docs/internals/eval-index.md`,
which lists what each eval covers, what it misses, its latest number and where
the dataset is. Each card reads its date from its dataset, so nobody types it
on the card.

## Site layout {#site-layout}

```
web/
├── docusaurus.config.ts     # site configuration (single docs instance at "/")
├── sidebars.ts              # docs sidebar
├── src/pages/               # custom React pages (home, reference grids)
├── docs/                    # all documentation, served at "/"
│   ├── kapi/                # CLI + desktop + get-started + guides + walkthrough MDX
│   ├── framework/           # concepts: content model, flows, formats, segmentation
│   ├── react/               # the i18n runtime for React
│   ├── toolbox/             # format-aware command-line utilities
│   ├── reference/           # generated command / format / tool reference
│   └── contribute/
│       ├── architecture/    # architecture decisions (this document)
│       └── implementation/  # schemas, protocols, algorithms
├── i18n/<locale>/           # translated docs, a build artefact the loop writes
├── walkthroughs/            # authored prompts: {id}.md + {id}.scene.yaml
├── scenes/                  # per-walkthrough embed fixtures, seeded in-browser
└── static/
    ├── img/                 # local images (logos, favicons)
    └── data/                # generated dashboard datasets
```

## Site builds and locales {#channels}

The Git ref selected by `.github/workflows/docs-kapi.yml` determines the
published site. `docs/stable` builds for the root of GitHub Pages. A
release advances that branch through `release-docs.yml`. Changes on
`main` build the development channel under `/next/`. A pull request
preview has its own base URL. `pages-deploy.yml` uses the artifact name
to distinguish the stable and development deployments.

A normal pull request builds English. A change to the locale inputs
selected by the workflow, or the `docs-all-locales` label, requests all
locales. The release and development channels build all locales.

- The pseudo-locale action generates `qps` before Docusaurus reads it.
- The bundle action downloads published `nb` and `qpa` translations.
  If the download is unavailable, it warns and the build uses the files
  on disk. Missing pages can fall back to English.
- `web/docusaurus.config.ts` reads `DOCS_LOCALES`. For a local source
  build run `DOCS_LOCALES=en make docs-build`. This checks built links.
  See [browser labs](../surfaces/browser-labs.md#verification) for the
  checks that run commands in the site.

## The walkthrough pipeline {#walkthrough-pipeline}

To change an interactive walkthrough, check its narrative, scene and page together.

1. **The walkthrough prompt** is the part a person writes. Each prompt is at
   `web/walkthroughs/{id}.md`. Its YAML frontmatter declares an ordered scene
   list. Each scene has an id, a kind, a binary, fixtures, and a
   `smoke_contract` of commands to re-run for regression. The prose sections are
   the source of truth for everything on the published page.

2. **The interactive embed** is generated from the companion
   `web/walkthroughs/{id}.scene.yaml`. `scripts/walkthrough-gen/gen.ts` compiles
   each scene into a playground embed config and keeps the prompt's
   `smoke_contract` in sync. It writes any fixture bytes that the embed seeds in
   the browser under `web/scenes/{id}/`. The generator is deterministic. It
   formats its output with the workspace formatter and writes no timestamps, so
   re-runs are idempotent:

   ```bash
   node --experimental-strip-types scripts/walkthrough-gen/gen.ts <id>     # one walkthrough
   node --experimental-strip-types scripts/walkthrough-gen/gen.ts --all    # all of them
   node --experimental-strip-types scripts/walkthrough-gen/gen.ts --check  # fail if any output is stale
   ```

   The embeds are committed, so the site builds directly from them. Regenerate
   them when the scene or generator changes. The snippet harness checks
   the commands declared in the prompt against the scene fixtures. The embeds render live in the browser against the
   CLI compiled to WebAssembly (`make web-wasm-cli`).

3. **The published page** interleaves the prompt's prose into the MDX under
   `web/docs/kapi/`. It embeds the playground as the primary artifact. Where a
   narrated explainer exists, it also embeds a themed video:

   ```mdx
   import { ThemedVideo } from "@neokapi/docs-shared";

   <ThemedVideo
     sources={{
       light: "/video/kapi/kapi-send-to-translator-light.webm",
       dark: "/video/kapi/kapi-send-to-translator-dark.webm",
     }}
     maxWidth="900px"
   />
   ```

   `ThemedVideo` matches the active colour scheme. The harness supplies matched
   light and dark WebM files. WebM is used for its size and quality.

## Asset generation targets {#asset-generation-targets}

Videos, screenshots and ML models are produced on a developer machine and published to the CDN:

```bash
make harness-videos        # render the narrated explainers (light + dark)
make harness-videos-staged # full pass: stack up → seed → record → narrate → package
make publish-cdn-videos    # publish the videos → CDN
make publish-cdn-all       # publish videos + images + models → CDN
make web-wasm-cli          # build the in-browser CLI → web/static/wasm/
```
