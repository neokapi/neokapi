---
sidebar_position: 7
title: "In-app help: topics and guards"
description: "How Kapi Desktop's Help panel finds and cuts its topics from the docs page: the topic registry, the raw import, the section cut, what is dropped, how links are rewritten, and the tests that guard it."
architecture: ../../architecture/surfaces/in-app-help.md
keywords: [in-app help, help panel, topicsFromDocs, guided tour, kapi-desktop, implementation note]
---

# In-app help: topics and guards

Implements [In-app help](../../architecture/surfaces/in-app-help.md).

## Topics {#topics}

- **The registry.** `apps/kapi-desktop/frontend/src/guide/topics.ts` lists
  each topic as an id, the heading id of its section, and the tours that walk
  through it. The topics are sections of one page,
  `web/docs/kapi/desktop/overview.mdx`, the page that describes where each part of
  the app is. A section the app embeds carries an explicit heading id
  (`## Decide {#decide}`), so rewording a heading changes neither the
  website's anchor nor the app's topic. A comment at the top of the page lists
  which headings the app reads.
- **The import.** The app imports the page with Vite's `?raw` query, so the
  source is in the bundle and no request leaves the machine to show a topic.
  The development server, the test runner and Storybook resolve the import the
  same way the release build does.
- **The cut.** `topicsFromDocs` in `@neokapi/ui-primitives`
  (`packages/ui/src/components/guide/docs-topics.ts`) reads a section from its
  heading to the next heading at the same level or above, and keeps its
  subsections. The heading is the topic's title. The first sentence of the
  first paragraph, without its markup, is the line the topic list shows under
  the title, so an embedded section opens with a sentence that states what the
  part is for.
- **What it leaves out.** MDX comments and the import lines. Screenshots and
  videos (`ThemedImage`, `ThemedVideo`) are dropped on purpose: the reader has
  the screen they show in front of them. Any other component is reported, and
  the test suite fails on a report, because the panel renders Markdown and a
  component it cannot draw would vanish without a trace.
- **Links.** A link to another embedded section of the same page becomes a
  link to that topic and opens it in the panel. A root-relative link becomes
  an absolute link to the site. The panel hands every link to the app's
  `onOpenUrl`, which opens the system browser, so no link navigates the
  webview away from the app.
- **The way out.** The topic's last line, **Open on the website**, opens the
  section's own anchor on the site. The reader lands on the text they just
  read, with the rest of the page around it.

## Guards {#guards}

- `apps/kapi-desktop/frontend/src/__tests__/guides.test.ts` fails when a
  topic names a section the page does not have, when a section holds a
  component the panel cannot draw, when a link in a topic names a topic or a
  docs page that does not exist, when a page title names a topic the registry
  lacks, and when a tour step points at a `data-slot` the frontend never
  draws.
- `packages/ui/src/__tests__/docs-topics.test.ts` covers the cut: section
  bounds, subsections, fenced code, dropped and reported components, link
  rewriting and the summary line.
- `packages/ui/src/__tests__/Guide.test.tsx` covers the panel and the tours,
  including that a link in a topic opens another topic or goes out through
  `onOpenUrl`, and that an info button for a topic the provider lacks draws
  nothing.
