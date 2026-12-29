---
id: grammar-rule
sidebar_position: 23
title: Running the grammar rule
description: The parse operation of the kapi-check plugin, the batches the host sends, the kept parses, and how the model turns a text into a tree.
keywords: [implementation note, grammar, parser, kapi-check, ONNX, check cache]
architecture: ../../architecture/engine/grammar-rule.md
---

# Running the grammar rule

Implements [The grammar rule](../../architecture/engine/grammar-rule.md).

## The parse operation {#the-parse-operation}

The host sends one JSON line to the plugin and reads one
(`plugins/check/checkproto`):

```json
{"id": 3, "op": "parse", "texts": ["Kapi reads it."], "model": "kniv-v8-small-en"}
{"id": 3, "parses": [[{"start": 0, "end": 4, "lemma": "kapi", "tag": "PROPN", "head": 1, "relation": "nsubj"}]]}
```

`start` and `end` are byte offsets, and `head` is the index of a word, or -1 for the root.
The example shows the first word only. An inline code span in the block is the word
`CODE` in the text that the plugin receives, so a file name in code can be a subject.

## The host {#the-host}

`host/check_grammar.go` makes one check for a run. The files of the run share one plugin
process, which starts with the first block that has no kept parse. A request has at most 64
blocks and about 32 KB. A block over 128 KB is left out before the host looks for the
placeholders in it. One pass over the text finds them, so the time grows with its length
only.

`host/check_grammar_parses.go` keeps the parses in the table `parses` of `checks.db`,
beside the [check cache](https://github.com/neokapi/neokapi/blob/main/docs/internals/performance.md#the-check-cache).
New parses are written in groups of 256, so a first run that you stop keeps most of its
work. A parse that no run reads for 90 days is deleted. `KAPI_NO_CHECK_CACHE=1` switches
it off.

The key of a checked file and the fingerprint of the project snapshot contain the plugin,
the version of the model and whether the rule can run. A run in which the plugin stopped
with an error records neither.

## Unlisted forms {#unlisted-forms}

`core/check/parsedforms.go` finds the forms of a list of words and phrases in a parse, and
`core/profile/unlistedforms.go` makes the findings from the word rules of a point: those
of the terms store, of a starter pack and of the workspace. The files at a point share one
search.

A word of the text is a form of a word to avoid when the parser tags it as a noun, a verb,
an adjective or an adverb, and gives it the same base form. The parser gives some verbs a
wrong base form, such as "implemente" for "implementing", so a verb with a regular ending
of the word counts too. In a phrase, one word takes the form, and the others are as in the
rule: "signs up" for "sign up".

A text is parsed only when it has a word that can be such a form. The word begins as the
word to avoid does, without a last "e", "y", "d" or "f", and is at most four letters
longer. A text with listed forms only is not parsed.

## The part of speech of a word rule {#part-of-speech}

`core/check/partofspeech.go` compares the `part_of_speech` of a word rule with the tags of
the parsed words in a finding:

| `part_of_speech` | Tags |
| --- | --- |
| `noun` | `NOUN`, `PROPN` |
| `verb` | `VERB`, `AUX` |
| `adjective` | `ADJ` |
| `adverb` | `ADV` |

A phrase is kept when one of its words has the tag. The findings come from the word search
of `kapi check` (`voice-vocab-check`), which marks each finding of such a rule as one that
reports, with the metadata `part_of_speech` and `part_of_speech_unchecked`. The host then
parses the texts of these findings only, leaves out the uses with another part of speech,
and removes the second mark from the others. A finding with that mark has no fix. An
unlisted form is compared with the same tags.

`WordingDefaults.ReportsByPartOfSpeech` in `core/project/wording.go` returns whether the
rules are applied in this way in content of a language. `host/check_partofspeech.go` does
the parsing for `kapi check` and for the gates of `kapi check --ship`. The other places
parse nothing, so they report each use: the findings on the source in Review, the check of
a block before its translation, and each check of a source text on a server, which takes
the setting from the project settings of the last push. None of them fails because of such
a rule.

`WordRuleFails` in the same file returns whether a use of a word to avoid fails, from the
advisory mark, the part of speech and the state of the grammar rule. The word search, the
count of rules and the list of `kapi rules` use it, and so does `GuidedPartOfSpeech`, which returns the
part of speech for the guidance. `rulesview.SayThisNotThat` puts it into `not_as` of a
line, and leaves it out when two rules about the word differ. For the guidance, the grammar
rule counts as on when the source at the point is English and the project has no English
target language (`KapiProject.ComparesPartOfSpeech`), because translations are checked
without the rule. The rules beside an open document on a server use the same function. A
caller without the rule gives none, and its lines have the part of speech of advisory rules
only.

`execution.part_of_speech` in the report has the number of rules (`report_only`), counted
once for a run, and `checked`, which is false when a finding stayed without a parse because
the plugin did not run.

## The model {#the-model}

`plugins/check/internal/parse` splits a text into sentences and words, runs the model on
windows of up to 64 words and builds the tree from the scores of each pair of words
(`tree.go`). The memory at the peak depends on the longest window: with these limits it was
316 to 350 MB in three runs over our documentation, and with windows of 128 words and
sentences of 200 words it was 480 MB, for the same processor time. One text at a time
needs less memory than a batch and is not slower.

Three limits keep a window small. The other sentences and windows of the text are parsed.

| Limit | What is left out | Longest in our documentation and that of others |
| --- | --- | --- |
| 100 words | The sentence | About one sentence in 750 is longer |
| 1,000 bytes, with one space between the words | The sentence. A window has the same limit | 591 bytes |
| 1,024 tokens, the longest input that the publisher of the model states | The window, with every sentence in it | 174 tokens |

The limit in bytes is for a text without spaces, such as an encoded value: it is one word,
and one token for each one or two bytes. The tokenizer makes at most one token of a byte,
so the limit in tokens applies only when it replaces a character with a longer one. An
English sentence has about 1.2 tokens for each word (median). With one block at the limits,
the peak memory of the plugin was 253 MB, and with 120 blocks of different lengths up to
the limits it was 297 MB. A word of 8 KB needs 2.9 GB without the limit in bytes.

The build tag `onnx` includes the engine. A build without it returns an error for the
operation, and the tests of the words, the windows and the tree run in both.

A file that its publisher no longer offers stops the download with an error that contains
the address. The rule then has the same state as with a missing model.

## Accuracy {#accuracy}

A finding is right when a thing is the subject of a verb for people. The sentences come
from documentation of this project and of others, and from general English such as news
and fiction. Each sentence was judged before the rule ran on it, and the table has the
first count, before any change to the rule because of it.

| Set | Findings | Right | Harmless | Wrong | Uses found |
| --- | --- | --- | --- | --- | --- |
| First | 83 | 79 | 0 | 4 | 79 of 89 |
| Second | 77 | 72 | 3 | 2 | 72 of 82 |

In the documentation in both sets, no finding was wrong. Twelve sentences of the second
set, with the noun "name" or "promise" after an article, were counted as no use without
a judgement of their own, and the rule reports none of them. Both sets are known now, so
a later change of the rule needs a new set.

### Unlisted forms {#accuracy-of-unlisted-forms}

The test part of the Universal Dependencies English EWT treebank has the base form of each
word, written by people. The measurement took each word with two or more uses of another
form as a word to avoid: 341 words in 2,077 sentences.

| Measure | Result |
| --- | --- |
| Findings | 1,296 |
| Findings with the base form of the treebank | 1,280 (98.8%) |
| Uses with the beginning of the word that the search found | 1,280 of 1,310 (97.7%) |
| Uses that begin another way, such as "had" for "have" | 311, none is looked for |

Seven of the other 16 findings are in names such as "alt.animals". The training data of
the model has another part of the same treebank, so a text of another kind can give a lower
share. In 65 pages of our documentation, a list of 56 words had 567 findings with 39
different forms, and each one was a form of its word.

## Tests {#tests}

`core/check/grammar_test.go` contains sentences with their parses from the model, so the
rule is tested without the plugin. `host/check_grammar_test.go` and
`host/check_partofspeech_test.go` replace the plugin with one that returns fixed parses. `TestParseSmoke` in the plugin runs the real model, and needs
the build tag `onnx`, the ONNX Runtime library and the model.

`TestGrammarCheckWithItsModel` in `kapi/e2e` uses the real kapi binary, plugin and model. It
installs the packaged plugin, downloads the model with `kapi models pull`, and compares the
findings of two short texts and their positions. It also compares the part of speech of a
word in the sentences of `grammar_sentences_test.go`, where most words are in two uses, such
as a noun and a verb. The test has the list of the errors that we accept, and fails when a
new model or a changed rule gives another list. The workflow `grammar-model.yml` runs it on
Linux and Windows when a pull request changes the plugin, the rule or the model download. To
run it on your machine, package the plugin with `scripts/package-check-plugin.sh` and give
the archive to `scripts/test-grammar-model.sh`. The test fails when the archive or the model
is missing.
