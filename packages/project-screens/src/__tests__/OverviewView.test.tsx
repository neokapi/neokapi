// @vitest-environment jsdom
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { FilesList, type FilesListProps } from "../FilesList";
import { OverviewSteps, type OverviewStepsProps } from "../OverviewSteps";
import { OverviewView, decideRowKey, type OverviewViewProps } from "../OverviewView";
import type { ScreenTarget } from "../port";
import {
  MAP_ALL_KEPT,
  MAP_EMPTY,
  MAP_PARTLY_READ,
  MAP_PENDING,
  MAP_SOURCE_ONLY_UNCHECKED,
  MAP_SUGGESTED_ONLY,
} from "../stories/fixtures";
import type { OverviewSummary } from "../types";

function renderView(summary: OverviewSummary, over: Partial<OverviewViewProps> = {}) {
  const props = {
    projectName: "Fernwell",
    summary,
    navigate: vi.fn<(target: ScreenTarget) => void>(),
    ...over,
  };
  render(<OverviewView {...props} />);
  return props;
}

/** The counts as assistive technology reads them, in order. */
const counts = () =>
  Array.from(document.querySelectorAll('[data-slot="overview-counts"] [data-slot="stat"]')).map(
    (li) => li.querySelector(".sr-only")?.textContent,
  );

describe("the Overview", () => {
  it("shows the four counts, with findings the only one in the warning ink", () => {
    renderView(MAP_PENDING);
    expect(counts()).toEqual(["4 files", "251 blocks", "23 rules", "4 findings"]);
    const tones = Array.from(document.querySelectorAll('[data-slot="stat"]')).map((li) =>
      li.getAttribute("data-tone"),
    );
    expect(tones).toEqual(["default", "default", "default", "warning"]);
  });

  it("draws no findings in the warning ink when there are none, and says when none ran", () => {
    renderView(MAP_ALL_KEPT);
    expect(document.querySelector('[data-slot="stat"][data-tone="warning"]')).toBeNull();
    renderView(MAP_SOURCE_ONLY_UNCHECKED);
    const unchecked = document.querySelectorAll('[data-slot="overview-counts"]')[1];
    expect(unchecked.querySelector('[data-tone="muted"]')).not.toBeNull();
  });

  it("names when kapi read the files, and no count the files count already gives", () => {
    renderView(MAP_PENDING);
    const read = document.querySelector('[data-slot="overview-read"]')?.textContent ?? "";
    expect(read).toMatch(/^Last read /);
    expect(read).not.toMatch(/\d+ files?/);
  });

  it("names how many files kapi read when that differs from the files count", () => {
    renderView(MAP_PARTLY_READ);
    expect(document.querySelector('[data-slot="overview-read"]')?.textContent).toMatch(
      /^Last read 3 files /,
    );
  });

  it("leaves the line out before the first read when the counts agree", () => {
    renderView({ ...MAP_ALL_KEPT, read_at: undefined });
    expect(document.querySelector('[data-slot="overview-read"]')).toBeNull();
  });

  it("lists each suggestion with its kind mark and evidence, and the row opens it", async () => {
    const { navigate } = renderView(MAP_PENDING);
    const rows = document.querySelectorAll('[data-slot="overview-suggestion"]');
    expect(rows).toHaveLength(MAP_PENDING.suggestions.length);
    const kinds = Array.from(rows).map((r) =>
      r.querySelector('[data-slot="kind-icon"]')?.getAttribute("data-kind"),
    );
    expect(kinds).toEqual(["conflict", "name", "name", "word", "note"]);
    expect(rows[1].textContent).toContain("1 block · 1 file");

    await userEvent.click(
      rows[1].querySelector('[data-slot="overview-suggestion-decide"]') as HTMLElement,
    );
    expect(navigate).toHaveBeenCalledWith({
      kind: "rules",
      row: decideRowKey(MAP_PENDING.suggestions[1]),
    });
    expect(decideRowKey(MAP_PENDING.suggestions[0])).toBe(
      `conflict:${MAP_PENDING.suggestions[0].item.id}`,
    );
  });

  it("shows kapi suggests only when disagreements make it differ from Decide", () => {
    renderView(MAP_SUGGESTED_ONLY);
    expect(screen.getByRole("button", { name: "Decide 4" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /kapi suggests/ })).not.toBeInTheDocument();
  });

  it("offers Decide with the count awaiting, once", async () => {
    const { navigate } = renderView(MAP_PENDING);
    await userEvent.click(screen.getByRole("button", { name: "Decide 5" }));
    expect(navigate).toHaveBeenLastCalledWith({ kind: "rules" });
    expect(screen.queryByRole("button", { name: /kapi suggests/ })).not.toBeInTheDocument();
  });

  it("sends each count to the place that holds what it counts", async () => {
    const { navigate } = renderView(MAP_PENDING);
    await userEvent.click(screen.getByRole("button", { name: "4 findings" }));
    expect(navigate).toHaveBeenCalledWith({ kind: "checks" });
    await userEvent.click(screen.getByRole("button", { name: "23 rules" }));
    expect(navigate).toHaveBeenCalledWith({ kind: "kept" });
    await userEvent.click(screen.getByRole("button", { name: "251 blocks" }));
    expect(navigate).toHaveBeenCalledWith({ kind: "blocks" });
  });

  it("lists the files with their blocks and findings, and the row opens one", async () => {
    const { navigate } = renderView(MAP_PENDING);
    const rows = document.querySelectorAll('[data-slot="overview-file"]');
    expect(Array.from(rows).map((r) => r.getAttribute("data-path"))).toEqual(
      MAP_PENDING.file_rows.map((f) => f.relative),
    );
    expect(rows[0].textContent).not.toContain("markdown");
    expect(rows[0].textContent).toContain("billing.md");
    expect(rows[0].textContent).toContain("42 blocks");
    expect(rows[0].textContent).toContain("3 findings");
    expect(rows[2].querySelector('[data-slot="overview-file-findings"]')).toBeNull();

    await userEvent.click(rows[1].querySelector('[data-slot="overview-file-open"]') as HTMLElement);
    expect(navigate).toHaveBeenCalledWith({
      kind: "reader",
      path: MAP_PENDING.file_rows[1].relative,
    });
  });

  it("says in one line when nobody has suggested anything, and leads to an assistant", async () => {
    const { navigate } = renderView(MAP_ALL_KEPT);
    const empty = document.querySelector('[data-slot="overview-suggestions-empty"]') as HTMLElement;
    expect(empty).toHaveTextContent("No suggestions yet.");
    expect(empty.textContent?.match(/Connect an assistant/g)).toHaveLength(1);
    expect(screen.queryByRole("button", { name: /^Decide/ })).not.toBeInTheDocument();
    await userEvent.click(within(empty).getByRole("button", { name: "Connect an assistant" }));
    expect(navigate).toHaveBeenCalledWith({ kind: "connect-assistant" });
  });
});

describe("the Overview a host acts on only in part", () => {
  it("hides each button whose target the host does not open", () => {
    renderView(MAP_PENDING, { canNavigate: () => false });
    expect(screen.queryByRole("button", { name: /^Decide/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /kapi suggests/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "Open" })).toBeNull();
    expect(screen.queryByRole("button", { name: "23 rules" })).toBeNull();
    expect(counts()).toEqual(["4 files", "251 blocks", "23 rules", "4 findings"]);
  });

  it("leads an empty list to no assistant when the host connects none", () => {
    renderView(MAP_ALL_KEPT, { canNavigate: (target) => target.kind !== "connect-assistant" });
    const empty = document.querySelector('[data-slot="overview-suggestions-empty"]') as HTMLElement;
    expect(within(empty).queryByRole("button")).toBeNull();
  });
});

describe("the files of a project", () => {
  function renderFiles(rows: OverviewSummary["file_rows"], over: Partial<FilesListProps> = {}) {
    const props = {
      rows,
      navigate: vi.fn<(target: ScreenTarget) => void>(),
      onPreviewFile: vi.fn(),
      addFiles: <button type="button">Add files</button>,
      ...over,
    };
    render(<FilesList {...props} />);
    return props;
  }
  const openFirst = () =>
    userEvent.click(document.querySelector<HTMLElement>('[data-slot="overview-file-open"]')!);

  it("previews a file the block cache holds no blocks for", async () => {
    const unread = { ...MAP_PENDING.file_rows[0], blocks: 0 };
    const { navigate, onPreviewFile } = renderFiles([unread]);
    await openFirst();
    expect(onPreviewFile).toHaveBeenCalledWith(unread);
    expect(navigate).not.toHaveBeenCalled();
  });

  it("previews a file when the host opens no document", async () => {
    const { onPreviewFile, navigate } = renderFiles(MAP_PENDING.file_rows, {
      canNavigate: (target) => target.kind !== "reader",
    });
    await openFirst();
    expect(onPreviewFile).toHaveBeenCalledWith(MAP_PENDING.file_rows[0]);
    expect(navigate).not.toHaveBeenCalled();
  });

  it("draws the host's add-files action in a project with none", () => {
    renderFiles([]);
    expect(screen.getByText("No content files yet")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add files" })).toBeInTheDocument();
  });

  it("leads a project waiting to be set up to the page that sets it up", async () => {
    const { navigate } = renderFiles([], { setupPending: true });
    expect(screen.queryByRole("button", { name: "Add files" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Set up the project" }));
    expect(navigate).toHaveBeenCalledWith({ kind: "setup" });
  });
});

describe("the first steps", () => {
  const steps: OverviewSummary["steps"] = [
    { id: "decide", done: false, count: 3 },
    { id: "check", done: true },
    { id: "fix", done: false, count: 3881 },
    { id: "connect", done: true },
    { id: "share", done: false },
  ];

  function renderSteps(over: Partial<OverviewStepsProps> = {}) {
    const props = {
      steps: steps!,
      onRun: vi.fn(),
      navigate: vi.fn<(target: ScreenTarget) => void>(),
      ...over,
    };
    render(<OverviewSteps {...props} />);
    return props;
  }

  it("draws none on the Overview of a project that is set up", () => {
    renderView(MAP_PENDING);
    expect(document.querySelector('[data-slot="overview-steps"]')).toBeNull();
    renderView({ ...MAP_PENDING, steps });
    expect(document.querySelector('[data-slot="overview-steps"]')).not.toBeNull();
  });

  it("lists each step with what it has left and how many are done", () => {
    renderSteps();
    const section = within(document.querySelector<HTMLElement>('[data-slot="overview-steps"]')!);
    expect(section.getByText("2 of 5")).toBeTruthy();
    expect(section.getByText("3 waiting")).toBeTruthy();
    expect(section.getByText("3,881 failing")).toBeTruthy();
    // A done step leads nowhere; an open one opens the place that does it.
    const acts = Array.from(document.querySelectorAll('[data-slot="overview-step-act"]')).map((b) =>
      b.closest("li")?.getAttribute("data-step"),
    );
    expect(acts).toEqual(["decide", "fix", "share"]);
  });

  it("opens the place each open step leads to, and runs the checks for the check step", async () => {
    const props = renderSteps({
      steps: steps!.map((s) => (s.id === "check" ? { ...s, done: false } : s)),
    });
    const act = (id: string) =>
      document.querySelector<HTMLElement>(`[data-step="${id}"] [data-slot="overview-step-act"]`)!;
    await userEvent.click(act("decide"));
    await userEvent.click(act("fix"));
    await userEvent.click(act("share"));
    expect(vi.mocked(props.navigate).mock.calls.map(([target]) => target)).toEqual([
      { kind: "rules" },
      { kind: "checks" },
      { kind: "share" },
    ]);
    await userEvent.click(act("check"));
    expect(props.onRun).toHaveBeenCalledOnce();
  });

  it("draws no tick and no action for a decision when nothing waits yet", () => {
    renderSteps({ steps: [{ id: "decide", done: false }] });
    expect(document.querySelector('[data-slot="overview-steps-done"]')).toHaveTextContent("0 of 1");
    expect(document.querySelector('[data-slot="overview-step-act"]')).toBeNull();
  });

  it("hides a step's action when the host does not open its place", () => {
    renderSteps({ canNavigate: (target) => target.kind !== "share" });
    expect(
      document.querySelector('[data-step="share"] [data-slot="overview-step-act"]'),
    ).toBeNull();
  });

  it("dismisses, and starts the host's tour from Guide", async () => {
    const { onDismiss, onGuide } = renderSteps({ onDismiss: vi.fn(), onGuide: vi.fn() });
    await userEvent.click(screen.getByRole("button", { name: "Guide" }));
    expect(onGuide).toHaveBeenCalledOnce();
    await userEvent.click(screen.getByRole("button", { name: "Dismiss first steps" }));
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it("offers neither when the host has none", () => {
    renderSteps();
    expect(screen.queryByRole("button", { name: "Guide" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Dismiss first steps" })).toBeNull();
  });
});
