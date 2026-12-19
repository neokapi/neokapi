/**
 * Integration tests for the governed review session: the flat cross-item queue
 * builds from the dashboard stats + block reads, the keyboard model moves and
 * decides, approve advances to the next pending block, and "Approve all
 * passing" clears the queue and reflects the auto-continue to delivery.
 */
import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { ReviewSession } from "../components/review/ReviewSession";
import { ApiProvider } from "../context/ApiContext";
import { WorkspaceProvider } from "../context/WorkspaceContext";
import type { ReviewQueueFilter } from "../components/review/reviewQueue";
import type { ChangeResult } from "@neokapi/contract-types";
import type { ContentChangeSet } from "@neokapi/editor";
import { createMockAdapter, type MockAdapter } from "../stories/mock-adapter";
import { sampleProject } from "../stories/fixtures";
import type {
  ApprovePassingRequest,
  BlockInfo,
  TargetEntry,
  TranslationDashboardStats,
  Workspace,
} from "../types/api";

const mockWorkspace: Workspace = {
  id: "ws-1",
  name: "Demo Workspace",
  slug: "demo",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
};

function block(id: string, source: string, target: TargetEntry): BlockInfo {
  return {
    id,
    source,
    source_coded: source,
    source_spans: [],
    targets: { "fr-FR": target },
    translatable: true,
    has_spans: false,
    properties: {},
  };
}

const blocks: BlockInfo[] = [
  block("b1", "Hello world", "Bonjour le monde"),
  block("b2", "Goodbye now", "Au revoir"),
  block("b3", "Settings", { text: "Réglages", status: "established" }),
];

function locale(over: Record<string, unknown>) {
  return {
    locale: "fr-FR",
    translated_blocks: 2,
    total_blocks: 3,
    translated_words: 0,
    total_words: 0,
    percentage: 66,
    approved_blocks: 0,
    failing_checks: 0,
    ...over,
  };
}

const stats: TranslationDashboardStats = {
  locale_stats: [locale({})],
  item_stats: [
    {
      item_name: "messages.json",
      item_id: "itm-msg1",
      format: "json",
      collection_id: "coll-default",
      block_count: 3,
      word_count: 0,
      locales: [locale({})],
    },
  ],
  collection_stats: [],
  total_blocks: 3,
  translatable_blocks: 3,
  total_source_words: 0,
};

function renderSession(
  dashboardStats: TranslationDashboardStats = stats,
  prepare?: (adapter: MockAdapter) => void,
  opts?: { initialFilter?: ReviewQueueFilter; blocks?: BlockInfo[] },
): { adapter: MockAdapter } {
  const adapter = createMockAdapter(opts?.blocks ?? blocks);
  prepare?.(adapter);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ApiProvider adapter={adapter}>
        <WorkspaceProvider initialWorkspace={mockWorkspace}>
          <ReviewSession
            project={sampleProject}
            dashboardStats={dashboardStats}
            stream="main"
            initialFilter={opts?.initialFilter}
          />
        </WorkspaceProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { adapter };
}

/** The result of a change set refused while a push is applied to the stream. */
const busy = (set: ContentChangeSet): ChangeResult => ({
  schema: "kapi.change-result/v1",
  status: "refused",
  record: null,
  docs: [],
  ops: set.ops.map((op, i) => ({
    i,
    op: op.op,
    status: "refused",
    error: { code: "busy", message: "a push is being applied to this stream" },
  })),
});

const e1 = "itm-msg1::b1::fr-FR";
const e2 = "itm-msg1::b2::fr-FR";

async function waitForQueue() {
  await waitFor(() => expect(screen.getByTestId(`queue-row-${e1}`)).toBeInTheDocument());
}

describe("ReviewSession", () => {
  it("builds the flat pending queue from stats + blocks (reviewed block excluded)", async () => {
    renderSession();
    await waitForQueue();
    // b1, b2 pending; b3 is reviewed → not in the queue.
    expect(screen.getByTestId(`queue-row-${e2}`)).toBeInTheDocument();
    expect(screen.queryByTestId("queue-row-itm-msg1::b3::fr-FR")).not.toBeInTheDocument();
    expect(screen.getByTestId("review-pending-count").textContent).toContain("2 pending");
    expect(screen.getByTestId("reviewer-position").textContent).toContain("1 of 2");
  });

  it("moves between blocks with the j/k keyboard model", async () => {
    const user = userEvent.setup();
    renderSession();
    await waitForQueue();
    expect(screen.getByTestId("reviewer-position").textContent).toContain("1 of 2");
    await user.keyboard("j");
    await waitFor(() =>
      expect(screen.getByTestId("reviewer-position").textContent).toContain("2 of 2"),
    );
    await user.keyboard("k");
    await waitFor(() =>
      expect(screen.getByTestId("reviewer-position").textContent).toContain("1 of 2"),
    );
  });

  it("puts the decision at the trailing edge, Reject then Approve", async () => {
    renderSession();
    await waitForQueue();
    const decisions = screen.getByTestId("reviewer-decisions");
    expect(Array.from(decisions.children, (b) => b.getAttribute("data-testid"))).toEqual([
      "reviewer-reject",
      "reviewer-approve",
    ]);
    expect(decisions.parentElement?.lastElementChild).toBe(decisions);
    expect(decisions.parentElement?.firstElementChild).toBe(
      screen.getByTestId("reviewer-key-hints"),
    );
  });

  it("approve sends a decision and advances to the next pending block", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession();
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-approve"));

    await waitFor(() => expect(adapter.opsOf("decide")).toHaveLength(1));
    expect(adapter.opsOf("decide")[0]).toMatchObject({
      at: { doc: "messages.json", block: "b1", edition: "fr-FR" },
      outcome: "establish",
    });
    // The queue shrinks and the next pending block slides into place.
    await waitFor(() =>
      expect(screen.getByTestId("review-pending-count").textContent).toContain("1 pending"),
    );
    expect(screen.queryByTestId(`queue-row-${e1}`)).not.toBeInTheDocument();
    expect(screen.getByTestId("reviewer-position").textContent).toContain("1 of 1");
  });

  it("approves via the 'a' keyboard shortcut", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession();
    await waitForQueue();
    await user.keyboard("a");
    await waitFor(() => expect(adapter.opsOf("decide")).toHaveLength(1));
    expect(adapter.opsOf("decide")[0].outcome).toBe("establish");
  });

  it("reject sends a reject decision, which demotes to draft", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession();
    await waitForQueue();
    await user.click(screen.getByTestId("reviewer-reject"));
    await waitFor(() => expect(adapter.opsOf("decide")).toHaveLength(1));
    expect(adapter.opsOf("decide")[0]).toMatchObject({ outcome: "reject" });
  });

  it("shows a translation someone changed before approving it, and keeps it on request", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession();
    await waitForQueue();
    adapter.editElsewhere("b1", "fr-FR", "Salut le monde");

    await user.click(screen.getByTestId("reviewer-approve"));

    const dialog = await screen.findByTestId("stale-prompt");
    expect(within(dialog).getByTestId("stale-current").textContent).toBe("Salut le monde");
    await user.click(within(dialog).getByTestId("stale-keep"));

    // Nothing was approved: the refused decision is the only one sent, and the
    // entry comes back with the wording that stands.
    expect(adapter.opsOf("decide")).toHaveLength(1);
    await waitFor(() => expect(screen.getByTestId(`queue-row-${e1}`)).toBeInTheDocument());
  });

  // Approving needs review permission, so a translator gets a disabled button
  // that says why rather than a 403 on click.
  it("disables Approve for a caller without review permission", async () => {
    renderSession(stats, (adapter) => {
      vi.spyOn(adapter, "getCallerPermissions").mockResolvedValue({
        permissions: ["view_content", "translate"],
        languages: [],
      });
    });
    await waitForQueue();

    await waitFor(() => expect(screen.getByTestId("reviewer-approve")).toBeDisabled());
    expect(screen.getByTestId("reviewer-approve").getAttribute("title")).toContain(
      "review permission",
    );
  });

  it("runs the check pass only over the scopes the loaded queue holds", async () => {
    // A second item the dashboard flags as failing, with nothing pending in
    // the server's queue: it must cost no check request.
    const withQuietFailingItem: TranslationDashboardStats = {
      ...stats,
      item_stats: [
        ...stats.item_stats,
        {
          item_name: "empty.json",
          item_id: "itm-empty",
          format: "json",
          collection_id: "coll-default",
          block_count: 0,
          word_count: 0,
          locales: [locale({ translated_blocks: 0, failing_checks: 3 })],
        },
      ],
    };
    let runCheck!: ReturnType<typeof vi.spyOn<MockAdapter, "runFileCheck">>;
    renderSession(withQuietFailingItem, (adapter) => {
      runCheck = vi.spyOn(adapter, "runFileCheck");
    });
    await waitForQueue();

    expect(runCheck.mock.calls.map((c) => c[2])).not.toContain("empty.json");
  });

  // The block a save leaves behind is the server's to report. Reconstructing it
  // client-side means a second copy of the demotion rule, which can disagree —
  // so the session re-reads, and only falls back when the read cannot happen.
  it("shows the re-read block after an inline save, not a local reconstruction", async () => {
    const user = userEvent.setup();
    const serverBlock = block("b1", "Hello world", {
      text: "Bonjour le monde (server)",
      status: "draft",
    });
    let getBlock!: ReturnType<typeof vi.spyOn<MockAdapter, "getBlock">>;
    renderSession(stats, (adapter) => {
      getBlock = vi.spyOn(adapter, "getBlock").mockResolvedValue(serverBlock);
    });
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-edit"));
    await user.click(screen.getByTestId("unified-save"));

    await waitFor(() => expect(getBlock).toHaveBeenCalledTimes(1));
    expect(getBlock.mock.calls[0].slice(0, 3)).toEqual(["demo", sampleProject.id, "b1"]);
    await waitFor(() =>
      expect(screen.getByTestId("reviewer-target-cell").textContent).toContain("(server)"),
    );
  });

  it("shows the findings of a correction the checks refuse, and saves it anyway on request", async () => {
    const user = userEvent.setup();
    const finding = {
      rule: "placeholders.integrity",
      message: "A variable is missing",
      fails: true,
    };
    let adapter!: MockAdapter;
    renderSession(stats, (a) => {
      adapter = a;
      a.failingCheck = [finding];
    });
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-edit"));
    await user.click(screen.getByTestId("unified-save"));

    const dialog = await screen.findByTestId("gate-prompt");
    expect(within(dialog).getByTestId("check-finding").textContent).toContain(finding.message);
    await user.click(within(dialog).getByTestId("findings-override"));

    await waitFor(() => expect(adapter.changeSetCalls).toHaveLength(2));
    expect(adapter.changeSetCalls[1].set.gate).toBe("report");
    await waitFor(() => expect(screen.queryByTestId("reviewer-editor")).not.toBeInTheDocument());
  });

  it("keeps the editor open while a push is applied, and sends the same save again", async () => {
    const user = userEvent.setup();
    let apply!: ReturnType<typeof vi.spyOn<MockAdapter, "applyChanges">>;
    renderSession(stats, (adapter) => {
      apply = vi
        .spyOn(adapter, "applyChanges")
        .mockImplementationOnce(async (_ws, _project, set) => busy(set));
    });
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-edit"));
    await user.click(screen.getByTestId("unified-save"));

    expect(await screen.findByText(/A push is being applied to this project/)).toBeInTheDocument();
    expect(screen.getByTestId("reviewer-editor")).toBeInTheDocument();

    await user.click(screen.getByTestId("unified-save"));
    await waitFor(() => expect(screen.queryByTestId("reviewer-editor")).not.toBeInTheDocument());
    expect(apply).toHaveBeenCalledTimes(2);
    expect(apply.mock.calls[1][2].ops).toEqual(apply.mock.calls[0][2].ops);
  });

  it("brings an entry back when its approval meets a push being applied", async () => {
    const user = userEvent.setup();
    renderSession(stats, (adapter) => {
      vi.spyOn(adapter, "applyChanges").mockImplementationOnce(async (_ws, _project, set) =>
        busy(set),
      );
    });
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-approve"));

    expect(await screen.findByText(/A push is being applied to this project/)).toBeInTheDocument();
    await waitFor(() => expect(screen.getByTestId(`queue-row-${e1}`)).toBeInTheDocument());
  });

  it("falls back to the local reconstruction when the re-read fails", async () => {
    const user = userEvent.setup();
    renderSession(stats, (adapter) => {
      vi.spyOn(adapter, "getBlock").mockRejectedValue(new Error("offline"));
    });
    await waitForQueue();

    await user.click(screen.getByTestId("reviewer-edit"));
    await user.click(screen.getByTestId("unified-save"));

    // The save itself succeeded; a failed follow-up read must not report it as
    // an error, and the reviewer keeps showing the saved text.
    await waitFor(() => expect(screen.queryByTestId("reviewer-editor")).not.toBeInTheDocument());
    expect(screen.getByTestId("reviewer-target-cell").textContent).toContain("Bonjour le monde");
  });

  // Apply collection scope in the server query so pagination and pending counts
  // cover the entire collection.
  describe("a collection scope is asked of the server", () => {
    const twoItems: BlockInfo[] = [
      block("b1", "Hello world", "Bonjour le monde"),
      block("b2", "Goodbye now", "Au revoir"),
    ];
    const twoItemStats: TranslationDashboardStats = {
      ...stats,
      item_stats: [
        { ...stats.item_stats[0], item_name: "app.json", item_id: "itm-app" },
        { ...stats.item_stats[0], item_name: "docs.json", item_id: "itm-docs" },
      ],
    };
    // b1 lives in app.json, which is in a collection; b2 lives in docs.json,
    // which is in none — the "" scope.
    const inCollections = (a: MockAdapter) => {
      a.itemNames = { b1: "app.json", b2: "docs.json" };
      a.itemCollections = { "app.json": "coll-app" };
    };

    it("pages the collection's queue, and its total", async () => {
      const { adapter } = renderSession(twoItemStats, inCollections, {
        initialFilter: { collectionId: "coll-app" },
        blocks: twoItems,
      });
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-app::b1::fr-FR")).toBeInTheDocument(),
      );

      expect(adapter.pendingReviewCalls[0]?.collectionId).toBe("coll-app");
      expect(screen.queryByTestId("queue-row-itm-docs::b2::fr-FR")).not.toBeInTheDocument();
      expect(screen.getByTestId("review-pending-count").textContent).toContain("1 pending");
    });

    it("asks for the ungrouped bucket with the empty id, not with no scope", async () => {
      const { adapter } = renderSession(twoItemStats, inCollections, {
        initialFilter: { collectionId: "" },
        blocks: twoItems,
      });
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-docs::b2::fr-FR")).toBeInTheDocument(),
      );

      expect(adapter.pendingReviewCalls[0]?.collectionId).toBe("");
      expect(screen.queryByTestId("queue-row-itm-app::b1::fr-FR")).not.toBeInTheDocument();
    });

    it("asks for a pinned collection's blocks, and drops them when cleared", async () => {
      const user = userEvent.setup();
      const { adapter } = renderSession(twoItemStats, inCollections, {
        initialFilter: { pinned: "pin-1" },
        blocks: twoItems,
      });
      await waitFor(() => expect(adapter.pendingReviewCalls[0]?.pinned).toBe("pin-1"));
      expect(await screen.findByTestId("filter-pinned")).toBeInTheDocument();
      await user.click(screen.getByTestId("filter-clear"));
      await waitFor(() => expect(adapter.pendingReviewCalls.at(-1)?.pinned).toBeUndefined());
    });

    // Every filter the session offers, and how "Approve all passing" is held
    // to it: the scope the request carries, and the passing entries the
    // button counts, which are the ones the reviewer can see. The table is
    // mapped over every filter field, so a filter added to ReviewQueueFilter
    // does not compile until it has a case here.
    type BulkCase =
      | { filter: ReviewQueueFilter; sent: Partial<ApprovePassingRequest>; count: number }
      | { filter: ReviewQueueFilter; disabled: true };
    const bulkCases: { [K in keyof Required<ReviewQueueFilter>]: BulkCase[] } = {
      itemId: [{ filter: { itemId: "itm-app" }, sent: { item: "app.json" }, count: 1 }],
      locale: [{ filter: { locale: "fr-FR" }, sent: { locales: ["fr-FR"] }, count: 2 }],
      verdict: [
        { filter: { verdict: "passing" }, sent: {}, count: 2 },
        { filter: { verdict: "failing" }, disabled: true },
        { filter: { verdict: "not_checked" }, disabled: true },
      ],
      collectionId: [
        { filter: { collectionId: "coll-app" }, sent: { collection: "coll-app" }, count: 1 },
        { filter: { collectionId: "" }, sent: { collection: "" }, count: 1 },
      ],
      pinned: [{ filter: { pinned: "pin-1" }, sent: { pinned: "pin-1" }, count: 2 }],
      coauthored: [{ filter: { coauthored: "mine" }, sent: { coauthored: "mine" }, count: 1 }],
    };

    it.each(
      Object.values(bulkCases)
        .flat()
        .map((c) => [JSON.stringify(c.filter), c] as const),
    )("'Approve all passing' approves only what the reviewer sees under %s", async (_name, c) => {
      const user = userEvent.setup();
      const { adapter } = renderSession(
        twoItemStats,
        (a) => {
          inCollections(a);
          a.coAuthoredBlocks = { b1: ["agent", "mine"] };
          a.blockEvidence = {
            b1: { term_compliance: "compliant" },
            b2: { term_compliance: "compliant" },
          };
        },
        { initialFilter: c.filter, blocks: twoItems },
      );
      // The queue has loaded once the session counts what waits, which it
      // does under a verdict filter too, where no row is shown.
      await waitFor(() =>
        expect(screen.getByTestId("review-pending-count").textContent).not.toBe("0 pending"),
      );
      const button = screen.getByTestId("approve-all-passing");
      if ("disabled" in c) {
        expect(button).toBeDisabled();
        return;
      }
      await waitFor(() => expect(button).toBeEnabled());
      expect(button.textContent).toContain(String(c.count));
      await user.click(button);
      await user.click(await screen.findByRole("button", { name: "Approve passing" }));

      await waitFor(() => expect(adapter.approvePassingReviewCalls).toHaveLength(1));
      const { stream: _stream, ...scope } = adapter.approvePassingReviewCalls[0];
      expect(scope).toEqual(c.sent);
    });

    it("asks the server for co-authored translations, and says when none wait", async () => {
      const user = userEvent.setup();
      const { adapter } = renderSession(twoItemStats, inCollections, { blocks: twoItems });
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-app::b1::fr-FR")).toBeInTheDocument(),
      );
      expect(adapter.pendingReviewCalls[0]?.coauthored).toBeUndefined();

      await user.click(screen.getByTestId("filter-coauthored-mine"));
      await waitFor(() => expect(adapter.pendingReviewCalls.at(-1)?.coauthored).toBe("mine"));
      expect(await screen.findByTestId("coauthored-empty")).toHaveTextContent(
        "No translation waits from an agent you directed.",
      );
      expect(screen.getByTestId("filter-coauthored-mine")).toHaveAttribute("aria-pressed", "true");

      await user.click(screen.getByTestId("filter-coauthored-agent"));
      await waitFor(() => expect(adapter.pendingReviewCalls.at(-1)?.coauthored).toBe("agent"));
      // Clearing returns to the unscoped queue the session opened on.
      await user.click(screen.getByTestId("filter-clear"));
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-app::b1::fr-FR")).toBeInTheDocument(),
      );
    });

    it("asks for no scope at all when the session opens unfiltered", async () => {
      const { adapter } = renderSession(twoItemStats, inCollections, { blocks: twoItems });
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-app::b1::fr-FR")).toBeInTheDocument(),
      );

      expect(adapter.pendingReviewCalls[0]?.collectionId).toBeUndefined();
      expect(screen.getByTestId("queue-row-itm-docs::b2::fr-FR")).toBeInTheDocument();
    });

    it("reloads from the server when the reviewer clears the scope", async () => {
      const user = userEvent.setup();
      const { adapter } = renderSession(twoItemStats, inCollections, {
        initialFilter: { collectionId: "coll-app" },
        blocks: twoItems,
      });
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-app::b1::fr-FR")).toBeInTheDocument(),
      );

      await user.click(screen.getByTestId("filter-clear"));
      await waitFor(() =>
        expect(screen.getByTestId("queue-row-itm-docs::b2::fr-FR")).toBeInTheDocument(),
      );
      expect(adapter.pendingReviewCalls.at(-1)?.collectionId).toBeUndefined();
    });
  });

  // Passing counts must use the same checks, terms and voice evidence as the
  // server's approve-passing endpoint.
  describe("bucketing on the bars the server applies", () => {
    it("keeps a term violation and a below-bar score out of the passing count", async () => {
      renderSession(stats, (a) => {
        a.blockEvidence = {
          b1: { term_compliance: "violation" },
          b2: { term_compliance: "compliant", voice_score: 40, voice_bar: 80 },
        };
      });
      await waitForQueue();

      // Neither block carries a failing check, so a check-only bucket said two.
      expect(screen.getByTestId("filter-verdict-passing").textContent).toContain("(0)");
      expect(screen.getByTestId("filter-verdict-failing").textContent).toContain("(2)");
      expect(screen.getByTestId("approve-all-passing")).toBeDisabled();
    });

    it("counts a compliant, above-bar block as passing", async () => {
      renderSession(stats, (a) => {
        a.blockEvidence = {
          b1: { term_compliance: "compliant", voice_score: 95, voice_bar: 80 },
          b2: { term_compliance: "violation" },
        };
      });
      await waitForQueue();

      expect(screen.getByTestId("filter-verdict-passing").textContent).toContain("(1)");
      expect(screen.getByTestId("approve-all-passing")).toBeEnabled();
      expect(within(screen.getByTestId("approve-all-passing")).getByText("1")).toBeInTheDocument();
    });

    it("names the bar a block missed, and shows its score against its own bar", async () => {
      renderSession(stats, (a) => {
        a.blockEvidence = { b1: { term_compliance: "violation", voice_score: 62, voice_bar: 90 } };
      });
      await waitForQueue();

      // The bars read inside the verdict, and the score reads in the rail
      // beside the profile that set the bar it is measured against.
      const verdict = screen.getByTestId("reviewer-verdict-failing");
      expect(verdict.textContent).toContain("Misses a bar: terminology, voice");
      expect(verdict.getAttribute("title")).toContain("Terminology");
      expect(verdict.getAttribute("title")).toContain("Below the voice bar");
      await waitFor(() =>
        expect(screen.getByTestId("point-voice-score").textContent).toContain("Voice 62 of 90"),
      );
      expect(screen.getByTestId("point-voice-score")).toHaveAttribute("data-below-bar", "true");
    });

    it("counts the passing blocks the pass actually covers when a locale is filtered", async () => {
      const user = userEvent.setup();
      // Count passing entries for the locale submitted to approve-passing.
      const bilingual: BlockInfo[] = [
        { ...block("b1", "Hello world", "Bonjour le monde"), targets: { "fr-FR": "Bonjour" } },
        { ...block("b2", "Goodbye now", "Au revoir"), targets: { "de-DE": "Auf Wiedersehen" } },
      ];
      const bilingualStats: TranslationDashboardStats = {
        ...stats,
        locale_stats: [locale({}), locale({ locale: "de-DE" })],
        item_stats: [
          { ...stats.item_stats[0], locales: [locale({}), locale({ locale: "de-DE" })] },
        ],
      };
      renderSession(
        bilingualStats,
        (a) => {
          a.blockEvidence = {
            b1: { term_compliance: "compliant" },
            b2: { term_compliance: "compliant" },
          };
        },
        { blocks: bilingual },
      );
      await waitForQueue();
      expect(screen.getByTestId("approve-all-passing").textContent).toContain("2");

      await user.click(screen.getByTestId("filter-language"));
      await user.click(await screen.findByTestId("filter-language-de-DE"));
      await waitFor(() =>
        expect(screen.getByTestId("approve-all-passing").textContent).toContain("1"),
      );
    });

    it("files an entry whose terminology was not checked under its own verdict", async () => {
      // Terms govern the locale and nothing checked these targets: they
      // violated nothing, and the server holds no evidence to approve them on,
      // so they are neither passing nor failing and the reviewer reads why.
      renderSession(stats, (a) => {
        a.blockEvidence = { b1: { term_compliance: "" }, b2: { term_compliance: "" } };
      });
      await waitForQueue();

      expect(screen.getByTestId("filter-verdict-not_checked").textContent).toContain(
        "Not checked (2)",
      );
      expect(screen.getByTestId("filter-verdict-passing").textContent).toContain("(0)");
      expect(screen.getByTestId("filter-verdict-failing").textContent).toContain("(0)");
      expect(screen.getByTestId("approve-all-passing")).toBeDisabled();
      expect(screen.getByTestId(`queue-row-${e1}`)).toHaveAttribute("data-verdict", "not_checked");

      const verdict = screen.getByTestId("reviewer-verdict-not_checked");
      expect(verdict.textContent).toContain("Not checked: terminology");
      expect(verdict.getAttribute("title")).toContain(
        "a bar that applies to this language has no result",
      );
    });

    it("files a governed block nothing has scored under not checked", async () => {
      renderSession(stats, (a) => {
        a.blockEvidence = {
          b1: { term_compliance: "compliant", voice_bar: 80 },
          b2: { term_compliance: "compliant", voice_bar: 80 },
        };
      });
      await waitForQueue();

      expect(screen.getByTestId("filter-verdict-not_checked").textContent).toContain(
        "Not checked (2)",
      );
      expect(screen.getByTestId("approve-all-passing")).toBeDisabled();
      expect(screen.getByTestId("reviewer-verdict-not_checked").textContent).toContain(
        "Not checked: voice",
      );
    });

    it("counts the blocks of a language nothing governs as passing, and says what does not apply", async () => {
      renderSession(stats, (a) => {
        a.blockEvidence = { b1: {}, b2: {} };
      });
      await waitForQueue();

      expect(screen.getByTestId("filter-verdict-passing").textContent).toContain("(2)");
      expect(screen.getByTestId("filter-verdict-not_checked").textContent).toContain("(0)");
      const verdict = screen.getByTestId("reviewer-verdict-passing");
      expect(verdict.textContent).toContain("Clears every bar");
      expect(verdict.getAttribute("title")).toContain("No terms apply to this language");
      expect(verdict.getAttribute("title")).toContain("No voice profile applies to this language");
    });

    it("approving all passing leaves the entries whose terminology was not checked", async () => {
      const user = userEvent.setup();
      renderSession(stats, (a) => {
        a.blockEvidence = { b1: { term_compliance: "compliant" }, b2: { term_compliance: "" } };
      });
      await waitForQueue();
      expect(within(screen.getByTestId("approve-all-passing")).getByText("1")).toBeInTheDocument();

      await user.click(screen.getByTestId("approve-all-passing"));
      await user.click(await screen.findByRole("button", { name: "Approve passing" }));

      const message = await screen.findByText(/skipped/);
      expect(message.textContent).toContain("1 skipped (1 with terminology not checked)");
      await waitFor(() => expect(screen.getByTestId(`queue-row-${e2}`)).toBeInTheDocument());
    });
  });

  it("names which bar the bulk pass's skipped blocks missed", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession(stats, (a) => {
      a.blockEvidence = {
        b1: { term_compliance: "compliant" },
        b2: { term_compliance: "compliant" },
      };
      a.approvePassingResult = {
        approved: 3,
        skipped: 6,
        skipped_failing_checks: 1,
        skipped_term_violations: 2,
        skipped_terms_not_checked: 1,
        skipped_below_voice_bar: 1,
        skipped_voice_not_checked: 1,
        skipped_self_authored: 0,
        remaining_pending: 5,
        review_completed: false,
      };
    });
    await waitForQueue();

    await user.click(screen.getByTestId("approve-all-passing"));
    await user.click(await screen.findByRole("button", { name: "Approve passing" }));
    await waitFor(() => expect(adapter.approvePassingReviewCalls).toHaveLength(1));

    // "Skipped for failing checks, terminology, or the brand bar" named all
    // three every time and so told a reviewer nothing about what to fix.
    const message = await screen.findByText(/skipped/);
    expect(message.textContent).toContain("1 with failing checks");
    expect(message.textContent).toContain("2 with terminology breaks");
    expect(message.textContent).toContain("1 with terminology not checked");
    expect(message.textContent).toContain("1 below the voice bar");
    expect(message.textContent).toContain("1 with voice not checked");
  });

  it("'Approve all passing' sends the co-authorship filter the reviewer works under", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession(stats, (a) => {
      a.blockEvidence = {
        b1: { term_compliance: "compliant" },
        b2: { term_compliance: "compliant" },
      };
      a.coAuthoredBlocks = { b1: ["agent", "mine"] };
    });
    await waitForQueue();
    await user.click(screen.getByTestId("filter-coauthored-mine"));
    await waitFor(() => expect(adapter.pendingReviewCalls.at(-1)?.coauthored).toBe("mine"));
    await waitFor(() => expect(screen.getByTestId("approve-all-passing")).toBeEnabled());

    await user.click(screen.getByTestId("approve-all-passing"));
    await user.click(await screen.findByRole("button", { name: "Approve passing" }));

    await waitFor(() => expect(adapter.approvePassingReviewCalls).toHaveLength(1));
    expect(adapter.approvePassingReviewCalls[0].coauthored).toBe("mine");
  });

  it("counts the queue under each co-authorship filter on its pill", async () => {
    const user = userEvent.setup();
    renderSession(stats, (a) => {
      a.coAuthoredBlocks = { b1: ["agent", "mine"] };
    });
    await waitForQueue();
    expect(screen.getByTestId("filter-coauthored-agent").textContent).toBe("Co-authored (1)");
    expect(screen.getByTestId("filter-coauthored-mine").textContent).toBe("Mine (1)");
    // The counts do not depend on the filter, and stay while it loads.
    await user.click(screen.getByTestId("filter-coauthored-mine"));
    expect(screen.getByTestId("filter-coauthored-agent").textContent).toBe("Co-authored (1)");
  });

  it("'Approve all passing' clears the queue and shows the delivering state", async () => {
    const user = userEvent.setup();
    const { adapter } = renderSession(stats, (a) => {
      a.blockEvidence = {
        b1: { term_compliance: "compliant" },
        b2: { term_compliance: "compliant" },
      };
    });
    await waitForQueue();

    await user.click(screen.getByTestId("approve-all-passing"));
    // Confirm in the dialog.
    const confirm = await screen.findByRole("button", { name: "Approve passing" });
    await user.click(confirm);

    await waitFor(() => expect(adapter.approvePassingReviewCalls).toHaveLength(1));
    await waitFor(() => expect(screen.getByTestId("review-delivering")).toBeInTheDocument());
    expect(
      within(screen.getByTestId("review-delivering")).getByText(/delivering/i),
    ).toBeInTheDocument();
  });
});
