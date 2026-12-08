// The review inbox's count of the source approvals a push sent for review:
// totalled with what else waits on Home, and listed per project in the Review
// tab, where a row opens the project's review on the web.
import type { ReviewHome } from "@neokapi/bowrain-client";
import { fireEvent, render, screen } from "@testing-library/react-native";
import * as WebBrowser from "expo-web-browser";

import ReviewInbox from "../app/(tabs)/review/index";
import { waitingSummary } from "../components/home/HomeCards";
import i18n from "../lib/i18n";
import { anyWaiting, projectKey, summarize } from "../lib/home";
import { sourceApprovalsUrl } from "../lib/reviewNav";
import { withTestProviders } from "./testProviders";

jest.mock("expo-router", () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({}),
  useFocusEffect: () => undefined,
}));

jest.mock("expo-web-browser", () => ({ openBrowserAsync: jest.fn() }));

const mockHome = jest.fn<Promise<ReviewHome>, unknown[]>();
jest.mock("../lib/auth", () => ({
  useAuth: () => ({
    session: { serverUrl: "http://localhost:8080/" },
    client: {
      with() {
        return this;
      },
      reviewHome: (...a: unknown[]) => mockHome(...a),
    },
  }),
}));

const source = {
  workspace: "acme",
  workspace_name: "Acme",
  project: "p1",
  project_name: "Docs",
  stream: "main",
  locale: "en",
  proposals: 2,
};

const home: ReviewHome = { context: [], languages: [], sources: [source], projects: [] };

beforeEach(() => {
  mockHome.mockReset();
  (WebBrowser.openBrowserAsync as jest.Mock).mockReset();
});

describe("source approvals in the inbox", () => {
  it("are totalled with what else waits", () => {
    const s = summarize(home);
    expect(s.total).toEqual({ translations: 0, context: 0, sources: 2, languages: 0 });
    expect(s.byProject.get(projectKey("acme", "p1"))?.sourceEntry).toEqual(source);
    expect(anyWaiting(s.total)).toBe(true);
    expect(waitingSummary(s.total, i18n.t)).toBe("2 source approvals");
  });

  it("read a cache written before the inbox carried them as none", () => {
    const older = { context: [], languages: [], projects: [] } as unknown as ReviewHome;
    expect(summarize(older).total.sources).toBe(0);
    expect(anyWaiting(summarize(older).total)).toBe(false);
  });

  it("are a row in the Review tab that opens the project's review on the web", async () => {
    mockHome.mockResolvedValue(home);
    await render(withTestProviders(<ReviewInbox />));
    // Source approvals are content: they sit on the Content path.
    await fireEvent.press(await screen.findByTestId("review-path-content"));
    const row = await screen.findByTestId("inbox-source-p1");
    expect(screen.getByText("Source: 2 approvals to decide")).toBeTruthy();
    expect(
      screen.getByText("Docs\nA push sent these for review. Decide them in Bowrain on the web."),
    ).toBeTruthy();
    expect(screen.queryByText("All caught up")).toBeNull();
    await fireEvent.press(row);
    expect(WebBrowser.openBrowserAsync).toHaveBeenCalledWith(
      "http://localhost:8080/acme/p/p1/s/main/review?proposals=true",
    );
  });

  it("name the web page for a stream with characters a path escapes", () => {
    expect(sourceApprovalsUrl("https://app.example", { ...source, stream: "release/1.0" })).toBe(
      "https://app.example/acme/p/p1/s/release%2F1.0/review?proposals=true",
    );
  });
});
