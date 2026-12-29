// Proposing a change to the source from a review, and deciding one in the queue.
import { describe, it, expect, vi } from "vite-plus/test";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { rewrite } from "./rewrite";
import type { Run } from "@neokapi/kapi-format";
import { ProposeSourceChangeDialog } from "../components/review/ProposeSourceChangeDialog";
import { SourceDetail } from "../components/review/SourceDetail";
import { apiErrorFromResponse } from "../errors/ApiError";
import { createMockAdapter } from "../stories/mock-adapter";
import { sampleProject } from "../stories/fixtures";
import { sampleProposal, sourceEntry, waitingBlock } from "../stories/reviewFixtures";
import type { BlockInfo, SourceProposal } from "../types/api";
import { act, paneProps, renderPane } from "./reviewPane";

describe("ProposeSourceChangeDialog", () => {
  function propose(runs: Run[]) {
    const adapter = createMockAdapter([]);
    renderPane(
      adapter,
      <ProposeSourceChangeDialog
        open
        onOpenChange={() => {}}
        projectId="proj-1"
        block={waitingBlock({ source_runs: runs })}
        itemName="ui.json"
        sourceLocale="en-US"
        foundInLocale="fr-FR"
        localeCount={3}
      />,
    );
    return adapter;
  }
  const field = () =>
    document.querySelector<HTMLElement>("[data-slot='propose-source-text'] [contenteditable]")!;

  const bold: Run[] = [
    { text: "Colour " },
    { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "" } },
    { text: "picker" },
    { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "" } },
  ];

  it("proposes the new words with the formatting of the source", async () => {
    const adapter = propose(bold);
    expect(screen.getByTestId("propose-source-submit")).toBeDisabled();
    rewrite(field(), "Colour ", "Color ");
    await waitFor(() => expect(screen.getByTestId("propose-source-submit")).toBeEnabled());
    await userEvent.click(screen.getByTestId("propose-source-submit"));

    await waitFor(() => expect(adapter.createSourceProposalCalls).toHaveLength(1));
    expect(adapter.createSourceProposalCalls[0]).toMatchObject({
      block_id: "b1",
      item_name: "ui.json",
      proposed_source: 'Color <x id="1"/>picker<x id="/1"/>',
      kind: "text-fix",
      found_in_locale: "fr-FR",
    });
  });

  it("shows formatting, and never its markers", () => {
    propose(bold);
    expect(field()).toHaveTextContent("Colour");
    expect(document.body).not.toHaveTextContent("<x id");
    // The words are content, which a session recording masks.
    expect(field().closest("[data-sensitive]")).not.toBeNull();
  });

  it("says who approves it and what an approval does", () => {
    propose(bold);
    expect(screen.getByRole("dialog")).toHaveAccessibleDescription(
      "Somebody who may edit the source text approves it.",
    );
    expect(
      screen.getByText("Once approved, the block is translated again in 3 languages."),
    ).toBeTruthy();
  });
});

describe("a proposed change to the source", () => {
  function open(over: Partial<SourceProposal> = {}, id = "sp-1", blocks: BlockInfo[] = []) {
    const adapter = createMockAdapter(blocks);
    adapter.sourceProposals.push({ ...sampleProposal, ...over });
    const props = paneProps({ ...sourceEntry, id });
    renderPane(adapter, <SourceDetail {...props} project={sampleProject} />);
    return { adapter, ...props };
  }

  it("shows both wordings and what approving costs, and is approved", async () => {
    const { adapter, onAnswered } = open();
    expect(await screen.findByText("Color picker")).toBeInTheDocument();
    expect(screen.getByText("Colour picker")).toBeInTheDocument();
    expect(screen.getByText("US English")).toBeInTheDocument();
    expect(screen.getByText(/drafts the translation again in \d+ languages?/)).toBeInTheDocument();
    await userEvent.click(act("approve"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(adapter.decideSourceProposalCalls).toMatchObject([
      { proposalId: "sp-1", decision: "approve" },
    ]);
  });

  it("shows the numbers and dates that the proposal changes", async () => {
    open({
      original_source: "Ready in 40 seconds",
      proposed_source: "Done in 30 seconds",
      changed_values: [{ kind: "number", was: "40 seconds", now: "30 seconds" }],
    });
    expect((await screen.findByRole("listitem")).textContent).toBe("40 seconds30 seconds");
  });

  it("names the wording it read when it approves a text that a push sent", async () => {
    const { adapter } = open({
      kind: "approve",
      original_source: "Reset your password",
      proposed_source: "",
      source_revision: "r:0123456789abcdef",
    });
    expect(await screen.findByText("Approve this source block?")).toBeInTheDocument();
    expect(screen.getByText("Reset your password")).toBeInTheDocument();
    await userEvent.click(act("approve"));
    await waitFor(() =>
      expect(adapter.decideSourceProposalCalls).toMatchObject([
        { decision: "approve", sourceRevision: "r:0123456789abcdef" },
      ]),
    );
  });

  it("draws the codes of both wordings as the block's own, and never their markers", async () => {
    const name = { ph: { id: "1", type: "code:variable", data: "{{.Name}}", equiv: "{{.Name}}" } };
    const strong = { id: "2", type: "fmt:bold", data: "<strong>" };
    open(
      {
        original_source: "Hello , welcome",
        proposed_source: 'Hi <x id="1/"/>, <x id="2"/>welcome<x id="/2"/> back',
      },
      "sp-1",
      [
        waitingBlock({
          source: "Hello , welcome",
          source_runs: [
            { text: "Hello " },
            name,
            { text: ", " },
            { pcOpen: strong },
            { text: "welcome" },
            { pcClose: { ...strong, data: "</strong>" } },
          ],
        }),
      ],
    );
    const welcomes = await screen.findAllByText("welcome");
    expect(welcomes.map((w) => w.style.fontWeight)).toEqual(["700", "700"]);
    const marks = [...document.querySelectorAll("[data-inline-code]")].map((c) => c.textContent);
    expect(marks).toHaveLength(2);
    expect(marks[1]).toBe(marks[0]);
    expect(document.body.textContent).not.toContain("<x");
  });

  it("shows the words of a proposal whose code the source has lost since", async () => {
    open(
      {
        original_source: "Hello, welcome",
        proposed_source: 'Hi, <x id="2"/>welcome<x id="/2"/> <x id="1/"/>back',
      },
      "sp-1",
      [waitingBlock({ source: "Hello" })],
    );
    expect(await screen.findByText("Hi, welcome back")).toBeInTheDocument();
    expect(screen.getByText("Hello, welcome")).toBeInTheDocument();
  });

  it("says what happened and moves on when it was decided meanwhile", async () => {
    const { adapter, onAnswered } = open();
    const answer = { error: "Dana has already written this wording" };
    vi.spyOn(adapter, "decideSourceProposal").mockImplementation(async () => {
      adapter.sourceProposals[0].status = "lapsed";
      throw apiErrorFromResponse(409, JSON.stringify(answer));
    });
    await screen.findByText("Color picker");
    await userEvent.click(act("approve"));
    await waitFor(() =>
      expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided", message: answer.error }),
    );
  });

  it("stays and gives the reason when the text changed and the proposal still waits", async () => {
    const { adapter, onAnswered } = open();
    const answer = { error: "the text changed after this was proposed" };
    vi.spyOn(adapter, "decideSourceProposal").mockRejectedValue(
      apiErrorFromResponse(409, JSON.stringify(answer)),
    );
    await screen.findByText("Color picker");
    await userEvent.click(act("approve"));
    expect(await screen.findByText("The decision was not recorded")).toBeInTheDocument();
    expect(screen.getByText(/The text changed after this was proposed/)).toBeInTheDocument();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("offers no approval once the text has changed, and shows all three wordings", async () => {
    const changed_values = [{ kind: "number" as const, was: "40 seconds", now: "30 seconds" }];
    const { adapter, onAnswered } = open({ outdated: "changed", changed_values }, "sp-1", [
      waitingBlock({ source: "Pick a colour", source_runs: [{ text: "Pick a colour" }] }),
    ]);
    expect(
      await screen.findByText("The text has changed since this was proposed"),
    ).toBeInTheDocument();
    for (const words of ["Colour picker", "Pick a colour", "Color picker"]) {
      expect(screen.getByText(words)).toBeInTheDocument();
    }
    expect(document.querySelector("[data-slot='review-approve']")).toBeNull();
    expect(screen.queryByText(/drafts the translation again/)).toBeNull();
    // The values are compared with the text before.
    expect(screen.queryByText(/40 seconds/)).toBeNull();
    await userEvent.click(act("reject"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(adapter.decideSourceProposalCalls).toMatchObject([{ decision: "reject" }]);
  });

  it("closes a proposal whose wording the text already has", async () => {
    const { adapter, onAnswered } = open({ outdated: "written" }, "sp-1", [
      waitingBlock({ source: "Color picker", source_runs: [{ text: "Color picker" }] }),
    ]);
    expect(await screen.findByText("The text already has this wording")).toBeInTheDocument();
    expect(screen.getAllByText("Color picker")).toHaveLength(1);
    for (const none of ["approve", "reject"]) {
      expect(document.querySelector(`[data-slot='review-${none}']`)).toBeNull();
    }
    await userEvent.click(act("close"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(adapter.decideSourceProposalCalls).toMatchObject([{ decision: "close" }]);
  });

  it("can only be rejected once the document no longer has the text", async () => {
    open({ outdated: "gone" });
    expect(await screen.findByText("The document no longer has this text")).toBeInTheDocument();
    expect(document.querySelector("[data-slot='review-approve']")).toBeNull();
    expect(act("reject")).toBeInTheDocument();
  });

  it("offers the reject act alone after an approval that came too late", async () => {
    const { adapter } = open({}, "sp-1", [
      waitingBlock({ source: "Pick a colour", source_runs: [{ text: "Pick a colour" }] }),
    ]);
    vi.spyOn(adapter, "decideSourceProposal").mockImplementation(async () => {
      adapter.sourceProposals[0] = { ...adapter.sourceProposals[0], outdated: "changed" };
      throw apiErrorFromResponse(
        409,
        JSON.stringify({ error: "the text changed after this was proposed" }),
      );
    });
    await screen.findByText("Color picker");
    await userEvent.click(act("approve"));
    expect(
      await screen.findByText("The text has changed since this was proposed"),
    ).toBeInTheDocument();
    expect(document.querySelector("[data-slot='review-approve']")).toBeNull();
  });

  it("says that it no longer waits once it was decided", async () => {
    open({}, "sp-gone");
    expect(await screen.findByText("It no longer waits.")).toBeInTheDocument();
  });
});
