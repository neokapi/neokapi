import { afterEach, beforeEach, describe, it, expect, vi } from "vite-plus/test";
import { deferred, fireEvent, render, screen, waitFor, within } from "./testUtils";
import userEvent from "@testing-library/user-event";

// The page reads again on backend events, which no test runtime emits; the
// hook stands in and records what the page listens for.
const listened: Array<{ events: string[]; keys: readonly unknown[] }> = [];
vi.mock("../hooks/useInvalidateOnEvent", () => ({
  useInvalidateOnEvent: (events: string | string[], keys: readonly unknown[]) => {
    listened.push({ events: Array.isArray(events) ? events : [events], keys });
  },
}));

import { decideRowKey } from "@neokapi/project-screens";
import {
  DECIDE_IDS,
  DECIDE_VIEW,
  DISAGREEMENT,
  EMPTY_DECIDE_VIEW,
  FORMS_VIEW,
  NAME_VIEW,
  VOICE_DECISION,
  VOICE_VIEW,
  WORD_VIEW,
  readKapiMart,
  reportedIn,
} from "@neokapi/project-screens/fixtures";
import { ReviewPage, forgetReviewPosition } from "../components/ReviewPage";
import { ErrorProvider } from "../components/ErrorBanner";
import { api } from "../hooks/useApi";
import { qk } from "../lib/queryKeys";
import { questionId } from "../lib/reviewQueue";
import { queueChanges, textRev } from "../stories/memoryChanges";
import { CONTEXT_DIGEST } from "../stories/fixtures/contextDigest";
import type { MapSuggestionRow, ReviewItem } from "../types/api";

const QUICKCAST = DECIDE_IDS.quickcast;

const TEXT: ReviewItem = {
  locale: "de-DE",
  file: "locales/de-DE.json",
  key: "greeting",
  source: "Hello",
  target: "Hallo",
  has_findings: false,
};

function open(props: Partial<Parameters<typeof ReviewPage>[0]> = {}) {
  return render(
    <ErrorProvider>
      <ReviewPage
        tabID="t1"
        items={[TEXT]}
        changes={queueChanges([TEXT])}
        loadUnit={async (item) => ({
          locale: item.locale,
          file: item.file,
          key: item.key,
          source: item.source,
          target: item.target ?? "",
          rev: textRev(item.target ?? ""),
          basis: textRev(item.source),
          status: "translated",
          findings: [],
        })}
        {...props}
      />
    </ErrorProvider>,
  );
}

const rows = () => Array.from(document.querySelectorAll<HTMLElement>("[data-slot='review-item']"));
const selected = () =>
  rows().find((row) => row.getAttribute("aria-selected") === "true")?.dataset.id;
const key = (k: string) => fireEvent.keyDown(window, { key: k });
/** A row of the Overview for one suggestion, as OverviewSummary sends it. */
function mapRow(group: MapSuggestionRow["group"], id: string): MapSuggestionRow {
  const item = { ...CONTEXT_DIGEST.suggested[0].groups[0].items[0], id };
  return { group, item, blocks: 1, files: 1 };
}

beforeEach(() => {
  vi.spyOn(api, "rulesDecideView").mockResolvedValue(DECIDE_VIEW);
  vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
});
afterEach(() => {
  vi.restoreAllMocks();
  forgetReviewPosition("t1");
  listened.length = 0;
});

describe("ReviewPage: suggestions", () => {
  it("lists the suggestions and the texts as one list, the suggestions first", async () => {
    open();
    await waitFor(() =>
      expect(rows().map((r) => r.dataset.id)).toEqual([
        ...DECIDE_VIEW.decisions.map(questionId),
        "de-DE:locales/de-DE.json:greeting",
      ]),
    );
    expect(selected()).toBe(questionId(DECIDE_VIEW.decisions[0]));
    expect(document.querySelector("[data-slot='review-kind-all']")?.textContent).toContain(
      String(DECIDE_VIEW.decisions.length + 1),
    );
    // One person decides here.
    expect(screen.queryByRole("button", { name: "Assigned to me" })).toBeNull();
  });

  it("goes on with the texts when the last suggestion is answered", async () => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(WORD_VIEW);
    vi.spyOn(api, "decideRule").mockResolvedValue({
      answer: "keep",
      kept: 1,
      dropped: 0,
      later: 0,
    });
    open();
    await screen.findByRole("button", { name: /^Keep/ });
    key("a");
    await waitFor(() => expect(selected()).toBe("de-DE:locales/de-DE.json:greeting"));
    expect(await screen.findByRole("button", { name: "Approve" })).toBeInTheDocument();
  });

  it("lists the suggestions while the texts are read", async () => {
    const texts = deferred<never>();
    vi.spyOn(api, "reviewQueue").mockReturnValue(texts.promise);
    open({ items: undefined });
    await waitFor(() => expect(rows()).toHaveLength(DECIDE_VIEW.decisions.length));
    expect(screen.getByRole("button", { name: "Loading more" })).toBeDisabled();
    texts.resolve({ pending: [TEXT] } as never);
    await waitFor(() => expect(rows()).toHaveLength(DECIDE_VIEW.decisions.length + 1));
    expect(selected()).toBe(questionId(DECIDE_VIEW.decisions[0]));
  });

  it("says which part could not be read, and lists the other", async () => {
    vi.spyOn(api, "reviewQueue").mockRejectedValue(new Error("the store is locked"));
    open({ items: undefined });
    await waitFor(() => expect(rows()).toHaveLength(DECIDE_VIEW.decisions.length));
    expect(await screen.findByText("Some of what waits could not be read")).toBeInTheDocument();
  });

  it("reads no texts in a project that is not translated", async () => {
    const queue = vi.spyOn(api, "reviewQueue");
    open({ items: undefined, languages: false });
    await waitFor(() => expect(rows()).toHaveLength(DECIDE_VIEW.decisions.length));
    expect(queue).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Loading more" })).toBeNull();
  });

  it("opens on the suggestion a row of Home names", async () => {
    open({ row: decideRowKey(mapRow("suggested", QUICKCAST)) });
    await waitFor(() => expect(selected()).toBe(QUICKCAST));
  });

  it("opens a disagreement Home lists by its first side on its question", async () => {
    open({ row: decideRowKey(mapRow("conflict", DISAGREEMENT.options[1].id!)) });
    await waitFor(() => expect(selected()).toBe(DISAGREEMENT.options[0].id));
  });

  it("says so when the suggestion Home names no longer waits", async () => {
    open({ row: "suggested:gone" });
    expect(await screen.findByText("This no longer waits.")).toBeInTheDocument();
    expect(selected()).toBeUndefined();
    await userEvent.click(screen.getByRole("button", { name: "Open the first that does" }));
    await waitFor(() => expect(selected()).toBe(questionId(DECIDE_VIEW.decisions[0])));
  });

  it("opens the document at the text, and is at the question on the way back", async () => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(WORD_VIEW);
    vi.spyOn(api, "reviewQueue").mockResolvedValue({ pending: [TEXT] } as never);
    const onOpenDocument = vi.fn();
    const { unmount } = open({ items: undefined, onOpenDocument });
    await userEvent.click(await screen.findByRole("button", { name: "about.html" }));
    expect(onOpenDocument).toHaveBeenCalledWith(
      expect.objectContaining({ doc: "site/about.html", block: "p2" }),
      "review",
    );
    unmount();
    open({ items: undefined, onOpenDocument });
    await waitFor(() => expect(selected()).toBe(DECIDE_IDS.business));
  });

  it("reads each place a check then reports from the project the tab has open", async () => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(WORD_VIEW);
    const passage = vi
      .spyOn(api, "passage")
      .mockImplementation(async (_tab, request) =>
        JSON.stringify({ passage: await readKapiMart(JSON.parse(request)) }),
      );
    open();
    expect(await screen.findByText(/adds a second host/)).toBeInTheDocument();
    expect(passage.mock.calls.map(([tab, request]) => [tab, JSON.parse(request)])).toEqual([
      ["t1", { ref: reportedIn("business").places[0], extent: "container", marks: [] }],
    ]);
  });

  it("reads what a typed form changes, and shows it", async () => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(NAME_VIEW);
    const read = vi.spyOn(api, "rulesDecideConsequence").mockResolvedValue({
      consequence: "The other 3 forms become findings in 16 blocks.",
      reported: { ...reportedIn("Quick"), blocks: 16 },
    });
    open();
    await userEvent.type(
      await screen.findByRole("textbox", { name: "Form to write" }),
      "Quick-cast",
    );
    expect(await screen.findByText(/become findings in 16 blocks/)).toBeInTheDocument();
    expect(read).toHaveBeenCalledWith("t1", { id: QUICKCAST, form: "Quick-cast" });
  });

  it("sends the other forms of the rule's words that were shown and left in", async () => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(FORMS_VIEW);
    vi.spyOn(api, "rulesDecideConsequence").mockResolvedValue({ consequence: "Four blocks." });
    const decideRule = vi
      .spyOn(api, "decideRule")
      .mockResolvedValue({ answer: "keep", kept: 1, dropped: 0, later: 0 });
    open();
    await userEvent.click(await screen.findByRole("button", { name: "Leave out tiers" }));
    await userEvent.click(screen.getByRole("button", { name: /^Keep/ }));
    await waitFor(() =>
      expect(decideRule).toHaveBeenLastCalledWith("t1", DECIDE_IDS.plan, "keep", "", "", {
        word_forms: [{ word: "plan", form: "plans", replacement: "packages" }],
        exact: true,
      }),
    );
  });

  it("records each answer, and goes on with the next question", async () => {
    const decideRule = vi
      .spyOn(api, "decideRule")
      .mockResolvedValue({ answer: "keep", kept: 1, dropped: 1, later: 0 });
    open({ row: `suggested:${QUICKCAST}` });
    await waitFor(() => expect(selected()).toBe(QUICKCAST));
    await screen.findByRole("button", { name: /^Keep/ });
    key("3");
    key("a");
    await waitFor(() =>
      expect(decideRule).toHaveBeenLastCalledWith("t1", QUICKCAST, "keep", "QuickCast", ""),
    );
    await waitFor(() => expect(rows().map((r) => r.dataset.id)).not.toContain(QUICKCAST));
    await screen.findByRole("button", { name: /^Keep/ });
    key("r");
    await waitFor(() => expect(decideRule).toHaveBeenCalledTimes(2));
  });

  it("puts a question off without recording it", async () => {
    const decideRule = vi.spyOn(api, "decideRule");
    open();
    await userEvent.click(await screen.findByRole("button", { name: "Later" }));
    await waitFor(() => expect(selected()).toBe(questionId(DECIDE_VIEW.decisions[1])));
    expect(screen.getByRole("button", { name: "Show 1 left for later" })).toBeInTheDocument();
    expect(decideRule.mock.calls.every(([, , answer]) => answer === "later")).toBe(true);
  });

  it("reads the questions again when the one answered has changed", async () => {
    const read = vi.mocked(api.rulesDecideView).mockResolvedValue(VOICE_VIEW);
    const decideRule = vi
      .spyOn(api, "decideRule")
      .mockRejectedValue(new Error("the question changed, read it again"));
    open();
    await userEvent.click(await screen.findByRole("button", { name: /^Accept/ }));
    await waitFor(() =>
      expect(decideRule).toHaveBeenLastCalledWith(
        "t1",
        VOICE_DECISION.id,
        "keep",
        "",
        VOICE_DECISION.voice!.revision,
      ),
    );
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  });

  it("listens for a decision recorded, a file changed and the files read again", () => {
    open();
    const decide = listened.find((l) =>
      l.keys.some((k) => JSON.stringify(k) === JSON.stringify(qk.rulesDecide("t1"))),
    );
    expect(decide?.events).toEqual(
      expect.arrayContaining(["workspace:changed", "project-files-changed", "project:extracted"]),
    );
  });

  it("moves the home's marker once it shows what waits", async () => {
    open();
    await waitFor(() => expect(rows().length).toBeGreaterThan(0));
    await waitFor(() => expect(api.markProjectContextDigestSeen).toHaveBeenCalledTimes(1));
  });

  it.each([
    ["nothing waits", {}, EMPTY_DECIDE_VIEW],
    ["the list shows the translations alone", { kind: "translation" as const }, DECIDE_VIEW],
  ])("leaves the marker where it is when %s", async (_, props, view) => {
    vi.mocked(api.rulesDecideView).mockResolvedValue(view);
    open(props);
    await waitFor(() => expect(selected()).toBe("de-DE:locales/de-DE.json:greeting"));
    expect(api.markProjectContextDigestSeen).not.toHaveBeenCalled();
  });

  it("links to the project's Review on its Bowrain server", async () => {
    vi.spyOn(api, "getProjectServer").mockResolvedValue({
      url: "https://app.bowrain.cloud/fernwell/p1",
      host: "app.bowrain.cloud",
      stream: "main",
    } as never);
    open();
    const link = await screen.findByRole("link", { name: "Review in Bowrain" });
    expect(link).toHaveAttribute("href", "https://app.bowrain.cloud/fernwell/review?project=p1");
    expect(within(link).queryByText(/\d/)).toBeNull();
  });
});
