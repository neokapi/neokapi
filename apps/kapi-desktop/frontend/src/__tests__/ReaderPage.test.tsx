import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within, waitFor } from "./testUtils";
import { qk } from "../lib/queryKeys";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, it, expect, vi } from "vite-plus/test";
import { ErrorProvider } from "../components/ErrorBanner";
import { ChecksPanel } from "../components/ChecksPanel";
import { DocumentsPage } from "../components/DocumentsPage";
import { ReaderPage } from "../components/ReaderPage";
import { api } from "../hooks/useApi";
import { readerTargetOf, readerView } from "../lib/screenTargets";
import {
  MAP_PENDING,
  READER_CLEAN,
  READER_REFUSED,
  READER_WITH_FIXES,
  READER_WITHOUT_FIXES,
} from "@neokapi/project-screens/fixtures";
import type { CheckRunResult, OverviewSummary } from "../types/api";

afterEach(() => {
  vi.restoreAllMocks();
});

function block(id: string): HTMLElement {
  const el = document.querySelector<HTMLElement>(
    `[data-slot="reader-block"][data-block-id="${id}"]`,
  );
  if (!el) throw new Error(`no block ${id}`);
  return el;
}

describe("the Reader", () => {
  it("draws each finding on its words, its row under the block, and the rules in the margin", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);

    expect(await screen.findByRole("heading", { name: "docs/billing.md" })).toBeInTheDocument();
    expect(screen.getByText("3 blocks · 3 findings")).toBeInTheDocument();

    const p2 = block("p2");
    const marks = p2.querySelectorAll('mark[data-overlay-type="finding"]');
    expect([...marks].map((m) => m.textContent)).toEqual(["Login", "utilize"]);
    expect(within(p2).getByText("Sign in, not Login")).toBeInTheDocument();
    expect(within(p2).getByText("use, not utilize")).toBeInTheDocument();
    // The placeholder is drawn as a chip, not dropped.
    expect(block("p3").textContent).toContain("Your credits reset on");
    expect(block("p3").querySelector('mark[data-overlay-type="finding"]')?.textContent).toBe(
      "absolutely delighted",
    );

    const margin = document.querySelector<HTMLElement>('[data-slot="reader-rules"]')!;
    const rules = [...margin.querySelectorAll('[data-slot="reader-rule"]')];
    expect(rules.map((r) => r.getAttribute("data-kind"))).toEqual([
      "tone",
      "word",
      "name",
      "word",
      "note",
      "word",
    ]);
    expect(within(margin).getByText("voice fernwell")).toBeInTheDocument();
    expect(within(margin).getByText("Sign in, not Login")).toBeInTheDocument();
    expect(within(margin).getByText("suggested")).toBeInTheDocument();
  });

  it("offers Fix only on a finding that has a fix", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    expect(within(block("p2")).getAllByRole("button", { name: "Fix" })).toHaveLength(2);
    expect(within(block("p3")).queryByRole("button", { name: "Fix" })).toBeNull();
    expect(within(block("p3")).getByText("Edit by hand")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Fix 2 in this file" })).toBeInTheDocument();
  });

  it("draws no Fix at all when no finding has one", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITHOUT_FIXES);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    expect(screen.queryByRole("button", { name: /^Fix/ })).toBeNull();
    expect(within(block("p3")).getAllByText("Edit by hand")).toHaveLength(2);
    expect(within(block("p3")).getByText("fr")).toBeInTheDocument();
  });

  it("applies one fix through the backend and draws the file it answers with", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    const after = {
      ...READER_WITH_FIXES,
      findings: 2,
      fixable: 1,
      blocks: READER_WITH_FIXES.blocks.map((b) =>
        b.id === "p2"
          ? {
              ...b,
              runs: [
                { text: "Sign in to see your invoices, then utilize the export to download them." },
              ],
              findings: b.findings
                .filter((f) => f.id !== "a1f0-1")
                .map((f) => ({
                  ...f,
                  position: {
                    kind: "range" as const,
                    start: { run: 0, offset: 35 },
                    end: { run: 0, offset: 42 },
                  },
                })),
            }
          : b,
      ),
    };
    const fix = vi.spyOn(api, "fixFinding").mockResolvedValue(after);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    await userEvent.click(within(block("p2")).getAllByRole("button", { name: "Fix" })[0]);
    expect(fix).toHaveBeenCalledWith("t1", "docs/billing.md", "a1f0-1");
    await waitFor(() => expect(block("p2").textContent).toContain("Sign in to see your invoices"));
    expect(within(block("p2")).queryByText("Sign in, not Login")).toBeNull();
    expect(within(block("p2")).getAllByRole("button", { name: "Fix" })).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Fix 1 in this file" })).toBeInTheDocument();
  });

  it("applies every fix in the file at once", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    const fixFile = vi.spyOn(api, "fixFile").mockResolvedValue(READER_CLEAN);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    await userEvent.click(screen.getByRole("button", { name: "Fix 2 in this file" }));
    expect(fixFile).toHaveBeenCalledWith("t1", "docs/billing.md");
    await waitFor(() => expect(screen.getByText("3 blocks · 0 findings")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: /^Fix/ })).toBeNull();
  });

  it("says why a refused fix did not apply, under its finding", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_REFUSED);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    const row = block("p2").querySelector<HTMLElement>(
      '[data-slot="reader-finding"][data-id="b2c3-1"]',
    )!;
    expect(within(row).getByRole("alert").textContent).toMatch(/^Not fixed: the edit introduces/);
  });

  it("draws a file with no findings with its blocks and the margin only", async () => {
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_CLEAN);
    render(<ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />);
    await screen.findByRole("heading", { name: "docs/billing.md" });

    expect(document.querySelectorAll('[data-slot="reader-finding"]')).toHaveLength(0);
    expect(document.querySelectorAll('mark[data-overlay-type="finding"]')).toHaveLength(0);
    expect(screen.queryByRole("button", { name: /^Fix/ })).toBeNull();
    expect(document.querySelectorAll('[data-slot="reader-rule"]')).toHaveLength(6);
  });

  it("names a file and a block in its view", () => {
    expect(readerTargetOf(readerView("docs/a:b.md", "p:2"))).toEqual({
      path: "docs/a:b.md",
      blockID: "p:2",
    });
    expect(readerTargetOf(readerView("docs/billing.md"))).toEqual({ path: "docs/billing.md" });
    expect(readerTargetOf("home:overview")).toBeNull();
  });

  it("keeps a fix's refusals when the file is read again", async () => {
    const read = vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    vi.spyOn(api, "fixFile").mockResolvedValue(READER_REFUSED);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <ReaderPage tabID="t1" path="docs/billing.md" onBack={vi.fn()} />
      </QueryClientProvider>,
    );
    await screen.findByRole("heading", { name: "docs/billing.md" });
    await userEvent.click(screen.getByRole("button", { name: "Fix 2 in this file" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/^Not fixed: the edit introduces/);

    // The file changing on disk reads it again, and that read names no refusal.
    await client.invalidateQueries({ queryKey: qk.readerFile("t1", "docs/billing.md") });
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("alert")).toHaveTextContent(/^Not fixed: the edit introduces/);
  });

  it("scrolls to the block it opened at once, not again after a fix", async () => {
    const scroll = vi.fn();
    const original = Element.prototype.scrollIntoView;
    Element.prototype.scrollIntoView = scroll;
    try {
      vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
      vi.spyOn(api, "fixFinding").mockResolvedValue({ ...READER_WITH_FIXES, fixable: 1 });
      render(<ReaderPage tabID="t1" path="docs/billing.md" focusBlockID="p2" onBack={vi.fn()} />);
      await screen.findByRole("heading", { name: "docs/billing.md" });
      await waitFor(() => expect(scroll).toHaveBeenCalledTimes(1));

      await userEvent.click(within(block("p2")).getAllByRole("button", { name: "Fix" })[0]);
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Fix 1 in this file" })).toBeInTheDocument(),
      );
      expect(scroll).toHaveBeenCalledTimes(1);
    } finally {
      Element.prototype.scrollIntoView = original;
    }
  });
});

/** Documents, Checks and the Reader, routed by address as ViewSwitch routes them. */
function Routed({
  summary,
  start,
  back = "content:documents",
}: {
  summary: OverviewSummary;
  start: string;
  back?: string;
}) {
  const [view, setView] = useState(start);
  const target = readerTargetOf(view);
  if (target) {
    return (
      <ReaderPage
        tabID="t1"
        path={target.path}
        focusBlockID={target.blockID}
        onBack={() => setView(back)}
      />
    );
  }
  if (view === "content:checks") {
    return (
      <ChecksPanel
        tabID="t1"
        onOpenReader={(path, blockID) => setView(readerView(path, blockID))}
      />
    );
  }
  return (
    <DocumentsPage
      tabID="t1"
      summary={summary}
      onNavigate={setView}
      onOpenReader={(path) => setView(readerView(path))}
    />
  );
}

describe("opening the Reader", () => {
  it("opens from a row of Documents", async () => {
    const read = vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    render(<Routed summary={MAP_PENDING} start="content:documents" />);
    const row = document.querySelector<HTMLElement>(
      '[data-slot="overview-file"][data-path="docs/billing.md"]',
    )!;
    await userEvent.click(row.querySelector('[data-slot="overview-file-open"]') as HTMLElement);
    expect(await screen.findByRole("heading", { name: "docs/billing.md" })).toBeInTheDocument();
    expect(read).toHaveBeenCalledWith("t1", "docs/billing.md");
  });

  it("leaves a file the block cache holds no blocks for to the preview", async () => {
    const read = vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    const unread: OverviewSummary = {
      ...MAP_PENDING,
      file_rows: MAP_PENDING.file_rows.map((f) =>
        f.relative === "docs/billing.md" ? { ...f, blocks: 0 } : f,
      ),
    };
    render(<Routed summary={unread} start="content:documents" />);
    const row = document.querySelector<HTMLElement>(
      '[data-slot="overview-file"][data-path="docs/billing.md"]',
    )!;
    await userEvent.click(row.querySelector('[data-slot="overview-file-open"]') as HTMLElement);
    // The preview sheet opens on the file; the Reader's page title does not.
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 1, name: "docs/billing.md" })).toBeNull();
    expect(read).not.toHaveBeenCalled();
  });

  it("opens from a finding on the Checks page, at its block", async () => {
    const last: CheckRunResult = {
      pass: false,
      verdict: "failed",
      score: 80,
      files: [
        {
          path: "/work/fernwell/docs/billing.md",
          findings: [
            {
              category: "vocabulary",
              fails: true,
              message: 'Forbidden term "utilize" found',
              block_id: "p3",
            },
          ],
        },
      ],
    };
    vi.spyOn(api, "lastProjectChecks").mockResolvedValue(last);
    const read = vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    render(
      <ErrorProvider>
        <Routed summary={MAP_PENDING} start="content:checks" />
      </ErrorProvider>,
    );
    await userEvent.click(await screen.findByTestId("finding-open-document"));
    expect(await screen.findByRole("heading", { name: "docs/billing.md" })).toBeInTheDocument();
    expect(read).toHaveBeenCalledWith("t1", "/work/fernwell/docs/billing.md");
    expect(block("p3").getAttribute("data-focused")).toBe("true");
  });

  it("goes back to the finding it opened from", async () => {
    vi.spyOn(api, "lastProjectChecks").mockResolvedValue({
      pass: false,
      verdict: "failed",
      score: 80,
      files: [
        {
          path: "/work/fernwell/docs/billing.md",
          findings: ["One", "Two", "Three"].map((message) => ({
            category: "vocabulary",
            fails: true,
            message,
            block_id: "p3",
          })),
        },
      ],
    });
    vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    render(
      <ErrorProvider>
        <Routed summary={MAP_PENDING} start="content:checks" back="content:checks" />
      </ErrorProvider>,
    );
    await userEvent.click((await screen.findAllByTestId("finding-row"))[1]);
    await userEvent.click(screen.getByTestId("finding-open-document"));
    await screen.findByRole("heading", { name: "docs/billing.md" });
    await userEvent.click(screen.getByRole("button", { name: /Back/ }));
    const rows = await screen.findAllByTestId("finding-row");
    expect(rows[1]).toHaveAttribute("aria-selected", "true");
  });

  it("opens a finding on a comment in the preview, which shows it by line", async () => {
    const last: CheckRunResult = {
      pass: false,
      verdict: "failed",
      score: 90,
      files: [
        {
          path: "/work/fernwell/config/app.yaml",
          findings: [
            {
              category: "comments",
              fails: true,
              message: 'Forbidden term "utilize" found',
              block_id: "c1",
              lines: { first: 1, last: 1 },
            },
          ],
        },
      ],
    };
    vi.spyOn(api, "lastProjectChecks").mockResolvedValue(last);
    const read = vi.spyOn(api, "readerFile").mockResolvedValue(READER_WITH_FIXES);
    const open = vi.fn();
    render(
      <ErrorProvider>
        <ChecksPanel tabID="t1" onOpenReader={open} />
      </ErrorProvider>,
    );
    await userEvent.click(await screen.findByTestId("finding-open-document"));
    expect(await screen.findByRole("dialog")).toBeInTheDocument();
    expect(open).not.toHaveBeenCalled();
    expect(read).not.toHaveBeenCalled();
  });
});
