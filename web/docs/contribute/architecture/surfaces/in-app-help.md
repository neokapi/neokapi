---
id: in-app-help
sidebar_position: 8
title: "In-app help"
description: "Kapi Desktop shows the docs as its help. A help topic is a section of a docs page. The build cuts it from the page source, an info button beside the page title opens it, and it links to the same section on the website. Tours start only when the user starts them."
keywords: [neokapi, architecture decision, help, help panel, guided tour, contextual help, progressive disclosure, single source, docs, Kapi Desktop]
---

# In-app help

## Summary {#summary}

Kapi Desktop takes its help text from one source: the docs. A help topic in
the app is a section of a docs page. The build reads it from that page's MDX.
The Help panel and the website show the same text, and a docs change updates
both. The last line of a topic opens the same section on the website, inside
its full page.

Help appears where the user needs it. An info button beside a page's title
opens the panel on the topic for that page. A link inside a topic opens the
next topic in the panel. Tours highlight the controls a task uses. None of
these start on their own.

The design follows two published sources. The help system pattern of AWS's
Cloudscape design system describes a ramp of content. It starts with the words
on the page, moves to a help panel opened by an info link beside a heading,
and ends with the full documentation. Nielsen Norman Group's research on
onboarding describes two kinds of help. *Push* revelations appear whatever the
user is doing, and users often skip them. *Pull* revelations appear when the
user asks for them or the task needs them. The research recommends pull
revelations. The [references](#references) list both sources.

## Content ramp {#the-content-ramp}

Each step down the ramp contains more text and takes more of the reader's
time. A reader moves to the next step only when the previous one was not
enough.

| Step | Content | Location | Source |
| --- | --- | --- | --- |
| Words on the page | Labels, counts, the one line of an empty state, a setting's tooltip | On the control | The app's string catalog |
| Info button | Opens the Help panel on the topic for the page | Beside the page title, through the `help` prop of `PageHeader` | The topic id |
| Help panel topic | The purpose of the page, what each part does, the decision the person makes there | A sheet at the right of the window | A docs section |
| Guided tour | The controls one task uses, highlighted in turn, each with a short note | Over the window | The app's string catalog |
| The website | The whole page, the project manifests and the reference | The system browser | The docs |

The page patterns guide (`packages/ui/docs/page-patterns.md`) contains the
rule for the first step. A page explains itself through its structure and its
empty states. A sentence under a heading moves into the topic.

## Topics as docs sections {#a-topic-is-a-docs-section}

The app lists the topic ids. The docs contain the topic text.

Each topic is a section of the docs page that describes the app. An explicit
heading id identifies the section, so rewording the heading does not change
it. The app bundle includes the page's source. The app cuts a topic from its
heading to the next heading at the same level or higher. It drops screenshots
and videos, and it reports any other component it cannot render. A link to
another embedded section opens that topic. Every other link opens the system
browser. The last line of the topic opens the same section on the website.
[The in-app help note](/contribute/implementation/surfaces/in-app-help#topics)
describes the registry, the import and the cut.

The app and the stable docs are built from the same release tag. So the
section in the app and the section the link opens contain the same text.

### Translation {#translation}

A topic is translated together with its page. The docs translation writes the
translated page to `web/i18n/<locale>/docusaurus-plugin-content-docs/current/`
and keeps the explicit heading ids. At build time, the app includes each
translated copy of the page that exists and reads the same sections from it.
If the translated page does not yet have a topic, the app shows the English
section. Links in a translated topic stay on that language's site. The
translated pages are build output. A build without them shows every topic in
English and does not fail, because target-language drift never blocks a
build.

### Text kept in the app {#what-stays-in-the-app}

Two kinds of text stay in the app's string catalog, because each belongs to a
control rather than to a subject:

- **Microcopy.** A label, a tooltip or the line of an empty state describes
  its control. It changes when the control changes.
- **Tour steps.** A step identifies a control by its `data-slot` and describes
  what the control does in a sentence or two. A docs page has no reason to
  refer to the element that renders the control. Each tour refers to the
  topic that explains its subject, and the topic lists the tours for it. The
  panel shows both together.

## Tours start on request {#pull-not-push}

A tour starts only when the reader starts it. The reader can start one from
**Start** in the Help panel, from a step of **Get started** on the home page,
or from **Guide** in a project's first steps. No tour opens when the app
launches, when a project opens or after an update. **Get started** is the
only card that offers help without a request. **Hide** removes it
permanently, and **Show it again** in App settings brings it back.

A tour's note appears beside the control it explains and keeps the control
visible. **Next**, **Back**, Esc and the × move through the tour or end it.
The tour skips a step whose control is not on the page, such as a line that
appears only for some suggestions. It does not show that step with nothing
highlighted. The panel and **Get started** mark a finished tour. They do not
mark a skipped one.

## Help for a downstream product {#help-for-a-downstream-product}

These docs describe kapi and the framework, and nothing built on top of them.
The repo's docs guards enforce this. The Help panel reads these docs, so it
has no topic about a product built on kapi. Where the app offers such a
product, as the Share page offers a managed workspace, the action opens that
product's own docs in the browser. Each product's docs are the single source
for that product. Also, an import from a downstream docs tree into the Apache
app would cross the licence boundary that the module audit enforces.

## Guards {#guards}

Tests in the desktop frontend and the shared UI package fail in these cases:

- A topic refers to a section that the page lacks.
- A section contains a component the panel cannot render.
- A link or a tour step points at nothing.

[The in-app help note](/contribute/implementation/surfaces/in-app-help#guards)
lists the test files.

If a docs-only change renames a heading id, the desktop tests fail on the next
change that runs them. For this reason, a comment at the top of the page instructs
the writer to keep each id.

## Writing a section the app embeds {#writing-a-section-the-app-embeds}

- Start with one sentence that states the purpose of the part. The topic list
  shows this sentence.
- Write control names in bold, as they appear on screen.
- Make the section readable on its own. Link to a sibling section by its
  anchor, which opens it in the panel. Do not write "above" or "below".
- Use Markdown, a table, a list or a code block. A screenshot is fine. It
  shows only on the website. Put any other component outside the embedded
  sections.
- Keep the heading id when you reword the heading.

## References {#references}

- Cloudscape Design System, [Help system](https://cloudscape.design/patterns/general/help-system/):
  info links beside headings, the help panel, learn-more links, and the
  progressive ramp from page text to documentation.
- Nielsen Norman Group, [Onboarding tutorials vs. contextual
  help](https://www.nngroup.com/articles/onboarding-tutorials/): push and
  pull revelations, and why users skip tutorials shown up front.
- Nielsen Norman Group, [Help and
  documentation](https://www.nngroup.com/articles/help-and-documentation/):
  the tenth usability heuristic, and help that is searchable, task-focused and
  shown in context.
- [Kapi Desktop](kapi-desktop.md) for the desktop app that contains the help.

## Implementation notes {#implementation-notes}

- [In-app help: topics and guards](../../implementation/surfaces/in-app-help.md): the topic registry, the section cut and the tests
