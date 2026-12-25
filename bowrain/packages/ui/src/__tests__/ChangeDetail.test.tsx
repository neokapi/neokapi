import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { readKapiMart } from "@neokapi/project-screens/fixtures";
import type { ApiAdapter } from "../api/adapter";
import { ChangeDetail } from "../components/review/ChangeDetail";
import { apiErrorFromResponse } from "../errors/ApiError";
import { createMockAdapter } from "../stories/mock-adapter";
import { changeEntry, sampleChange, shopPlace } from "../stories/reviewFixtures";
import type { ChangeSetDetail, ChangeSetImpact } from "../types/brand-graph";
import { act, paneProps, renderPane } from "./reviewPane";

function open(over: Partial<ChangeSetDetail> = {}, api: Partial<ApiAdapter> = {}, own = false) {
  const adapter = Object.assign(createMockAdapter([]), {
    getChangeset: vi.fn().mockResolvedValue({ ...sampleChange, ...over }),
    ...api,
  });
  const read = vi.fn(readKapiMart);
  const { read: _read, onOpenDocument: _open, ...props } = paneProps({ ...changeEntry, own });
  const onOpenDocumentIn = vi.fn();
  renderPane(
    adapter,
    <ChangeDetail {...props} readIn={() => read} onOpenDocumentIn={onOpenDocumentIn} />,
  );
  return { adapter, onOpenDocumentIn, read, ...props };
}

describe("a change to the terms", () => {
  it("says what it does in words, and shows the texts it affects in their documents", async () => {
    const { read } = open();
    expect(await screen.findByText("Avoid “store”")).toBeInTheDocument();
    expect(screen.getByText("One word for the place people buy.")).toBeInTheDocument();
    expect(screen.getByText("KapiMart")).toBeInTheDocument();
    await waitFor(() =>
      expect(read).toHaveBeenCalledWith(expect.objectContaining({ ref: shopPlace })),
    );
    expect(document.body.textContent).not.toContain("c-shop");
  });

  it("is approved with a comment, and still waits to be applied", async () => {
    const { adapter, onAnswered } = open();
    const approve = vi.spyOn(adapter, "approveChangeset");
    await userEvent.type(await screen.findByRole("textbox"), "Reads well");
    await userEvent.click(act("approve"));
    await waitFor(() =>
      expect(onAnswered).toHaveBeenCalledWith(expect.objectContaining({ outcome: "moved" })),
    );
    expect(approve).toHaveBeenCalledWith("demo", "cs-1", { comment: "Reads well" });
  });

  it.each([
    ["draft", "submit"],
    ["approved", "apply"],
  ] as const)("moves on from %s by its button alone, and never by a key", async (status, id) => {
    const moved = vi.fn();
    open({ status }, { submitChangeset: moved, mergeChangeset: moved });
    await screen.findByText("Avoid “store”");
    fireEvent.keyDown(document.body, { key: "a" });
    expect(moved).not.toHaveBeenCalled();
    expect(act(id)).not.toHaveAttribute("aria-keyshortcuts");
  });

  it("offers its author to take it back, and never to approve it", async () => {
    open({}, {}, true);
    expect(await screen.findByText(/You wrote this/)).toBeInTheDocument();
    expect(act("approve")).toBeNull();
    expect(act("discard")).toHaveTextContent("Withdraw");
  });

  it("names the edits that an apply was refused over", async () => {
    const body = JSON.stringify({
      error: "conflict",
      conflicts: [{ seq: 1, concept_id: "c-shop", reason: "the term's status has changed" }],
    });
    const { onAnswered } = open(
      { status: "approved" },
      { mergeChangeset: vi.fn().mockRejectedValue(apiErrorFromResponse(409, body)) },
    );
    await screen.findByText("Avoid “store”");
    await userEvent.click(act("apply"));
    expect(
      await screen.findByText(/These terms changed after it was written: “shop”/),
    ).toBeVisible();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("gives the server's reason where it edits terms another member decides", async () => {
    const reason =
      "this change edits terms that another member decides, so nothing was merged; it stays open until a member who manages all of its terms merges it";
    const body = JSON.stringify({ error: reason, code: "terms_decided_by_others" });
    const { onAnswered } = open(
      { status: "approved" },
      { mergeChangeset: vi.fn().mockRejectedValue(apiErrorFromResponse(403, body)) },
    );
    await screen.findByText("Avoid “store”");
    await userEvent.click(act("apply"));
    expect(await screen.findByText(new RegExp(reason, "i"))).toBeVisible();
    expect(act("apply")).toBeEnabled();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("gives the server's reason where the reader may not reject it", async () => {
    const reason = "only a reviewer, or the member who proposed all of it, may withdraw it";
    const { onAnswered } = open(
      {},
      {
        rejectChangeset: vi
          .fn()
          .mockRejectedValue(apiErrorFromResponse(403, JSON.stringify({ error: reason }))),
      },
    );
    await screen.findByText("Avoid “store”");
    await userEvent.click(act("reject"));
    expect(await screen.findByText(new RegExp(reason, "i"))).toBeVisible();
    expect(act("reject")).toBeEnabled();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("looks the texts up on request where none are held with it", async () => {
    const measured: ChangeSetImpact = {
      total_blocks: 40,
      affected_blocks: 1,
      new_violations: 1,
      resolved: 0,
      words: 9,
      projects: [],
      samples: [
        {
          project_id: "p1",
          collection_id: "",
          collection_name: "",
          stream: "main",
          locale: "en-US",
          item_name: shopPlace.doc,
          block_id: shopPlace.block!,
          place: shopPlace,
          text: "…",
          new_violations: 1,
        },
      ],
    };
    const refreshChangesetBlastRadius = vi.fn().mockResolvedValue(measured);
    const { read } = open(
      { impact_summary: undefined, affected: undefined },
      { refreshChangesetBlastRadius },
    );
    const find = await screen.findByRole("button", { name: "Find the texts it affects" });
    expect(read).not.toHaveBeenCalled();
    await userEvent.click(find);
    await waitFor(() => expect(read).toHaveBeenCalled());
    expect(refreshChangesetBlastRadius).toHaveBeenCalledWith("demo", "cs-1");
  });

  it.each([
    [403, /Reading it takes access to the whole workspace/],
    [404, /It no longer waits/],
  ])("says why it cannot be read (%d)", async (status, said) => {
    open({}, { getChangeset: vi.fn().mockRejectedValue(apiErrorFromResponse(status, "{}")) });
    expect(await screen.findByText(said)).toBeInTheDocument();
  });
});
