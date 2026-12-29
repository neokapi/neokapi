---
id: changed-values
sidebar_position: 24
title: Comparing the values of a block
description: Which numbers, dates and addresses kapi finds in a block, when two of them are equal, where a reviewer gets the result, and what the comparison does not find.
keywords: [implementation note, numbers, dates, facts.number, facts.date, commit check, core/check]
architecture: ../../architecture/engine/the-change-contract.md
---

# Comparing the values of a block

Implements [The change contract](../../architecture/engine/the-change-contract.md#hooks).

## Two functions {#two-functions}

`check.Facts(text, language)` returns the values in the text of a block, and
`check.MissingFacts(facts, other)` the values of one list that the other does not
have. Neither uses a model. `check.AddFactFindings` calls them for each changed block
and turns the result into findings. The rule is `facts.` and the kind of the value.

The text of a block comes from `check.NewGrammarText`, for each form of a plural.
Bold inside a value does not divide it, and a code span or a placeholder has no value.

## Values that are equal {#equal-values}

| Kind | Equal | Different |
| --- | --- | --- |
| `number` | 3 and three; 12,000 and 12 000; 5% and 5 percent; €12 and 12 euros; 180 seconds and 3 minutes; a month and one month | 40 seconds and 40 minutes; €12 and $12 |
| `date` | 3 May 2027 and 2027-05-03; 3 May 2027 and 3 May | 3 May and 4 May; 3 May 2027 and May 2027 |
| `time` | 14:30 and 2:30 pm | 14:30 and 15:30 |
| `version` | v1.6.0 and 1.6.0 | 1.6.0 and 1.6.1 |
| `link` | `https://kapi.dev/docs/` and `kapi.dev/docs` | two addresses |

- A number without a unit is equal to the same number with one, because "20 to 30
  minutes" gives the unit once.
- A number word without a unit matches a number in digits and gives no finding of its
  own. "The three outcomes" and "these outcomes" are equal.
- "A week" is a duration, except after a number or a word such as "times". "€12 a
  month" is a price per month.
- 03/05/2027 can be a day in March or in May, so it is equal to both.

A value that is gone and a new one of the same kind and unit make one finding, with
both values.

## Two wordings in review {#review}

`check.ChangedValues(before, after, language)` gives the same comparison as data, for a
person who decides between two wordings of a block in one language. A review surface
sends it as `changed_values`, beside the two wordings: each entry has the kind, the old
value in `was` and the new one in `now`.

| `changed_values` | Shown |
| --- | --- |
| Entries | Each old value with its new one, and "Gone" or "New" on a value without a pair |
| An empty list | "Same numbers and dates" |
| Absent | Nothing. Neither wording has a value, or a small number can be a word in the other one |

`reviewdeck.FixCandidates` adds it to a recycled and to an AI fix, and Kapi Desktop to an
AI proposal. It compares with the draft, so a value that the draft has wrong and the fix
has right is in the list too. The comparison never approves or rejects anything.

The edits that kapi records have a hash of the text and not the text, so there is no
such list beside a change that is already in the file.

## Languages {#languages}

`core/check/facts.go` reads digits of every script, symbols, short units such as `km`,
currency codes and addresses. The language of the block determines whether "1.500" has a
decimal or a group. `core/check/factwords.go` has the number words, units and months of
each language that has an entry. In a language without one, a whole number up to twelve
gives a finding only when another number replaced it, because the other version can have
the number as a word.

## What it does not find {#limits}

- a statement without a value
- two values that changed places, such as "from 3 to 40" and "from 40 to 3"
- "up to 40" that became "40"
- a month or a weekday without a number
- the target of a link in a block, which is an inline code
