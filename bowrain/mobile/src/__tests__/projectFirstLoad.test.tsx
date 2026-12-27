// A project's screen fills each section in place as its request answers. The
// header, the plan card and the lines for suggestions and languages hold their
// place while they load; the activity strip, which shows only when there is
// activity, comes last, once the sections above it have answered. The list of
// languages, in the Content tab, waits for the permissions that narrow it.
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { router } from "expo-router";

import { startAt } from "./routerMock";
import { withTestProviders } from "./testProviders";
import ProjectHome from "../app/(tabs)/(home)/[ws]/[project]/index";
import { LanguageList } from "../components/content/LanguageList";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

/** One pending answer per client method, settled by the test. */
const mockPending = new Map<
  string,
  { resolve: (v: unknown) => void; reject: (e: unknown) => void }
>();
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) =>
        method === "with"
          ? () => receiver
          : () =>
              new Promise((resolve, reject) => {
                mockPending.set(method, { resolve, reject });
              }),
    },
  );
  return { useAuth: () => ({ client }) };
});

/** What a screen reader reads for a card that is loading, which is busy. */
function loadingLabel(testID: string): string | undefined {
  const { accessibilityLabel, accessibilityState } = screen.getByTestId(testID).props;
  return accessibilityState?.busy ? accessibilityLabel : undefined;
}

async function answer(method: string, value: unknown) {
  await waitFor(() => expect(mockPending.has(method)).toBe(true));
  await act(async () => mockPending.get(method)!.resolve(value));
}

async function fail(method: string) {
  await waitFor(() => expect(mockPending.has(method)).toBe(true));
  await act(async () => mockPending.get(method)!.reject(new Error("forbidden")));
}

const project = {
  id: "p1",
  name: "Website",
  target_languages: ["nb", "de"],
  default_source_language: "en",
  block_count: 12,
};
const inbox = {
  projects: [],
  languages: [
    {
      workspace: "acme",
      workspace_name: "ACME",
      project: "p1",
      project_name: "Website",
      stream: "main",
      locale: "nb",
      waiting: 12,
      fast: 12,
      closer: 0,
      desk: 0,
      unclassified: 0,
    },
  ],
  context: [
    {
      workspace: "acme",
      workspace_name: "ACME",
      project: "p1",
      project_name: "Website",
      waiting: 3,
      by_kind: { note: 3 },
    },
  ],
};
const feedEntry = {
  id: "e1",
  kind: "push",
  actor: "u1",
  actor_name: "Kari",
  occurred_at: new Date().toISOString(),
  summary: "pushed 3 files",
};

beforeEach(() => {
  mockPending.clear();
  jest.clearAllMocks();
  startAt({ ws: "acme", project: "p1" });
});

describe("a project's first load", () => {
  it("holds the header, the plan card and its two lines while they load", async () => {
    await render(withTestProviders(<ProjectHome />));
    expect(
      screen.getByTestId("project-header-loading", { includeHiddenElements: true }),
    ).toBeTruthy();
    expect(loadingLabel("project-plan")).toBe("Review plan, Loading");

    await answer("projects", [project]);
    expect(await screen.findByTestId("project-header")).toBeTruthy();
    // The two lines are there from the start, each loading in one line.
    expect(loadingLabel("project-context")).toBe("Suggestions, Loading");
    expect(loadingLabel("project-languages")).toBe("Languages, Loading");

    await answer("reviewPlan", { next: null });
    await waitFor(() =>
      expect(screen.getByTestId("project-plan")).toHaveTextContent(/Nothing waits for you/),
    );
  });

  it("says in the plan card when the plan failed to load", async () => {
    await render(withTestProviders(<ProjectHome />));
    await fail("reviewPlan");
    await waitFor(() =>
      expect(screen.getByTestId("project-plan")).toHaveTextContent(/Could not load this/),
    );
  });

  it("reserves the header facts' lines at a large text size before the project loads", async () => {
    // The test renderer's text scale is 2, a large size: the facts go under the
    // mark in a fixed number of lines that the placeholder holds too.
    await render(withTestProviders(<ProjectHome />));
    const before = screen.getByTestId("project-header-facts", {
      includeHiddenElements: true,
    }).props;
    await answer("projects", [project]);
    await screen.findByTestId("project-header");
    const after = screen.getByTestId("project-header-facts").props;
    expect(after.numberOfLines).toBe(before.numberOfLines);
    expect(after.style).toEqual(before.style);
    expect(after.style).toMatchObject({ minHeight: 3 * 20 * 2 });
  });

  it("retries a failed plan from the plan card", async () => {
    await render(withTestProviders(<ProjectHome />));
    await fail("reviewPlan");
    mockPending.delete("reviewPlan");
    await fireEvent.press(await screen.findByTestId("plan-retry"));
    // The retry asks again, and the card is loading until it answers. The
    // query client renders the fetching state in a later tick than the call,
    // so the card is awaited; the request stays unanswered meanwhile.
    await waitFor(() => expect(mockPending.has("reviewPlan")).toBe(true));
    await waitFor(() => expect(loadingLabel("project-plan")).toBe("Review plan, Loading"));
    expect(screen.queryByTestId("plan-retry")).toBeNull();
    await answer("reviewPlan", { next: null });
    await waitFor(() =>
      expect(screen.getByTestId("project-plan")).toHaveTextContent(/Nothing waits for you/),
    );
    expect(screen.queryByTestId("plan-retry")).toBeNull();
  });

  it("fills its lines in place with what waits, and leads to the languages", async () => {
    await render(withTestProviders(<ProjectHome />));
    await answer("projects", [project]);
    await answer("reviewHome", inbox);
    // The title stays "Suggestions"; the count is the pill's, the kinds the detail's.
    await waitFor(() => expect(screen.getByTestId("project-context")).toHaveTextContent(/3 notes/));
    expect(screen.getByTestId("project-context")).toHaveTextContent(/Suggestions0 voice/);
    expect(screen.getByTestId("project-languages")).toHaveTextContent(
      /Languages12 translations in 1 language/,
    );
    await fireEvent.press(screen.getByTestId("project-languages"));
    expect(router.dismissTo).toHaveBeenCalledWith({
      pathname: "/content",
      params: { part: "languages" },
    });
    expect(screen.queryByTestId("project-activity")).toBeNull();
    await answer("feed", { entries: [feedEntry] });
    await fireEvent.press(await screen.findByTestId("project-activity"));
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/activity",
      params: { ws: "acme", project: "p1" },
    });
  });

  it("says when nothing waits, for suggestions and for languages", async () => {
    await render(withTestProviders(<ProjectHome />));
    await answer("reviewHome", { projects: [], languages: [], context: [] });
    await waitFor(() =>
      expect(screen.getByTestId("project-context")).toHaveTextContent(/Nothing waiting for you/),
    );
    expect(screen.getByTestId("project-languages")).toHaveTextContent(/Nothing waiting for you/);
  });
});

describe("the languages of a project", () => {
  const recent = { ws: "acme", project: "p1", name: "Website" };

  it("wait for the permissions, so none vanishes when they narrow the list", async () => {
    await render(withTestProviders(<LanguageList recent={recent} />));
    await answer("projects", [project]);
    await answer("reviewHome", inbox);
    expect(screen.queryByTestId("language-nb")).toBeNull();
    expect(screen.getByTestId("loading-cards")).toBeTruthy();
    await answer("permissions", { permissions: ["review"], languages: ["nb"] });
    await fireEvent.press(await screen.findByTestId("language-nb"));
    expect(screen.queryByTestId("language-de")).toBeNull();
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/[locale]",
      params: { ws: "acme", project: "p1", locale: "nb" },
    });
  });

  it("say when the person may not review", async () => {
    await render(withTestProviders(<LanguageList recent={recent} />));
    await answer("projects", [project]);
    await answer("permissions", { permissions: ["view"], languages: [] });
    expect(
      await screen.findByText("You do not have review permission in this project."),
    ).toBeTruthy();
  });
});
