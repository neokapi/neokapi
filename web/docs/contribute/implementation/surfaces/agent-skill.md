---
sidebar_position: 4
title: "Agent skill: layout and distribution"
description: "The directory layout of the kapi Agent Skill source under host/skills/data/kapi, and the build targets that copy it into the plugin bundle, the marketplace, the portable skill collection, the dogfood checkout and the binary."
architecture: ../../architecture/surfaces/agent-surfaces.md
keywords: [agent skill, SKILL.md, kapi help, plugin bundle, make plugin-bundle, make publish-skill, go:embed, implementation note]
---

# Agent skill: layout and distribution

Implements [Agent surfaces: MCP and skills](../../architecture/surfaces/agent-surfaces.md).

## Layout {#layout}

```
host/skills/data/kapi/
├── SKILL.md            four habits, each in its CLI and MCP form, under 365 words
└── references/         the topics `kapi help <topic>` serves
    ├── edit.md         read → edit → write → verify
    ├── create.md       author → parse → check → revise
    ├── voice.md        retrieve guidance, score a draft, fix it
    ├── translate.md    translation and terminology
    ├── project.md      the project model
    ├── context.md      ask what applies, and notice when it moves
    ├── check.md        the report, its exit codes, the release gates
    ├── growing-context.md   the everyday calls, discovery, and the refresh path
    ├── toolbox.md
    ├── i18n.md         routes by detected stack into…
    └── i18n/           …per-ecosystem playbooks + a machine-readable registry
```

## Distribution {#distribution}

The following targets distribute copies from one source tree:

| Target | What it produces |
| --- | --- |
| `make plugin-bundle` | the Claude Code plugin bundle under `packages/kapi-claude-plugin` |
| `make publish-plugin` | mirrors that bundle to the `neokapi-plugins` marketplace repo |
| `make publish-skill` | mirrors the portable skill into the agent-skills collection, for any `SKILL.md`-aware tool |
| `make dev-skills` | copies `SKILL.md` into this repo's own `.claude/skills` for dogfooding |
| `host/skills` (`go:embed`) | the `SKILL.md` `kapi init` writes into a project (see [the wiring](../../architecture/surfaces/agent-surfaces.md#kapi-init-wires-an-agent-up)), and the topics `kapi help` serves |
