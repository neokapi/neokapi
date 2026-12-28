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

## The mark in a project's copy {#mark}

`skills.Stamp` adds one line at the end of the `SKILL.md` that kapi writes into a
project:

```html
<!-- kapi:owned 1.6.0 sha256:9dcd4ac3e666dc44 -->
```

It has the version of kapi and the first 16 digits of the SHA-256 of the text
above it. A development build writes `dev` as its version. The source file and the
published copies have no mark.

`skillFileStateOf` in `host/skillfile.go` compares the file in a project with the
one this kapi ships:

| The file in the project | What kapi does | Hint |
| --- | --- | --- |
| the same text, with any mark or none | leaves it | no |
| kapi's own, from an older release | updates it | yes |
| kapi's own, and one of the two versions is a development build | updates it | no |
| kapi's own, from a newer release | leaves it, with a line in the output | no |
| any other text | leaves it, with a line in the output | no |

The comparison and the digest use `\n` as the line ending, so a file that Git
checks out with `\r\n` is still kapi's own.

Releases before 1.6.0 wrote no mark. `host/skills/retired.sha256` lists the
digests of the files they wrote, and counts as older than every release. The list
is closed, because every file kapi writes now has the mark.
