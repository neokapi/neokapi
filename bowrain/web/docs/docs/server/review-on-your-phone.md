---
sidebar_position: 5
title: Review on your phone
description: Answer a question about a word, or decide on a translation, in a few seconds on your phone. What you see on each tab, and what each swipe does.
keywords: [review, mobile app, phone, iOS, swipe, fix, bowrain]
---

# Review on your phone

Most decisions take a few seconds. The Bowrain app shows them one at a time, with what
you need to decide. They count the same as decisions on the web, with the same
permissions and the same record.

The app is in beta on iOS.

## Sign in {#sign-in}

Tap **Sign in**, and finish in the browser with the account you use on the web.

If your workspace runs on its own server, first tap the cog on the sign-in screen. Under
**Server settings**, choose **Specify a different server** and enter its web address.

## Find your work {#find-the-work}

| Tab | What it shows |
| --- | --- |
| **Home** | **Overview** has your next step, then your workspaces and projects. **Activity** has what happened in a project |
| **Review** | Everything that waits for you, in two lists. The number on the tab counts it |
| **Content** | A project's **Documents**, and the **Languages** you review in it |
| **Context** | **Explore** is a map of a project's content, its terms and its voice. **Pinned** has what your team keeps at hand |
| **Settings** | Your account, the languages you review, the server and the appearance |

**Content**, **Context** and **Activity** show the project you opened last. Tap its name
at the top to choose another.

**Review** has two lists. Start with the first, because one answer there can change many
sentences:

- **Suggestions**: questions about words, terms and the voice, for each project.
- **Translations**: the languages you review, with the translations that wait in each. The
  language with the most comes first.

When no suggestion waits, **Review** opens on **Translations**.

## Answer a question {#answer-a-question}

Each card shows **What changes**, **Where it applies** and **Impact**, which is how much
text it affects.

Tap **Session** beside the project's name to answer its questions one after the other.
Swipe each card, or use the button for it:

| Swipe | Button | Result |
| --- | --- | --- |
| Right | **Keep**, or **Keep as a term** | It becomes a rule, with your name |
| Left | **Not a term**, **Not this term** or **Retire** | It is turned down, once you confirm |
| Up | **Later** | Nothing is recorded. The card moves to the end |

For one or two questions you can stay in the list. Swiping there shows the next card. To
answer, tap **Keep**, **Drop**, or **Edit** to write another wording first.

Some answers [need a second person](/server/context#tiered-governance). The card then shows
that it was sent for review. Answering needs the permission to manage terms or the voice.
[Review a term in each language](/server/terminology#review-a-term) shows an example from
start to finish.

The app shows the rules that apply to one text, under **Why this?** on its card. The list
of all rules is on the web: open **Context**, then **Rules**.

## Decide on translations {#the-deck}

Tap a language to start. The cards you can judge at a glance come first, marked
**Quick**, then the ones marked **Look closer**.

Each card shows the source and the translation. Placeholders and codes are drawn as
labels. When there is something to know, the card also shows a score from an assistant,
the checks that fail, and notes about terms and the voice. **In context** opens the
text on its page.

Some translations need a larger screen. They are listed below the cards as
**for the desk**, and you decide on them on a computer. That happens when a check fails,
when the source changed after an approval, after a rejection, and for long texts.

### What each swipe does {#decide-on-a-card}

| Action | Swipe | What happens |
| --- | --- | --- |
| **Approve** | Right | The translation is approved |
| **Reject** | Left | You choose a reason and can add a note. Bowrain writes a new draft |
| **Later** | Up | Nothing is recorded. The card moves to the end |
| **Fix** | None | You correct it yourself |

Your note goes to the AI model as you wrote it, so leave out anything it should not read.

**Undo** takes back your last decision. You cannot approve a translation you wrote
yourself. Another reviewer does that.

### Correct a translation {#fix-a-translation}

Tap **Fix**, and choose what is wrong: the term, the meaning, the tone, a placeholder or
the grammar. Bowrain then offers the corrections it has ready: the right term, and a
translation approved before for the same words or for an earlier version of this text.
**Suggest a rewrite** has the AI write another, which uses credits.

Take one with **Use this fix**, or tap **Edit the translation** to write your own.
Placeholders and codes are locked, so you change only the words. A text with plural forms
can only be edited on a computer.

Correct a translation when you can see the right wording. It applies at once. After a
rejection, the text has no approved translation until the new draft is ready.

## What happens next {#what-happens-after-a-decision}

Your approval is recorded with your name, and later drafts reuse the wording. See
[What an approval leaves behind](/server/review#what-an-approval-leaves-behind).

Your decision applies to the text you read. If someone changed it in the meantime, nothing
is recorded. You see a message, and the new version comes back as a card.

A correction keeps its words when that happens. Tap **See your correction** for the
current text above your version, then **Save my version** or **Keep the current
text**. Your version stays on the phone for a day.

## Without a connection {#without-a-connection}

You can keep deciding offline. Your decisions wait on the phone and are sent, in order,
when the connection returns. The app needs a connection to offer corrections.

If you sign out with decisions still waiting, you have to confirm first, because signing
out deletes them.

## Read a document {#documents}

Open **Content**, then **Documents**, for the files of a project. If the project has
collections, choose one to see its files alone. Tap a file to read it from top to bottom,
in the source language or in a translation.

A sheet or a table keeps its rows and columns. Swipe it sideways to see the rest. Words
with a line under them have a term, a finding or a note. Tap them to read it.

**View in document**, on the page of a text, opens its file at that text. **Show more
before** reads the part above it.

## See what happened {#activity}

Open **Home**, then **Activity**, for the pushes, runs, reviews and decisions in a
project. A review that waits has a button that starts it.

## Your account {#account}

**Settings** has your account, the languages you review, the server, the appearance and
the app's version. **Manage account** opens your settings in the browser. **Sign out** is
at the bottom.

The app follows your phone's language when it has a translation for it, and is in
English otherwise.

## Related {#related}

- [The loop](/the-loop): one question, from start to finish
- [Review](/server/review): the same decisions on the web
- [Reviewing a large project](/reviewing-a-large-project): what to decide first
- [Members and roles](/server/members-and-roles): who may review which language
