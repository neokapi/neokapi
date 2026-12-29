---
id: grammar-rule
sidebar_position: 11
title: The grammar rule
description: How kapi checks an English text with a sentence parser in an optional plugin, what each side guarantees, and what happens when the parser cannot run.
keywords: [neokapi, architecture decision, checks, parser, Universal Dependencies, plugin, model]
---

# The grammar rule

## Summary {#summary}

The grammar rule reports a thing as the subject of a verb for people, such as "the
schedule decided". It works on a **parse** of an English text: the part of speech of
each word, and the word it depends on. The optional `kapi-check` plugin makes the parse
with a model. The rule itself is plain code in the framework. The base forms in the same
parse give the forms of a word to avoid that its rule does not list.

## Context {#context}

The plain-wording check looks for the same mistake with a list of nouns. It misses a
thing that is not on the list and a subject that is far from its verb. A parse gives the
subject of every verb, but it needs a model and a native runtime. The framework has
neither, and the `kapi` binary links no code of a plugin.

## Decision {#decision}

- **The plugin parses, and the framework applies the rule.** The plugin returns words
  with byte offsets, a base form, a tag, a head and a relation, in the terms of Universal
  Dependencies. It has no part of the rule. A change of the rule needs no new plugin, and
  another parser can replace the model.
- **The host checks a parse before it uses it.** Each word lies in the text, in order, and
  its heads lead to a root. A parse that does not fit is an error of the plugin.
- **The rule is off by default.** A person turns it on with `--grammar`, and a project
  with `defaults.wording.grammar`. It uses the project's verbs, things and people of
  `defaults.wording`.
- **A finding only reports.** A parser makes mistakes, so no setting makes a finding of
  this rule fail a check.
- **Only a listed word fails a check.** A word rule applies to the words and the forms
  that it lists. Another form with the same base form is reported as
  `grammar.unlisted-form`, with the form to write and the form to add. The verdict is
  then the same on a computer without the plugin. A person adds the form to the rule. A
  rule marked `exact`, a name, and a suggested rule have no such finding.
- **A rule about one part of speech reports.** With the grammar rule on, a word rule with a
  `part_of_speech` of noun, verb, adjective or adverb never fails a check in English
  content. With a parse, only the uses with that part of speech are reported. Without one,
  each use is, with the condition in the suggestion. The verdict is then the same with and
  without the plugin, and on a server, which has no parser and applies the setting of the
  last push. The report has the number of these rules. With the grammar rule off,
  the field is information, and the word rule fails as any other one does.
- **The guidance permits no use that a check fails.** The writing guidance gives the part
  of speech of a word to avoid only where another use of the word cannot fail: for an
  advisory rule, and in a project where each check compares the part of speech. One
  function determines both. The part of speech is no input of a translation, so a change of
  it makes no translation out of date.
- **One finding for one place.** A finding on words that the plain-wording check, or a
  word rule, reports too is left out.
- **The manifest describes the model.** Its `purpose` connects it to the rule, so the
  host has no model id. Its `credits` list the model, the base model and the training
  data, each with the license its publisher states, and `kapi models` shows them.

### When the rule does not run {#when-the-rule-does-not-run}

| Case | `--grammar` | `defaults.wording.grammar` |
| --- | --- | --- |
| The plugin or the model is missing | The check stops with an error | The rule has the status `did_not_run` with the reason; the verdict and the exit code are those of the other checks |
| The plugin stops with an error, or misses its canary | The check stops, or did not run | As above, and nothing of the run is kept in the cache |
| The content is not English | The rule has the status `unsupported`, with the reason, and the verdict stays | The same |

The two columns differ because a person who types the flag asks for this rule, and a
project that has the key is checked on computers without the plugin.

### What is kept {#what-is-kept}

A parse depends on the text, the plugin and the version of the model, so it is kept in the
check cache of the project under these. The rule reads a kept parse again, so a new build
of kapi does not need the plugin for a text that it has parsed. A change of the terms
reads the kept parses too. Only a text with a form of a listed verb, or with a word that
begins as a word to avoid does, is parsed.

## Implementation notes {#implementation-notes}

- [Running the grammar rule](../../implementation/engine/grammar-rule.md)
