---
sidebar_position: 18
title: Redaction
description: Keep names, codenames and secrets out of the text kapi sends to a model or a translator, and put them back in the translation.
keywords: [redaction, sensitive content, privacy, placeholders, translation, data protection]
---

import { RedactionDiagram } from "@neokapi/docs-shared";

# Redaction

Redaction keeps a person's name, an unreleased product or a secret out of the
text that a model or an outside translator receives. kapi replaces each value
with a placeholder before it sends the text, and puts the original back in the
translation. The originals stay on your machine.

<RedactionDiagram
  original="Email Sarah Chen the Project Halcyon launch date."
  redact={[
    { text: "Sarah Chen", label: "<x id=p1/>" },
    "Project Halcyon",
  ]}
  translated="Envoyez à Sarah Chen la date de lancement de Project Halcyon."
  notes={["", "what the model receives", "originals restored on your machine"]}
/>

## What it does not cover {#what-redaction-does-not-cover}

- **An agent that reads your files.** It reads the originals in them. kapi's MCP
  tools for reading content return the originals to the agent too.
- **The files on your machine.** Your source files, the translations, the content
  memory and the terms store contain the originals.
- **Images and speech.** Rules apply to text, and `media-refine` sends a picture
  or a sound clip as it is.
- **Another spelling, an inflected form or a translation of a name.** Each needs
  [a rule of its own](/framework/redaction-reference#how-a-rule-finds-a-value).
- **A server.** kapi sends nothing to a connected server while redaction is on, and a
  server that reads your repository stores nothing from it. See
  [Redaction in a project with a server](#redaction-and-a-connected-project).

## Set it up {#recipe-configuration}

<span id="rules-file" />

1. List what to withhold in a rules file. The list is itself sensitive, so add the
   file to `.gitignore`.

   ```yaml title="redaction.yaml"
   version: v1
   rules:
     - term: Sarah Chen
       category: person
     - term: Project Halcyon
       category: product
       flags: [ignorecase]
     - pattern: 'ACME-[A-Z]+-\d+'     # a regular expression
       category: product
   ```

2. Turn redaction on in `kapi.yaml`.

   ```yaml title="kapi.yaml"
   defaults:
     source_language: en
     target_languages: [fr, de]
     redaction:
       enabled: true
       rules: redaction.yaml
   ```

3. <span id="in-process-secure-translate" />Translate a file with the built-in flow
   `secure-translate`. It redacts, translates and restores in one run.

   ```bash
   kapi run secure-translate -i docs/launch.md --target-lang fr -o launch.fr.md
   ```

4. To see what the model received, add `--explain-prompts`. The text reads
   `Email <x id="p1"/> the <x id="p2"/> launch date.`

A new or changed rule applies from the next run. kapi does not translate finished
blocks again because of it.

## What each command does {#workflows}

| Command | With redaction on |
| --- | --- |
| `kapi run secure-translate` | Redacts, translates and restores. Without rules for the file it stops and sends nothing. |
| `kapi up`, `kapi run <flow>` | Your flow needs a `redact` step before the first step that sends text out. Without it, kapi stops before it sends anything. |
| `kapi exec <tool>` | Redacts before a tool that calls a model or runs another program, and restores after it. |
| `kapi extract` | Writes placeholders into the file for the translator. `kapi merge` restores the originals. |
| `kapi translate` | Stops, and prints the `secure-translate` command to run instead. |
| `kapi push`, `kapi up` in a project with a server | [Stops before it sends anything](#redaction-and-a-connected-project). |

A model on your own machine is the exception. A flow of your own without a `redact`
step runs with it, and the model reads the text as it is.

The rules also apply to the AI actions in Kapi Desktop, to `kapi voice check --ai`,
to `kapi terms expand` and to the MCP tools that call a model. They cover everything
that goes with the text, such as the text around it, the terms and the instructions
([the full list](/framework/redaction-reference#what-the-policy-covers)).

To redact in `kapi up`, put the steps into the flow of your project:

```yaml title="kapi.yaml"
defaults:
  flow: translate-safely
flows:
  translate-safely:
    steps:
      - tool: redact
      - tool: translate
      - tool: unredact
```

## Send a file to a translator {#external-extract-translate-merge}

```bash
# Write files with placeholders in place of the values
kapi extract --target-lang fr

# When the translated file is back, put the originals into the result
kapi merge -i out/docs-launch.md.en-to-fr.xliff
```

The translator must keep the placeholders. The originals never leave your machine, so
run `kapi merge` on the machine that made the extract. To add rules for one extract,
use `--redact-rules <file>`.

If a block still contains a value after redaction, kapi leaves it out of the file and
prints a warning with its number.

## Let a model find the names {#detection}

Rules find what you list. The `entity-extract` step finds names you did not list. Run
your rules first, so that this step does not send the values you know about:

```yaml title="kapi.yaml"
flows:
  find-names:
    steps:
      - tool: redact                 # your rules
      - tool: entity-extract
      - tool: redact                 # the names the model found
        config:
          detectors: [entities]
      - tool: translate
      - tool: unredact
```

`entity-extract` sends the text to your AI provider to find the names. If they may not
leave your machine, use a model that runs on it, for example with `--provider ollama`.
See [Names a model finds](/framework/redaction-reference#names-a-model-finds) for what
this step can miss.

## Other rules for some files {#rules-for-some-files}

A collection, or one item in it, can have a `redaction:` of its own. It replaces the
one under `defaults` for those files, and the two are not combined.

```yaml title="kapi.yaml"
collections:
  - name: legal
    redaction:
      enabled: true
      rules: legal-redaction.yaml
    content:
      - path: "legal/*.md"

  - path: "src/locales/*.json"
    redaction:
      enabled: false                 # nothing is withheld here
```

## Redaction in a project with a server {#redaction-and-a-connected-project}

A push sends more than the text of a file, and kapi cannot redact all of it. While
any `redaction:` in `kapi.yaml` is on, these commands therefore stop before the first
request:

- `kapi push`, also with `--dry-run` or `--preview`, and also for a file without rules;
- `kapi up`, also with `--local`, because it pushes at the end;
- `kapi context sync`. With `--no-push` it reads what others shared, and works.

The same applies in Kapi Desktop, for the MCP tools and for an automation. `kapi pull`,
`kapi up --plan`, `kapi exec` and `kapi extract` work.

A server can also read the files itself, when the repository is connected to it. That
sync stops too, before the server stores anything. It stops for a `kapi.yaml` in the
folder of a file it reads, or in any folder above it, and also when the redaction
setting in that `kapi.yaml` cannot be read.

If the server may store the values, set `enabled: false`. If it may not, remove the
`server:` block, disconnect the repository from the server and work on your machine.
When you turn redaction on in a project that is already connected, the content sent
before stays on the server.

## Look up {#look-up}

| Question | Section |
| --- | --- |
| <span id="what-the-policy-covers" />Which parts of a request are redacted? | [What the rules cover](/framework/redaction-reference#what-the-policy-covers) |
| <span id="how-a-rule-finds-a-value" />Does a rule find a name in bold, or in a link? | [How a rule finds a value](/framework/redaction-reference#how-a-rule-finds-a-value) |
| <span id="texts-kapi-leaves-out" />Why does a block have no translation? | [Blocks kapi leaves out](/framework/redaction-reference#texts-kapi-leaves-out) |
| <span id="where-the-originals-live" /><span id="how-it-stays-local" />Where are the originals, and what may I delete? | [Where the originals are](/framework/redaction-reference#where-the-originals-live) |
| <span id="redacted-kpz-packages" />Can I redact a `.kpz` package? | [Packages](/framework/redaction-reference#redacted-kpz-packages) |
| <span id="turning-a-rule-on-or-off" />What happens when I change a rule? | [When a rule changes](/framework/redaction-reference#turning-a-rule-on-or-off) |

The design is described in [Redaction and clearance](/contribute/architecture/context/redaction).
