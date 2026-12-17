---
title: Source Language Preparation
sidebar_position: 3
---

# Prepare a page before translation

Your menu says “Dashboard”, but the English help text sends customers to
the “control panel”. Correct the source before the same mismatch reaches
the French and German pages.

## Start with the source {#why-fix-the-source-first}

Check where the instruction leads. If the control panel and the dashboard
are different screens, ask the writer which screen the customer needs.
Here both names refer to the page that shows account activity. The menu
uses “Dashboard”, so the help text should say “Open the dashboard.”

## Check the English files {#checks-on-source-content}

Save this message as `src/locales/en/app.json` in a new directory.

```json
{"open":"Open the control panel."}
```

From that directory, check the English files. This example applies a rule
only to the folder whose messages refer to the account dashboard.

```bash
kapi check src/locales/en/ --validate strict --forbid "control panel"
```

The command exits **3**. The finding points to `app.json:open` and names
the phrase to review. You can run this check before you have a project,
a server connection or a translated file.

### Read the findings {#built-in-rules}

`--validate strict` asks the file reader to report structural and encoding
problems and makes major problems fail the check. `--forbid` adds a pattern
to look for in the source text. The phrase in this exercise is an editorial
decision for this folder.

A comparison of placeholders or required translations needs a target.
Run those checks once you have a [draft](/cli/use-cases/website-translation).

## Apply the decision {#example-flows-for-source-prep}

### Use the same term across pages {#term-consistency-check}

If the rule also applies to other pages, record the decision on the
[concept](/server/terminology) and review its scope. In a connected
project, [pull](/cli/commands/pull) the reviewed terms and check the
source with `kapi check src/locales/en/`. A forbidden term can fail a
source check. An advisory rule reports the use for review.

### Estimate the work {#scoping-and-content-stats}

```bash
kapi inspect --stats src/locales/en/app.json
```

The example has one block. In a project with target languages and paths,
use [`kapi up --plan`](/cli/commands/up) to see what content memory can
supply and what remains to translate.

### Correct the instruction {#cleanup}

Keep the message key and replace the text in `app.json`.

```json
{"open":"Open the dashboard."}
```

Repeat the original check with `--forbid "control panel"`. It exits **0**
for the corrected file. Read the instruction in the interface before you
send it for translation.

## Check changes before merging {#ci-integration}

### Before a push {#pre-push-check-gate}

Run the same source check from the repository root. You can also include
it in an existing pre-push hook. Keep the exit status so a failing check
stops the push.

### GitHub Actions {#github-actions}

In a [workflow that installs kapi](/cli/use-cases/github-actions), add
this step after checkout and setup. It checks the files in the pull
request's working tree without calling Bowrain.

```yaml
- name: Check account instructions
  run: kapi check src/locales/en/ --validate strict --forbid "control panel"
```

## Related {#related}

- [Translate and review a help page](/cli/use-cases/website-translation)
- [Check translations against workspace terms](/cli/use-cases/brand-terminology-ci)
