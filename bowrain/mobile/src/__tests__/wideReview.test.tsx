// The Review tab in a wide window: the texts of a suggestion beside its card,
// and the collections of a language beside the languages.
import type { ContextCard, ContextInboxEntry } from "@neokapi/bowrain-client";
import { fireEvent, waitFor, within } from "@testing-library/react-native";
import { router, Stack } from "expo-router";
import { act, renderRouter, screen as rendered } from "expo-router/testing-library";
import type { ReactNode } from "react";
import { Text } from "react-native";

import TabsLayout from "../app/(tabs)/_layout";
import * as reviewLayout from "../app/(tabs)/review/_layout";
import Review from "../app/(tabs)/review/index";
import LanguagePage from "../app/(tabs)/review/[ws]/[project]/[locale]";
import { CardTexts } from "../components/review/CardTexts";
import { passageOf, unitOf } from "./passages";
import { withTestProviders } from "./testProviders";
import { IPAD, IPAD_HALF, PHONE, resizeTo } from "./window";

/** The answers of the server by client method. One without an answer stays open. */
const mockAnswers: Record<string, jest.Mock> = {};
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) => {
        if (method === "with") return () => receiver;
        if (method === "follow") return () => () => undefined;
        return mockAnswers[method] ?? (() => new Promise(() => undefined));
      },
    },
  );
  return {
    useAuth: () => ({ client, session: { serverUrl: "https://h" } }),
    useSignedInUserId: () => "u1",
  };
});

const base = {
  where: { level: "project" },
  author: { kind: "person", name: "Maria", agent_authored: false },
  own_work: false,
  actions: ["keep", "reject", "later"],
} satisfies Partial<ContextCard>;
const berth: ContextCard = {
  ...base,
  item: { kind: "op", id: "op-berth" },
  kind: "term_rule",
  revision: "r1",
  term: { term: "quay place", replacement: "berth" },
  actions: ["keep", "edit", "reject", "later"],
};
const alert: ContextCard = {
  ...base,
  item: { kind: "concept", id: "c-alert" },
  kind: "concept",
  revision: "r2",
  terms: [{ text: "alert", locale: "en", status: "proposed" }],
};
const note: ContextCard = {
  ...base,
  item: { kind: "op", id: "op-note" },
  kind: "note",
  revision: "r3",
  text: "Docs speak to the reader as you.",
};
const voice: ContextCard = {
  ...base,
  item: { kind: "voice_rule", id: "vr-1", profile: "house" },
  kind: "voice_rule",
  revision: "r4",
  pattern: { list: "forbidden", regex: "\\bplease\\b", description: "Leave out please" },
} as unknown as ContextCard;

const inbox = (project: string, waiting: number): ContextInboxEntry =>
  ({
    workspace: "acme",
    workspace_name: "Acme",
    project,
    project_name: project,
    waiting,
    by_kind: {},
  }) as unknown as ContextInboxEntry;
const language = (locale: string) => ({
  workspace: "acme",
  workspace_name: "Acme",
  project: "compass",
  project_name: "compass",
  stream: "main",
  locale,
  waiting: 3,
  fast: 3,
  closer: 0,
  desk: 0,
  unclassified: 0,
});
const deckOf = (cards: ContextCard[]) => ({
  mode: "pending",
  bound: true,
  counts: { total: cards.length },
  cards,
});
/** The words of each search, with the texts that have them. */
const uses: Record<string, { doc: string; block: string }[]> = {
  "quay place": [
    { doc: "guide.md", block: "g1" },
    { doc: "guide.md", block: "g2" },
    { doc: "app.json", block: "a1" },
  ],
  alert: [{ doc: "alerts.md", block: "x1" }],
};

const page = (name: string) => () => <Text>{`the ${name} page`}</Text>;
const tab = () => <Stack />;
const routes = {
  _layout: () => <Stack screenOptions={{ headerShown: false }} />,
  "(tabs)/_layout": TabsLayout,
  "(tabs)/(home)/_layout": tab,
  "(tabs)/(home)/workspaces": page("home"),
  "(tabs)/review/_layout": reviewLayout,
  "(tabs)/review/index": Review,
  "(tabs)/review/[ws]/[project]/[locale]": LanguagePage,
  "(tabs)/content/_layout": tab,
  "(tabs)/content/index": page("content"),
  "(tabs)/(context)/_layout": tab,
  "(tabs)/(context)/context": page("context"),
  "(tabs)/settings/_layout": tab,
  "(tabs)/settings/index": page("settings"),
  "[ws]/[project]/context": page("session"),
  "[ws]/[project]/[locale]": page("deck"),
};
const start = (initialUrl: string) =>
  renderRouter(routes, {
    initialUrl,
    wrapper: ({ children }: { children: ReactNode }) => withTestProviders(children),
  });
const go = (move: () => void) => act(async () => move());
const path = () => (rendered as unknown as { getPathname: () => string }).getPathname();
/** The list of the tab that is on view: a link can open the tabs a second time. */
const list = () => within(rendered.getAllByTestId("list-review").at(-1)!);
const texts = () => within(rendered.getByTestId("card-texts"));
const selected = (testID: string) =>
  list().getByTestId(testID).props.accessibilityState?.selected === true;
/** The first card of a project. */
const card = async (project: string) => {
  const cards = await list().findByTestId(`changes-pager-${project}`);
  return within(cards).getAllByTestId("change-open")[0];
};
const marked = async (project: string) => (await card(project)).props.accessibilityState?.selected;

beforeEach(async () => {
  for (const method of Object.keys(mockAnswers)) delete mockAnswers[method];
  mockAnswers.reviewHome = jest.fn(async () => ({
    context: [inbox("compass", 2), inbox("harbour", 1)],
    languages: [language("fr"), language("nb")],
    sources: [],
    projects: [],
  }));
  mockAnswers.contextDeck = jest.fn(async (_ws: string, project: string) =>
    deckOf(project === "compass" ? [berth, note] : [alert]),
  );
  mockAnswers.contextUses = jest.fn(async (_ws: string, _p: string, words: string[]) => {
    const places = uses[words[0]] ?? [];
    return { blocks: places.length, places, complete: true };
  });
  mockAnswers.readPassage = jest.fn(
    async (_scope: unknown, { ref }: { ref: { doc: string; block?: string } }) =>
      passageOf(
        [unitOf("g1", "First text."), unitOf("g2", "Second text."), unitOf("a1", "Third text.")],
        { ref },
      ),
  );
  mockAnswers.deckCollections = jest.fn(async (_scope: unknown, locale: string) => ({
    locale,
    all: { waiting: 3, fast: 3, desk: 0, decided: 1, translations: 4 },
    collections: [],
  }));
  await resizeTo(IPAD);
});
afterEach(() => resizeTo(PHONE));

/** The places the documents were opened at, in order. A document reads its marks after its text. */
const opened = () => [
  ...new Set(mockAnswers.readPassage.mock.calls.map(([, { ref }]) => `${ref.doc}#${ref.block}`)),
];

describe("the suggestions in a wide window", () => {
  it("have the texts of the first card beside them, one place after the other", async () => {
    await start("/review");
    expect(await rendered.findByTestId("card-texts-at")).toHaveTextContent("1 of 3");
    expect(texts().getByText("Used in 3 texts")).toBeTruthy();
    expect(await marked("compass")).toBe(true);
    expect(await marked("harbour")).toBe(false);
    expect(rendered.getByTestId("card-texts-before")).toBeDisabled();
    await fireEvent.press(rendered.getByTestId("card-texts-next"));
    await fireEvent.press(rendered.getByTestId("card-texts-next"));
    expect(rendered.getByTestId("card-texts-at")).toHaveTextContent("3 of 3");
    expect(rendered.getByTestId("card-texts-next")).toBeDisabled();
    await waitFor(() => expect(opened()).toEqual(["guide.md#g1", "guide.md#g2", "app.json#a1"]));
  });

  it("show those of a card that is pressed, and open it when it is pressed again", async () => {
    await start("/review");
    await rendered.findByTestId("card-texts");
    await fireEvent.press(await card("harbour"));
    expect(path()).toBe("/review");
    expect(await marked("harbour")).toBe(true);
    expect(await marked("compass")).toBe(false);
    expect(await texts().findByText("Used in 1 text")).toBeTruthy();
    // One place has nothing to step to.
    expect(rendered.queryByTestId("card-texts-next")).toBeNull();
    await fireEvent.press(await card("harbour"));
    expect(path()).toBe("/acme/harbour/context");
  });

  it("are cards that open at once in a narrow window", async () => {
    await resizeTo(IPAD_HALF);
    await start("/review");
    const [open] = await rendered.findAllByTestId("change-open");
    expect(open.props.accessibilityState?.selected).toBeUndefined();
    expect(rendered.queryByTestId("card-texts")).toBeNull();
    await fireEvent.press(open);
    expect(path()).toBe("/acme/compass/context");
  });
});

describe("the translations in a wide window", () => {
  const openPart = async (part: string) =>
    fireEvent.press(await list().findByTestId(`review-part-${part}`));
  const at = (locale: string) => `inbox-compass-${locale}`;

  it("have the collections of the first language, then of the one that is opened", async () => {
    await start("/review");
    await openPart("translations");
    await waitFor(() => expect(mockAnswers.deckCollections).toHaveBeenCalledTimes(1));
    expect(mockAnswers.deckCollections.mock.calls[0][1]).toBe("fr");
    expect(selected(at("fr"))).toBe(true);
    // The one beside the list already changes nothing.
    await fireEvent.press(list().getByTestId(at("fr")));
    expect(path()).toBe("/review");

    await fireEvent.press(list().getByTestId(at("nb")));
    expect(path()).toBe("/review/acme/compass/nb");
    expect([selected(at("fr")), selected(at("nb"))]).toEqual([false, true]);
    // The other part closes the page of the language.
    await openPart("suggestions");
    expect(path()).toBe("/review");
    expect(await rendered.findByTestId("card-texts")).toBeTruthy();
  });

  it("stay on view when a language opens and the tabs are over another page", async () => {
    // A link followed from the session opens the tabs a second time.
    await start("/acme/compass/context");
    await go(() => router.push("/review?part=translations"));
    await fireEvent.press(await list().findByTestId(at("nb")));
    expect(path()).toBe("/review/acme/compass/nb");
    expect(selected(at("nb"))).toBe(true);
    await go(() => router.back());
    expect(path()).toBe("/review");
    expect(selected(at("fr"))).toBe(true);
  });

  it("offer the cards of a language when the server does not list its collections", async () => {
    mockAnswers.deckCollections = jest.fn(async () => null);
    await start("/review?part=translations");
    await fireEvent.press(await rendered.findByTestId("collections-deck"));
    expect(path()).toBe("/acme/compass/fr");
  });
});

describe("the texts of a card", () => {
  const scope = { workspace: "acme", project: "compass" };
  const show = (card: ContextCard) =>
    renderRouter(
      { index: () => <CardTexts scope={scope} card={card} /> },
      { wrapper: ({ children }: { children: ReactNode }) => withTestProviders(children) },
    );

  it("are the excerpts of a voice rule", async () => {
    mockAnswers.contextRuleExamples = jest.fn(async () => ({
      examples: [{ before: "Now ", match: "please", after: " wait.", item: "guide.md" }],
      complete: true,
      scanned: 10,
    }));
    await show(voice);
    expect(await rendered.findByTestId("rule-example")).toHaveTextContent(/please wait\./);
    expect(mockAnswers.contextUses).not.toHaveBeenCalled();
  });

  it("are none for a note, and for words no text has", async () => {
    await show(note);
    expect(rendered.getByTestId("card-texts-none")).toHaveTextContent(/No words to look up/);
    expect(mockAnswers.contextUses).not.toHaveBeenCalled();
    await rendered.unmount();

    await show({ ...berth, term: { term: "Anlegeplatz", replacement: "Liegeplatz" } });
    const none = await rendered.findByTestId("card-texts-none");
    expect(none).toHaveTextContent(/Nothing in the source texts matches/);
    expect(none).toHaveTextContent(/Translations are not searched\./);
  });

  it("are the first of many", async () => {
    const places = uses["quay place"];
    mockAnswers.contextUses = jest.fn(async () => ({ blocks: 19, places, complete: true }));
    await show(berth);
    expect(await rendered.findByTestId("card-texts-at")).toHaveTextContent("1 of 3");
    expect(rendered.getByTestId("card-texts")).toHaveTextContent(/The first 3 open here\./);
  });
});
