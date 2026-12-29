import {
  inboxProjectFromServer,
  planFromServer,
  reviewLanguagesFromServer,
  type ReviewHome,
  type ReviewLanguages,
} from "@neokapi/bowrain-client";
import { startAt } from "./routerMock";
import { withTestProviders } from "./testProviders";
import { fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { router } from "expo-router";
import { Alert } from "react-native";

import ReviewInbox from "../app/(tabs)/review/index";
import ReviewLanguagesScreen from "../app/[ws]/[project]/languages";
import { followedChipLabel } from "../lib/languages";

jest.mock("expo-router", () => jest.requireActual("./routerMock").expoRouter);

const mockHome = jest.fn<Promise<ReviewHome>, unknown[]>();
const mockLanguages = jest.fn<Promise<ReviewLanguages>, unknown[]>();
const mockSetFollowed = jest.fn<Promise<ReviewLanguages>, unknown[]>();
const mockSetProject = jest.fn<Promise<ReviewLanguages>, unknown[]>();
const mockPlan = jest.fn();
const mockInvolve = jest.fn();
const mockOverrides = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => ({
    client: {
      // The client a query narrows with its signal is this same double.
      with() {
        return this;
      },
      reviewHome: (...a: unknown[]) => mockHome(...a),
      reviewLanguages: (...a: unknown[]) => mockLanguages(...a),
      setFollowedLanguages: (...a: unknown[]) => mockSetFollowed(...a),
      setProjectLanguage: (...a: unknown[]) => mockSetProject(...a),
      reviewPlan: (...a: unknown[]) => mockPlan(...a),
      setInvolvement: (...a: unknown[]) => mockInvolve(...a),
      setInvolvementOverrides: (...a: unknown[]) => mockOverrides(...a),
    },
  }),
}));

const project = (saved: boolean) =>
  inboxProjectFromServer({
    workspace: "ws",
    workspace_name: "WS",
    project: "p",
    project_name: "neokapi",
    followed: ["nb"],
    saved,
    can_manage: true,
    waiting: 40,
    plan: {
      involvement: "context",
      next: "context",
      steps: [
        { level: "coordinates", state: "done", count: 0, progress: 100, done: true },
        {
          level: "context",
          state: "not_started",
          count: 0,
          progress: 0,
          scan: "waiting_quota",
          quota_resets_at: "2026-12-01T00:00:00Z",
        },
        { level: "exceptions", state: "open", count: 3, progress: 50 },
        { level: "interfaces", state: "open", count: 34, progress: 0 },
        { level: "policy", state: "open", count: 800, progress: 0, settle: "held" },
      ],
      held: [{ locale: "nb", count: 1200, reason: "context" }],
    },
  });

const languages = (over: Partial<Parameters<typeof reviewLanguagesFromServer>[0]> = {}) =>
  reviewLanguagesFromServer({
    followed: ["nb", "sv"],
    saved: false,
    allowed: ["nb", "sv"],
    source: "en",
    project: ["nb", "sv"],
    can_manage: false,
    ...over,
  });

describe("the Review tab plan card", () => {
  beforeEach(() => {
    jest.clearAllMocks();
    startAt();
  });

  it("shows one next step, the later steps and the held translations", async () => {
    mockHome.mockResolvedValue({
      context: [],
      languages: [],
      sources: [],
      projects: [project(true)],
    });
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByTestId("plan-card-p")).toBeTruthy();
    expect(screen.getByText("Step 2 of 5")).toBeTruthy();
    expect(screen.getByText("Review terms and rules")).toBeTruthy();
    expect(screen.getByText("Waits for the AI limit to reset on December 1, 2026")).toBeTruthy();
    expect(screen.queryByTestId("plan-card-p-coordinates")).toBeNull();
    expect(screen.getByLabelText("Failed checks, 3")).toBeTruthy();
    expect(screen.getByLabelText("Pages to read, 34")).toBeTruthy();
    expect(screen.getByLabelText("Approve the rest, Waits")).toBeTruthy();
    expect(
      screen.getByText("1,200 Norwegian Bokmål translations wait until the context is decided."),
    ).toBeTruthy();
    expect(screen.queryByTestId("plan-card-p-setup")).toBeNull();

    await fireEvent.press(screen.getByTestId("plan-card-p-next"));
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/plan",
      params: { ws: "ws", project: "p", step: "context" },
    });
    await fireEvent.press(screen.getByTestId("plan-card-p-exceptions"));
    expect(router.push).toHaveBeenLastCalledWith({
      pathname: "/[ws]/[project]/plan",
      params: { ws: "ws", project: "p", step: "exceptions" },
    });
  });

  it("offers to show what changed after the team confirmed where context applies", async () => {
    const p = project(true);
    p.plan!.next = "coordinates";
    p.plan!.steps[0] = {
      level: "coordinates",
      state: "attention",
      count: 1,
      progress: 100,
      done: false,
      changed: 1,
    };
    mockHome.mockResolvedValue({ context: [], languages: [], sources: [], projects: [p] });
    await render(withTestProviders(<ReviewInbox />));
    expect(await screen.findByText("Step 1 of 5")).toBeTruthy();
    expect(screen.getByText("1 change since the last confirmation")).toBeTruthy();
    expect(screen.getByText("Check where your context applies")).toBeTruthy();
    expect(screen.getByText("See what changed")).toBeTruthy();
    expect(screen.getByLabelText("Terms and rules, Not started")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("plan-card-p-next"));
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/coordinates",
      params: { ws: "ws", project: "p", languages: "nb" },
    });
  });

  it("opens the setup first while no languages are saved", async () => {
    mockHome.mockResolvedValue({
      context: [],
      languages: [],
      sources: [],
      projects: [project(false)],
    });
    await render(withTestProviders(<ReviewInbox />));
    await fireEvent.press(await screen.findByTestId("plan-card-p-interfaces"));
    expect(router.push).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/languages",
      params: { ws: "ws", project: "p", setup: "1", next: "interfaces" },
    });
    await fireEvent.press(screen.getByTestId("plan-card-p-setup"));
    expect(router.push).toHaveBeenLastCalledWith({
      pathname: "/[ws]/[project]/languages",
      params: { ws: "ws", project: "p", setup: "1" },
    });
  });
});

describe("the languages screen", () => {
  beforeEach(() => {
    jest.clearAllMocks();
    startAt({ ws: "ws", project: "p" });
  });

  it("lets a manager set how involved the reviewers are", async () => {
    mockLanguages.mockResolvedValue(languages({ can_manage: true }));
    mockPlan.mockResolvedValue(
      planFromServer({
        stream: "main",
        involvement: "context",
        next: "",
        coordinates: { source_language: "en", confirmed: true },
        context: { waiting: 0, concepts: 0 },
        exceptions: {},
      }),
    );
    // The save answers only after the checks: the tick must move on the tap.
    let answer: () => void = () => {};
    mockInvolve.mockReturnValue(new Promise<void>((resolve) => (answer = resolve)));
    await render(withTestProviders(<ReviewLanguagesScreen />));
    await fireEvent.press(await screen.findByTestId("follow-involvement-every"));
    expect(mockInvolve).toHaveBeenCalledWith({ workspace: "ws", project: "p" }, "every");
    // The optimistic update lands after the query is cancelled, a microtask
    // later; the save is still unanswered.
    await waitFor(() =>
      expect(screen.getByTestId("follow-involvement-every").props.accessibilityState.selected).toBe(
        true,
      ),
    );
    expect(screen.getByTestId("follow-involvement-context").props.accessibilityState.selected).toBe(
      false,
    );
    answer();
  });

  it("lets a manager set the involvement for a product or channel", async () => {
    mockLanguages.mockResolvedValue(languages({ can_manage: true }));
    mockPlan.mockResolvedValue(
      planFromServer({
        stream: "main",
        involvement: "context",
        overrides: [{ coordinates: { product: "docs" }, involvement: "context", collections: 1 }],
        next: "",
        coordinates: {
          source_language: "en",
          confirmed: true,
          points: [
            { collection: "docs", coordinates: { product: "docs" } },
            { collection: "app-ui", coordinates: { product: "app", channel: "ui" } },
          ],
        },
        context: { waiting: 0, concepts: 0 },
        exceptions: {},
      }),
    );
    let answer: () => void = () => {};
    mockOverrides.mockReturnValue(new Promise<void>((resolve) => (answer = resolve)));
    await render(withTestProviders(<ReviewLanguagesScreen />));
    const docs = await screen.findByTestId("follow-override-product=docs");
    expect(docs.props.accessibilityLabel).toBe("docs: A sample of the pages");

    await fireEvent.press(screen.getByTestId("follow-override-add"));
    await fireEvent.press(screen.getByTestId("follow-override-point-channel=ui,product=app"));
    await fireEvent.press(screen.getByTestId("follow-override-level-every"));
    expect(mockOverrides).toHaveBeenCalledWith({ workspace: "ws", project: "p" }, [
      { coordinates: { product: "docs" }, involvement: "context" },
      { coordinates: { product: "app", channel: "ui" }, involvement: "every" },
    ]);
    // The row appears on the tap, before the save answers.
    expect(
      (await screen.findByTestId("follow-override-channel=ui,product=app")).props
        .accessibilityLabel,
    ).toBe("app · ui: Every translation");

    await fireEvent.press(screen.getByTestId("follow-override-product=docs"));
    await fireEvent.press(screen.getByTestId("follow-override-remove"));
    expect(mockOverrides).toHaveBeenLastCalledWith({ workspace: "ws", project: "p" }, [
      { coordinates: { product: "app", channel: "ui" }, involvement: "every" },
    ]);
    await waitFor(() => expect(screen.queryByTestId("follow-override-product=docs")).toBeNull());
    answer();
  });

  it("shows a reviewer only their languages and saves the choice", async () => {
    mockLanguages.mockResolvedValue(languages());
    mockSetFollowed.mockResolvedValue(languages({ followed: ["nb"], saved: true }));
    await render(withTestProviders(<ReviewLanguagesScreen />));
    expect(await screen.findByTestId("follow-mine-sv")).toBeTruthy();
    expect(screen.queryByTestId("follow-project-nb")).toBeNull();
    expect(screen.queryByTestId("follow-coordinates")).toBeNull();
    expect(mockPlan).not.toHaveBeenCalled();

    await fireEvent.press(screen.getByTestId("follow-mine-sv"));
    await fireEvent.press(screen.getByTestId("follow-save"));
    expect(mockSetFollowed).toHaveBeenCalledWith("ws", "p", ["nb"]);
    expect(router.back).toHaveBeenCalled();
  });

  it("goes on to the step asked for after the setup", async () => {
    startAt({ ws: "ws", project: "p", setup: "1", next: "exceptions" });
    mockLanguages.mockResolvedValue(languages());
    mockSetFollowed.mockResolvedValue(languages({ saved: true }));
    await render(withTestProviders(<ReviewLanguagesScreen />));
    await fireEvent.press(await screen.findByTestId("follow-save"));
    expect(router.replace).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/plan",
      params: { ws: "ws", project: "p", step: "exceptions" },
    });
  });

  it("opens where context applies with the saved languages after setup", async () => {
    startAt({ ws: "ws", project: "p", setup: "1", next: "coordinates" });
    mockLanguages.mockResolvedValue(languages());
    mockSetFollowed.mockResolvedValue(languages({ saved: true, followed: ["sv"] }));
    await render(withTestProviders(<ReviewLanguagesScreen />));
    await fireEvent.press(await screen.findByTestId("follow-save"));
    expect(router.replace).toHaveBeenCalledWith({
      pathname: "/[ws]/[project]/coordinates",
      params: { ws: "ws", project: "p", languages: "sv" },
    });
  });

  it("lets a manager turn a project language on as a recipe change", async () => {
    mockLanguages.mockResolvedValue(languages({ can_manage: true, pending_project: ["nb"] }));
    mockPlan.mockReturnValue(new Promise(() => undefined));
    mockSetProject.mockResolvedValue(languages({ can_manage: true }));
    jest.spyOn(Alert, "alert").mockImplementation((_t, _m, buttons) => {
      buttons?.find((b) => b.style !== "cancel")?.onPress?.();
    });
    await render(withTestProviders(<ReviewLanguagesScreen />));
    const sv = await screen.findByTestId("follow-project-sv");
    expect(sv.props.value).toBe(false);
    expect(screen.getByText("After the next sync")).toBeTruthy();
    expect(screen.getByTestId("follow-coordinates")).toBeTruthy();
    expect(screen.getByText("Products and channels")).toBeTruthy();
    expect(screen.getByText("Where context applies")).toBeTruthy();

    await fireEvent(sv, "valueChange", true);
    expect(mockSetProject).toHaveBeenCalledWith("ws", "p", "sv", true);
  });
});

describe("followedChipLabel", () => {
  const label = (c: string) => c.toUpperCase();
  it("names one language, or the first and how many more", () => {
    expect(followedChipLabel([], label)).toBe("No languages");
    expect(followedChipLabel([["nb"], ["nb"]], label)).toBe("NB");
    expect(followedChipLabel([["nb"], ["sv", "de"]], label)).toBe("NB +2");
  });
});
