// The panes of the suggestions a workspace holds beside the project's own
// questions: a proposed term, and a word rule from corrections.
import { describe, it, expect, vi } from "vite-plus/test";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ContextCard, RuleWhere } from "@neokapi/bowrain-client";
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

const valueOf = (field: HTMLElement) => (field as HTMLInputElement).value;
/** The line that shows a term of the concept. */
const line = (text: string) => screen.getByText(text).parentElement;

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

  it("shows the forms it is kept with, each changed or taken out", async () => {
    const { adapter, onAnswered } = open();
    const forms = within(await screen.findByRole("group", { name: "Forms" }));
    const values = () => forms.queryAllByRole("textbox", { name: "Form" }).map(valueOf);
    expect(values()).toEqual(["sporingssiden", "sporingssider", "sporingssidene"]);
    await userEvent.click(forms.getByRole("button", { name: "Remove “sporingssider”" }));
    expect(values()).toEqual(["sporingssiden", "sporingssidene"]);
    expect(forms.getAllByRole("textbox")[1]).toHaveFocus();
    await userEvent.type(forms.getAllByRole("textbox")[0], "e");
    await userEvent.click(forms.getByRole("button", { name: "Add form" }));
    await userEvent.keyboard("sporingsside-");
    await userEvent.click(act("keep"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalled());
    const [sent] = adapter.decideContextCardCalls;
    expect(sent.forms).toEqual(["sporingssidene", "sporingssidene", "sporingsside-"]);
    expect(sent.text).toBeUndefined();
  });

  it("is kept as proposed without a word about its forms", async () => {
    const { adapter, onAnswered } = open();
    await screen.findByRole("group", { name: "Forms" });
    await userEvent.click(act("keep"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalled());
    const [sent] = adapter.decideContextCardCalls;
    expect([sent.text, sent.forms]).toEqual([undefined, undefined]);
  });

  it("drops the proposed forms for a term in the reader's own wording", async () => {
    open();
    const wording = await screen.findByRole("textbox", { name: "Wording to keep" });
    await userEvent.type(wording, "n");
    expect(screen.queryByRole("textbox", { name: "Form" })).toBeNull();
    await userEvent.type(wording, "{Backspace}");
    expect(screen.getAllByRole("textbox", { name: "Form" })).toHaveLength(3);
  });

  it("names the forms to a reader who may not keep it", async () => {
    open({ actions: ["reject"], keep_refused: "own_work" });
    expect(await screen.findByText("sporingsside")).toBeVisible();
    expect(line("sporingsside")).toHaveTextContent(
      "also sporingssiden, sporingssider, sporingssidene",
    );
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("shows what a keep leaves of the term, in the wording the reader gives it", async () => {
    open();
    const wording = await screen.findByRole("textbox", { name: "Wording to keep" });
    expect(screen.getByText("Where a parcel is now.")).toBeInTheDocument();
    expect(line("tracking page")).toHaveTextContent(/^tracking pageApproved$/);
    expect(line("sporing")).toHaveTextContent(/^sporingDeprecated$/);
    expect(line("sporingsside")).toHaveTextContent(/^sporingssidePreferredNewalso sporingssiden, /);

    await userEvent.clear(wording);
    await userEvent.type(wording, "følgeside");
    expect(line("følgeside")).toHaveTextContent(/^følgesidePreferredNew$/);
    expect(screen.queryByText("sporingsside")).toBeNull();
    expect(line("sporing")).toHaveTextContent(/^sporingDeprecated$/);

    // A term it has already is the one to use from then on, and not added.
    await userEvent.clear(wording);
    await userEvent.type(wording, "Sporing");
    expect(line("sporing")).toHaveTextContent(/^sporingDeprecatedPreferred$/);
    expect(screen.queryByText("Sporing")).toBeNull();
  });

  it("says before the approval that the owner approves their own work alone", async () => {
    const approval = { waiting: ["op1"], changes: [], digest: "d1" };
    open({ basis: "solo_owner", approval });
    expect(
      await screen.findByText(
        "You wrote this and nobody else here can approve it, so you approve it yourself.",
      ),
    ).toBeVisible();
    cleanup();
    open({ basis: "peer", approval });
    await screen.findByRole("textbox", { name: "Wording to keep" });
    expect(screen.queryByText(/nobody else here can approve it/)).toBeNull();
  });

  it("says that a rule was kept once, and why it waits again", async () => {
    open({ lapsed: { by: "Ada Lovelace", why: "rights" } });
    expect(
      await screen.findByText("Kept by Ada Lovelace, who can no longer decide about this term."),
    ).toBeVisible();
    cleanup();
    open({ lapsed: { why: "rights" } });
    expect(
      await screen.findByText("Kept by a member who can no longer decide about this term."),
    ).toBeVisible();
    cleanup();
    open({ lapsed: { by: "Ada Lovelace", why: "token" } });
    expect(
      await screen.findByText(
        "Kept by Ada Lovelace with an API token that has no right to decide about this term.",
      ),
    ).toBeVisible();
    cleanup();
    open({ lapsed: { by: "Ada Lovelace", why: "terms" } });
    expect(
      await screen.findByText("Kept by Ada Lovelace, but this is the preferred word in the terms."),
    ).toBeVisible();
    cleanup();
    open({ actions: ["reject"], keep_refused: "dates", lapsed: { by: "Ada", why: "dates" } });
    expect(
      await screen.findByText(
        "The dates of this rule are too far away, so nobody can keep it. Reject it.",
      ),
    ).toBeVisible();
    expect(screen.queryByText(/Kept by/)).toBeNull();
  });

  it("says that a term also applies where the reader manages none", async () => {
    open({ actions: ["reject"], keep_refused: "elsewhere" });
    expect(
      await screen.findByText(
        "This also applies where you don’t manage terms, so another member keeps it.",
      ),
    ).toBeInTheDocument();
    expect(act("keep")).toBeDisabled();
    expect(act("reject")).toBeEnabled();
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

  it("is suggested by a reader who may not decide it, who is offered no Reject", async () => {
    const { adapter, onAnswered } = open({ actions: ["keep", "edit", "later"], suggests: true });
    await waitFor(() => expect(act("keep")).toBeEnabled());
    expect(act("keep")).toHaveTextContent("Suggest");
    expect(act("reject")).toBeNull();
    fireEvent.keyDown(document.body, { key: "r" });
    vi.spyOn(adapter, "decideContextCard").mockResolvedValue({ outcome: "suggested" });
    await userEvent.click(act("keep"));
    await waitFor(() =>
      expect(onAnswered).toHaveBeenCalledWith({
        outcome: "decided",
        message: "Saved as your suggestion. Another member decides it.",
      }),
    );
    expect(adapter.decideContextCard).toHaveBeenCalledTimes(1);
  });

  const suggested = (over: object) => ({
    ...termCard.translation!,
    suggested: [{ by: "Mai Berg", text: "sporing", forms: ["sporinger"], at: "", ...over }],
  });

  it("says that the reader suggested it, and what", async () => {
    open({
      actions: ["later"],
      keep_refused: "suggested",
      translation: suggested({ mine: true }),
    });
    expect(
      await screen.findByText("You suggested this. Another member decides it."),
    ).toBeInTheDocument();
    const row = within(screen.getByRole("listitem"));
    expect(row.getByText("sporing, sporinger")).toBeInTheDocument();
    expect(row.getByText("You")).toBeInTheDocument();
    expect(row.queryByRole("button")).toBeNull();
    expect(act("keep")).toBeDisabled();
  });

  it("takes its words from the card when it is opened by its address", async () => {
    const { read } = open({ text: "Where a parcel is now." }, undefined, {
      ...termEntry,
      line: "",
      term: { item: termItem, text: "" },
    });
    expect(
      await screen.findByText("Translate “tracking page” as “sporingsside”"),
    ).toBeInTheDocument();
    expect(screen.getByText("Where a parcel is now.")).toBeInTheDocument();
    await waitFor(() =>
      expect(read).toHaveBeenCalledWith(expect.objectContaining({ ref: shopPlace })),
    );
  });

  it("shows what a member suggests, which the reader takes over and keeps", async () => {
    const { adapter, onAnswered } = open({ translation: suggested({}) });
    const row = within(await screen.findByRole("listitem"));
    expect(row.getByText("Mai Berg")).toBeInTheDocument();
    await userEvent.click(row.getByRole("button", { name: "Use “sporing”" }));
    expect(screen.getByRole("textbox", { name: "Wording to keep" })).toHaveValue("sporing");
    expect(screen.getAllByRole("textbox", { name: "Form" }).map(valueOf)).toEqual(["sporinger"]);
    await userEvent.click(act("keep"));
    await waitFor(() => expect(onAnswered).toHaveBeenCalled());
    expect(adapter.decideContextCardCalls).toMatchObject([
      { action: "keep", text: "sporing", forms: ["sporinger"] },
    ]);
  });

  it("names a member whose account has no name in words", async () => {
    open({ translation: suggested({ by: "" }) });
    expect(within(await screen.findByRole("listitem")).getByText("Unnamed member")).toBeVisible();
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
    expect(line("sporingsside")).toHaveTextContent("sporingssideApprovedNew");
    expect(line("suivi")).toHaveTextContent("suiviAdmittedForbidden");
    expect(line("tracking page")).toHaveTextContent(
      /^tracking pageApprovedalso tracking pages ?Newuntil Jun 30, 2027 ?New$/,
    );
    expect(screen.getByText("In a check").nextSibling).toHaveTextContent("Fails Reports");
    expect(screen.getByText("Applies in").nextSibling).toHaveTextContent(
      /^Returns portal, Storefront$/,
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

  it.each([
    ["from the queue", removedTermsEntry],
    [
      "by its address",
      { ...removedTermsEntry, line: "", term: { item: removedTermsCard.item, text: "" } },
    ],
  ])("names what it removes, and counts the links it changes, opened %s", async (_, entry) => {
    const adapter = createMockAdapter([]);
    adapter.contextCards = [removedTermsCard];
    adapter.contextUses = { blocks: 0, places: [], complete: true };
    renderPane(
      adapter,
      <TermDetail
        {...paneProps(entry)}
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

  it("says where a term applies, with the projects a reader decides in", async () => {
    const [write] = suggestedTermCard.writes!;
    const places = [
      [{ projects: undefined }, "This project and others"],
      [{ more_projects: 1 }, "Returns portal, Storefront and 1 other project"],
      [{ more_projects: 4 }, "Returns portal, Storefront and 4 other projects"],
    ] as const;
    for (const [place, words] of places) {
      const adapter = createMockAdapter([]);
      adapter.contextCards = [
        { ...suggestedTermCard, writes: [{ ...write, was: undefined, ...place }] },
      ];
      adapter.contextUses = { blocks: 0, places: [], complete: true };
      const { unmount } = renderPane(
        adapter,
        <TermDetail
          {...paneProps(suggestedTermEntry)}
          item={suggestedTermCard.item}
          projectId="p1"
          stream="main"
        />,
      );
      expect((await screen.findByText("Applies in")).nextSibling).toHaveTextContent(words);
      unmount();
    }
  });

  it("names the part of the project a rule applies to", async () => {
    const own = { name: "Online Store", files: ["error-messages.properties"] };
    const more = { name: ".", files: ["a.md", "b.md", "c.md"], more_files: 2 };
    const parts = [
      [{ kind: "nowhere" }, "No file of this project"],
      [{ kind: "project" }, "This project"],
      [
        { kind: "part", groups: [{ name: "Website" }, own] },
        "Websiteerror-messages.properties in Online Store",
      ],
      [
        { kind: "part", groups: [more] },
        "a.md, b.md, c.md and 2 more files in the project’s root folder",
      ],
    ] as const;
    const write = { ...suggestedTermCard.writes![0], was: undefined, applies: "project" as const };
    for (const [where, words] of parts) {
      for (const writes of [undefined, [write]]) {
        const adapter = createMockAdapter([]);
        adapter.contextCards = [
          {
            ...suggestedTermCard,
            writes,
            where: { level: "project", coordinates: { channel: "a" }, in: where as RuleWhere },
          },
        ];
        adapter.contextUses = { blocks: 0, places: [], complete: true };
        const { unmount } = renderPane(
          adapter,
          <TermDetail
            {...paneProps(suggestedTermEntry)}
            item={suggestedTermCard.item}
            projectId="p1"
            stream="main"
          />,
        );
        expect((await screen.findByText("Applies in")).nextSibling?.textContent).toBe(words);
        unmount();
      }
    }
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
