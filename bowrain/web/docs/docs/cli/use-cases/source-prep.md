---
title: Source Language Preparation
sidebar_position: 3
---

# Source Language Preparation

Check, clean and prepare source-language content before a run translates it into every target language. kapi runs these checks locally and in CI.

## Why fix the source first {#why-fix-the-source-first}

A misspelled term, an inconsistent placeholder format or a missing sentence boundary in the source reappears in every target language. A fix in the source is one fix instead of one per language.

Common source problems:

- **Inconsistent terms**: the same concept called different things in different files
- **Placeholder errors**: mismatched or malformed variables (for example `%s` vs `%d` mismatch)
- **Whitespace issues**: trailing spaces, mixed line endings, zero-width characters
- **Length problems**: strings too long for UI constraints
- **Missing translations**: source strings without corresponding target entries

## Checks on Source Content {#checks-on-source-content}

Run quality checks directly on source files without any server connection:

```bash
# Run the rule-based checks on source content
kapi exec qa -i src/locales/en/ --source-lang en

# Check the source against the terms store's forbidden and retired terms
kapi check src/locales/en/ --termstore product-terms

# Validate XML/HTML structure in source strings
kapi xml-validation -i src/locales/en/
```

### Built-In Rules {#built-in-rules}

The `qa` tool validates:

| Rule           | What It Checks                                                 |
| -------------- | -------------------------------------------------------------- |
| `whitespace`   | Leading/trailing whitespace, double spaces, mixed line endings |
| `punctuation`  | Missing or mismatched sentence-ending punctuation              |
| `placeholders` | Placeholder format consistency and completeness                |
| `terminology`  | Required terms present and correctly used                      |
| `length`       | String length within configured limits                         |
| `patterns`     | Custom regex patterns (for example brand name capitalization)  |
| `characters`   | Invalid or unexpected Unicode characters                       |

## Example Flows for Source Prep {#example-flows-for-source-prep}

### Term Consistency Check {#term-consistency-check}

Create `flows/source-checks.yaml`, with `flows_dir: flows` in `kapi.yaml`:

Step config keys are the tool's own schema keys, in camelCase; see
[the tool reference](https://neokapi.github.io/reference/tools/qa).
kapi ignores an unrecognized key without an error, so a misspelled key
silently drops its check. The locale comes from the run's `--target-lang`, so
one flow serves every locale.

```yaml
name: source-checks
description: Validate source content quality before translation

steps:
  - tool: term-check
    config:
      case_sensitive: true

  - tool: placeholder-check
    config:
      flag_extra: true

  - tool: qa
    config:
      check_double_spaces: true
      check_doubled_word: true
      check_patterns: true
      check_target_inconsistency: true
```

Run it, then gate on the findings. The flow annotates the content, and
`kapi check` turns the findings into an exit code:

```bash
kapi run source-checks --target-lang fr
kapi check src/locales/en/*.json --target src/locales/fr/app.json \
  --target-lang fr
```

The command exits non-zero when a finding fails; advisory findings are
reported and fail nothing.

### Scoping and Content Stats {#scoping-and-content-stats}

Before starting a project, analyze the source content:

```bash
# Content stats (blocks, words, characters) across all source files
kapi inspect --stats src/locales/en/*.json

# Memory reuse, remaining work, and token estimate for the pending locales
kapi up --plan
```

### Cleanup {#cleanup}

`case-transform` normalizes the source; `whitespace-correct` tidies the target
against it, so it runs after a target exists. Step config keys are camelCase,
the same spelling as the tool's schema, which
[the tool reference](https://neokapi.github.io/reference/tools/whitespace-correct)
lists.

```yaml
name: cleanup
description: Normalize source case, then tidy the target's whitespace

steps:
  - tool: case-transform
    config:
      mode: title
      apply_source: true

  - tool: whitespace-correct
    config:
      normalize_spaces: true
      match_source_whitespace: true
      remove_zero_width_chars: true
```

## CI Integration {#ci-integration}

### Pre-Push Check Gate {#pre-push-check-gate}

Add the source checks to your CI pipeline so content that fails validation is never pushed to the server. Declare local automation rules at the top level of your `kapi.yaml` recipe:

```yaml
automations:
  - name: checks-before-push
    trigger: pre-push
    actions:
      - type: run_flow
        config:
          flow: source-checks
          fail_on_error: true
```

### GitHub Actions {#github-actions}

Run the source checks on every pull request that modifies content files:

```yaml
name: Source checks

on:
  pull_request:
    paths:
      - "src/locales/en/**"

jobs:
  source-checks:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7

      - uses: neokapi/setup-kapi@v1
        with:
          version: "1.2.0"
          plugins: bowrain@1.2.0

      - name: Run the source checks
        run: kapi run source-checks

      - name: Content stats report
        run: kapi inspect --stats src/locales/en/*.json --json
```

This catches source-language issues at the PR stage, before they propagate to translations.

## Related {#related}

- [Flows](/cli/flows/overview): available tools and flow configuration
- [Terms](https://neokapi.github.io/framework/terminology): managing terms stores
- [Rule-based checks](https://neokapi.github.io/framework/checks/rule-checks): rule-based content checks
- [GitHub Actions](/cli/use-cases/github-actions): CI/CD integration
