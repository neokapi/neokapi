import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import userEvent from "@testing-library/user-event";
import { render, screen, waitFor, within } from "./testUtils";

import {
  BOWRAIN_ABOUT_URL,
  BOWRAIN_SHARE_COMMAND,
  SharePanel,
  lastSegments,
  reachedRungs,
  venueLink,
  venueParts,
  venueProject,
} from "../components/SharePanel";
import { api } from "../hooks/useApi";
import {
  VENUE_NEVER_SYNCED_VIEW,
  VENUE_PUSHES_WAITING_VIEW,
  VENUE_UNREACHABLE,
  VENUE_UNREACHABLE_VIEW,
  VENUE_VIEW,
  CONTACTED,
  LOCAL_VIEW,
  LOCAL_VIEW_WITH_PLUGIN,
  SYNC_ERROR,
  SYNC_RESULT,
  BROKEN_PLACE_ERROR,
  BROKEN_PLACE_VIEW,
} from "../stories/fixtures/sharing";
import type { ShareRungID } from "../types/api";

afterEach(() => {
  vi.restoreAllMocks();
});

/** The list item for one rung. */
const rung = (name: ShareRungID) =>
  document.querySelector<HTMLElement>(`[data-slot='share-rung'][data-rung='${name}']`)!;

/** The rungs, nearest first, by name. */
const names = () =>
  Array.from(document.querySelectorAll<HTMLElement>("[data-slot='share-rung']")).map(
    (el) => el.querySelector("p")?.textContent,
  );

/** The rung the list marks as the one the project stands on. */
const marked = () =>
  Array.from(document.querySelectorAll<HTMLElement>("[data-slot='share-rung'][data-current]")).map(
    (el) => el.dataset.rung,
  );

const reach = (name: ShareRungID) =>
  rung(name).querySelector("[data-slot='share-reach']")?.textContent ?? "";
const slot = (name: string, within: HTMLElement = document.body) =>
  within.querySelector<HTMLElement>(`[data-slot='${name}']`);

/** The facts under a rung, as label and value. */
const facts = (name: ShareRungID) => {
  const dts = Array.from(rung(name).querySelectorAll("dt"));
  return Object.fromEntries(dts.map((dt) => [dt.textContent, dt.nextElementSibling?.textContent]));
};

/** The buttons drawn in the page's primary colour, anywhere in the panel. */
const primaries = () =>
  Array.from(
    document.querySelectorAll<HTMLElement>(
      "[data-slot='share-panel'] :is(button, a)[data-variant='default']",
    ),
  ).map((b) => b.textContent);

/** The last contact as Bowrain's rung draws it. */
const contactTime = () => {
  const time = rung("server").querySelector("time");
  expect(time).toHaveAttribute("dateTime", CONTACTED);
  return time?.textContent ?? "";
};

describe("the rungs a project has reached", () => {
  it("are this Mac always, and Bowrain's once connected", () => {
    expect(reachedRungs(LOCAL_VIEW)).toEqual({ machine: true, server: false });
    expect(reachedRungs(VENUE_VIEW)).toEqual({ machine: true, server: true });
  });

  it("names a Bowrain project by its URL's path", () => {
    expect(venueProject("https://app.bowrain.cloud/acme/help")).toBe("acme/help");
    expect(venueProject("https://app.bowrain.cloud/")).toBe("");
    expect(venueProject(undefined)).toBe("");
    expect(venueParts("https://app.bowrain.cloud/acme/help")).toEqual({
      workspace: "acme",
      project: "help",
    });
    expect(venueParts("https://app.bowrain.cloud/projects/help")).toEqual({ project: "help" });
  });

  it("opens a Bowrain URL only over http or https, on the host the recipe names", () => {
    const host = "app.bowrain.cloud";
    expect(venueLink({ venue_url: "https://app.bowrain.cloud/acme/help", venue_host: host })).toBe(
      "https://app.bowrain.cloud/acme/help",
    );
    expect(
      venueLink({ venue_url: "http://localhost:8080/acme/help", venue_host: "localhost:8080" }),
    ).toBe("http://localhost:8080/acme/help");
    expect(venueLink({ venue_url: "javascript:alert(1)", venue_host: host })).toBeNull();
    expect(venueLink({ venue_url: "file:///etc/passwd", venue_host: host })).toBeNull();
    expect(venueLink({ venue_url: "data:text/html,<p>hi</p>", venue_host: host })).toBeNull();
    expect(
      venueLink({ venue_url: "https://elsewhere.example/acme/help", venue_host: host }),
    ).toBeNull();
    expect(venueLink({ venue_url: "not a url", venue_host: host })).toBeNull();
    expect(venueLink({ venue_url: undefined, venue_host: host })).toBeNull();
  });

  it("shows a path by its last segments", () => {
    expect(lastSegments("/fakehome/.local/share/kapi/workspaces/default", 2)).toBe(
      "workspaces/default",
    );
    expect(lastSegments("C:\\Users\\me\\kapi\\workspaces\\default\\", 2)).toBe(
      "workspaces/default",
    );
  });
});

describe("the Share page", () => {
  it("is titled Sharing and lists two rungs", () => {
    render(<SharePanel tabID="t1" projectName="Fernwell" view={LOCAL_VIEW} />);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Sharing");
    const ladder = screen.getByRole("list", { name: "How far your rules reach" });
    expect(ladder.dataset.slot).toBe("share-ladder");
    expect(within(ladder).getAllByRole("listitem")).toHaveLength(2);
    expect(names()).toEqual(["On this Mac", "Managed on Bowrain"]);
    expect(screen.queryByText(/kapi context sync/)).toBeNull();
  });

  it("names what each rung changes for the person", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW} />);
    expect(reach("machine")).toBe("Your rules, your assistants");
    expect(reach("server")).toBe("A team queue, who kept what, the same screens in a browser");
  });

  it("on this Mac: the first rung current, with the workspace and no button of its own", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW} />);
    expect(marked()).toEqual(["machine"]);
    expect(rung("machine")).toHaveAttribute("aria-current", "step");
    expect(slot("share-current", rung("machine"))?.textContent).toBe("Current");
    expect(slot("share-workspace", rung("machine"))?.textContent).toBe("workspaces/default");
    expect(within(rung("machine")).queryByRole("button")).toBeNull();
    expect(primaries()).toEqual([]);
  });

  it("with a kapi.yaml kapi cannot read: the first rung and the error", () => {
    render(<SharePanel tabID="t1" view={BROKEN_PLACE_VIEW} />);
    expect(marked()).toEqual(["machine"]);
    expect(within(rung("machine")).getByText("kapi.yaml could not be read.")).toBeInTheDocument();
    expect(slot("share-view-error", rung("machine"))?.textContent).toBe(BROKEN_PLACE_ERROR);
  });

  it("before Bowrain: Preview, About Bowrain and the command that connects it", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW} />);
    const bowrain = rung("server");
    expect(slot("share-bowrain-command", bowrain)?.textContent).toBe(BOWRAIN_SHARE_COMMAND);
    expect(slot("share-bowrain-plugin", bowrain)?.textContent).toBe(
      "Needs the kapi-bowrain plugin",
    );
    const about = within(bowrain).getByRole("link", { name: "About Bowrain" });
    expect(about).toHaveAttribute("href", BOWRAIN_ABOUT_URL);
    expect(about).toHaveAttribute("target", "_blank");
    expect(about).toHaveAttribute("rel", "noopener noreferrer");
    expect(
      within(bowrain)
        .getAllByRole("button")
        .map((b) => b.textContent?.trim()),
    ).toEqual(["Preview"]);
  });

  it("before Bowrain, with the plugin installed: the command alone", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW_WITH_PLUGIN} />);
    expect(slot("share-bowrain-command", rung("server"))).not.toBeNull();
    expect(slot("share-bowrain-plugin", rung("server"))).toBeNull();
  });

  it("managed on Bowrain: the second rung current, with the server, the rules, the last sync and the counts", () => {
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    expect(marked()).toEqual(["server"]);
    const bowrain = rung("server");
    expect(reach("server")).toBe(`12 rules · synced ${contactTime()}`);
    expect(slot("share-server", bowrain)?.textContent).toBe("app.bowrain.cloud");
    expect(slot("share-venue-workspace", bowrain)?.textContent).toBe("acme");
    expect(facts("server")).toEqual({
      Server: "app.bowrain.cloud",
      Workspace: "acme",
      "To push": "0",
      "To pull": "0",
    });
    expect(slot("share-bowrain-command")).toBeNull();
    // The workspace belongs to the first rung only while it is current.
    expect(slot("share-workspace")).toBeNull();
    const open = within(bowrain).getByRole("link", { name: "Open the project" });
    expect(open).toHaveAttribute("href", "https://app.bowrain.cloud/acme/help");
    expect(open).toHaveAttribute("target", "_blank");
    expect(open).toHaveAttribute("rel", "noopener noreferrer");
    expect(primaries()).toEqual(["Sync now"]);
  });

  it("with pushes waiting", () => {
    render(<SharePanel tabID="t1" view={VENUE_PUSHES_WAITING_VIEW} />);
    expect(facts("server")["To push"]).toBe("2");
    expect(facts("server")["To pull"]).toBe("0");
  });

  it("never synced from this Mac", () => {
    render(<SharePanel tabID="t1" view={VENUE_NEVER_SYNCED_VIEW} />);
    expect(reach("server")).toBe("12 rules · not synced from this Mac yet");
    expect(facts("server")["To push"]).toBe("4");
    expect(facts("server")["To pull"]).toBe("Known after the first sync");
  });

  it("one rule, and rules that could not be counted", () => {
    const { unmount } = render(<SharePanel tabID="t1" view={{ ...VENUE_VIEW, rules: 1 }} />);
    expect(reach("server")).toBe(`1 rule · synced ${contactTime()}`);
    unmount();
    render(<SharePanel tabID="t1" view={{ ...VENUE_VIEW, rules: undefined }} />);
    expect(reach("server")).toBe(`synced ${contactTime()}`);
  });

  it("with a server that could not be reached: says so once, with the time on the rung", () => {
    render(<SharePanel tabID="t1" view={VENUE_UNREACHABLE_VIEW} />);
    expect(reach("server")).toBe(`12 rules · synced ${contactTime()}`);
    expect(rung("server").querySelectorAll("time")).toHaveLength(1);
    expect(
      within(rung("server")).getByText("The server could not be reached."),
    ).toBeInTheDocument();
    expect(slot("share-status-error")?.textContent).toBe(VENUE_UNREACHABLE.status?.error);
    expect(primaries()).toEqual(["Sync now"]);
  });

  it("managed on Bowrain through a URL with another scheme: offers no link to open", () => {
    render(
      <SharePanel
        tabID="t1"
        view={{
          ...VENUE_VIEW,
          sharing: { ...VENUE_VIEW.sharing, venue_url: "javascript:alert(document.domain)" },
        }}
      />,
    );
    expect(slot("share-server", rung("server"))?.textContent).toBe("app.bowrain.cloud");
    expect(slot("share-open-bowrain")).toBeNull();
    expect(within(rung("server")).queryByRole("link")).toBeNull();
  });

  it("context-only: the rungs, and why sharing needs a checkout, with no button or command", () => {
    render(<SharePanel tabID="t1" view={LOCAL_VIEW} contextOnly />);
    expect(marked()).toEqual(["machine"]);
    expect(slot("share-needs-checkout")?.textContent).toBe(
      "Sharing is named in the project's kapi.yaml, so it needs a checkout of this project on this Mac.",
    );
    expect(screen.queryByRole("button")).toBeNull();
    expect(slot("share-bowrain-command")).toBeNull();
    expect(slot("share-bowrain-plugin")).toBeNull();
    expect(within(rung("server")).getByRole("link", { name: "About Bowrain" })).toBeInTheDocument();
  });
});

describe("Sync now", () => {
  it("calls the sync binding and shows what the sync did under the rung", async () => {
    const sync = vi.spyOn(api, "syncProjectContext").mockResolvedValue(SYNC_RESULT);
    render(<SharePanel tabID="t1" view={VENUE_PUSHES_WAITING_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));

    expect(sync).toHaveBeenCalledWith("t1");
    await waitFor(() =>
      expect(slot("share-sync-result", rung("server"))?.textContent).toBe(
        "Pulled 3, pushed 2, rules files written",
      ),
    );
  });

  it("leaves out the rules files when the sync wrote none", async () => {
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      rules_files: { files: [{ path: "AGENTS.md", action: "unchanged" }] },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(slot("share-sync-result")?.textContent).toBe("Pulled 3, pushed 2"));
  });

  it("names the rules whose answer a reviewer has to look at", async () => {
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      push: { ...SYNC_RESULT.push!, left_to_review: ['"use", not "boat"', "ship"] },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() =>
      expect(slot("share-sync-left-to-review")?.textContent).toBe(
        'Saved as a suggestion. A reviewer decides the change already proposed to: "use", not "boat"; ship',
      ),
    );
  });

  it("names the terms outside the region the person manages", async () => {
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      push: { ...SYNC_RESULT.push!, outside_region: ["boat", "ship"] },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() =>
      expect(slot("share-sync-outside-region")?.textContent).toBe(
        "Saved as a suggestion, because these terms are outside the region you manage: boat; ship",
      ),
    );
    expect(slot("share-sync-left-to-review")).toBeNull();
  });

  it("names what took effect because nobody else can approve it", async () => {
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      push: { ...SYNC_RESULT.push!, in_effect: ["boat", "ship"] },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() =>
      expect(slot("share-sync-in-effect")?.textContent).toBe(
        "In effect without a review, because you own the workspace and nobody else can approve this: boat; ship",
      ),
    );
  });

  it("says what applies until a waiting change is approved", async () => {
    const complaints = vi.spyOn(console, "error").mockImplementation(() => {});
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      pull: {
        ...SYNC_RESULT.pull!,
        waiting: [
          { kind: "term", name: "utilize", change: "added" },
          { kind: "term", name: "boat", change: "changed" },
          { kind: "term", name: "ship", change: "removed" },
          { kind: "term", name: "ship", change: "added" },
          { kind: "voice", name: "House", change: "added" },
          { kind: "voice", name: "Harbour", change: "changed" },
        ],
      },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() => expect(slot("share-sync-waiting")).not.toBeNull());
    expect(slot("share-sync-waiting")!.querySelector("p")?.textContent).toBe(
      "These changes wait for approval. Until then:",
    );
    expect(
      Array.from(slot("share-sync-waiting")!.querySelectorAll("li")).map((li) => li.textContent),
    ).toEqual([
      "utilize is a suggestion, and a check doesn't fail on it",
      "boat applies in its old wording",
      "ship still applies",
      "ship is a suggestion, and a check doesn't fail on it",
      "House doesn't apply",
      "Harbour applies in its old version",
    ]);
    expect(complaints, "two changes may have the same name").not.toHaveBeenCalled();
  });

  it("names what the pull passed over", async () => {
    vi.spyOn(api, "syncProjectContext").mockResolvedValue({
      ...SYNC_RESULT,
      pull: { ...SYNC_RESULT.pull!, passed_over: ["log/w1/a.jsonl"] },
    });
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));
    await waitFor(() =>
      expect(slot("share-sync-passed-over")?.textContent).toBe(
        'Passed over, not read: "log/w1/a.jsonl"',
      ),
    );
  });

  it("shows the error exactly as the backend returned it", async () => {
    vi.spyOn(api, "syncProjectContext").mockRejectedValue(new Error(SYNC_ERROR));
    render(<SharePanel tabID="t1" view={VENUE_VIEW} />);
    await userEvent.click(screen.getByRole("button", { name: "Sync now" }));

    const error = await screen.findByRole("alert");
    expect(error.textContent).toBe(SYNC_ERROR);
    expect(slot("share-sync-result")).toBeNull();
  });
});

describe("reading the backend", () => {
  it("reads the Share page when none is given", async () => {
    const read = vi.spyOn(api, "shareView").mockResolvedValue(VENUE_VIEW);
    render(<SharePanel tabID="t1" />);
    expect(read).toHaveBeenCalledWith("t1");
    await waitFor(() => expect(marked()).toEqual(["server"]));
  });
});
