# Page patterns and density

Kapi Desktop and the Bowrain platform show people words about words: rules,
terms, decisions and the sentences they were seen in. The content is text. The
page around it does not have to be. A screen that narrates its data in
sentences, explains each section under its heading and lays everything out as
one document reads as heavy even when it holds little. This file says which
shape a page takes, where explanation lives, and how a fact is shown, so that
density comes from the content and never from the chrome.

It rests on published guidance rather than on rules of our own. Where this
file and a reference disagree, the reference wins unless the exception is
named here. The two files beside it, [type-scale.md](type-scale.md) and
[judgement-colours.md](judgement-colours.md), fix text sizes and button
colours; this one fixes layout and copy density.

## What the references settle

| Question | Reference | What it says |
| --- | --- | --- |
| Which shapes a page can take | [Material 3 canonical layouts](https://m3.material.io/foundations/layout/canonical-layouts/overview) | List-detail, supporting pane and feed cover most screens. Pick one; do not invent a fifth. |
| How a desktop app arranges them | [Apple HIG: layout](https://developer.apple.com/design/human-interface-guidelines/layout), [split views](https://developer.apple.com/design/human-interface-guidelines/split-views), [lists and tables](https://developer.apple.com/design/human-interface-guidelines/lists-and-tables), [sidebars](https://developer.apple.com/design/human-interface-guidelines/sidebars) | A sidebar names places, a list shows items, a detail pane shows one. Rows are scannable and consistent. |
| How much to show at once | [Nielsen Norman Group: progressive disclosure](https://www.nngroup.com/articles/progressive-disclosure/) | Show the few things most people need first; the rest on request. |
| What a page must and must not do | [NN/g: ten usability heuristics](https://www.nngroup.com/articles/ten-usability-heuristics/) | Recognition rather than recall (6). Aesthetic and minimalist design (8): every extra unit of information competes with the relevant ones. |
| How people read a screen | [NN/g: how users read on the web](https://www.nngroup.com/articles/how-users-read-on-the-web/) | They scan. Lead with the point, one idea per paragraph, highlighted keywords, lists over prose. |
| How to group without labels | [NN/g: proximity](https://www.nngroup.com/articles/gestalt-proximity/), [common region](https://www.nngroup.com/articles/common-region/) | Space and a shared background group things. A heading over every group is a sign the spacing is wrong. |
| How to make one thing stand out | [Refactoring UI](https://www.refactoringui.com/) | De-emphasise the rest rather than enlarging the one. Labels are a last resort. Fewer borders. |
| Copy and content handling | [Vercel Web Interface Guidelines](https://github.com/vercel-labs/web-interface-guidelines) | Active voice, second person, numerals for counts, specific button labels, truncation and `min-w-0` for long content, tabular numbers in columns. |
| The component vocabulary | [shadcn/ui](https://ui.shadcn.com/) | The primitives in `src/components/ui` are these. A new pattern composes them before it adds one. |

One named exception. Vercel and the macOS HIG use Title Case for buttons and
headings. Our surfaces use sentence case, on the desktop, the platform and the
web alike, because they share copy with the docs and the CLI. Keep sentence
case.

## The four page shapes

Every screen is one of these. The pull request that adds or reshapes a screen
names which.

| Shape | What it is for | Regions |
| --- | --- | --- |
| Overview | The first screen of an app or a project: what is here and what needs you | A page header; a row of labelled counts; one or two lists of rows, each row leading to a place. Nothing on it is edited in place. |
| List and detail | Anything a person triages, browses or searches: suggestions, history, terms, content memory, the review queue | A list pane of one-line rows with selection, a detail pane for the selected item, and the item's actions in the detail pane's header. Keyboard moves the selection and fires the actions. |
| Settings and setup | Connections, sharing, bindings: a small number of facts, each with one action | Labelled rows, one control or button each. Where the state is a ladder, a stepper shows the rungs and the current one; the step's detail sits below it. |
| Reader | One document a person reads: the brief for a file, a rules file, a voice profile | A picker or title above, the document below, at reading width. Related documents are tabs, never stacked sections. |

A list-and-detail page keeps its list narrow and its rows one line tall. The
sentence an item was seen in, the file, who noticed it and when belong to the
detail pane, where there is room for all of them. Collapsing an item in place
is the document shape in disguise, and it leaves the list as long as before.

## Page width

A page sits in `PageContainer`, which centres it and gives it the shared side
padding. The width follows the shape, so two pages of the same shape line up
on the desktop and the platform. No page sets `max-w-*` or `mx-auto` itself.

| Width | Max | Shapes |
| --- | --- | --- |
| `narrow` | 36rem | A setup step, a sign-in, a form of two or three fields |
| `standard` | 64rem | Settings and setup |
| `wide` | 80rem | Overview, a page that is one list or table, Reader |
| `full` | none | List and detail, editors, canvases |

- **Every bounded page is centred.** A column pinned to the left edge leaves
  the right of a wide window empty.
- **An Overview fills its width.** Its counts run across the row, and from
  `xl` up its lists sit side by side rather than one under the other.
- **A setting is a `SettingsRow`.** The label sits on the left and the control
  fills the column on the right, from `md` up. Two facts that belong together,
  such as the source language and the languages to translate into, share a row.
- **Prose keeps 65 to 75 characters a line.** Set that on the text element,
  never on the page: a Reader's document is narrow inside a `wide` page.
- **A `full` page draws its own panes.** Its header strip is `PageHeader` with
  `px-6 pt-5 pb-3` over a bordered body, and its empty state sits in a
  `narrow` container.

## Structure before sentences

A fact shown as a sentence has to be read; a fact shown in its place is seen.
These hold on every shape.

- **A number is a count with a label.** "There are 61 rules across 4
  projects. 11 suggestions are waiting." becomes four labelled counts in a
  row: projects 4, rules 61, suggestions 11, needs you 1. Numbers in a column
  take `tabular-nums`.
- **A status is a badge or an icon with a word.** `StatusBadge` for a ladder;
  an icon beside a word for a connection. A clause ("is not yet set up",
  "is working there now") is a status written out.
- **A row has one primary line and at most one meta line.** The meta line
  carries at most three facts, separated by a middle dot. A fourth fact goes
  to the detail pane or a tooltip.
- **A fact appears once per screen.** A project's name, its count of new
  items and its path are each shown in one place.
- **A path shows its last segment.** The full path is the tooltip, or a line
  in the detail pane. A path inside a sentence pushes the sentence to two
  lines and reads as a value, not as prose.
- **Who did something is a mark and a name.** An assistant host, a person and
  a sync each get an avatar or icon, so a reader recognises the actor before
  reading the name.

## Explanation lives in five places

A paragraph under a heading that tells the reader what the section is for
is the first thing to remove from a screen. It is read once and seen every
time. Explanation belongs in one of these, in this order of preference:

1. **The empty state.** When a section has nothing, `EmptyState` says what
   would appear and offers the one action that fills it. This is the only
   place a section explains itself in full.
2. **An affordance on the heading.** A tooltip or popover behind an
   information mark, for a reader who asks.
3. **The first-run card.** "Get started" on the home, hidden once.
4. **A help topic or a guided tour.** `PageHeader`'s `help` puts an info
   button beside the title that opens the Help panel on the page's topic. A
   topic is a section of the docs, read from its source when the app is
   built, so write the explanation there, not in the component. A tour lights
   each control of one task in turn and starts only when the person asks for
   one. See the in-app help AD, *In-app help*, in the architecture docs.
5. **The docs.** The last line of a help topic opens the same section on the
   website, in the page around it.

A page's command-line equivalent is a terminal icon at the right of the page's
navigation or header. Its tooltip shows the command, and a click copies it, as
the Context sections do for `kapi rules`. It appears once per page and never as
a caption under a section.

## Loading

One rule for the web app, the phone app and Kapi Desktop, so that a wait looks
the same on every screen.

| What is on its way | What the screen shows |
| --- | --- |
| The first load of content | A skeleton in the shape of that content, until the content is there. A spinner never comes after it. |
| A refresh in the background | Nothing. The content on the screen stays. |
| The result of a button | A spinner inside the button that was pressed. |
| More rows of a list | A spinner at the end of the list. |
| Pull to refresh on a phone | The system's own spinner, at the top. |
| Long work: a run, an upload, a scan | Its progress: the step, the count or the percentage. |
| Content on a device with no connection and nothing saved | The notice that there is no connection. This is not loading. |

- **The shape comes from the content.** A list has rows, a set of cards has
  cards, a document has a heading and paragraphs. The side padding and the
  corners are those of the content, so the page does not move when it arrives.
- **A retry after a failed first load is a first load.** The skeleton comes back
  in the place of the error.
- **A change of filter or view that needs other content** is a first load too,
  unless the old content is kept in place until the new one arrives.
- **With reduced motion the skeleton does not move.**
- **A screen reader reads "Loading" once** for each part of the screen that
  loads. The label is on the frame, and the grey shapes inside it are not
  elements of their own. A button with a spinner has its own label and is marked
  as busy.

In the phone app, `QueryState` takes the shape as a required argument
(`bowrain/mobile/src/components/Skeleton.tsx`), and a test fails when a screen
draws a spinner of its own.

In the web app and Kapi Desktop, the shapes are in
`packages/ui/src/components/LoadingShapes.tsx`: rows, a table, a list with a
detail pane, a document, fields, lines of text and the title row of a page. The
Storybook shows them under **Patterns/Loading**.

- **One picture for the page and its content.** A route draws the skeleton of
  its page while the code of the page loads
  (`bowrain/packages/ui/src/components/skeletons.tsx`). The page then draws the
  same shape in the place of its content. Export the shape of the content, and
  use it in both.
- **Put what the page has without the content outside the shape.** The title,
  the search and the buttons are there as soon as the code of the page is.
- **Keep the place of a line that arrives later**, such as the count below a
  title or a row of filters. Without it, the page moves when the line arrives.
- **Draw only the content the page is for.** Some content needs a first request
  that prepares it, such as the list of groups for a map. The shape stays until
  the content itself is there.
- **An empty state is for content that was read.** While the content is on its
  way, a page does not show "No terms" or a count of 0.
- `LoadingFrame` has the label for a screen reader. A frame inside another
  frame adds no second label, so shapes can be put together.

## Hierarchy

- A page has one title, through `PageHeader`. Groups inside it take
  `SectionHeading` only when spacing and background do not separate them on
  their own. Three sections in view at once is the ceiling; the rest scroll.
- A page has one `default` button, the act it exists for. Row actions are
  `outline` or `ghost`. See [judgement-colours.md](judgement-colours.md).
- A button that starts a change is a `ChangeButton`, and such a menu item is a
  `ChangeMenuItem`. Both are off while the app turns changes off, for example in
  a read-only workspace, and the reason is their title. A button that reads,
  exports or removes access stays a `Button`.
- Emphasis comes from weight and colour, not from more words. The primary
  line is body weight in the foreground colour; everything else on the row is
  the caption step in the muted colour.
- Space and background separate regions before a border does. A border marks
  an interactive or selected region. A card never holds another card.
- Spacing steps are multiples of four pixels, taken from the scale the
  components already use. A list row is 40 to 48 pixels tall. Prose reads at
  65 to 75 characters a line; lists and tables take the pane.
- A keyboard shortcut shows as `kbd` on hover or focus, not permanently on
  every row.
- A decision pair and a dialog footer order their buttons the same way. The
  confirming action (Approve, Save, Accept) comes last, at the trailing edge.
  The negative or destructive action (Reject, Cancel, Discard) sits before it,
  with clear space between the two rather than the adjacent `gap-2`. In a
  review action bar the key hints sit on the leading edge. Swiping right to
  approve on a phone follows the same direction.

## Copy

- Sentence case, second person, active voice, numerals for counts.
- A button names its act: Keep, Change, Drop, Connect, Sync now. Never
  Continue or OK.
- An error names what happened and the next step.
- The vocabulary and register are those of
  [brand-communication.md](../../../docs/internals/brand-communication.md).

## Checklist for a page pull request

- The page's shape is named in the description.
- The page sits in `PageContainer` at its shape's width.
- No explanatory paragraph sits under a heading; each explanation is in one
  of the five places above.
- Every number has a label and none is inside a generated sentence.
- Each fact appears once on the screen.
- One `default` button.
- No meta line carries more than three facts.
- Paths show their last segment, full on hover.
- The first load is a skeleton in the shape of the content. A spinner is in a
  pressed button or at the end of a list, and nowhere else.
- The command-line equivalent is the terminal icon, once, and nowhere else.
- Empty states use `EmptyState` with one action.
- Stories cover empty, one item, many items and long content, in light and
  dark.

## Whole pages in Storybook

A component can look right on its own and still stand on a page that is too full.
So every page of the Bowrain web app has a story under **Pages**, drawn by the app
itself: the router, the navigation and the page. Only the server is invented.

```tsx
export const OneProject: Story = { args: { path: "/acme/review?project=help" } };
```

- `bowrain/packages/app/src/stories/AppPage.tsx` draws the page at an address.
  `sample-workspace.ts` beside it is the invented company, Acme. A story adds
  answers of its own with `api`, and opens a panel with `press`.
- `pages.test.tsx` fails when a route has no story.
- The same test counts the words that a page has in sentences, which are texts of
  eight words or more. A new page has at most 20. `page-words.json` lists the
  pages with more. Their numbers go down and never up: when a page needs an
  explanation, one of the five places above has room for it.

## Components

- **`PageContainer`** is the column every page sits in, at one of four
  widths. **`SettingsRow`** is one setting, label left and control right.
- **`SettingLine`** (`@neokapi/ui`, the platform) is a `SettingsRow` with the
  value in the middle and the control at the end. A settings page has one card
  for each subject, with its lines divided by `divide-y`, and no card for a
  single setting. What a change leads to is in the form that opens under the
  line, where the person decides.
- **`StatRow`** draws the overview's labelled counts in a row, with the warning
  ink for the one count that needs a person.
- **`StepList`** draws a task of a few steps, one line each with a name and one
  short fact, and one step open at a time. The next step is open, and its button
  is the one `default` button. Use it for a plan, a set-up or an import, on every
  surface with the same step names. A step has no sentence that explains it: one
  help link in the header of the panel leads to the page in the docs.
- **`ActorMark`** names who did something with two letters and a hue for each
  assistant host, and a neutral mark for a person or a sync.
- **`KindIcon`** marks what kind of thing a digest row is: a name, a word, a
  note, wording in another language, a disagreement, an established rule or
  drift.
- **`ListDetail`** is the list-and-detail shape: a keyboard-driven list of
  one-line rows, grouped under sticky headers, beside a detail pane whose
  toolbar holds the item's actions.
- **`PassageView`** (`@neokapi/ui-primitives/passage`) shows a place in its
  document: a sentence in its paragraph and section, under the document's
  name, with everything recorded about it marked on its words. Use it wherever
  a screen would show a sentence on its own. It draws a `Passage` and fetches
  nothing. A fill marks the words that led there. A line under words marks
  something recorded, in a pattern for each kind. A mark that asks the reader
  for something has an icon too. With `fixes`, a finding that has one shows its
  old and new words and a button beneath the text. Leave `fixes` out for a
  reader who may not change the text: they see the finding and no button.
- **`PassagePlaces`** (`@neokapi/ui-primitives/passage`) shows several places one
  at a time, under a heading that says what they have in common. Use it where a
  person decides something that affects text in more than one place.
- **`DocumentView`** (`@neokapi/ui-primitives/passage`) is the page of a whole
  document, opened at a place. It reads a page at a time as the reader scrolls.
  A click on a text, or an arrow key from the place, makes another text the
  place and gives the host its address (`onPlace`). With `linkOf` the place has
  "Copy link", which names the words that are selected. `panel` is what holds
  for the whole document, such as its rules. It stands beside the text when the
  page is wide enough, and opens from one button when it is not. Lead to the page
  from `onOpenDocument` of the two views above.
