import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { PassageRequest } from "@neokapi/contract-types";
import { DECIDE_VIEW, EMPTY_DECIDE_VIEW, readKapiMart } from "@neokapi/project-screens/fixtures";
import { spyOn, userEvent, waitFor, within } from "storybook/test";
import { ReviewPage } from "../components/ReviewPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { TypedTextProvider } from "../context/TypedTextContext";
import { api } from "../hooks/useApi";
import type { ReviewContext, ReviewItem, ReviewUnitDetail } from "../types/api";
import { listedRow, queueChanges, textRev } from "./memoryChanges";
import { memoryPassages, memoryUnit, type MemoryDocument } from "./memoryPassages";

/** A date placeholder, the kind a concatenating run walk deletes silently. */
const DATE_PH = { id: "1", type: "var", data: "{date}", equiv: "date" };

/** What the page reads through the bindings: the questions, and the documents. */
function answer(decide = EMPTY_DECIDE_VIEW) {
  spyOn(api, "rulesDecideView").mockResolvedValue(decide);
  spyOn(api, "getProjectServer").mockResolvedValue(null);
  spyOn(api, "markProjectContextDigestSeen").mockResolvedValue(null);
  spyOn(api, "passage").mockImplementation(async (_tab, body) => {
    const request = JSON.parse(body) as PassageRequest;
    const read = request.ref.doc.startsWith("site/")
      ? readKapiMart
      : memoryPassages(documentsIn(request.ref.edition));
    return JSON.stringify({ passage: await read(request) });
  });
}

/** The documents the texts of the list are in, with their translations into a language. */
function documentsIn(edition?: string): MemoryDocument[] {
  const originals = new Map<string, ReviewItem>();
  for (const it of QUEUE) originals.set(`${it.relative} ${it.key}`, it);
  return [...new Set(QUEUE.map((it) => it.relative!))].map((doc) => ({
    doc,
    title: doc,
    format: doc.endsWith(".md") ? "markdown" : "json",
    units: [...originals.values()]
      .filter((it) => it.relative === doc)
      .map((it) => {
        const target = QUEUE.find((q) => q.key === it.key && q.locale === edition)?.target;
        return memoryUnit(doc, it.key, "paragraph", it.source, {
          source: { rev: textRev(it.source), runs: [{ text: it.source }] },
          edition: target
            ? { rev: textRev(target), runs: [{ text: target }], status: "translated" }
            : undefined,
        });
      }),
  }));
}

/** Opens the editor of the text, as a person does. */
async function edit({ canvasElement }: { canvasElement: HTMLElement }) {
  await userEvent.click(await within(canvasElement).findByRole("button", { name: /^Edit/ }));
}

const meta: Meta<typeof ReviewPage> = {
  title: "Project/ReviewPage",
  component: ReviewPage,
  parameters: { layout: "fullscreen" },
  beforeEach: () => answer(),
  decorators: [
    (Story) => (
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <ErrorProvider>
          <TypedTextProvider>
            <div className="h-screen">
              <Story />
            </div>
          </TypedTextProvider>
        </ErrorProvider>
      </QueryClientProvider>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof ReviewPage>;

const QUEUE: ReviewItem[] = [
  {
    locale: "nb",
    file: "locales/nb.json",
    relative: "locales/en-US.json",
    source_locale: "en-US",
    key: "hero.title",
    collection: "Marketing",
    source: "Ship every language without the toil",
    target: "Send lokalisert innhold uten slitet",
    has_findings: false,
  },
  {
    locale: "nb",
    file: "locales/nb.json",
    relative: "locales/en-US.json",
    source_locale: "en-US",
    key: "cta.primary",
    collection: "Marketing",
    source: "Get started with {product}",
    target: "Kom i gang",
    has_findings: true,
  },
  {
    locale: "nb",
    file: "docs/guide/nb/intro.md",
    relative: "docs/guide/intro.md",
    source_locale: "en-US",
    key: "intro.p1",
    collection: "Docs",
    source: "KapiMart is a sample storefront used across the documentation.",
    target: "KapiMart er en eksempelbutikk brukt i dokumentasjonen.",
    has_findings: false,
  },
  {
    locale: "de-DE",
    file: "locales/de-DE.json",
    relative: "locales/en-US.json",
    source_locale: "en-US",
    key: "hero.title",
    collection: "Marketing",
    source: "Ship every language without the toil",
    target: "Lokalisierte Inhalte ohne Mühsal ausliefern",
    has_findings: false,
  },
  {
    locale: "de-DE",
    file: "locales/de-DE.json",
    relative: "locales/en-US.json",
    source_locale: "en-US",
    key: "cta.primary",
    collection: "Marketing",
    source: "Get started with {product}",
    target: "Loslegen mit {product}",
    has_findings: false,
  },
];

/** The original of two texts, which their translations wait for. */
const SOURCE_ROWS: ReviewItem[] = [
  {
    locale: "en-US",
    language: "en-US",
    is_source: true,
    file: "locales/en-US.json",
    relative: "locales/en-US.json",
    key: "hero.title",
    collection: "Marketing",
    source_locale: "en-US",
    source: "Ship every language without the toil",
    status: "written",
    held: true,
  },
  {
    locale: "en-US",
    language: "en-US",
    is_source: true,
    file: "locales/en-US.json",
    relative: "locales/en-US.json",
    key: "cta.primary",
    collection: "Marketing",
    source_locale: "en-US",
    source: "Get started with {product}",
    status: "written",
    held: true,
  },
];

const DETAILS: Record<string, Partial<ReviewUnitDetail>> = {
  "nb:cta.primary": {
    status: "translated",
    origin: { kind: "mt", engine: "deepl" },
    findings: [
      {
        category: "placeholder",
        fails: true,
        message: "placeholder {product} missing from target",
        suggestion: "Carry {product} into the translation verbatim",
      },
    ],
  },
  "nb:hero.title": {
    status: "translated",
    origin: { kind: "ai", engine: "claude" },
  },
  "de-DE:hero.title": {
    status: "established",
    review_state: "approved",
    origin: { kind: "human" },
  },
  "nb:intro.p1": {
    status: "draft",
    review_state: "rejected",
    note: "Too literal — KapiMart is a brand name, keep the English framing.",
  },
};

async function loadUnit(item: ReviewItem): Promise<ReviewUnitDetail> {
  const extra = DETAILS[`${item.locale}:${item.key}`] ?? {};
  return {
    locale: item.locale,
    file: item.file,
    key: item.key,
    collection: item.collection,
    source: item.source,
    target: item.target ?? "",
    rev: textRev(item.target ?? ""),
    basis: textRev(item.source),
    status: "translated",
    findings: [],
    ...extra,
  };
}

/** The suggestions first, then the original, then the translations. */
export const Everything: Story = {
  beforeEach: () => answer(DECIDE_VIEW),
  args: {
    tabID: "storybook",
    items: [...SOURCE_ROWS, ...QUEUE].map(listedRow),
    loadUnit,
    changes: queueChanges([...SOURCE_ROWS, ...QUEUE]),
  },
};

/** The list narrowed to translations, where the ones that pass are approved together. */
export const Translations: Story = {
  args: {
    tabID: "storybook",
    kind: "translation",
    items: QUEUE.map(listedRow),
    loadUnit,
    changes: queueChanges(QUEUE),
  },
};

const ABOUT: ReviewItem[] = [
  {
    locale: "fr",
    file: "site/fr/about.html",
    relative: "site/about.html",
    key: "p3",
    source_locale: "en",
    source: "Join us",
    target: "Rejoignez-nous",
    has_findings: false,
  },
];

/** A translation where it stands in its document. */
export const InItsDocument: Story = {
  args: {
    tabID: "storybook",
    items: ABOUT.map(listedRow),
    loadUnit,
    changes: queueChanges(ABOUT),
    onOpenDocument: () => {},
  },
};

export const ScopedToCollection: Story = {
  args: {
    tabID: "storybook",
    kind: "translation",
    items: QUEUE.map(listedRow),
    scope: { collection: "Marketing", locale: "nb" },
    loadUnit,
    changes: queueChanges(QUEUE),
  },
};

export const Empty: Story = {
  args: {
    tabID: "storybook",
    items: [],
    loadUnit,
  },
};

// Hundreds of texts in many files and languages: the list draws some at a time.
const LARGE_QUEUE: ReviewItem[] = (() => {
  const locales = ["nb", "de-DE", "fr-FR", "ja-JP", "es-ES", "pt-BR"];
  const out: ReviewItem[] = [];
  for (let f = 0; f < 40; f++) {
    const file = `locales/section-${String(f).padStart(2, "0")}.json`;
    for (let k = 0; k < 12; k++) {
      const locale = locales[(f + k) % locales.length];
      out.push({
        locale,
        file,
        key: `section${f}.item.${k}`,
        collection: f % 2 === 0 ? "Marketing" : "Docs",
        source_locale: "en-US",
        source: `Source string ${f}.${k}: ship every language without the toil`,
        target: `Target ${f}.${k}`,
        has_findings: (f + k) % 5 === 0,
      });
    }
  }
  return out;
})();

export const LargeQueue: Story = {
  name: "Large queue",
  args: {
    tabID: "storybook",
    kind: "translation",
    items: LARGE_QUEUE.map(listedRow),
    loadUnit,
    changes: queueChanges(LARGE_QUEUE),
  },
};

// What is known about one text: where it applies, what was approved before,
// what the checks said, and where the wording came from.
const CONTEXT: ReviewContext = {
  point: {
    path: "content/marketing.json",
    profile: "retail",
    channel: "web",
    collection: "Marketing",
    ref: "retail/web",
    default: false,
    coordinates: { product: "kapimart", channel: "web", brand: "northsea" },
    voice: {
      name: "Kapimart retail",
      source: "pack:retail",
      field: "defaults.voice",
      guide: "Write in the second person. Keep sentences under twenty words.",
    },
    term_rules: [
      { term: "cart", replacement: "basket" },
      { term: "sign in", replacement: "log in", advisory: true },
      { term: "checkout", replacement: "pay" },
      { term: "Kapimart", do_not_translate: true },
    ],
    terms_total: 40,
    profiles: [{ name: "retail", valid_from: "2026-01-01", state: "active" }],
    notes: ["The terms store was read three days ago."],
  },
  neighbourhood: {
    key: "cta.primary",
    before: [{ key: "hero.title", source: [{ text: "Ship every language without the toil" }] }],
    after: [
      {
        key: "cta.note",
        source: [{ text: "Your credits reset on " }, { ph: DATE_PH }, { text: "." }],
        target: [{ text: "Kredittene tilbakestilles " }, { ph: DATE_PH }, { text: "." }],
      },
    ],
    window: 2,
  },
  history: {
    prior: {
      source: "Get started with {product}",
      target: "Kom i gang med {product}",
      context_fingerprint: "abc123",
      governed: false,
    },
    match: { score: 88, source: "Get started with {product}", target: "Kom i gang med {product}" },
  },
  judgement: {
    ai_score: 74,
    ai_model: "claude-x",
    ai_findings: [{ severity: "minor", message: "The call to action is softer than the source." }],
  },
  provenance: {
    origin: { kind: "mt", engine: "deepl" },
    review_state: "rejected",
    by: "agent/desktop",
    at: "2026-08-30T10:00:00Z",
    note: "Too literal for this surface.",
    stale: true,
  },
};

async function loadUnitWithContext(item: ReviewItem): Promise<ReviewUnitDetail> {
  return { ...(await loadUnit(item)), context: CONTEXT };
}

/** Every language the project has work in, the source language among them. */
const UNIFIED_QUEUE: ReviewItem[] = [
  ...SOURCE_ROWS,
  ...QUEUE.map((it) => ({ ...it, language: it.locale })),
];

/** What is known about an original, which has the same parts as a translation. */
async function loadSourceContext(item: ReviewItem): Promise<ReviewContext> {
  return {
    ...CONTEXT,
    neighbourhood: {
      key: item.key,
      before: [{ key: "nav.home", source: [{ text: "Home" }] }],
      after: [{ key: "cta.note", source: [{ text: "Your credits reset on " }, { ph: DATE_PH }] }],
      window: 2,
    },
    history: {},
    judgement: {},
    provenance: {},
  };
}

const unifiedArgs = {
  tabID: "storybook",
  items: UNIFIED_QUEUE.map(listedRow),
  loadUnit: loadUnitWithContext,
  loadSourceContext,
  changes: queueChanges(UNIFIED_QUEUE),
};

/** An original, which its translations wait for. */
export const SourceLanguage: Story = {
  name: "The source language",
  args: { ...unifiedArgs, kind: "source" },
};

/** What is known about a text: its voice and terms, the checks, what was approved, who wrote it. */
export const WhatIsKnown: Story = {
  args: { ...unifiedArgs, kind: "translation", scope: { locale: "nb", collection: "Marketing" } },
};

/** The German of one text, for the stories about editing it. */
const ONE = QUEUE.filter((it) => it.locale === "de-DE" && it.key === "hero.title");

/**
 * A translation with inline codes in the editor: each code is a chip the
 * reviewer types beside, and a save sends the text with the codes it read.
 */
export const FormattedEdit: Story = {
  name: "Edit: formatted translation",
  args: {
    tabID: "storybook",
    items: ONE.map(listedRow),
    loadUnit,
    changes: queueChanges(ONE, {
      "de-DE:hero.title": {
        text: 'Lokalisierte Inhalte <x id="1"/>ohne Mühsal<x id="/1"/> ausliefern',
        codes: { "1": { kind: "paired", type: "fmt:bold" } },
      },
    }),
  },
  play: edit,
};

/** A plural translation, edited a form at a time; each changed form is saved by its path. */
export const PluralEdit: Story = {
  name: "Edit: plural translation",
  args: {
    tabID: "storybook",
    items: ONE.map(listedRow),
    loadUnit,
    changes: queueChanges(ONE, {
      "de-DE:hero.title": {
        text: '<x id="n/"/> Artikel im Warenkorb',
        codes: { "n/": { kind: "placeholder", type: "jsx:var", equiv: "count" } },
        structures: [
          {
            path: [0],
            kind: "plural",
            pivot: "count",
            branches: {
              one: '<x id="n/"/> Artikel im Warenkorb',
              other: '<x id="n/"/> Artikel im Warenkorb',
            },
          },
        ],
      },
    }),
  },
  play: edit,
};

/**
 * Another writer saved the translation after the page read it. Edit it and
 * save: nothing is written, and the editor shows the text as it stands and asks
 * before applying the edit over it.
 */
export const StaleOnSave: Story = {
  name: "Edit: changed since it was opened",
  args: {
    tabID: "storybook",
    items: ONE.map(listedRow),
    loadUnit,
    changes: (() => {
      const changes = queueChanges(ONE);
      const read = changes.read.bind(changes);
      let reads = 0;
      changes.read = async (request) => {
        const page = await read(request);
        if (++reads === 1) {
          changes.touch("locales/de-DE.json", "hero.title", "Lokalisierte Inhalte, ohne Mühe");
        }
        return page;
      };
      return changes;
    })(),
  },
  play: edit,
};

/**
 * A translation that passes, and was made for an earlier original. It is
 * approved on its own, beside the original of now.
 */
const EARLIER = QUEUE.map((it) => (it.key === "hero.title" ? { ...it, stale: true } : it));

export const EarlierOriginal: Story = {
  name: "A translation of an earlier original",
  args: {
    tabID: "storybook",
    kind: "translation",
    items: EARLIER.map(listedRow),
    loadUnit,
    changes: queueChanges(EARLIER),
  },
  play: async ({ canvasElement }) => {
    const all = await waitFor(() => {
      const el = canvasElement.querySelector<HTMLButtonElement>(
        "[data-slot='review-approve-passing']",
      );
      if (!el || el.disabled) throw new Error("the list has not been read yet");
      return el;
    });
    all.click();
  },
};

/** The unit's recorded changes, open under its provenance. */
export const RecordedChanges: Story = {
  name: "Recorded changes",
  args: {
    tabID: "storybook",
    items: ONE.map(listedRow),
    loadUnit,
    changes: queueChanges(
      ONE,
      {},
      {
        [JSON.stringify({ doc: "locales/en-US.json", block: "hero.title", edition: "de-DE" })]: [
          {
            record: "op-3",
            before: "r:1111111111111111",
            after: "r:2222222222222222",
            actor: { kind: "person", name: "Ingrid" },
            origin: "desktop",
            at: "2026-10-02T14:12:00Z",
          },
          {
            record: "op-2",
            before: "absent",
            after: "r:1111111111111111",
            basis: "r:0000000000000000",
            actor: { kind: "tool", name: "translate" },
            origin: "flow:up",
            at: "2026-10-01T09:30:00Z",
          },
        ],
      },
    ),
  },
  play: async ({ canvasElement }) => {
    const toggle = await waitFor(() => {
      const el = canvasElement.querySelector<HTMLButtonElement>(
        "[data-slot='review-changes-toggle']",
      );
      if (!el) throw new Error("the changes card has not drawn yet");
      return el;
    });
    if (toggle.getAttribute("aria-expanded") !== "true") toggle.click();
  },
};
