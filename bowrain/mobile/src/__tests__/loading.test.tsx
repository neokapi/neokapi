// The rule for what a screen shows while it loads. A first load shows a
// skeleton in the shape of the content until the content is there. A refresh in
// the background shows nothing. A spinner is in a button somebody pressed or at
// the end of a list, and nowhere else.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

import type { ContextCard, DeckCard, FixCandidates } from "@neokapi/bowrain-client";
import { onlineManager, useQuery, type QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import type { ReactElement } from "react";
import { AccessibilityInfo, Animated, Text } from "react-native";

import Deck from "../app/[ws]/[project]/[locale]";
import Suggestions from "../app/[ws]/[project]/context";
import Coordinates from "../app/[ws]/[project]/coordinates";
import ReviewLanguagesScreen from "../app/[ws]/[project]/languages";
import PinSheet from "../app/[ws]/[project]/pin";
import ReviewPlanScreen from "../app/[ws]/[project]/plan";
import WhySheet from "../app/[ws]/[project]/why";
import ReviewLanguagesPicker from "../app/review-languages";
import Touched from "../app/(tabs)/(home)/activity/[ws]/[project]/touched";
import Projects from "../app/(tabs)/(home)/[ws]/index";
import Workspaces from "../app/(tabs)/(home)/workspaces";
import Node from "../app/(tabs)/(context)/explore/[ws]/[project]/node";
import PinnedCollection from "../app/(tabs)/(context)/pinned/[ws]/[project]/[cid]";
import LanguageCollections from "../app/(tabs)/review/[ws]/[project]/[locale]";
import ReviewInbox from "../app/(tabs)/review/index";
import { DocumentList } from "../components/content/DocumentList";
import { LanguageList } from "../components/content/LanguageList";
import { PinnedCollections } from "../components/explore/PinnedCollections";
import { ProjectMap } from "../components/explore/ProjectMap";
import { FeedList } from "../components/feed/FeedList";
import { ReviewDecisions } from "../components/feed/ReviewDecisions";
import { FixSheet } from "../components/FixSheet";
import { InContextView } from "../components/InContextView";
import { KeptCorrection } from "../components/KeptCorrection";
import { QueryState, ReadNotice } from "../components/List";
import { ProjectPicker } from "../components/ProjectPicker";
import { ContextChangeCard } from "../components/review/ContextChangeCard";
import { Skeleton, SKELETON_SHAPES, type SkeletonShape } from "../components/Skeleton";
import { ButtonSpinner, MoreSpinner } from "../components/Spinner";
import type { Standing } from "../lib/decisions";
import { useFeed } from "../lib/feed";
import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);
jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

// The swipe runs on the native side.
jest.mock("../components/SwipeCard", () => {
  const React = require("react");
  const { View } = require("react-native");
  const SwipeCard = (p: { children: unknown }) => React.createElement(View, null, p.children);
  return { SwipeCard, StackedCard: () => null };
});

/** The answer of each client method; a method without one never answers. */
const mockAnswers = new Map<string, () => Promise<unknown>>();
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) =>
        method === "with"
          ? () => receiver
          : () => mockAnswers.get(method)?.() ?? new Promise(() => undefined),
    },
  );
  const auth = { client, session: { serverUrl: "https://server", name: "Ola", email: "o@e.com" } };
  return { useAuth: () => auth, useSignedInUserId: () => "u1" };
});

/** What a screen reader reads as loading. */
const labelled = () => screen.queryAllByLabelText("Loading");
/** Every spinner drawn, with or without a label. */
const spinners = () => screen.container.queryAll((node) => node.type === "ActivityIndicator");

beforeEach(() => {
  onlineManager.setOnline(true);
  startAt({ ws: "acme", project: "p1", locale: "nb" });
  mockAnswers.clear();
});
afterEach(() => jest.restoreAllMocks());

const recent = { ws: "acme", project: "p1", name: "Website" };
const scope = { workspace: "acme", project: "p1" };

const deckCard: DeckCard = {
  key: "b1:nb",
  blockId: "b1",
  item: "docs/start.md",
  locale: "nb",
  collectionId: "",
  source: [{ text: "Save" }],
  target: [{ text: "Lagre" }],
  targetRevision: "r:0000000000000001",
  sourceRevision: "r:aaaaaaaaaaaaaaaa",
  group: "fast",
  notes: [],
  findingsCount: 0,
  failingFindingsCount: 0,
  ownWork: false,
};

const suggestion: ContextCard = {
  item: { kind: "op", id: "0a1" },
  kind: "term_rule",
  revision: "0a1",
  status: "suggested",
  term: { term: "work space", replacement: "workspace" },
  language: "en",
  where: { level: "project" },
  author: { kind: "person", name: "Kari", agent_authored: false },
  own_work: false,
  actions: ["keep", "edit", "reject", "later"],
};

const never = () => new Promise<never>(() => undefined);

describe("the first load of a screen", () => {
  const screens: [string, SkeletonShape, () => ReactElement, Record<string, string>?][] = [
    ["the workspaces", "home", () => <Workspaces />],
    ["the projects of a workspace", "cards", () => <Projects />],
    ["the languages of a project", "cards", () => <LanguageList recent={recent} />],
    ["the review plan", "cards", () => <ReviewPlanScreen />],
    ["the translations waiting", "cards", () => <ReviewInbox />, { part: "translations" }],
    ["the suggestions waiting", "review-card", () => <ReviewInbox />, { part: "suggestions" }],
    ["the collections of a language", "progress-rows", () => <LanguageCollections />],
    ["the review deck", "review-card", () => <Deck />],
    ["a session of suggestions", "review-card", () => <Suggestions />],
    ["the documents", "rows", () => <DocumentList recent={recent} />],
    ["a text in its document", "document", () => <InContext />],
    ["the activity", "feed", () => <Activity />],
    ["what an entry touched", "text-cards", () => <Touched />, { entry: "e1" }],
    [
      "the decisions of an entry",
      "text-cards",
      () => <ReviewDecisions ws="acme" project="p1" entry="e1" />,
    ],
    ["the project map", "grouped-map", () => <ProjectMap recent={recent} />],
    ["the coordinates", "map", () => <Coordinates />],
    ["a page of the context", "detail", () => <Node />, { ref: "voice:v1" }],
    ["the pinned collections", "text-cards", () => <PinnedCollections recent={recent} />],
    ["one pinned collection", "detail", () => <PinnedCollection />, { cid: "c1" }],
    ["the pin sheet", "grouped-rows", () => <PinSheet />, { ref: "block:b1" }],
    ["the reasons of a text", "grouped-rows", () => <WhySheet />, { block: "b1" }],
    ["the languages you review", "sections", () => <ReviewLanguagesScreen />],
    ["the projects to review", "sections", () => <ReviewLanguagesPicker />],
    ["the project picker", "sections", () => <ProjectPicker />],
  ];

  it.each(screens)("shows %s as %s", async (...[, shape, draw, params]) => {
    startAt({ ws: "acme", project: "p1", locale: "nb", ...params });
    await render(withTestProviders(draw()));
    expect(screen.getByTestId(`loading-${shape}`)).toBeTruthy();
    expect(labelled()).toHaveLength(1);
    expect(spinners()).toHaveLength(0);
  });

  it.each([
    ["the review deck", () => <Deck />],
    ["a session of suggestions", () => <Suggestions />],
  ] as [string, () => ReactElement][])(
    "keeps the place of the buttons under the first card of %s",
    async (_, draw) => {
      startAt({ ws: "acme", project: "p1", locale: "nb" });
      await render(withTestProviders(draw()));
      expect(screen.getByTestId("action-bar-space")).toBeTruthy();
      expect(screen.queryByTestId("action-approve")).toBeNull();
      expect(screen.queryByLabelText("0 cards")).toBeNull();
    },
  );

  function Activity() {
    const feed = useFeed("acme", "p1");
    return <FeedList ws="acme" project="p1" feed={feed} reload={feed.refetch} />;
  }
  function InContext() {
    return (
      <InContextView
        card={deckCard}
        scope={scope}
        load={never}
        onApprove={() => undefined}
        onFix={() => undefined}
      />
    );
  }
});

let qc: QueryClient;

/** A screen that reads one thing, the way every screen does. */
function Guide({ load }: { load: () => Promise<string> }) {
  const query = useQuery({ queryKey: ["guide"], queryFn: load, retry: false });
  return query.data ? <Text>{query.data}</Text> : <QueryState query={query} shape="document" />;
}

describe("a refresh in the background", () => {
  beforeEach(() => {
    qc = createTestQueryClient();
  });

  it("leaves the content in place and shows nothing", async () => {
    let settle: (v: string) => void = () => undefined;
    const load = jest
      .fn<Promise<string>, []>()
      .mockResolvedValueOnce("The guide")
      .mockImplementationOnce(() => new Promise((r) => (settle = r)));
    await render(withTestProviders(<Guide load={load} />, qc));
    expect(await screen.findByText("The guide")).toBeTruthy();
    expect(labelled()).toHaveLength(0);

    await act(async () => void qc.refetchQueries({ queryKey: ["guide"] }));
    await waitFor(() => expect(qc.isFetching()).toBe(1));
    expect(screen.getByText("The guide")).toBeTruthy();
    expect(labelled()).toHaveLength(0);
    expect(spinners()).toHaveLength(0);

    await act(async () => settle("The new guide"));
    expect(await screen.findByText("The new guide")).toBeTruthy();
  });

  it("leaves the workspaces in place", async () => {
    mockAnswers.set("workspaces", async () => [{ id: "w1", slug: "acme", name: "Acme" }]);
    mockAnswers.set("reviewHome", async () => ({ projects: [], languages: [], context: [] }));
    await render(withTestProviders(<Workspaces />, qc));
    expect(await screen.findByTestId("workspace-acme")).toBeTruthy();

    mockAnswers.set("workspaces", never);
    await act(async () => void qc.refetchQueries({ queryKey: ["workspaces"] }));
    await waitFor(() => expect(qc.isFetching({ queryKey: ["workspaces"] })).toBe(1));
    expect(screen.getByTestId("workspace-acme")).toBeTruthy();
    expect(labelled()).toHaveLength(0);
    expect(spinners()).toHaveLength(0);
  });

  it("shows the skeleton again for a retry when nothing was loaded", async () => {
    const load = jest
      .fn<Promise<string>, []>()
      .mockRejectedValueOnce(new TypeError("Network request failed"))
      .mockImplementationOnce(never);
    await render(withTestProviders(<Guide load={load} />, qc));
    await fireEvent.press(await screen.findByText("Try again"));
    expect(await screen.findByTestId("loading-document")).toBeTruthy();
    expect(spinners()).toHaveLength(0);
  });
});

describe("the fix sheet", () => {
  const fixes: FixCandidates = {
    candidates: [
      { id: "term-0", kind: "term", label: "Use it", runs: [{ text: "Lagre nå" }], reasons: [] },
    ],
    dropped: [],
    notes: [],
  };
  const sheet = (loadFixes: () => Promise<FixCandidates>) =>
    withTestProviders(
      <FixSheet
        card={deckCard}
        loadFixes={loadFixes}
        onFix={() => undefined}
        onReject={() => undefined}
        onClose={() => undefined}
      />,
    );

  it("shows the ready-made fixes as a skeleton at first", async () => {
    await render(sheet(never));
    expect(screen.getByTestId("loading-text-cards")).toBeTruthy();
    expect(labelled()).toHaveLength(1);
    expect(spinners()).toHaveLength(0);
  });

  it("leaves the fixes in place while a rewrite is written, with a spinner in the button", async () => {
    const load = jest.fn<Promise<FixCandidates>, []>().mockResolvedValueOnce(fixes);
    load.mockImplementation(never);
    await render(sheet(load));
    await fireEvent.press(await screen.findByTestId("fix-ask-ai"));
    await waitFor(() => expect(spinners()).toHaveLength(1));
    expect(screen.getByTestId("fix-ask-ai").props.accessibilityState).toMatchObject({ busy: true });
    expect(screen.getByTestId("use-term-0")).toBeTruthy();
    expect(screen.queryByTestId("loading-text-cards")).toBeNull();
  });

  it("shows a skeleton for the fixes of another reason", async () => {
    const load = jest.fn<Promise<FixCandidates>, []>().mockResolvedValueOnce(fixes);
    load.mockImplementation(never);
    await render(sheet(load));
    await screen.findByTestId("use-term-0");
    await fireEvent.press(screen.getByTestId("reason-wrong_term"));
    expect(await screen.findByTestId("loading-text-cards")).toBeTruthy();
    expect(screen.queryByTestId("use-term-0")).toBeNull();
    expect(spinners()).toHaveLength(0);
  });
});

describe("a kept correction", () => {
  const vars = {
    id: "d1",
    scope,
    card: deckCard,
    kind: "fix" as const,
    runs: [{ text: "Lagre nå" }],
    madeAt: 0,
  };
  const now: Standing = {
    card: deckCard,
    texts: [{ blockId: "b1", item: "docs/start.md", target: deckCard.target, reviewed: false }],
    changed: true,
    originalChanged: false,
  };

  it("shows a skeleton for the current text, and nothing while it is read again", async () => {
    const client = createTestQueryClient();
    let settle: (v: Standing) => void = () => undefined;
    const load = jest
      .fn<Promise<Standing>, []>()
      .mockImplementationOnce(() => new Promise((r) => (settle = r)))
      .mockImplementationOnce(never);
    const nothing = () => undefined;
    await render(
      withTestProviders(
        <KeptCorrection
          notice={{ id: "d1", kind: "refused", card: deckCard, vars }}
          loadStanding={load}
          onEdit={nothing}
          onSave={nothing}
          onDiscard={nothing}
          onOpen={nothing}
          onClose={nothing}
        />,
        client,
      ),
    );
    expect(screen.getByTestId("loading-text-cards")).toBeTruthy();
    expect(labelled()).toHaveLength(1);
    expect(spinners()).toHaveLength(0);

    await act(async () => settle(now));
    expect(await screen.findByTestId("kept-current")).toBeTruthy();
    await act(async () => void client.refetchQueries({ queryKey: ["standing", "d1"] }));
    await waitFor(() => expect(client.isFetching()).toBe(1));
    expect(screen.getByTestId("kept-current")).toBeTruthy();
    expect(labelled()).toHaveLength(0);
    expect(spinners()).toHaveLength(0);
  });
});

describe("a suggestion", () => {
  it("shows its number of texts as a line that loads", async () => {
    await render(
      withTestProviders(
        <ContextChangeCard
          card={suggestion}
          scope={scope}
          width={320}
          onKeep={() => undefined}
          onDrop={() => undefined}
          onOpen={() => undefined}
        />,
      ),
    );
    expect(screen.getByTestId("loading-line")).toBeTruthy();
    expect(labelled()).toHaveLength(1);
    expect(spinners()).toHaveLength(0);
  });
});

describe("a skeleton", () => {
  it("starts below a transparent header when it is alone on a screen", async () => {
    await render(<ReadNotice state="loading" shape="cards" size="screen" />);
    const [scroll] = screen.container.queryAll(
      (node) => node.props.contentInsetAdjustmentBehavior === "automatic",
    );
    // iOS gives a scroll view that cannot scroll no space for the header.
    expect(scroll.props.scrollEnabled).not.toBe(false);
  });

  it.each(SKELETON_SHAPES)("is read as one thing, for %s", async (shape) => {
    await render(<Skeleton shape={shape} />);
    const frame = screen.getByLabelText("Loading");
    expect(screen.getAllByRole("progressbar")).toEqual([frame]);
    expect(frame.props.accessible).toBe(true);
    // Nothing inside the frame is an element of its own for a screen reader.
    const own = frame.queryAll(
      (node) => node.props.accessible === true || node.props.accessibilityLabel !== undefined,
    );
    expect(own).toHaveLength(0);
  });

  /** A stand-in for the loop, so a test can read whether it runs. */
  function loops() {
    const loop = { start: jest.fn(), stop: jest.fn(), reset: jest.fn() };
    jest
      .spyOn(Animated, "loop")
      .mockReturnValue(loop as unknown as ReturnType<typeof Animated.loop>);
    return loop;
  }
  const motion = (reduced: boolean) =>
    jest.spyOn(AccessibilityInfo, "isReduceMotionEnabled").mockResolvedValue(reduced);
  const opacity = () => {
    const style = screen.getByLabelText("Loading").props.style;
    return Object.assign({}, ...[style].flat(3)).opacity;
  };

  it("pulses, with one pulse for all of them", async () => {
    const loop = loops();
    motion(false);
    const view = await render(
      <>
        <Skeleton shape="rows" />
        <Skeleton shape="cards" />
      </>,
    );
    await waitFor(() => expect(loop.start).toHaveBeenCalledTimes(1));
    await view.unmount();
    expect(loop.stop).toHaveBeenCalled();
  });

  it("does not move with reduced motion", async () => {
    const loop = loops();
    const asked = motion(true);
    await render(<Skeleton shape="rows" />);
    await waitFor(() => expect(asked).toHaveBeenCalled());
    await act(async () => undefined);
    expect(loop.start).not.toHaveBeenCalled();
    expect(opacity()).toBe(1);
  });

  it("stops when reduced motion is turned on while it shows", async () => {
    const loop = loops();
    motion(false);
    let change: (reduced: boolean) => void = () => undefined;
    jest.spyOn(AccessibilityInfo, "addEventListener").mockImplementation(((
      _event: string,
      on: (reduced: boolean) => void,
    ) => {
      change = on;
      return { remove: () => undefined };
    }) as unknown as typeof AccessibilityInfo.addEventListener);
    await render(<Skeleton shape="rows" />);
    await waitFor(() => expect(loop.start).toHaveBeenCalledTimes(1));
    await act(async () => change(true));
    expect(loop.stop).toHaveBeenCalled();
    expect(loop.start).toHaveBeenCalledTimes(1);
    expect(opacity()).toBe(1);
  });
});

describe("a spinner", () => {
  it("is read as loading at the end of a list, and not in a button, which reads as busy", async () => {
    await render(
      <>
        <MoreSpinner />
        <ButtonSpinner />
      </>,
    );
    expect(labelled()).toHaveLength(1);
    expect(spinners()).toHaveLength(2);
  });

  // ButtonSpinner and MoreSpinner are the two places the rule allows. A screen
  // that draws a spinner of its own skips the rule.
  it("comes from Spinner.tsx on every screen", () => {
    const src = join(__dirname, "..");
    const files = (dir: string): string[] =>
      readdirSync(dir).flatMap((name) => {
        const path = join(dir, name);
        if (statSync(path).isDirectory()) return name === "__tests__" ? [] : files(path);
        return path.endsWith(".tsx") ? [path] : [];
      });
    const drawn = files(src)
      .filter((path) => /\bActivityIndicator\b/.test(readFileSync(path, "utf8")))
      .map((path) => relative(src, path));
    expect(drawn).toEqual([join("components", "Spinner.tsx")]);
  });
});
