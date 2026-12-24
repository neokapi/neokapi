import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { render, fireEvent, screen, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";

import {
  DECIDE_IDS,
  DECIDE_VIEW,
  NAME_VIEW,
  VOICE_DECISION,
  VOICE_VIEW,
  WORD_VIEW,
  readKapiMart,
  reportedIn,
} from "@neokapi/project-screens/fixtures";
import { DecidePage } from "../components/DecidePage";
import { api } from "../hooks/useApi";

afterEach(() => {
  vi.restoreAllMocks();
});

const selectedId = () =>
  document
    .querySelector<HTMLElement>("[data-slot='decide-item'][aria-selected='true']")
    ?.getAttribute("data-id");
const key = (k: string) => fireEvent.keyDown(window, { key: k });

describe("Decide wired to the backend", () => {
  it("opens the document at the text, with the question for the way back", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(WORD_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    const onOpenDocument = vi.fn();
    render(<DecidePage tabID="t1" onOpenDocument={onOpenDocument} />);
    await userEvent.click(await screen.findByRole("button", { name: "about.html" }));
    expect(onOpenDocument).toHaveBeenCalledWith(
      expect.objectContaining({ doc: "site/about.html", block: "p2" }),
      `review:suggestions:suggested:${DECIDE_IDS.business}`,
    );
  });

  it("reads each place a check then reports from the project the tab has open", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(WORD_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    const passage = vi
      .spyOn(api, "passage")
      .mockImplementation(async (_tab, request) =>
        JSON.stringify({ passage: await readKapiMart(JSON.parse(request)) }),
      );
    render(<DecidePage tabID="t1" />);
    expect(await screen.findByText(/adds a second host/)).toBeInTheDocument();
    expect(passage.mock.calls.map(([tab, request]) => [tab, JSON.parse(request)])).toEqual([
      ["t1", { ref: reportedIn("business").places[0], extent: "container", marks: [] }],
    ]);
  });

  it("reads what a typed form changes, and shows it", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(NAME_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    const read = vi.spyOn(api, "rulesDecideConsequence").mockResolvedValue({
      consequence: "The other 3 forms become findings in 16 blocks.",
      reported: { ...reportedIn("Quick"), blocks: 16 },
    });
    render(<DecidePage tabID="t1" />);
    await userEvent.type(
      await screen.findByRole("textbox", { name: "Form to write" }),
      "Quick-cast",
    );
    expect(await screen.findByText(/become findings in 16 blocks/)).toBeInTheDocument();
    expect(screen.getByText("1 of the first 10, 16 in all")).toBeInTheDocument();
    expect(read).toHaveBeenCalledWith("t1", DECIDE_IDS.quickcast, "Quick-cast");
  });

  it("shows the file without a link when the tab opens no file", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(WORD_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    render(<DecidePage tabID="t1" />);
    await screen.findByText("Keep this as a rule?");
    expect(document.querySelector("[data-slot='decide-open-file']")).toBeNull();
  });

  it("calls DecideRule for each answer on the wired page", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(DECIDE_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    const decideRule = vi
      .spyOn(api, "decideRule")
      .mockResolvedValue({ answer: "keep", kept: 1, dropped: 1, later: 0 });
    render(<DecidePage tabID="t1" defaultSelected={`suggested:${DECIDE_IDS.quickcast}`} />);
    await waitFor(() => expect(selectedId()).toBe(DECIDE_IDS.quickcast));
    key("3");
    key("k");
    await waitFor(() =>
      expect(decideRule).toHaveBeenLastCalledWith(
        "t1",
        DECIDE_IDS.quickcast,
        "keep",
        "QuickCast",
        undefined,
      ),
    );
    await waitFor(() => expect(selectedId()).not.toBe(DECIDE_IDS.quickcast));
    key("n");
    await waitFor(() => expect(decideRule).toHaveBeenCalledTimes(2));
  });

  it("reads the questions again when the one answered has changed", async () => {
    const read = vi.spyOn(api, "rulesDecideView").mockResolvedValue(VOICE_VIEW);
    vi.spyOn(api, "markProjectContextDigestSeen").mockResolvedValue("");
    const decideRule = vi
      .spyOn(api, "decideRule")
      .mockRejectedValue(new Error("the question changed, read it again"));
    render(<DecidePage tabID="t1" />);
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
});
