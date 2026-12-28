---
sidebar_position: 3
title: Voice profiles
description: Describe how your texts should sound in one file. Models and agents write by it, and kapi checks texts against it.
keywords: [voice profile, content checks, writing style, terminology, term rules, MCP, AI assistant]
---

# Voice profiles

A voice profile describes how your texts should sound: the tone, the style, and examples
of the right and the wrong way to say something. kapi uses the same profile in two
places. A model or an agent receives it before it writes, and a check compares the text
with it afterwards.

To make one for your project, follow
[Set up your brand guide in 10 minutes](/kapi/recipes/brand-guide-in-10-minutes).

## What a profile contains {#what-a-profile-holds}

```yaml title="voice.yaml"
name: Acme
tone:
  personality: [helpful, confident]
  formality: neutral
style:
  active_voice: true
  sentence_length: medium
  person_pov: second                  # "you"
  prohibited_patterns:
    - regex: '!{2,}'
      description: One exclamation mark is enough
      fails: true
examples:
  - before: Users can leverage the platform to achieve synergy.
    after: Your team can use the workspace to work together.
    explanation: Active voice, no jargon
terms:
  - term: leverage
    replacement: use
```

| Part | What it is for |
| --- | --- |
| `tone`, `style` | Guidance for the writer. A model can judge a text by it. |
| `prohibited_patterns`, `required_patterns` | Expressions that kapi searches for. |
| `examples` | The most useful part for a model. |
| `terms` | Words to use and to avoid. When you import the file, they move to your [terms store](/framework/terminology). |

A profile can also have other settings for a language, a channel or an author. The
[voice profile reference](/reference/serialization/voice-profile) has every field.

In a project, `kapi.yaml` selects the profile:

```yaml title="kapi.yaml"
defaults:
  voice:
    profile: Acme                     # or `pack: technical-docs`
```

## What is checked, and what fails {#what-voice-checks-assess}

| Command | What it finds | Uses a model | Can it fail a check? |
| --- | --- | --- | --- |
| `kapi check` | Words and patterns from your rules | No | A word to avoid fails, unless its rule has `advisory: true`. A pattern reports, unless it has `fails: true` |
| `kapi check --voice` | Text that differs from your examples. Needs the `kapi-check` [plugin](/kapi/plugins#check-your-writing) | A small one on your machine | No, it reports |
| `kapi check --grammar` | A thing described as a person, in English text. See [The grammar rule](/framework/checks/grammar-rule) | A small one on your machine | No, it reports |
| `kapi voice check --ai` | Tone, style and clarity, as a model reads them | Your AI provider | No, it reports |

- **No finding means that no rule matched.** Whether a promise or a fact in the text is
  right is for a person to check.
- **A failed analysis is an error.** If the provider returns no answer, or kapi cannot
  read the answer, the command stops and gives no score.

## The score {#compliance-scoring}

`kapi voice check` starts at 100 and takes 25 off for each finding that fails and 1 for
each one that reports. A rule that nobody has confirmed yet takes nothing off. The score
helps you to compare texts. Whether a check fails depends on the findings alone.

## Try it on a text {#voice-profiles-with-the-cli}

```bash
kapi voice show --profile-file voice.yaml            # what a model receives
kapi voice check --profile-file voice.yaml notes.md  # exit code 3: it fails
kapi voice rewrite --profile-file voice.yaml --input-text "Leverage our solution"
```

`rewrite` replaces the words that have a `replacement`, without a model. It lists the
words that have none, and you change those yourself.

## Starter packs {#starter-packs}

A pack is a ready profile to start from. `kapi voice profiles` lists them, and
`kapi voice show --pack technical-docs` prints one. If you select a pack in `kapi.yaml`,
its words apply beside your own, and a finding shows that it came from the pack.

## In a flow and with an agent {#pipeline-integration}

- The [`voice-vocab-check`](/reference/tools/voice-vocab-check) step checks words and
  patterns without a model. The [`voice-check`](/reference/tools/voice-check) step uses one.
- <span id="mcp-integration" />An agent reads the voice from the rules files that kapi
  writes into the project, and from `kapi context <path>` for one file. Over
  [MCP](/reference/mcp) it can call `voice_check` and `voice_rewrite`.

## Related {#related}

- [Checks](/framework/checks): what else kapi checks.
- <span id="go-library" /><span id="store" /><span id="scoring-and-resolution" /><span id="pipeline-tools" /><span id="starter-packs-1" /><span id="content-model-integration" />[Content memory, terms and voice from Go](/framework/stores-from-go#voice): the Go packages.
- [Voice profiles](/contribute/architecture/context/voice-profiles): the design.
