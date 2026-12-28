// A count the app could not load is shown as not loaded, with a retry, and
// never as zero: a failed inbox must not tell a person that nothing waits.
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react-native";

import { startAt } from "./routerMock";
import { createTestQueryClient, withTestProviders } from "./testProviders";
import { LanguageList } from "../components/content/LanguageList";
import { inboxKey } from "../lib/home";
import Workspaces from "../app/(tabs)/(home)/workspaces";
import Projects from "../app/(tabs)/(home)/[ws]/index";
import ProjectHome from "../app/(tabs)/(home)/[ws]/[project]/index";
import ReviewInbox from "../app/(tabs)/review/index";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

/** Every call to a client method, and the answer the test gives each method. */
const mockCalls: string[] = [];
const mockAnswers = new Map<string, () => Promise<unknown>>();
jest.mock("../lib/auth", () => {
  const client = new Proxy(
    {},
    {
      get: (_target, method: string, receiver: unknown) =>
        method === "with"
          ? () => receiver
          : () => {
              mockCalls.push(method);
              const answer = mockAnswers.get(method);
              return answer ? answer() : new Promise(() => undefined);
            },
    },
  );
  return { useAuth: () => ({ client }) };
});

const fail = () => Promise.reject(new TypeError("Network request failed"));
const project = {
  id: "p1",
  name: "Website",
  target_languages: ["nb"],
  default_source_language: "en",
};

beforeEach(() => {
  startAt();
  mockCalls.length = 0;
  mockAnswers.clear();
});

describe("a failed inbox", () => {
  it("leaves the workspace cards unloaded, with a retry", async () => {
    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Workspaces />));
    expect(await screen.findByText("Not loaded")).toBeTruthy();
    expect(screen.queryByText("Nothing waiting for you")).toBeNull();
    expect(screen.getByTestId("counts-failed")).toBeTruthy();

    mockAnswers.set("reviewHome", async () => ({ context: [], languages: [], projects: [] }));
    await act(async () => fireEvent.press(screen.getByTestId("counts-retry")));
    await waitFor(() => expect(screen.getByText("Nothing waiting for you")).toBeTruthy());
    expect(screen.queryByTestId("counts-failed")).toBeNull();
    expect(mockCalls.filter((m) => m === "reviewHome").length).toBeGreaterThanOrEqual(2);
  });

  it("leaves the project cards unloaded, with a retry", async () => {
    startAt({ ws: "acme" });
    mockAnswers.set("projects", async () => [project]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Projects />));
    expect(await screen.findByText("Not loaded")).toBeTruthy();
    expect(screen.queryByText("Nothing waiting for you")).toBeNull();
    expect(screen.getByTestId("counts-failed")).toBeTruthy();
  });

  it("leaves a project's lines unloaded, with a retry", async () => {
    startAt({ ws: "acme", project: "p1" });
    mockAnswers.set("projects", async () => [project]);
    mockAnswers.set("reviewPlan", async () => ({ next: null }));
    mockAnswers.set("feed", async () => ({ entries: [] }));
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<ProjectHome />));
    // The suggestions and the languages both say so.
    expect(await screen.findAllByText("Not loaded")).toHaveLength(2);
    expect(screen.queryByText("Nothing waiting for you")).toBeNull();
    expect(await screen.findByTestId("counts-failed")).toBeTruthy();
  });

  it("leaves the languages of a project unloaded, with a retry", async () => {
    mockAnswers.set("projects", async () => [project]);
    mockAnswers.set("permissions", async () => ({ permissions: ["review"], languages: [] }));
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<LanguageList recent={{ ws: "acme", project: "p1" }} />));
    expect(await screen.findByTestId("language-nb")).toHaveTextContent(/Not loaded/);
    expect(screen.queryByText("Nothing waiting for you")).toBeNull();
    expect(await screen.findByTestId("counts-failed")).toBeTruthy();
  });

  it("shows the review tab's load failure with a retry, not that the person is caught up", async () => {
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByText("Could not load this. Check your connection.")).toBeTruthy();
    expect(screen.getByText("Try again")).toBeTruthy();
    expect(screen.queryByText("All caught up")).toBeNull();
  });

  it("marks the project badges as unknown, not as nothing waiting", async () => {
    startAt({ ws: "acme" });
    mockAnswers.set("projects", async () => [project]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Projects />));
    expect(
      await screen.findByTestId("badge-nb-unknown", { includeHiddenElements: true }),
    ).toBeTruthy();
  });
});

describe("counts whose refresh failed", () => {
  it("are kept and marked as possibly out of date, with a retry", async () => {
    const qc = createTestQueryClient();
    qc.setQueryData(inboxKey, { context: [], projects: [], languages: [] });
    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Workspaces />, qc));
    expect(await screen.findByTestId("counts-stale")).toBeTruthy();
    expect(screen.getByText("Nothing waiting for you")).toBeTruthy();
  });
});

describe("what a list has shown", () => {
  const second = { ...project, id: "p2", name: "Docs" };
  const waitsInP2 = {
    context: [],
    projects: [],
    languages: [
      {
        workspace: "acme",
        workspace_name: "Acme",
        project: "p2",
        project_name: "Docs",
        stream: "main",
        locale: "nb",
        waiting: 4,
        fast: 4,
        closer: 0,
        desk: 0,
        unclassified: 0,
      },
    ],
  };

  /** The project whose next step is to set up its review. */
  const setUp = {
    workspace: "acme",
    workspaceName: "Acme",
    project: "p2",
    projectName: "Docs",
    followed: [],
    saved: false,
    canManage: false,
    waiting: 4,
  };

  it("keeps its order when a retried inbox would re-sort it", async () => {
    startAt({ ws: "acme" });
    mockAnswers.set("projects", async () => [project, second]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Projects />));
    await screen.findByTestId("counts-failed");
    const order = () => screen.getAllByTestId(/^project-p\d$/).map((n) => n.props.testID);
    expect(order()).toEqual(["project-p1", "project-p2"]);

    // The retry says p2 has work waiting, which would sort it first.
    mockAnswers.set("reviewHome", async () => waitsInP2);
    await act(async () => fireEvent.press(screen.getByTestId("counts-retry")));
    await waitFor(() => expect(screen.getByText("4 translations in 1 language")).toBeTruthy());
    expect(order()).toEqual(["project-p1", "project-p2"]);
  });

  it("has one failure when nothing could be loaded, and one press loads it all", async () => {
    startAt({});
    mockAnswers.set("workspaces", fail);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Workspaces />));
    const retry = await screen.findByText("Try again");
    expect(screen.queryByTestId("home-next-place")).toBeNull();
    expect(screen.queryByTestId("counts-failed")).toBeNull();

    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", async () => ({ ...waitsInP2, projects: [setUp] }));
    await act(async () => fireEvent.press(retry));
    expect(await screen.findByTestId("workspace-acme")).toBeTruthy();
    expect(await screen.findByTestId("home-next")).toBeTruthy();
    expect(screen.queryByText("Try again")).toBeNull();
  });

  it("has the next step in the place of the failure, and the workspaces stay", async () => {
    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Workspaces />));
    await screen.findByTestId("counts-failed");
    const place = () => within(screen.getByTestId("home-next-place"));
    expect(screen.getByTestId("home-next-place").props.className).toContain("min-h-64");
    expect(place().getByTestId("counts-retry")).toBeTruthy();

    // During the request the place is grey, and the workspaces stay.
    let answer: (home: unknown) => void = () => undefined;
    mockAnswers.set("reviewHome", () => new Promise((resolve) => (answer = resolve)));
    await act(async () => fireEvent.press(screen.getByTestId("counts-retry")));
    expect(await place().findByTestId("loading-next-step")).toBeTruthy();
    expect(screen.getByTestId("workspace-acme")).toBeTruthy();
    expect(screen.queryByTestId("counts-failed")).toBeNull();
    await act(async () => answer({ ...waitsInP2, projects: [setUp] }));
    expect(await screen.findByText("4 translations")).toBeTruthy();
    expect(place().getByTestId("home-next")).toBeTruthy();
    // The row for the other decks would push the workspaces down.
    expect(screen.queryByTestId("home-next-more")).toBeNull();
  });

  it("adds no empty place when the late answer has no next step", async () => {
    mockAnswers.set("workspaces", async () => [{ id: "w1", name: "Acme", slug: "acme" }]);
    mockAnswers.set("reviewHome", fail);
    await render(withTestProviders(<Workspaces />));
    await screen.findByTestId("counts-failed");
    mockAnswers.set("reviewHome", async () => waitsInP2);
    await act(async () => fireEvent.press(screen.getByTestId("counts-retry")));
    await waitFor(() => expect(screen.getByText("4 translations")).toBeTruthy());
    expect(screen.queryByTestId("home-next")).toBeNull();
    expect(screen.queryByTestId("home-next-place")).toBeNull();
  });
});
