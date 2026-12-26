---
sidebar_position: 3
title: A project's pages
sidebar_label: A project's pages
description: Home shows what needs you, how each language stands and what changed. A document opens as a page, Suggestions holds the open questions, and Rules shows who kept each rule.
---

import { SwimlaneDiagram, ThemedImage } from "@neokapi/docs-shared";

# A project's pages

Pick a project at the top of the app. These pages then show how it stands, its
text, what waits for a decision and what people decided:

| Page | Where it is | What it shows |
| --- | --- | --- |
| [Home](#overview) | **Home** | What needs you, how each language stands, and what changed |
| [A document](#document) | Select a file in **Content**, or open a link to it | The whole text in each of its languages, to read, edit and approve |
| [Suggestions](#suggestions) | **Review** | The questions waiting for a decision |
| [Rules](#rules) | **Context** | The rules you have, and who kept each one |

Your whole team reads the same record from the server.

## Keeping a checkout's context on Bowrain {#keeping-a-checkouts-context-on-bowrain}

These pages read the project's context: the suggestions assistants
recorded and the decisions people made about them. When that context is stored
on the server, every checkout of the project reads the same decisions. A
`kapi.yaml` with a `server:` block keeps the context there.

```yaml
server:
  url: https://app.bowrain.cloud/my-team/abc123
```

<SwimlaneDiagram
  actors={[
    { label: "Your checkout", sub: "kapi.yaml and local context", role: "io" },
    { label: "Bowrain", sub: "the project's context", role: "qa" },
    { label: "A teammate", sub: "browser or desktop", role: "annotate" },
  ]}
  messages={[
    { from: 0, to: 1, label: "send what this machine recorded", detail: "kapi push or kapi up" },
    { from: 2, to: 1, label: "decide in Review", detail: "Keep · Not a rule · Later" },
    { from: 1, to: 0, label: "read what the team decided", detail: "the next kapi pull or kapi up" },
  ]}
  caption="Every checkout of the project sends its suggestions to Bowrain and reads back the decisions people made."
/>

To connect a checkout:

1. `kapi init --server` connects the project. Kapi Desktop then reports the
   place as *Managed on Bowrain*.
2. `kapi pull` reads what the team decided, `kapi push` sends what this machine
   recorded, and `kapi up` does both. `kapi context sync` exchanges the context
   without the content.

[Connect a repository](/connect) has the setup.

## Home {#overview}

| Part | What it shows |
| --- | --- |
| **Needs you** | What waits for your decision, each kind with its number: changes, suggested rules and terms, conflicts, changes to the source text, and translations by language. **Review** opens the list. When [drafting waits](/server/runs#held-work) for something you can change, that is here too. |
| **Languages** | A row for each language: [what it can ship as](/server/review#ship-states), how many translations are approved and how many fail a check. Select a language to see its documents. The line under the rows shows [how drafting goes](/server/runs). |
| **Delivery** | When each [connector](/server/connectors) of the project last read its source, and what it last delivered. |
| **What changed** | What people, their agents and Bowrain did, newest first. A card shows who did what, and the texts or the rule. Select it to see everything it holds. **Filter** narrows the list to a kind, such as **Push** or **Context**, or to a language. |

With **All projects** picked, **Home** shows the same for the whole workspace, with a
row for each project in place of the languages.

## A document {#document}

A document opens as one page, under **Content**, then **Documents**. You read the
whole text with its headings, lists and tables. Words with a finding are
underlined.

A Word document, a workbook, a presentation, a web page or an e-book has its own
alignment, colours and text sizes on the page. A colour that would be hard to read
is shown lighter or darker. The background of a slide, the coloured cells of a
sheet that hold no text, and the colours a sheet's conditional formats give are
not shown. Neither are the colours a web page takes from a separate style sheet. A
translation has the colours of its paragraphs and table cells, but the ones of
single words show only in the original.

The menu at the top switches the language. Each language shows how many of its
translations wait for your approval. In a translation, select a text to see its
original beneath it. **With original** shows the original of every text, beside
it on a wide page.

To see part of the document, use the row under its name:

- **Find** shows the texts that contain your words, in the translation or in the
  original.
- **Not translated**, **Waiting for approval** and **Rejected** show the
  translations that need you, each with how many there are.

Both work together, and **All** shows every text again.

### Download the translation {#download-the-translation}

A document you uploaded comes back as the same kind of file, in the language you are
reading:

1. Pick the language at the top, then click **Download translation**. Bowrain shows
   how many of the texts are translated and how many wait for review.
2. Click **Choose the original file**, and pick the file the document was uploaded
   from.

Bowrain writes the translation into that file and saves it to your downloads.
Everything else in the file stays as it is. The file gets approved translations, or
every translation in a project that ships without review. A text without one keeps the
language of the original. In a PO or XLIFF file its translation stays empty.

You choose the file again because Bowrain keeps the texts of a document and not the
file. It stores neither the file you choose nor the one you get.

When the file differs from the document, Bowrain shows how many texts match. **Download
anyway** translates those and leaves the others as they are.

A document from a connected repository or folder has no such button. Its translations
[go back where it came from](/server/getting-started#where-the-translations-go).

A script gets the same file from
`POST /api/v1/{workspace}/{project}/items/main/translated?item={item}&locale={language}`,
with the original in the `files` part of a multipart form. The caller needs the
**view content** permission in that language. The server rejects a file that differs
and returns the counts. With `partial=true` it accepts the file.

### Edit and approve a text {#edit-and-approve-a-text}

Select a text, or go to it with the arrow keys. Its buttons are what your role
allows:

| Button | Key | Needs | What happens |
| --- | --- | --- | --- |
| **Edit**, or **Translate** for a text without a translation | <kbd>E</kbd> or <kbd>Enter</kbd> | `translate`, or `edit_source` for the original | The text becomes a field. **Save** or <kbd>Enter</kbd> writes it. **Save and next**, or <kbd>Enter</kbd> with <kbd>Ctrl</kbd> or <kbd>⌘</kbd>, writes it and opens the next text you may edit. <kbd>Esc</kbd> closes the field. |
| **Suggest a change** | <kbd>E</kbd> or <kbd>Enter</kbd> | `review`, on the original | Your wording waits for somebody who may edit the original. |
| **Approve** | <kbd>A</kbd> | `review` | The translation is approved for the original as it is now. |
| **Reject** | <kbd>R</kbd> | `review` | You say what is wrong, if you like, and the translation leaves **Review** until a new draft is written with your answer. |
| **Draft again** | <kbd>D</kbd> | `translate` | On a rejected translation, and on one whose original has changed: a new draft is written now, and it waits for approval. |
| **Draft with AI** | <kbd>D</kbd> | `translate` | On a text without a translation: the first draft is written now, and it waits for approval. |

**Missing**, under the field, shows the formatting, links and variables of the
original that your translation does not have yet. Select one to put it where the
cursor is, or around the words you selected.

After a change to the original, the page shows how many translations need an
update. **The original has changed since** marks a translation of an older
original. If the translation is still right, choose **Approve**, and the mark
goes.

**Restricted** or **Published** beside the buttons means that not everybody may
change the text. A restricted text takes an edit or a new draft from its owner
and from the reviewers of its language, and a published one from a project
manager.

When the files of the project come from a repository or a connector, the
original has no **Edit**. The page shows where to edit it. You edit and approve
its translations here.

A text you have not saved stays open: you save or cancel before the page goes to
another text.

### About the text {#about-the-text}

Two tabs stand beside the document. On a narrow page, a button at the top opens
them.

- **This text** is about the text you selected: what was approved before for
  this text and for the same words elsewhere, the terms and the voice that
  apply, how the translation was written, and the notes. **Use this wording**
  takes the recycled translation over.
  - **Earlier versions** lists the earlier wordings of the translation, with the
    person and the day. **Restore** writes that wording again, and it waits for
    approval.
  - **Other languages** shows the same text in every other language, and marks
    one that needs an update. Select it to open the document in that language.
    On an original, the list is called **Translations**.
  - Anybody who can see the text can add a note. The person who wrote it, or a
    project manager, can delete it.
- **Document** lists the [findings and the rules](#findings-and-rules).

### Fix a finding {#fix-a-finding}

Beneath the text you see the words as they are, the words they would become, and
a button. The button depends on what your role allows:

| Your role allows | The button | What happens |
| --- | --- | --- |
| Editing the text: `edit_source`, or `translate` for a translation | **Fix** | The text changes at once. The page then shows how many translations need an update. |
| Reviewing, without editing: `review` | **Suggest this change** | The new words wait for somebody who may edit the original. |
| Reading | None | You see the finding. |

A finding without a known fix has no button. When the files of the project come
from a repository or a connector, no original has one. Correct the text there, and
the next push or sync brings it to Bowrain.

To answer the suggested changes, open [**Review**](/server/review) and choose
**Source text**. **Approve** writes the new words and starts a run that drafts
the translations again.

When somebody writes exactly the words you suggested, the suggestion closes by
itself. You get a notification when your suggestion is approved, rejected or
written, with a link to the text.

### Findings and rules {#findings-and-rules}

**Findings** and **Rules here** are under **Document**, beside the text.

- Select a finding to go to its text. One that occurs in several texts is one
  line with its number of places, and each press leads to the next.
- **Fix all** writes every fix of the document, and **Suggest all** suggests them.
- **Rules here** lists the rules that apply to the document. The voice is one
  line. Select it to read what to write, what never to write, and examples.

### Send a teammate to a file {#send-a-teammate-to-a-file}

Select a text in the document, then **Copy link**. The link opens the document at
that text. Mark some words first, and the button changes to **Copy link to these
words**. The link then opens with those words marked.

The link gives nobody access. Each person sees what their own role allows:

| Who opens it | What they see |
| --- | --- |
| A member who can view the project's content (`view_content`) | The document as it is now, with every change made since you copied the link. |
| A member who can't | **The text could not be read** |
| Somebody who isn't signed in | The sign-in page, and the document after it. |
| Somebody who isn't a member of the workspace | A workspace of their own. [Invite them](/server/members-and-roles) first. |

When the document or the text has gone, the page shows a message: *billing.md is no
longer in the project*, or *billing.md no longer holds this text*.

## Suggestions {#suggestions}

Pick a project, open [**Review**](/server/review), then choose **Suggestions**, to
see the questions about that project.

<ThemedImage
  alt="The open questions about a project's suggestions"
  sources={{
    light: "/img/web-app/light/project-rules.png",
    dark: "/img/web-app/dark/project-rules.png",
  }}
/>

| Part | What it shows |
| --- | --- |
| The list | One row per suggestion waiting for a decision, beside the question about the selected one. |
| **What becomes a finding** | The sentences a check would report once you keep the selected option, one at a time, each in its place on the page. **Open the document** opens the page at those words. |
| **Where it was seen** | The sentence the suggestion came from, where keeping it turns nothing into a finding. |
| **Assigned to** | The member a question is assigned to, or a dash. The picker in the question lists the workspace's members and **Nobody**. |
| **Assigned to me** | Shows only the questions assigned to you. |
| **Keep**, **Not a rule**, **Later** | The answers. **Keep** and **Not a rule** record the decision as you, in the project's context. While a teammate's change to the rule waits for review, only a reviewer's answer settles it, and yours is saved as a suggestion. **Later** records nothing and keeps the assignee. |
| **Accept**, **Leave it as it is** | The answers to a suggested change of a [voice](/server/context-voice). The question lists each field as the voice reads now and with the change. **Accept** changes the voice for every project in the workspace. |

An assistant can suggest the same thing in several sessions. That is one
question, and one answer settles it.

The list also holds suggested terms and their translations. See
[Review a term in each language](/server/terminology#review-a-term).

**Accept** takes the change as the question shows it. If the voice changes while
you read, you have to read the question again before you accept. A question shows
a voice's present values to members who may read the voice.

Answering a question needs the permission for its kind: `manage_terms` for
a name or a word, `manage_voice` for a note, and `manage_memory` for a memory
pair. A change to a voice needs `manage_voice` in the workspace. The list holds
the questions you may answer.

## Rules {#rules}

Open **Context**, then **Rules**, to see the rules of one project. **Kept by** has
one row per active rule: its kind, the rule, who kept it, the day and where it
applies, newest first.

## Related {#related}

- [Connect a repository](/connect): what `kapi.yaml` records, and what a push may change
- [Members and roles](/server/members-and-roles): the permissions on this page
- [Review](/server/review): deciding on translations
