// Proposing a change to the source from a review, and deciding one in the queue.
import { describe, it, expect } from "vite-plus/test";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ProposeSourceChangeDialog } from "../components/review/ProposeSourceChangeDialog";
import { SourceDetail } from "../components/review/SourceDetail";
import { createMockAdapter } from "../stories/mock-adapter";
import { sampleProject } from "../stories/fixtures";
import { sampleProposal, sourceEntry } from "../stories/reviewFixtures";
import type { SourceProposal } from "../types/api";
import { act, paneProps, renderPane } from "./reviewPane";

describe("ProposeSourceChangeDialog", () => {
  it("creates a source proposal on submit", async () => {
    const user = userEvent.setup();
    const adapter = createMockAdapter([]);
    renderPane(
      adapter,
      <ProposeSourceChangeDialog
        open
        onOpenChange={() => {}}
        projectId="proj-1"
        blockId="b1"
        itemName="ui.json"
        sourceLocale="en-US"
        foundInLocale="fr-FR"
        initialSource="Colour picker"
        localeCount={3}
      />,
    );

    const textarea = screen.getByTestId("propose-source-text");
    await user.clear(textarea);
    await user.type(textarea, "Color picker");
    await user.click(screen.getByTestId("propose-source-submit"));

    await waitFor(() => expect(adapter.createSourceProposalCalls).toHaveLength(1));
    expect(adapter.createSourceProposalCalls[0]).toMatchObject({
      block_id: "b1",
      item_name: "ui.json",
      proposed_source: "Color picker",
      kind: "text-fix",
      found_in_locale: "fr-FR",
    });
  });

  it("disables submit when the source is unchanged (text-fix)", async () => {
    const adapter = createMockAdapter([]);
    renderPane(
      adapter,
      <ProposeSourceChangeDialog
        open
        onOpenChange={() => {}}
        projectId="proj-1"
        blockId="b1"
        itemName="ui.json"
        sourceLocale="en-US"
        initialSource="Colour picker"
      />,
    );
    expect(screen.getByTestId("propose-source-submit")).toBeDisabled();
  });

  it("makes the wider blast radius legible (re-drafts all locales)", () => {
    const adapter = createMockAdapter([]);
    renderPane(
      adapter,
      <ProposeSourceChangeDialog
        open
        onOpenChange={() => {}}
        projectId="proj-1"
        blockId="b1"
        itemName="ui.json"
        sourceLocale="en-US"
        initialSource="Colour picker"
        localeCount={3}
      />,
    );
    expect(screen.getByTestId("propose-source-impact").textContent).toContain("all 3 locales");
  });
});

describe("a proposed change to the source", () => {
  function open(over: Partial<SourceProposal> = {}, id = "sp-1") {
    const adapter = createMockAdapter([]);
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

  it("names the wording it read when it approves a text that a push sent", async () => {
    const { adapter } = open({
      kind: "approve",
      original_source: "Reset your password",
      proposed_source: "",
      source_revision: "r:0123456789abcdef",
    });
    expect(await screen.findByText("Approve this source text?")).toBeInTheDocument();
    expect(screen.getByText("Reset your password")).toBeInTheDocument();
    await userEvent.click(act("approve"));
    await waitFor(() =>
      expect(adapter.decideSourceProposalCalls).toMatchObject([
        { decision: "approve", sourceRevision: "r:0123456789abcdef" },
      ]),
    );
  });

  it("says that it no longer waits once it was decided", async () => {
    open({}, "sp-gone");
    expect(await screen.findByText("It no longer waits.")).toBeInTheDocument();
  });
});
