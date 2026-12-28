import { describe, it, expect, vi } from "vite-plus/test";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ApprovePassing } from "../components/review/ApprovePassing";
import { createMockAdapter } from "../stories/mock-adapter";
import { waitingBlock } from "../stories/reviewFixtures";
import { renderPane } from "./reviewPane";

const evidence = {
  b1: { term_compliance: "compliant" as const, voice_score: 94, voice_bar: 90 },
  b2: { term_compliance: "violation" as const },
  b3: { term_compliance: "compliant" as const, voice_score: 62, voice_bar: 90 },
  b4: { term_compliance: "" as const },
};

function open(ids: string[] = Object.keys(evidence)) {
  const adapter = createMockAdapter(ids.map((id) => waitingBlock({ id })));
  adapter.blockEvidence = evidence;
  const onApproved = vi.fn();
  const scope = { stream: "main", locales: ["fr-FR"], collection: "coll-app" };
  renderPane(adapter, <ApprovePassing projectId="p1" scope={scope} onApproved={onApproved} />);
  return { adapter, onApproved, scope };
}

describe("approving what passes", () => {
  it("says how many it approves and why the rest stays, before it approves any", async () => {
    const { adapter, onApproved, scope } = open();
    await userEvent.click(screen.getByRole("button", { name: /Approve all that pass/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Approve 1 translation?")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("3 stay in the queue");
    for (const why of ["Breaking a term rule", "Terms not checked yet", "Below the voice score"]) {
      expect(within(dialog).getByText(why)).toBeInTheDocument();
    }
    expect(adapter.approvePassingReviewCalls).toEqual([{ ...scope, dry_run: true }]);

    await userEvent.click(within(dialog).getByRole("button", { name: "Approve them" }));
    await waitFor(() =>
      expect(onApproved).toHaveBeenCalledWith(expect.objectContaining({ approved: 1 })),
    );
    expect(adapter.approvePassingReviewCalls).toHaveLength(2);
    expect(adapter.approvePassingReviewCalls[1].dry_run).toBeFalsy();
  });

  it("says how many stay because their original changed", async () => {
    const { adapter } = open(["b1"]);
    adapter.approvePassingResult = {
      approved: 4,
      skipped: 2,
      skipped_failing_checks: 0,
      skipped_term_violations: 0,
      skipped_terms_not_checked: 0,
      skipped_below_voice_bar: 0,
      skipped_original_changed: 2,
      skipped_self_authored: 0,
      remaining_pending: 2,
      review_completed: false,
    };
    await userEvent.click(screen.getByRole("button", { name: /Approve all that pass/ }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByText("Approve 4 translations?")).toBeInTheDocument();
    expect(dialog).toHaveTextContent("2 stay in the queue");
    const reason = within(dialog).getByText("Original changed since").parentElement;
    expect(reason).toHaveTextContent("Original changed since2");
  });

  it("offers nothing to approve where nothing passes", async () => {
    open(["b2", "b3"]);
    await userEvent.click(screen.getByRole("button", { name: /Approve all that pass/ }));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText("No translation passes every check");
    expect(within(dialog).queryByRole("button", { name: /^Approve/ })).toBeNull();
  });
});
