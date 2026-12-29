import { describe, it, expect, vi } from "vite-plus/test";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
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
    // The projects it reaches are read after the change.
    expect(await screen.findByText("KapiMart")).toBeInTheDocument();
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

  it("is approved as the page shows it, and read again when it says something else", async () => {
    const release = (digest: string): ChangeSetDetail["ops"] => [
      {
        ...sampleChange.ops[0],
        op: "log.release",
        payload: {
          project_id: "p-1",
          ops: ["op-1"],
          changes: [{ kind: "ledger", id: "r-1", text: `Avoid “${digest}”`, after: "{}" }],
          digest,
        },
      },
    ];
    const getChangeset = vi
      .fn()
      .mockResolvedValueOnce({ ...sampleChange, ops: release("before") })
      .mockResolvedValue({ ...sampleChange, ops: release("now") });
    const approveChangeset = vi
      .fn()
      .mockRejectedValueOnce(apiErrorFromResponse(409, JSON.stringify({ error: "open it again" })))
      .mockResolvedValue(sampleChange);
    open({}, { getChangeset, approveChangeset });
    await screen.findByText("Avoid “before”");
    await userEvent.click(act("approve"));
    await screen.findByText("Avoid “now”");
    await userEvent.click(act("approve"));
    await waitFor(() => expect(approveChangeset).toHaveBeenCalledTimes(2));
    expect(approveChangeset.mock.calls.map(([, , req]) => req)).toEqual([
      { shown: ["before"] },
      { shown: ["now"] },
    ]);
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

  it.each(["draft", "in_review", "approved"] as const)(
    "is taken out of review by the member who may, in %s",
    async (status) => {
      open({ status }, {}, true);
      await screen.findByText("Avoid “store”");
      expect(act("discard")).toBeEnabled();
      cleanup();
      open({ status, may_withdraw: false }, {}, true);
      await screen.findByText("Avoid “store”");
      expect(act("discard")).toBeNull();
    },
  );

  it("says who decides it, to somebody who may not and to its author", async () => {
    const approval = { may: false, projects: ["Storefront", "Returns portal"], more_projects: 1 };
    const first = open({ approval });
    expect(
      await screen.findByText(
        "A member who manages these terms in Storefront, Returns portal and 1 other project decides this.",
      ),
    ).toBeVisible();
    expect(act("approve")).toBeNull();
    expect(act("reject")).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.keyDown(document.body, { key: "a" });
    fireEvent.keyDown(document.body, { key: "r" });
    expect(first.onAnswered).not.toHaveBeenCalled();
    cleanup();

    open({ approval: { may: true, projects: ["Storefront"] } }, {}, true);
    expect(
      await screen.findByText(
        "You wrote this, so another member who manages these terms in Storefront approves it.",
      ),
    ).toBeVisible();
    expect(act("approve")).toBeNull();
  });

  it("asks its author to send separately what another member can approve", async () => {
    open({ split: { terms: ["alert", "siren"] } }, {}, true);
    expect(
      await screen.findByText(
        "Another member can approve the edits of “alert”, “siren”, but not the whole change. Send those edits separately.",
      ),
    ).toBeVisible();
    expect(screen.queryByText(/You wrote this/)).toBeNull();
    expect(act("approve")).toBeNull();
    cleanup();

    open({ status: "draft", split: { terms: ["alert"], more_terms: 2 } });
    expect(
      await screen.findByText(/the edits of “alert” and 2 other terms, but not the whole change/),
    ).toBeVisible();
    cleanup();

    open({ status: "draft", split: { terms: [], more_terms: 1 } });
    expect(await screen.findByText(/can approve some of these edits/)).toBeVisible();
  });

  it("says before the approval that its author approves it alone", async () => {
    open({ solo_review: true, approval: { may: true, projects: ["Storefront"] } });
    expect(
      await screen.findByText(
        "You wrote this and nobody else here can approve it, so you approve it yourself.",
      ),
    ).toBeVisible();
    expect(act("approve")).toBeEnabled();
    expect(screen.queryByText(/A member who manages/)).toBeNull();
  });

  it.each([
    ["merged", "decided"],
    ["in_review", "moved"],
  ] as const)("applies the draft of an owner who decides alone: %s", async (status, outcome) => {
    const { onAnswered } = open(
      { status: "draft", solo_review: true },
      { submitChangeset: vi.fn().mockResolvedValue({ ...sampleChange, status }) },
    );
    expect(await screen.findByText(/so you approve it yourself/)).toBeVisible();
    expect(act("submit")).toHaveTextContent("Apply");
    await userEvent.click(act("submit"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome }));
  });

  it("sends a draft that holds another member's edit for review", async () => {
    const [first] = sampleChange.ops;
    open({
      status: "draft",
      solo_review: true,
      ops: [first, { ...first, seq: 9, created_by: "u-somebody" }],
    });
    await screen.findAllByText("Avoid “store”");
    expect(act("submit")).toHaveTextContent("Send for review");
    expect(screen.queryByText(/so you approve it yourself/)).toBeNull();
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
    const find = await screen.findByRole("button", { name: "Find the blocks it affects" });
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
