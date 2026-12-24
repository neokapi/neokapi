// The panes of the suggestions a workspace holds beside the project's own
// questions: a proposed term, and a word rule from corrections.
import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ContextCard } from "@neokapi/bowrain-client";
import { CorrectionDetail } from "../components/review/CorrectionDetail";
import { TermDetail } from "../components/review/TermDetail";
import { apiErrorFromResponse } from "../errors/ApiError";
import { createMockAdapter, type MockAdapter } from "../stories/mock-adapter";
import {
  correctionEntry,
  sampleCorrection,
  shopPlace,
  otherProjectTermCard,
  otherProjectTermEntry,
  removedTermsCard,
  removedTermsEntry,
  suggestedTermCard,
  suggestedTermEntry,
  termCard,
  termEntry,
  termItem,
} from "../stories/reviewFixtures";
import { act, paneProps, renderPane } from "./reviewPane";

describe("a proposed term", () => {
  function open(
    over: Partial<ContextCard> = {},
    prepare?: (adapter: MockAdapter) => void,
    entry = termEntry,
  ) {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [{ ...termCard, ...over }];
    adapter.contextUses = { blocks: 12, places: [shopPlace], complete: false };
    prepare?.(adapter);
    const props = paneProps(entry);
    renderPane(adapter, <TermDetail {...props} item={termItem} projectId="p1" stream="main" />);
    return { adapter, ...props };
  }

  it("asks whether to keep it, and shows where the term is written", async () => {
    const { read } = open();
    expect(screen.getByText("Translate “tracking page” as “sporingsside”")).toBeInTheDocument();
    await waitFor(() =>
      expect(read).toHaveBeenCalledWith(expect.objectContaining({ ref: shopPlace })),
    );
    // The walk stopped early, so the count is the least there are.
    expect(screen.getByText(/at least 12/i)).toBeInTheDocument();
  });

  it("is kept in the reader's own wording, on the revision that was read", async () => {
    const { adapter, onAnswered } = open();
    const wording = await screen.findByRole("textbox", { name: "Wording to keep" });
    await userEvent.clear(wording);
    await userEvent.type(wording, "sporing{Enter}");
    await waitFor(() =>
      expect(onAnswered).toHaveBeenCalledWith(expect.objectContaining({ outcome: "decided" })),
    );
    expect(adapter.decideContextCardCalls).toMatchObject([
      { item: termItem, action: "keep", text: "sporing", revision: "r1", base_revision: "c1" },
    ]);
  });

  it("is kept once by Enter, and never by the Enter that ends a composition", async () => {
    const { adapter } = open({}, (a) => {
      a.decideContextCard = vi.fn(() => new Promise<never>(() => {}));
    });
    const wording = await screen.findByRole("textbox", { name: "Wording to keep" });
    fireEvent.keyDown(wording, { key: "Enter", isComposing: true });
    expect(adapter.decideContextCard).not.toHaveBeenCalled();
    fireEvent.keyDown(wording, { key: "Enter" });
    await waitFor(() => expect(act("keep")).toBeDisabled());
    fireEvent.keyDown(wording, { key: "Enter" });
    expect(adapter.decideContextCard).toHaveBeenCalledTimes(1);
  });

  it("shows a character that would hide or reorder the wording it proposes", async () => {
    const proposed = "sporing\u202egro.elpmaxe";
    open({ translation: { ...termCard.translation!, proposed } }, undefined, {
      ...termEntry,
      term: { ...termEntry.term!, translation: proposed },
    });
    const wording = await screen.findByRole("textbox", { name: "Wording to keep" });
    expect(wording).toHaveValue(proposed);
    expect(
      screen.getByText("Translate “tracking page” as “sporing\\u202egro.elpmaxe”"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("With its hidden characters: sporing\\u202egro.elpmaxe"),
    ).toBeInTheDocument();
  });

  it("offers no Keep to its author, and says who keeps it", async () => {
    open({ actions: ["reject"], keep_refused: "own_work" });
    await waitFor(() => expect(act("keep")).toBeDisabled());
    expect(act("keep").title).not.toBe("");
    expect(screen.getByText(act("keep").title)).toBeInTheDocument();
  });

  it("reads the proposal again when it changed since it was read", async () => {
    const stale = apiErrorFromResponse(
      409,
      JSON.stringify({ error: "the proposal has changed", code: "stale" }),
    );
    const reads = vi.fn();
    const { onAnswered } = open({}, (adapter) => {
      const read = adapter.getContextCard;
      adapter.getContextCard = (...args) => {
        reads();
        return read(...args);
      };
      vi.spyOn(adapter, "decideContextCard").mockRejectedValue(stale);
    });
    await waitFor(() => expect(act("keep")).toBeEnabled());
    await userEvent.click(act("keep"));
    await waitFor(() => expect(reads).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("alert")).toBeInTheDocument();
    expect(onAnswered).not.toHaveBeenCalled();
  });

  it("says that it no longer waits once it was decided", async () => {
    open({ item: { kind: "term_proposal", id: "another" } });
    expect(await screen.findByText("It no longer waits.")).toBeInTheDocument();
  });
});

describe("a term somebody suggested", () => {
  it("shows what it would change, and is kept or rejected as a whole", async () => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [suggestedTermCard];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    const props = paneProps(suggestedTermEntry);
    const { container } = renderPane(
      adapter,
      <TermDetail {...props} item={suggestedTermCard.item} projectId="p1" stream="main" />,
    );
    expect(screen.getByText("Change the term “tracking page”")).toBeInTheDocument();
    await waitFor(() => expect(act("keep")).toBeEnabled());
    const crossedOut = [...container.querySelectorAll("del")].map((e) => e.textContent);
    expect(crossedOut).toEqual(["Where an order is.", "sporing", "Fails"]);
    const line = (text: string) => screen.getByText(text).parentElement;
    expect(line("sporingsside")).toHaveTextContent("sporingssideApprovedNew");
    expect(line("suivi")).toHaveTextContent("suiviAdmittedForbidden");
    expect(line("tracking page")).toHaveTextContent(
      /^tracking pageApprovedalso tracking pages ?Newuntil Jun 30, 2027 ?New$/,
    );
    expect(screen.getByText("In a check").nextSibling).toHaveTextContent("Fails Reports");
    expect(screen.getByText("Applies in").nextSibling).toHaveTextContent(
      /^This project and others$/,
    );
    expect(screen.getByText("It also changes details that aren’t shown here.")).toBeInTheDocument();
    expect(act("reject")).toHaveTextContent("Reject");

    await userEvent.click(act("keep"));
    await waitFor(() =>
      expect(props.onAnswered).toHaveBeenCalledWith(
        expect.objectContaining({ outcome: "decided" }),
      ),
    );
    expect(adapter.decideContextCardCalls).toMatchObject([
      {
        item: { kind: "op", id: "op-1" },
        action: "keep",
        revision: "op-1",
        base_revision: "base-1",
      },
    ]);
  });

  it("names what it removes, and counts the links it changes", async () => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [removedTermsCard];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    renderPane(
      adapter,
      <TermDetail
        {...paneProps(removedTermsEntry)}
        item={removedTermsCard.item}
        projectId="p1"
        stream="main"
      />,
    );
    await waitFor(() => expect(act("keep")).toBeEnabled());
    expect(
      screen.getByText("Remove “parcel page” and 1 more term · Change 3 links between terms"),
    ).toBeInTheDocument();
    expect(screen.getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "parcel page",
      "waybillOther projects keep it",
    ]);
    expect(screen.getByText("Links between terms").nextSibling).toHaveTextContent(
      "1 added · 2 removed",
    );
    expect(act("reject")).toHaveTextContent("Reject");
  });

  it("offers no Keep for a term of another project", async () => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [otherProjectTermCard];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    renderPane(
      adapter,
      <TermDetail
        {...paneProps(otherProjectTermEntry)}
        item={otherProjectTermCard.item}
        projectId="p1"
        stream="main"
      />,
    );
    expect(
      await screen.findByText("This changes a term of another project, so it can’t be kept here."),
    ).toBeInTheDocument();
    expect(act("keep")).toBeDisabled();
    expect(act("reject")).toBeEnabled();
    expect(act("reject")).toHaveTextContent("Reject");
  });

  it("shows the term as it is now when somebody changed it in the meantime", async () => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [suggestedTermCard];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    const props = paneProps(suggestedTermEntry);
    renderPane(
      adapter,
      <TermDetail {...props} item={suggestedTermCard.item} projectId="p1" stream="main" />,
    );
    await waitFor(() => expect(act("keep")).toBeEnabled());
    const [write] = suggestedTermCard.writes!;
    adapter.decideContextCard = async () => {
      adapter.contextCards = [
        {
          ...suggestedTermCard,
          base_revision: "base-2",
          writes: [{ ...write, was: { ...write.was!, definition: "Where a parcel is." } }],
        },
      ];
      throw apiErrorFromResponse(409, JSON.stringify({ error: "it changed", code: "stale" }));
    };
    await userEvent.click(act("keep"));
    expect(
      await screen.findByText("This changed. Read it again before you decide."),
    ).toBeInTheDocument();
    expect(await screen.findByText("Where a parcel is.")).toBeInTheDocument();
    expect(props.onAnswered).not.toHaveBeenCalled();
  });

  it("is a term or not a term when the project does not have it yet", async () => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [
      { ...suggestedTermCard, writes: [{ ...suggestedTermCard.writes![0], was: undefined }] },
    ];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    const { container } = renderPane(
      adapter,
      <TermDetail
        {...paneProps({
          ...suggestedTermEntry,
          term: { ...suggestedTermEntry.term!, edit: false },
        })}
        item={suggestedTermCard.item}
        projectId="p1"
        stream="main"
      />,
    );
    await waitFor(() => expect(act("keep")).toBeEnabled());
    expect(act("reject")).toHaveTextContent("Not a term");
    expect(container.querySelector("del")).toBeNull();
  });
});

describe("a word rule from corrections", () => {
  function open(scope?: { projectId: string; stream: string }) {
    const adapter = createMockAdapter([]);
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    const promote = vi.spyOn(adapter, "promoteVoiceRule");
    const reject = vi.spyOn(adapter, "rejectVoiceRule");
    const props = paneProps(correctionEntry);
    renderPane(
      adapter,
      <CorrectionDetail {...props} correction={sampleCorrection} scope={scope} />,
    );
    return { promote, reject, ...props };
  }

  it("is kept in the wording the reader leaves in the field", async () => {
    const { promote, onAnswered } = open();
    expect(screen.getByText("Write “use”, not “utilize”")).toBeInTheDocument();
    expect(screen.getByText("Corrected 4 times")).toBeInTheDocument();
    const field = screen.getByRole("textbox", { name: "Write instead" });
    await userEvent.clear(field);
    await userEvent.type(field, "apply");
    await userEvent.click(act("keep"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalledWith({ outcome: "decided" }));
    expect(promote).toHaveBeenCalledWith("demo", "vp-1", {
      term: "utilize",
      replacement: "apply",
      correction_count: 4,
    });
  });

  it("is kept once by Enter, and never by the Enter that ends a composition", async () => {
    const { promote } = open();
    promote.mockImplementation(() => new Promise<never>(() => {}));
    const field = screen.getByRole("textbox", { name: "Write instead" });
    fireEvent.keyDown(field, { key: "Enter", isComposing: true });
    fireEvent.keyDown(field, { key: "Enter" });
    await waitFor(() => expect(act("keep")).toBeDisabled());
    fireEvent.keyDown(field, { key: "Enter" });
    expect(promote).toHaveBeenCalledTimes(1);
  });

  it("is dropped by its key", async () => {
    const { reject, onAnswered } = open();
    fireEvent.keyDown(document.body, { key: "r" });
    await waitFor(() => expect(onAnswered).toHaveBeenCalled());
    expect(reject).toHaveBeenCalledWith("demo", "vp-1", { term: "utilize", replacement: "use" });
  });

  it("says why it shows no document while no project is picked", () => {
    open();
    expect(document.querySelector("[data-slot='review-no-place']")).toHaveTextContent(
      "This applies to the whole workspace. Pick a project to see where it writes “utilize”.",
    );
  });

  it("looks the wording up in the picked project", async () => {
    open({ projectId: "p1", stream: "main" });
    await waitFor(() =>
      expect(document.querySelector("[data-slot='review-no-place']")).toHaveTextContent(/.+/),
    );
  });
});
