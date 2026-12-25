import { describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { render, screen, waitFor, within } from "./testUtils";
import type { ProjectScreensPort } from "@neokapi/project-screens";
import {
  DECIDE_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
  readKapiMart,
  reportedIn,
} from "@neokapi/project-screens/fixtures";
import { PassageRefused } from "@neokapi/ui-primitives/passage";

import { SharePanel } from "../components/SharePanel";
import {
  PreviewRefusalError,
  localPreviewPort,
  previewOpens,
  previewSource,
  remotePreviewPort,
} from "../lib/previewPort";
import { api } from "../hooks/useApi";
import type { VenuePreviewAnswer, VenuePreviewPart } from "../types/api";
import { FERNWELL_PORT } from "../stories/fixtures/fernwellPort";
import { VENUE_SIGNED_IN_VIEW, VENUE_VIEW, LOCAL_VIEW } from "../stories/fixtures/sharing";

/** The Fernwell fixtures through the preview's reads. */
function fernwellPort(): ProjectScreensPort {
  return {
    overviewSummary: vi.fn(FERNWELL_PORT.overviewSummary),
    readerFile: vi.fn(FERNWELL_PORT.readerFile),
    decideView: vi.fn(FERNWELL_PORT.decideView),
    keptRules: vi.fn(FERNWELL_PORT.keptRules!),
    passage: vi.fn(FERNWELL_PORT.passage),
  };
}

/** Open the Share page's Preview and answer with the sheet. */
async function openPreview(port = fernwellPort()) {
  render(<SharePanel tabID="t1" projectName="Fernwell" view={LOCAL_VIEW} previewPort={port} />);
  await userEvent.click(screen.getByRole("button", { name: "Preview" }));
  const sheet = await screen.findByRole("dialog");
  return { sheet, port };
}

/** The controls that change the project, none of which a preview draws. */
function expectNoAction(sheet: HTMLElement) {
  const q = within(sheet);
  expect(q.queryByRole("button", { name: /^Keep/ })).toBeNull();
  expect(q.queryByRole("button", { name: /^Not a rule/ })).toBeNull();
  expect(q.queryByRole("button", { name: /^Later/ })).toBeNull();
  expect(q.queryByRole("button", { name: /^(Fix|Suggest|Edit|Approve)/ })).toBeNull();
  expect(q.queryByRole("button", { name: "Run on everything" })).toBeNull();
}

/** Open the first document Home lists. */
async function openDocument(sheet: HTMLElement) {
  await within(sheet).findByRole("heading", { name: "Fernwell" });
  await userEvent.click(sheet.querySelector<HTMLElement>('[data-slot="overview-file-open"]')!);
}

describe("Bowrain preview", () => {
  it("opens on the Overview, titled with the project, with no action", async () => {
    const { sheet } = await openPreview();
    expect(within(sheet).getByText("As this Mac shows it")).toBeInTheDocument();
    expect(within(sheet).getByRole("tab", { name: "Home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await within(sheet).findByRole("heading", { name: "Fernwell" });
    expectNoAction(sheet);
  });

  it("opens a document inside the sheet, with no action, and Back returns to the Overview", async () => {
    const { sheet, port } = await openPreview();
    await openDocument(sheet);
    await within(sheet).findByText(/to see your invoices/);
    // The sheet's title, and the first heading of the document itself.
    expect(within(sheet).getAllByRole("heading", { level: 1, name: "Billing" })).toHaveLength(2);
    expect(port.passage).toHaveBeenCalledWith(
      expect.objectContaining({ ref: { doc: "docs/billing.md" }, extent: "document" }),
    );
    expectNoAction(sheet);
    await userEvent.click(within(sheet).getByRole("button", { name: "Back" }));
    await within(sheet).findByRole("heading", { name: "Fernwell" });
  });

  it("lists the findings and the rules of the document, and leads from a finding to its text", async () => {
    const { sheet, port } = await openPreview();
    await openDocument(sheet);
    await userEvent.click(await within(sheet).findByRole("button", { name: "Findings and rules" }));
    await screen.findByRole("heading", { name: "Rules here" });
    expect(port.readerFile).toHaveBeenCalledWith("docs/billing.md");
    expectNoAction(document.body);
    await userEvent.click(screen.getByRole("button", { name: /Sign in, not Login/ }));
    await waitFor(() =>
      expect(
        within(sheet)
          .getByText(/to see your invoices/)
          .closest("[aria-current]"),
      ).toBeTruthy(),
    );
  });

  it("says a read that failed where it stands, and offers to try again", async () => {
    const port = fernwellPort();
    vi.mocked(port.passage).mockRejectedValueOnce(
      new PreviewRefusalError({ status: 0, message: "no route to host" }),
    );
    const { sheet } = await openPreview(port);
    await openDocument(sheet);
    await userEvent.click(await within(sheet).findByRole("button", { name: "Try again" }));
    await within(sheet).findByText(/to see your invoices/);
  });

  it("draws Rules with the questions and Kept by, and no Keep", async () => {
    const { sheet } = await openPreview();
    await userEvent.click(within(sheet).getByRole("tab", { name: "Rules" }));
    await within(sheet).findByRole("listbox", { name: "Suggestions to decide" });
    const kept = await within(sheet).findByRole("region", { name: "Kept by" });
    const rows = within(kept).getAllByRole("listitem");
    expect(rows.map((r) => r.querySelector("[data-slot='kept-by']")?.textContent)).toEqual(
      KEPT_RULES.map(() => expect.any(String)),
    );
    expect(rows[0]).toHaveTextContent(KEPT_RULES[0].rule);
    expect(rows[0].querySelector("[data-slot='kept-by']")).toHaveTextContent(/you$/);
    expect(rows[1].querySelector("[data-slot='kept-by']")).toHaveTextContent(/ada$/);
    expect(rows[2].querySelector("[data-slot='kept-by']")).toHaveTextContent(/kapi$/);
    expectNoAction(sheet);
  });

  it("opens Rules from the Overview's Decide", async () => {
    const { sheet } = await openPreview();
    await userEvent.click(
      await within(sheet).findByRole("button", { name: `Decide ${MAP_PENDING.awaiting}` }),
    );
    await waitFor(() =>
      expect(within(sheet).getByRole("tab", { name: "Rules" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
  });

  it("opens the document of a suggestion at its text, on Home", async () => {
    const { sheet, port } = await openPreview();
    await userEvent.click(within(sheet).getByRole("tab", { name: "Rules" }));
    const place = vi.mocked(port.passage);
    await waitFor(() => expect(place).toHaveBeenCalled());
    const { doc, block } = place.mock.calls[0][0].ref;
    await userEvent.click(await within(sheet).findByRole("button", { name: doc.split("/").pop() }));
    expect(within(sheet).getByRole("tab", { name: "Home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await waitFor(() =>
      expect(place).toHaveBeenLastCalledWith(
        expect.objectContaining({ ref: { doc, block }, extent: "document" }),
      ),
    );
    await within(sheet).findByRole("button", { name: "Back" });
  });

  it("draws no Preview on a tab with no checkout", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW} contextOnly previewPort={fernwellPort()} />);
    expect(screen.queryByRole("button", { name: "Preview" })).toBeNull();
  });
});

describe("the local preview port", () => {
  it("reads through the tab's bindings and carries no action", async () => {
    const overviewSummary = vi.spyOn(api, "overviewSummary").mockResolvedValue(MAP_PENDING);
    const keptRules = vi.spyOn(api, "keptRules").mockResolvedValue(KEPT_RULES);
    const port = localPreviewPort("t9");
    await expect(port.overviewSummary()).resolves.toBe(MAP_PENDING);
    await expect(port.keptRules?.()).resolves.toBe(KEPT_RULES);
    expect(overviewSummary).toHaveBeenCalledWith("t9");
    expect(keptRules).toHaveBeenCalledWith("t9");
    expect(Object.keys(port).sort()).toEqual([
      "decideView",
      "keptRules",
      "overviewSummary",
      "passage",
      "readerFile",
    ]);
    vi.restoreAllMocks();
  });

  it("rejects a read the backend does not answer", async () => {
    vi.spyOn(api, "rulesDecideView").mockResolvedValue(null);
    await expect(localPreviewPort("t9").decideView()).rejects.toThrow();
    vi.restoreAllMocks();
  });

  it("previews this Mac unless the recipe names a server a sign-in names", () => {
    expect(previewSource(LOCAL_VIEW)).toBe("local");
    expect(previewSource(VENUE_VIEW)).toBe("local");
    expect(previewSource(VENUE_SIGNED_IN_VIEW)).toBe("venue");
    expect(previewSource({ ...LOCAL_VIEW, signed_in: true })).toBe("local");
    expect(previewSource(null)).toBe("local");
  });

  it("opens the Overview, a document and Rules, and nothing else", () => {
    expect(previewOpens({ kind: "overview" })).toBe(true);
    expect(previewOpens({ kind: "reader", path: "a.md" })).toBe(true);
    expect(previewOpens({ kind: "rules" })).toBe(true);
    expect(previewOpens({ kind: "kept" })).toBe(true);
    expect(previewOpens({ kind: "checks" })).toBe(false);
    expect(previewOpens({ kind: "blocks" })).toBe(false);
    expect(previewOpens({ kind: "setup" })).toBe(false);
    expect(previewOpens({ kind: "connect-assistant" })).toBe(false);
  });
});

const ANY_PASSAGE = await readKapiMart({ ref: reportedIn("shop").places[0] });

/** The server's answers to each read, the Fernwell fixtures. */
function serverAnswers(part: VenuePreviewPart): VenuePreviewAnswer {
  switch (part) {
    case "overview":
      return { overview: MAP_PENDING };
    case "reader":
      return { reader: READER_WITH_FIXES };
    case "decide":
      return { decide: DECIDE_VIEW };
    case "kept":
      return { kept: KEPT_RULES };
    case "passage":
      return { passage: JSON.stringify({ passage: ANY_PASSAGE }) };
  }
}

describe("the remote preview port", () => {
  it("reads through VenuePreview, naming a document by its path", async () => {
    const preview = vi
      .spyOn(api, "venuePreview")
      .mockImplementation(async (_tab, part) => serverAnswers(part));
    const port = remotePreviewPort("t9", "Mira Holt");
    await expect(port.overviewSummary()).resolves.toBe(MAP_PENDING);
    await expect(port.readerFile("docs/billing.md")).resolves.toBe(READER_WITH_FIXES);
    expect(preview).toHaveBeenLastCalledWith("t9", "reader", "docs/billing.md");
    await expect(port.decideView()).resolves.toBe(DECIDE_VIEW);
    await expect(port.keptRules?.()).resolves.toBe(KEPT_RULES);
    expect(Object.keys(port).sort()).toEqual([
      "actorName",
      "decideView",
      "keptRules",
      "overviewSummary",
      "passage",
      "readerFile",
    ]);
    vi.restoreAllMocks();
  });

  it("reads a passage from the server, and says when its place is gone", async () => {
    const request = { ref: reportedIn("shop").places[0] };
    const shop = await readKapiMart(request);
    const gone = { code: "not_found", field: "block", message: "no such block" };
    const preview = vi
      .spyOn(api, "venuePreview")
      .mockResolvedValueOnce({ passage: JSON.stringify({ passage: shop }) })
      .mockResolvedValueOnce({ passage: JSON.stringify({ error: gone }) })
      .mockResolvedValueOnce({ passage: "{}" });
    const port = remotePreviewPort("t9");
    await expect(port.passage(request)).resolves.toEqual(shop);
    expect(preview).toHaveBeenCalledWith("t9", "passage", JSON.stringify(request));
    const refused = port.passage(request);
    await expect(refused).rejects.toBeInstanceOf(PassageRefused);
    await expect(refused).rejects.toMatchObject({ refusal: gone });
    await expect(port.passage(request)).rejects.toThrow("no passage was returned");
    vi.restoreAllMocks();
  });

  it("shows the server's member names, and the signed-in name for a person it leaves unnamed", () => {
    const port = remotePreviewPort("t9", "Mira Holt");
    expect(port.actorName?.({ kind: "person", name: "ada" })).toBe("ada");
    expect(port.actorName?.({ kind: "person" })).toBe("Mira Holt");
    expect(port.actorName?.({ kind: "agent", name: "claude-code" })).toBe("claude-code");
    // KAPI_SERVER_TOKEN stores no name: the screens then draw "you".
    expect(remotePreviewPort("t9").actorName?.({ kind: "person" })).toBeUndefined();
  });

  it("rejects a refused read with the refusal as it came", async () => {
    vi.spyOn(api, "venuePreview").mockResolvedValue({
      refusal: { status: 403, message: "insufficient project permissions", action: "open" },
    });
    const read = remotePreviewPort("t9").overviewSummary();
    await expect(read).rejects.toBeInstanceOf(PreviewRefusalError);
    await expect(read).rejects.toMatchObject({
      refusal: { status: 403, message: "insufficient project permissions", action: "open" },
    });
    vi.restoreAllMocks();
  });
});

describe("the connected preview", () => {
  /** Open Preview on the connected Share page, with no port given. */
  async function openConnected(view = VENUE_SIGNED_IN_VIEW) {
    render(<SharePanel tabID="t1" projectName="Fernwell" view={view} />);
    await userEvent.click(screen.getByRole("button", { name: "Preview" }));
    return screen.findByRole("dialog");
  }

  it("reads the server, says so, and names who kept each rule", async () => {
    const preview = vi
      .spyOn(api, "venuePreview")
      .mockImplementation(async (_tab, part) => serverAnswers(part));
    const local = vi.spyOn(api, "overviewSummary");
    const sheet = await openConnected();
    expect(within(sheet).getByText("As Bowrain shows it")).toBeInTheDocument();
    await within(sheet).findByRole("heading", { name: "Fernwell" });
    expect(preview).toHaveBeenCalledWith("t1", "overview", "");
    expect(local).not.toHaveBeenCalled();
    await userEvent.click(within(sheet).getByRole("tab", { name: "Rules" }));
    const kept = await within(sheet).findByRole("region", { name: "Kept by" });
    const rows = within(kept).getAllByRole("listitem");
    expect(rows[0].querySelector("[data-slot='kept-by']")).toHaveTextContent(/Mira Holt$/);
    expect(rows[1].querySelector("[data-slot='kept-by']")).toHaveTextContent(/ada$/);
    expect(within(kept).queryByText(/you$/)).toBeNull();
    expectNoAction(sheet);
    vi.restoreAllMocks();
  });

  it("draws an unnamed keeper as you when the sign-in stores no name", async () => {
    vi.spyOn(api, "venuePreview").mockImplementation(async (_tab, part) => serverAnswers(part));
    const sheet = await openConnected({ ...VENUE_SIGNED_IN_VIEW, signed_in_as: undefined });
    await userEvent.click(within(sheet).getByRole("tab", { name: "Rules" }));
    const kept = await within(sheet).findByRole("region", { name: "Kept by" });
    const rows = within(kept).getAllByRole("listitem");
    expect(rows[0].querySelector("[data-slot='kept-by']")).toHaveTextContent(/you$/);
    expect(rows[1].querySelector("[data-slot='kept-by']")).toHaveTextContent(/ada$/);
    vi.restoreAllMocks();
  });

  it("draws a permission refusal in the body, in the server's words, with Open Bowrain", async () => {
    vi.spyOn(api, "venuePreview").mockResolvedValue({
      refusal: { status: 403, message: "insufficient project permissions", action: "open" },
    });
    const sheet = await openConnected();
    const body = await within(sheet).findByRole("alert");
    expect(body).toHaveTextContent("insufficient project permissions");
    expect(body).toHaveTextContent("HTTP 403");
    expect(within(body).getByRole("link", { name: /Open Bowrain/ })).toHaveAttribute(
      "href",
      "https://app.bowrain.cloud/acme/help",
    );
    expect(within(sheet).queryByRole("tab", { name: "Home" })).toBeNull();
    vi.restoreAllMocks();
  });

  it("draws a sign-in the server does not take with the command that signs in", async () => {
    vi.spyOn(api, "venuePreview").mockResolvedValue({
      refusal: { status: 401, message: "invalid token", action: "sign_in" },
    });
    const sheet = await openConnected();
    const body = await within(sheet).findByRole("alert");
    expect(body).toHaveTextContent("invalid token");
    expect(body).toHaveTextContent("Sign in");
    expect(body.querySelector("[data-slot='venue-preview-sign-in']")).toHaveTextContent(
      "kapi auth login --server https://app.bowrain.cloud",
    );
    expect(within(body).queryByRole("link", { name: /Open Bowrain/ })).toBeNull();
    vi.restoreAllMocks();
  });

  it("names the server when this Mac holds no sign-in for it", async () => {
    vi.spyOn(api, "venuePreview").mockResolvedValue({
      refusal: { status: 0, action: "sign_in" },
    });
    const sheet = await openConnected();
    const body = await within(sheet).findByRole("alert");
    expect(body).toHaveTextContent("Not signed in to app.bowrain.cloud");
    expect(body).not.toHaveTextContent("HTTP");
    vi.restoreAllMocks();
  });

  it("draws a refusal in place of the document, with Back to the Overview", async () => {
    vi.spyOn(api, "venuePreview").mockImplementation(async (_tab, part) =>
      part === "passage"
        ? { refusal: { status: 404, message: "no such item", action: "open" } }
        : serverAnswers(part),
    );
    const sheet = await openConnected();
    await openDocument(sheet);
    const body = await within(sheet).findByRole("alert");
    expect(body).toHaveTextContent("no such item");
    expect(within(sheet).getByRole("tab", { name: "Home" })).toBeInTheDocument();
    await userEvent.click(within(body).getByRole("button", { name: /Back/ }));
    await within(sheet).findByRole("heading", { name: "Fernwell" });
    expect(within(sheet).queryByRole("alert")).toBeNull();
    vi.restoreAllMocks();
  });

  it("previews a connected project with no sign-in from this Mac, naming the server", async () => {
    const preview = vi.spyOn(api, "venuePreview");
    render(
      <SharePanel
        tabID="t1"
        projectName="Fernwell"
        view={VENUE_VIEW}
        previewPort={fernwellPort()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Preview" }));
    const sheet = await screen.findByRole("dialog");
    expect(within(sheet).getByText("As this Mac shows it")).toBeInTheDocument();
    expect(within(sheet).getByText("Not signed in to app.bowrain.cloud")).toBeInTheDocument();
    expect(sheet.querySelector("[data-slot='venue-preview-sign-in']")).toHaveTextContent(
      "kapi auth login --server https://app.bowrain.cloud",
    );
    await within(sheet).findByRole("heading", { name: "Fernwell" });
    expect(preview).not.toHaveBeenCalled();
    vi.restoreAllMocks();
  });

  it("names no server on a signed-in preview", async () => {
    vi.spyOn(api, "venuePreview").mockImplementation(async (_tab, part) => serverAnswers(part));
    const sheet = await openConnected();
    expect(within(sheet).queryByText(/^Not signed in/)).toBeNull();
    vi.restoreAllMocks();
  });
});
