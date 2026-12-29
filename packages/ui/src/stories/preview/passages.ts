// Passages for the PassageView stories and tests, in the shape a checkout or a
// server answers with (`kapi.passage/v1`). The builders place a mark by the
// words and the occurrence a fixture names and write the run anchor for them,
// as the engine does. The view itself only ever reads the anchor.

import type {
  Anchor,
  BlankFill,
  Color,
  Passage,
  PassageMark,
  PassageMarkKind,
  PassageRole,
  PassageStep,
  PassageText,
  PassageUnit,
  TextLook,
} from "@neokapi/contract-types";
import { rangeAnchorForChars, runsPlainText } from "@neokapi/kapi-format";
import type { Run } from "../../components/preview/types";

export const DOC = "docs/guide/alerts.md";

export const bold = (id: string, text: string): Run[] => [
  { pcOpen: { id, type: "fmt:bold", data: "**" } },
  { text },
  { pcClose: { id, type: "fmt:bold", data: "**" } },
];

export const code = (id: string, text: string): Run[] => [
  { pcOpen: { id, type: "fmt:code", data: "`" } },
  { text },
  { pcClose: { id, type: "fmt:code", data: "`" } },
];

export const link = (id: string, text: string): Run[] => [
  { pcOpen: { id, type: "link:hyperlink", data: "[" } },
  { text },
  { pcClose: { id, type: "link:hyperlink", data: "](/export)" } },
];

export const variable = (id: string, name: string): Run => ({
  ph: { id, type: "code:variable", data: `{${name}}`, equiv: name },
});

const runsOf = (content: string | Run[]): Run[] =>
  typeof content === "string" ? [{ text: content }] : content;

/** The run anchor of some words, counting their occurrences from 1. */
export function wordsAt(content: string | Run[], words: string, occurrence = 1): Anchor {
  const runs = runsOf(content);
  const text = runsPlainText(runs);
  let at = -1;
  for (let i = 0; i < occurrence; i++) at = text.indexOf(words, at + 1);
  if (at < 0) throw new Error(`fixture: "${words}" is not in "${text}"`);
  const start = Array.from(text.slice(0, at)).length;
  return rangeAnchorForChars(runs, start, start + Array.from(words).length) as Anchor;
}

export function text(content: string | Run[], over: Partial<PassageText> = {}): PassageText {
  return {
    rev: "r:0a1b2c3d4e5f6071",
    runs: runsOf(content) as PassageText["runs"],
    ...over,
  };
}

export const absent: PassageText = { rev: "absent", runs: [] };

export function unit(
  block: string,
  role: PassageRole,
  source: string | Run[],
  over: Partial<PassageUnit> = {},
  doc = DOC,
): PassageUnit {
  return { ref: { doc, block }, role, source: text(source), ...over };
}

export function mark(
  kind: PassageMarkKind,
  block: string,
  title: string,
  over: Partial<PassageMark> & { edition?: string } = {},
  doc = DOC,
): PassageMark {
  const { edition, ...rest } = over;
  return {
    kind,
    id: `${kind}-${title}`,
    ref: { doc, block, ...(edition ? { edition } : {}) },
    title,
    ...rest,
  };
}

const LAID_OUT: PassageStep[] = [
  { rung: "live", reached: false, why: "no_component" },
  { rung: "rendered", reached: false, why: "no_copy" },
  { rung: "laid_out", reached: true },
  { rung: "neighbours", reached: true },
];

export function passage(over: Partial<Passage> & Pick<Passage, "units">): Passage {
  return {
    schema: "kapi.passage/v1",
    ref: { doc: DOC, block: "p1" },
    document: { doc: DOC, title: "Alerts", format: "markdown", language: "en" },
    container: { kind: "section", title: "Send an alert", more_before: false, more_after: false },
    rung: "laid_out",
    ladder: LAID_OUT,
    marks: [],
    ...over,
  };
}

// ── A section of a guide ─────────────────────────────────────────────────────

const PLACE: Run[] = [
  { text: "An alert reaches one person. Send an alert to " },
  variable("1", "name"),
  { text: " when the " },
  ...link("2", "nightly export"),
  { text: " stops, and " },
  ...bold("3", "say what to do next"),
  { text: "." },
];

export const guideUnits: PassageUnit[] = [
  unit("h1", "heading", "Send an alert", { level: 2 }),
  unit("p0", "paragraph", [
    {
      text: "The person on duty reads alerts first, so an alert is the fastest way to reach them. Use ",
    },
    ...code("1", "notify"),
    { text: " from any machine that can reach the server." },
  ]),
  unit("p1", "paragraph", PLACE, { source: text(PLACE, { status: "established" }) }),
  unit("l1", "list_item", "Keep it under two sentences."),
  unit("l2", "list_item", "Name the export that stopped."),
  unit("c1", "code", 'notify --to ada \\\n  --message "The nightly export stopped"', {
    fixed: true,
  }),
  unit("p2", "paragraph", "An alert that nobody answers in ten minutes goes to the whole team."),
];

/** Steps in a numbered list, from the middle of it, with bullets inside a step. */
export const numberedSteps = passage({
  ref: { doc: DOC, block: "s9" },
  units: [
    unit("h1", "heading", "Hand over the watch", { level: 2 }),
    unit("s8", "list_item", "Read the open alerts.", { marker: "8." }),
    unit("s9", "list_item", "Tell the next person:", { marker: "9." }),
    unit("b1", "list_item", "What stopped"),
    unit("b2", "list_item", "Who works on it"),
    unit("s10", "list_item", "Sign the log.", { marker: "10." }),
    unit("n1", "list_item", "The log is kept for a year.", { marker: "10.1.a)" }),
  ],
  before: "cursor-before",
});

/** A place in a section, with the words that led there. */
export const guide = passage({
  ref: { doc: DOC, block: "p1", words: "alert", occurrence: 2 },
  words: { found: true, span: wordsAt(PLACE, "alert", 2), count: 2 },
  units: guideUnits,
  before: "cursor-before",
  after: "cursor-after",
  link: "https://content.example.com/acme/p/docs/s/main/at/docs/guide/alerts.md?block=p1",
});

// ── The same section in Norwegian ────────────────────────────────────────────

const PLACE_NB: Run[] = [
  { text: "Et varsel når én person. Send et varsel til " },
  variable("1", "name"),
  { text: " når den " },
  ...link("2", "nattlige eksporten"),
  { text: " stopper, og " },
  ...bold("3", "si hva som må gjøres"),
  { text: "." },
];

const NB: Record<string, PassageText> = {
  h1: text("Send et varsel", { status: "established" }),
  p0: text(
    [
      {
        text: "Den som har vakt, leser varsler først, så et varsel er den raskeste måten å nå dem på. Bruk ",
      },
      ...code("1", "notify"),
      { text: " fra en maskin som når serveren." },
    ],
    { status: "translated", waiting: true },
  ),
  p1: text(PLACE_NB, { status: "translated", waiting: true, stale: true }),
  l1: text("Hold det under to setninger.", { status: "established" }),
  p2: text("Et varsel som ingen svarer på innen ti minutter, går til hele teamet.", {
    status: "translated",
    waiting: true,
  }),
};

const nb = (words: string, occurrence?: number) => ({
  edition: "nb",
  span: wordsAt(PLACE_NB, words, occurrence),
});

export const translated: Passage = {
  ...guide,
  ref: { doc: DOC, block: "p1", edition: "nb", words: "varsel", occurrence: 2 },
  words: { found: true, span: wordsAt(PLACE_NB, "varsel", 2), count: 2 },
  units: guideUnits.map((u) => ({ ...u, edition: NB[u.ref.block ?? ""] ?? absent })),
  marks: [
    mark("term", "p1", "alert: varsel", { ...nb("varsel", 2), state: "used" }),
    // A server records how each text came to be, and says so for every one.
    ...["h1", "p1", "l1", "p2"].map((block) =>
      mark("change", block, "Rewritten", { edition: "nb", state: "modified" }),
    ),
    mark("decision", "l1", "Approved", { edition: "nb", state: "approved", by: "ada" }),
    mark("decision", "p1", "Sent back: the second sentence is too long", {
      edition: "nb",
      state: "rejected",
      by: "ada",
      at: "2026-12-22T09:30:00Z",
    }),
    mark("note", "p2", "Ask the support team about the ten minutes", {
      by: "claude-code",
      at: "2026-12-23T14:00:00Z",
    }),
  ],
};

// ── Every kind of mark ───────────────────────────────────────────────────────

const MARKED =
  "Alerts go to the person on duty. Please kindly check your alarm settings, and utilise the quiet hours if you do not want to be woken up.";

const section = (title: string) =>
  ({ kind: "section", title, more_before: false, more_after: false }) as const;

export const everyKind = passage({
  container: section("Quiet hours"),
  ref: { doc: DOC, block: "p1" },
  units: [
    unit("h1", "heading", "Quiet hours", { level: 2 }),
    unit("p0", "paragraph", "You choose when an alarm may make a sound."),
    unit("p1", "paragraph", MARKED),
    unit("p2", "paragraph", "Quiet hours end at seven."),
  ],
  marks: [
    mark("term", "p1", "alert", { span: wordsAt(MARKED, "Alerts"), state: "used" }),
    mark("voice", "p1", "One courtesy word is enough", {
      span: wordsAt(MARKED, "Please kindly"),
      suggestion: "Please",
    }),
    mark("finding", "p1", "Say alert, not alarm", {
      span: wordsAt(MARKED, "alarm"),
      fails: true,
      suggestion: "alert",
    }),
    mark("proposal", "p1", "Shorter word", {
      span: wordsAt(MARKED, "utilise"),
      state: "open",
      suggestion: "use",
      by: "claude-code",
      at: "2026-12-23T10:12:00Z",
    }),
    mark("term", "p1", "Avoid woken up", {
      span: wordsAt(MARKED, "woken up"),
      state: "avoid",
      suggested: true,
    }),
    mark("decision", "p1", "Approved", {
      state: "approved",
      by: "ada",
      at: "2026-12-20T08:00:00Z",
    }),
    mark("change", "p1", "Second sentence rewritten", {
      state: "modified",
      by: "codex",
      at: "2026-12-19T16:20:00Z",
    }),
    mark("note", "p1", "The support team asked for the last sentence", {
      by: "ada",
      at: "2026-12-18T11:05:00Z",
    }),
    mark("term", "p0", "Say alert, not alarm", {
      span: wordsAt("You choose when an alarm may make a sound.", "alarm"),
      state: "avoid",
      fails: true,
      suggestion: "alert",
    }),
    mark("note", "p2", "Check the hour with the support team", { by: "ada" }),
  ],
});

const STACKED = "Send an email alert to everyone on the team at once.";

export const stacked = passage({
  container: section("Reach a team"),
  units: [
    unit("h1", "heading", "Reach a team", { level: 2 }),
    unit("p1", "paragraph", STACKED),
    unit("p2", "paragraph", "A team has at least two people."),
  ],
  marks: [
    mark("term", "p1", "email alert", { span: wordsAt(STACKED, "email alert"), state: "used" }),
    mark("finding", "p1", "An alert goes to one person. Say digest for a team.", {
      span: wordsAt(STACKED, "alert to everyone on the team"),
      fails: true,
      suggestion: "digest to everyone on the team",
    }),
    mark("voice", "p1", "Name the team instead of everyone", {
      span: wordsAt(STACKED, "everyone"),
    }),
    mark("proposal", "p1", "Send a digest to the team", {
      suggestion: "Send a digest to the team.",
      by: "claude-code",
      at: "2026-12-23T10:12:00Z",
    }),
  ],
});

export const unread: Passage = {
  ...everyKind,
  unread: [
    { kind: "voice", why: "not_kept" },
    { kind: "change", why: "not_kept" },
    { kind: "note", why: "failed" },
  ],
  marks: everyKind.marks.filter((m) => m.kind !== "voice" && m.kind !== "note"),
};

export const wordsGone: Passage = {
  ...guide,
  ref: { doc: DOC, block: "p1", words: "emergency message" },
  words: { found: false },
};

// ── Right to left ────────────────────────────────────────────────────────────

const PLACE_AR: Run[] = [
  { text: "أرسل تنبيهًا إلى " },
  variable("1", "name"),
  { text: " عندما يتوقف " },
  ...code("2", "nightly-export"),
  { text: "، واذكر الخطوة التالية." },
];

export const rightToLeft = passage({
  ref: { doc: DOC, block: "p1", edition: "ar", words: "تنبيهًا" },
  words: { found: true, span: wordsAt(PLACE_AR, "تنبيهًا"), count: 1 },
  units: [
    unit("h1", "heading", "Send an alert", {
      level: 2,
      edition: text("إرسال تنبيه", { status: "established" }),
    }),
    unit("p1", "paragraph", PLACE, {
      edition: text(PLACE_AR, { status: "translated", waiting: true }),
    }),
    unit("l1", "list_item", "Keep it under two sentences.", {
      edition: text("اجعله أقل من جملتين.", { status: "established" }),
    }),
    unit("c1", "code", "notify --to ada", { fixed: true, edition: absent }),
  ],
  marks: [
    mark("term", "p1", "alert: تنبيه", {
      edition: "ar",
      span: wordsAt(PLACE_AR, "تنبيهًا"),
      state: "used",
    }),
    mark("finding", "p1", "Write the name of the export", {
      edition: "ar",
      span: wordsAt(PLACE_AR, "الخطوة التالية"),
    }),
  ],
});

// ── A plural ─────────────────────────────────────────────────────────────────

const plural = (one: Run[], other: Run[]): Run[] => [
  { plural: { pivot: "count", forms: { one, other } } } as unknown as Run,
];

const BELL = "app/src/AlertBell.tsx";

export const pluralForms = passage({
  ref: { doc: BELL, block: "s3", edition: "nb" },
  document: { doc: BELL, title: "AlertBell.tsx", format: "kbf", language: "en" },
  container: { kind: "component", title: "AlertBell", more_before: false, more_after: false },
  units: [
    unit("s1", "button", "Mark all as read", { edition: text("Merk alle som lest") }, BELL),
    unit(
      "s3",
      "text",
      plural([{ text: "One new alert" }], [variable("1", "count"), { text: " new alerts" }]),
      {
        edition: text(
          plural([{ text: "Ett nytt varsel" }], [variable("1", "count"), { text: " nye varsler" }]),
          { status: "translated", waiting: true },
        ),
      },
      BELL,
    ),
  ],
});

// ── An interface component ───────────────────────────────────────────────────

const FORM = "app/src/AlertForm.tsx";

/** A pair of codes as a component's strings hold it: the element by its tag. */
const element = (id: string, tag: string, words: string): Run[] => [
  { pcOpen: { id, type: "jsx:element", subType: tag, data: `<${tag}>`, equiv: `=m${id}` } },
  { text: words },
  { pcClose: { id, type: "jsx:element", subType: tag, data: `</${tag}>`, equiv: `=m${id}` } },
];

export const component = passage({
  ref: { doc: FORM, block: "s5" },
  document: { doc: FORM, title: "AlertForm.tsx", format: "kbf", language: "en" },
  container: { kind: "component", title: "AlertForm", more_before: false, more_after: true },
  rung: "live",
  ladder: [
    {
      rung: "live",
      reached: true,
      host: "storybook",
      url: "https://ui.example.com/?path=/story/alert-form",
      file: FORM,
    },
    { rung: "rendered", reached: false, why: "no_rendering" },
    { rung: "laid_out", reached: true },
    { rung: "neighbours", reached: true },
  ],
  units: [
    unit("s1", "heading", "New alert", { level: 2 }, FORM),
    unit(
      "s2",
      "paragraph",
      [
        { text: "The person on duty sees it " },
        ...element("1", "strong", "at once"),
        { text: "." },
      ],
      {},
      FORM,
    ),
    unit("s3", "label", "Who gets it", {}, FORM),
    unit("s4", "label", "Message", {}, FORM),
    unit("s5", "button", [{ text: "Alert " }, variable("1", "name")], {}, FORM),
    unit("s6", "button", "Cancel", {}, FORM),
    unit("s7", "link", "Who is on duty?", {}, FORM),
  ],
  marks: [
    mark(
      "term",
      "s5",
      "alert",
      { span: wordsAt([{ text: "Alert " }, variable("1", "name")], "Alert"), state: "used" },
      FORM,
    ),
  ],
});

// ── A catalog with no component ──────────────────────────────────────────────

const CATALOG = "app/locales/en.json";
const key = (name: string, value: string | Run[], edition?: PassageText) =>
  unit(name, "text", value, { name, ...(edition ? { edition } : {}) }, CATALOG);

export const catalog = passage({
  ref: { doc: CATALOG, block: "alerts.send.done", edition: "nb" },
  document: { doc: CATALOG, title: "en.json", format: "json", language: "en" },
  container: { kind: "window", title: "", more_before: true, more_after: true },
  rung: "neighbours",
  ladder: [
    { rung: "live", reached: false, why: "no_host" },
    { rung: "rendered", reached: false, why: "no_rendering" },
    { rung: "laid_out", reached: false, why: "no_structure" },
    { rung: "neighbours", reached: true },
  ],
  units: [
    key("alerts.send.title", "Send an alert", text("Send et varsel")),
    key("alerts.send.to", "Who gets it", text("Hvem får det")),
    key(
      "alerts.send.done",
      [{ text: "We told " }, variable("1", "name"), { text: "." }],
      text([{ text: "Vi ga beskjed til " }, variable("1", "name"), { text: "." }], {
        status: "draft",
        waiting: true,
      }),
    ),
    key("alerts.send.failed", "The alert was not sent", absent),
    key("alerts.quiet.title", "Quiet hours", text("Stille timer")),
  ],
  before: "cursor-before",
  after: "cursor-after",
});

// ── A long table ─────────────────────────────────────────────────────────────

const SHEET = "docs/reference/exports.md";
const EXPORTS = ["Orders", "Invoices", "Refunds", "Customers", "Stock", "Returns", "Payments"];
const COLUMNS = ["Export", "Runs", "Who is told", "How they are told", "What to do when it stops"];

const cell = (row: number, column: number, value: string, header = false) =>
  unit(
    `t:${row}:${column}`,
    "cell",
    value,
    { cell: { table: "t:1:1", row, column, ...(header ? { header: true } : {}) } },
    SHEET,
  );

const rowOf = (row: number): PassageUnit[] => {
  const name = `${EXPORTS[row % EXPORTS.length]} ${row}`;
  return [
    cell(row, 1, name),
    cell(row, 2, row % 3 === 0 ? "Every hour" : "Every night"),
    cell(row, 3, "The person on duty"),
    cell(row, 4, row % 2 === 0 ? "An alert" : "A digest in the morning"),
    // A cell with no text is no unit, so the table has a gap here.
    ...(row % 5 === 0
      ? []
      : [cell(row, 5, "Start it again and read the log for the first error.")]),
  ];
};

export const longTable = passage({
  ref: { doc: SHEET, block: "t:12:4" },
  document: { doc: SHEET, title: "Exports", format: "markdown", language: "en" },
  container: { kind: "section", title: "Every export", more_before: false, more_after: true },
  units: [
    unit("h1", "heading", "Every export", { level: 2 }, SHEET),
    ...COLUMNS.map((c, i) => cell(1, i + 1, c, true)),
    ...Array.from({ length: 24 }, (_, i) => rowOf(i + 2)).flat(),
  ],
  after: "cursor-after",
  marks: [
    mark("term", "t:12:4", "alert", { span: wordsAt("An alert", "alert"), state: "used" }, SHEET),
  ],
});

/** The middle of the same table: its heading row is not among the units. */
export const tableWindow: Passage = {
  ...longTable,
  units: Array.from({ length: 6 }, (_, i) => rowOf(i + 9)).flat(),
  container: { ...longTable.container, more_before: true },
  before: "cursor-before",
};

/**
 * What a request for the document at the table's first block answers with: its
 * headings and its first rows. A host asks for it to show the headings over a
 * part from the middle.
 */
export const tableStart: Passage = {
  ...longTable,
  units: longTable.units.slice(1, 21),
  marks: [],
};

/** The same cells from a reader that records no place for them. */
export const looseCells: Passage = {
  ...tableWindow,
  units: tableWindow.units.slice(8, 23).map(({ cell: _cell, ...u }) => u),
};

// ── A workbook ───────────────────────────────────────────────────────────────

const BOOK = "docs/harbour.xlsx";

/** A cell of a workbook, with what the document says about it. */
const booked = (
  at: string,
  value: string,
  nb: string | undefined,
  { cell: place, ...over }: Partial<PassageUnit> = {},
) => {
  const [table, row, column] = at.split(":");
  return unit(
    `${table}:${row}:${column}`,
    "cell",
    value,
    {
      ...(nb === undefined
        ? { fixed: true, edition: text(value) }
        : { edition: nb ? text(nb, { status: "translated", waiting: true }) : absent }),
      cell: { table, row: Number(row), column: Number(column), ...place },
      ...over,
    },
    BOOK,
  );
};

/** A cell that shows the text of another one. */
const again = (at: string, of: string, value: string, nb: string, over?: Partial<PassageUnit>) =>
  booked(at, value, undefined, {
    edition: text(nb),
    repeats: { doc: BOOK, block: of },
    ...over,
  });

/** A text of the file that is on none of its sheets. */
const beside = (block: string, value: string, nb: string) =>
  unit(block, "paragraph", value, { outside: true, edition: nb ? text(nb) : absent }, BOOK);

const tab = (block: string, name: string, over: Partial<PassageUnit> = {}) =>
  unit(block, "heading", name, { level: 2, fixed: true, edition: text(name), ...over }, BOOK);

/**
 * A workbook in its second language. "Marit" stands in three cells and is one
 * text, a row and a sheet are hidden, and the file holds texts that no cell
 * shows.
 */
export const workbook = passage({
  ref: { doc: BOOK, block: "plan:2:2", edition: "nb" },
  document: { doc: BOOK, title: "Harbour works", format: "openxml", language: "en" },
  container: { kind: "document", title: "Harbour works", more_before: false, more_after: false },
  units: [
    tab("tab:plan", "Plan"),
    booked("plan:1:1", "Job", "Jobb"),
    booked("plan:1:2", "Who", "Hvem"),
    booked("plan:1:3", "Cost", "Kostnad"),
    booked("plan:2:1", "Paint the pier", "Mal brygga"),
    booked("plan:2:2", "Marit on duty", "Marit på vakt", {
      cell: { table: "plan", row: 2, column: 2, others: 2 },
    }),
    booked("plan:2:3", "18,400.00", undefined),
    booked("plan:3:1", "Change the lamps", "Bytt lampene", { hidden: true }),
    again("plan:3:2", "plan:2:2", "Marit on duty", "Marit på vakt", { hidden: true }),
    booked("plan:3:3", "6,200.50", undefined, { hidden: true }),
    booked("plan:4:1", "Mend the crane", ""),
    booked("plan:4:2", "Olaf", "Olaf"),
    booked("plan:4:3", "91,250.00", undefined),
    tab("tab:old", "Last year", { hidden: true }),
    booked("old:1:1", "Dredge the basin", "Mudre bassenget", { hidden: true }),
    again("old:1:2", "plan:2:2", "Marit on duty", "Marit på vakt", { hidden: true }),
    beside("left", "Sweep the slipway", "Fei slippen"),
    beside("title", "Harbour works, spring", "Havnearbeid, vår"),
  ],
  marks: [
    mark(
      "term",
      "plan:2:2",
      "on duty",
      {
        edition: "nb",
        span: wordsAt("Marit på vakt", "på vakt"),
        state: "used",
      },
      BOOK,
    ),
  ],
});

/** The same place, by a link to a cell that shows the text again. */
export const repeatedCell: Passage = {
  ...workbook,
  ref: { doc: BOOK, block: "plan:3:2", edition: "nb" },
};

// ── A code sample ────────────────────────────────────────────────────────────

export const codeSample = passage({
  ref: { doc: DOC, block: "c1", edition: "nb" },
  units: [
    unit("h1", "heading", "Send an alert", { level: 2, edition: NB.h1 }),
    unit("p0", "paragraph", "Run this from any machine that can reach the server:", {
      edition: text("Kjør dette fra en maskin som når serveren:"),
    }),
    unit(
      "c1",
      "code",
      'notify --to ada \\\n  --message "The nightly export stopped" \\\n  --link https://status.example.com/exports/nightly/2026-12-24/log-of-the-first-error',
      { fixed: true, edition: absent },
    ),
    unit("p2", "paragraph", "The command waits until the alert has arrived.", {
      edition: text("Kommandoen venter til varselet er kommet frem."),
    }),
  ],
});

// ── A whole document, a page at a time ───────────────────────────────────────

const sections = (from: number, to: number): PassageUnit[] =>
  Array.from({ length: to - from }, (_, i) => from + i).flatMap((n) => [
    unit(`doc-h${n}`, "heading", `Step ${n}`, { level: 2 }),
    unit(
      `doc-p${n}`,
      "paragraph",
      `This is what happens in step ${n}. The person on duty reads the alert, opens the log, and starts the export again when the first error is one they know.`,
    ),
  ]);

/** One page of a document of thirty steps. */
export function documentPage(from: number, to: number): Passage {
  return passage({
    ref: { doc: DOC, block: "doc-p15" },
    container: { kind: "document", title: "Alerts", more_before: from > 1, more_after: to < 31 },
    units: sections(from, to),
    ...(from > 1 ? { before: String(from) } : {}),
    ...(to < 31 ? { after: String(to) } : {}),
  });
}

// ── A form with colours ──────────────────────────────────────────────────────

const VISIT = "forms/visit-report.docx";

const color = (value: string, theme?: Color["theme"]): Color => ({
  value,
  ...(theme ? { theme } : {}),
});
const looks = (content: string | Run[], words: string, look: Omit<TextLook, "span">): TextLook => ({
  span: wordsAt(content, words),
  ...look,
});

const NAVY = color("#1f3864", "accent1");
const PALE = color("#d9e2f3", "accent1");
const YELLOW = color("#ffff00");
const WHITE = color("#ffffff", "light1");

const QUIET = "Every message was read before noon, except the one about the fire door.";
const ASKS = "Who opened the gate? Write the name in full.";

/** The empty cells of the form's table, the corner over the row names among them. */
const FORM_BLANKS: BlankFill[] = [
  { row: 1, column: 1, background: NAVY },
  { row: 3, column: 3, background: PALE },
];

const formCell = (
  row: number,
  column: number,
  value: string | Run[],
  over: Partial<PassageUnit> = {},
  background?: Color,
) =>
  unit(
    `f:${row}:${column}`,
    "cell",
    value,
    {
      cell: {
        table: "f",
        row,
        column,
        columns: 3,
        ...(row === 1 ? { header: true } : {}),
        ...(row === 1 && column === 2 ? { first: true, blanks: FORM_BLANKS } : {}),
        ...(background ? { background } : {}),
      },
      ...over,
    },
    VISIT,
  );

const FORM_NB: Record<string, string> = {
  h1: "Besøksrapport",
  p1: "Tidevannsmuseet, vestre inngang",
  p2: "Alle meldinger ble lest før klokken tolv, bortsett fra den om branndøren.",
  p3: "Ring vakthavende først når en dør står åpen i en time.",
  p4: "Papirkopier blir ikke tatt vare på.",
  p5: "Denne linjen er hvit i filen, på en form som ikke vises her.",
  p6: "Lever skjemaet i skranken.",
  "f:1:2": "Det vi så",
  "f:1:3": "Hvem vet mer",
  "f:2:1": "Vestporten",
  "f:2:2": "Porten sto åpen ved stengetid.",
  "f:2:3": "Hvem åpnet porten? Skriv hele navnet.",
  "f:3:1": "Branndør",
  "f:3:2": "Lukket, og forseglingen er ny.",
};

/** A visit form as a Word file has it, with every look a document can record. */
export const form = passage({
  ref: { doc: VISIT, block: "f:2:3" },
  document: { doc: VISIT, title: "Visit report", format: "openxml", language: "en" },
  container: { kind: "document", title: "Visit report", more_before: false, more_after: false },
  units: [
    unit(
      "h1",
      "heading",
      "Visit report",
      { level: 1, appearance: { align: "center", color: color("#2f5496", "accent1") } },
      VISIT,
    ),
    unit(
      "p1",
      "paragraph",
      "Tide Museum, west entrance",
      { appearance: { align: "center" } },
      VISIT,
    ),
    unit(
      "p2",
      "paragraph",
      QUIET,
      {
        looks: [
          looks(QUIET, "before noon", { background: YELLOW }),
          looks(QUIET, "fire door", { color: color("#c00000"), size: "large" }),
        ],
      },
      VISIT,
    ),
    unit(
      "p3",
      "paragraph",
      "Call the duty officer first when a door stays open for an hour.",
      { appearance: { background: color("#fff2cc", "accent4") } },
      VISIT,
    ),
    formCell(1, 2, "What we saw", { appearance: { color: WHITE } }, NAVY),
    formCell(1, 3, "Who knows more", { appearance: { color: WHITE, align: "end" } }, NAVY),
    formCell(2, 1, "West gate", {}, PALE),
    formCell(2, 2, "The gate was open at closing time."),
    formCell(
      2,
      3,
      ASKS,
      { looks: [looks(ASKS, "in full", { background: YELLOW, color: color("#c00000") })] },
      PALE,
    ),
    formCell(3, 1, "Fire door", {}, PALE),
    formCell(3, 2, "Closed, and the seal is new."),
    unit(
      "p4",
      "paragraph",
      "Printed copies are not kept.",
      { appearance: { color: color("#bfbfbf"), size: "small", align: "end" } },
      VISIT,
    ),
    unit(
      "p5",
      "paragraph",
      "This line is white in the file, on a shape the view does not draw.",
      { appearance: { color: WHITE } },
      VISIT,
    ),
    unit(
      "p6",
      "paragraph",
      "Hand the form in at the desk.",
      { appearance: { background: color("#1f3864"), color: color("#ffff00"), size: "x-large" } },
      VISIT,
    ),
  ],
  marks: [
    mark("term", "f:2:3", "gate", { span: wordsAt(ASKS, "gate"), state: "used" }, VISIT),
    mark(
      "finding",
      "f:2:3",
      "Say what the name is for",
      { span: wordsAt(ASKS, "the name in full"), state: "fails" },
      VISIT,
    ),
    mark(
      "finding",
      "f:1:2",
      "Two words for one thing",
      {
        span: wordsAt("What we saw", "saw"),
        state: "fails",
      },
      VISIT,
    ),
    mark("term", "p2", "fire door", { span: wordsAt(QUIET, "fire door"), state: "avoid" }, VISIT),
    mark(
      "voice",
      "p6",
      "Start with the verb",
      {
        span: wordsAt("Hand the form in at the desk.", "Hand"),
      },
      VISIT,
    ),
    mark("finding", "f:2:1", "Unknown gate", { span: wordsAt("West gate", "West") }, VISIT),
  ],
});

/** The same form, where the words asked for stand on a colour. */
export const formWords: Passage = {
  ...form,
  ref: { doc: VISIT, block: "p2" },
  words: { found: true, span: wordsAt(QUIET, "before noon"), count: 1 },
};

/** The same form in a language, beside its original. */
export const formTranslated: Passage = {
  ...form,
  ref: { doc: VISIT, block: "p3", edition: "nb" },
  units: form.units.map((u) => ({
    ...u,
    edition: text(FORM_NB[u.ref.block ?? ""] ?? "Teksten på norsk"),
  })),
  marks: [],
};
