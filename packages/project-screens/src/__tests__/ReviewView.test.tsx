// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ReviewView, type ReviewViewProps } from "../ReviewView";
import { queueKey, type QueueEntry } from "../queue";
import {
  QUEUE_CHANGE,
  QUEUE_COUNTS,
  QUEUE_ENTRIES,
  QUEUE_SOURCE,
  QUEUE_SUGGESTIONS,
  QUEUE_TRANSLATIONS,
} from "../stories/fixtures";

function renderReview(over: Partial<ReviewViewProps> = {}) {
  const props = {
    entries: QUEUE_ENTRIES,
    counts: QUEUE_COUNTS,
    filter: {},
    onFilter: vi.fn(),
    onShowAll: vi.fn(),
    selected: queueKey(QUEUE_ENTRIES[0]),
    onSelect: vi.fn(),
    detail: <p>the change</p>,
    ...over,
  } satisfies ReviewViewProps;
  return { ...props, ...render(<ReviewView {...props} />) };
}

const slot = (name: string) => document.querySelector<HTMLElement>(`[data-slot='${name}']`);
const rows = () => screen.getAllByRole("option").map((r) => r.textContent);
const key = (k: string, target: Element | Window = document.body) =>
  fireEvent.keyDown(target, { key: k });

describe("the review queue", () => {
  it("lists every kind under a header of its own, with the counts as filters", () => {
    renderReview();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Review");
    expect(screen.getAllByRole("option")).toHaveLength(QUEUE_ENTRIES.length);
    const groups = screen.getAllByRole("group").map((g) => g.getAttribute("aria-labelledby"));
    expect(groups.filter(Boolean)).toHaveLength(5);
    expect(
      within(slot("review-filters")!)
        .getAllByRole("button")
        .map((b) => b.textContent),
    ).toEqual([
      "All10",
      "Changes1",
      "Suggestions4",
      "Conflicts1",
      "Source text1",
      "Translations3",
      "Assigned to me",
    ]);
  });

  it("shows a spinner at the end of the list while more rows load", () => {
    const onMore = vi.fn();
    const { rerender, ...props } = renderReview({ onMore });
    expect(screen.getByRole("button", { name: "Show more" })).toBeEnabled();
    expect(document.querySelector("[data-slot='more-rows'] svg")).toBeNull();
    rerender(<ReviewView {...props} onMore={onMore} loadingMore />);
    const more = screen.getByRole("button", { name: "Loading more" });
    expect(more).toBeDisabled();
    expect(more).toHaveAttribute("aria-busy", "true");
    expect(more.querySelector("svg")).not.toBeNull();
  });

  it("reads on before it says that nothing waits, when a page held nothing to list", () => {
    const onMore = vi.fn();
    const { rerender, ...props } = renderReview({
      entries: [],
      selected: null,
      detail: undefined,
      onMore,
    });
    expect(slot("review-empty")).toBeNull();
    expect(onMore).toHaveBeenCalledTimes(1);
    rerender(
      <ReviewView
        {...props}
        entries={[]}
        counts={QUEUE_COUNTS}
        filter={{}}
        selected={null}
        detail={undefined}
        onMore={undefined}
      />,
    );
    expect(slot("review-empty")).toHaveTextContent("Nothing waits for you.");
  });

  it("does not say that nothing waits while the first look runs", () => {
    renderReview({ entries: [], selected: null, detail: undefined, looking: true });
    expect(slot("review-empty")).toBeNull();
    expect(slot("looking")).toHaveTextContent("Looking through your files");
  });

  it("draws no filter for a kind the reader may not decide", () => {
    renderReview({
      counts: { ...QUEUE_COUNTS, kinds: QUEUE_COUNTS.kinds.filter((k) => k.kind !== "suggestion") },
      entries: QUEUE_TRANSLATIONS,
    });
    expect(slot("review-kind-suggestion")).toBeNull();
    expect(slot("review-assigned")).toBeNull();
    expect(slot("review-kind-translation")).toBeInTheDocument();
  });

  it("narrows to one kind and back", async () => {
    const { onFilter, rerender, ...rest } = renderReview({ filter: { locale: "nb" } });
    await userEvent.click(slot("review-kind-suggestion")!);
    expect(onFilter).toHaveBeenLastCalledWith({ locale: "nb", kind: "suggestion" });
    rerender(<ReviewView {...rest} onFilter={onFilter} filter={{ kind: "suggestion" }} />);
    expect(slot("review-kind-suggestion")).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(slot("review-kind-suggestion")!);
    expect(onFilter).toHaveBeenLastCalledWith({ kind: undefined });
  });

  it("names the project of each group where the queue covers several", () => {
    renderReview({ showProjects: true, entries: [QUEUE_SOURCE, ...QUEUE_TRANSLATIONS] });
    expect(screen.getByRole("group", { name: "Source text · KapiMart" })).toBeInTheDocument();
    expect(
      within(screen.getByRole("group", { name: "Translations · KapiMart" })).getAllByRole("option"),
    ).toHaveLength(2);
    expect(
      within(screen.getByRole("group", { name: "Translations · Fernwell" })).getAllByRole("option"),
    ).toHaveLength(1);
  });

  it("names a group of the whole workspace beside the groups of projects", () => {
    const change = { ...QUEUE_CHANGE, project: "p1", project_name: "KapiMart" };
    renderReview({
      entries: [
        change,
        { ...QUEUE_CHANGE, id: "cs-2", project: undefined, project_name: undefined },
      ],
      showProjects: true,
    });
    expect(screen.getByRole("group", { name: "Changes · KapiMart" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Changes · Whole workspace" })).toBeInTheDocument();
  });

  it("says whose an item is", () => {
    const mine = { ...QUEUE_SUGGESTIONS[0], mine: true };
    const assigned = { ...QUEUE_SUGGESTIONS[1], assignee: { id: "u2", name: "Maria Schmidt" } };
    const own: QueueEntry = { ...QUEUE_CHANGE, own: true, mine: true };
    renderReview({ entries: [own, mine, assigned] });
    const [first, second, third] = rows();
    expect(first).toContain("Yours, with another member");
    expect(second).toMatch(/Yours$/);
    expect(third).toMatch(/Maria Schmidt$/);
  });

  it("marks a proposal that can't be approved any more", () => {
    renderReview({
      entries: [
        { ...QUEUE_SOURCE, id: "s-changed", outdated: "changed" },
        { ...QUEUE_SOURCE, id: "s-open" },
      ],
    });
    const marked = screen.getAllByRole("option").map((r) => r.textContent?.includes("Out of date"));
    expect(marked).toEqual([true, false]);
  });

  it("moves with j and k from anywhere but a field", () => {
    const onSelect = vi.fn();
    renderReview({ selected: queueKey(QUEUE_ENTRIES[1]), onSelect });
    key("j");
    expect(onSelect).toHaveBeenLastCalledWith(queueKey(QUEUE_ENTRIES[2]));
    key("k");
    expect(onSelect).toHaveBeenLastCalledWith(queueKey(QUEUE_ENTRIES[0]));
    onSelect.mockClear();
    const field = document.body.appendChild(document.createElement("input"));
    key("j", field);
    field.remove();
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("keeps the item while its text is edited", () => {
    const onSelect = vi.fn();
    renderReview({ onSelect, detail: <div data-editing /> });
    key("j");
    expect(onSelect).not.toHaveBeenCalled();
  });

  it("reads the next page when the selection comes near the end", () => {
    const onMore = vi.fn();
    const entries = Array.from({ length: 40 }, (_, i) => ({
      ...QUEUE_TRANSLATIONS[0],
      id: `b${i}::nb`,
    }));
    const { rerender, ...props } = renderReview({
      entries,
      onMore,
      selected: queueKey(entries[3]),
    });
    expect(onMore).not.toHaveBeenCalled();
    rerender(<ReviewView {...props} selected={queueKey(entries[36])} />);
    expect(onMore).toHaveBeenCalledTimes(1);
  });

  it("says that nothing waits, and under a filter offers the whole queue", async () => {
    const empty = { entries: [], detail: undefined, selected: null };
    const { onShowAll, rerender, ...props } = renderReview(empty);
    expect(screen.getByText("Nothing waits for you.")).toBeInTheDocument();
    rerender(<ReviewView {...props} onShowAll={onShowAll} filter={{ locale: "nb" }} />);
    expect(screen.getByText("Nothing waits here.")).toBeInTheDocument();
    await userEvent.click(slot("review-show-all")!);
    expect(onShowAll).toHaveBeenCalled();
  });

  it("says that the reader may not decide a kind the address names", () => {
    renderReview({
      entries: [],
      detail: undefined,
      selected: null,
      filter: { kind: "change" },
      counts: { ...QUEUE_COUNTS, kinds: QUEUE_COUNTS.kinds.filter((k) => k.kind !== "change") },
    });
    expect(screen.getByText("You can’t decide changes here.")).toBeInTheDocument();
  });

  it("offers the items left for later, in the list and where nothing else waits", async () => {
    const later = { count: 2, onShow: vi.fn() };
    const { rerender, ...props } = renderReview({ later });
    await userEvent.click(within(screen.getByRole("listbox")).getByText("Show 2 left for later"));
    rerender(<ReviewView {...props} entries={[]} detail={undefined} selected={null} />);
    expect(screen.getByText("You left the rest for later.")).toBeInTheDocument();
    await userEvent.click(slot("review-show-later")!);
    expect(later.onShow).toHaveBeenCalledTimes(2);
  });

  it("asks for whom an item is only where items are assigned to people", () => {
    const { rerender, ...props } = renderReview();
    expect(slot("review-assigned")).toBeInTheDocument();
    rerender(<ReviewView {...props} assigns={false} />);
    expect(slot("review-assigned")).toBeNull();
  });

  it("does not claim that nothing waits where some of it could not be read", () => {
    renderReview({
      entries: [],
      detail: undefined,
      selected: null,
      emptyTitle: "Nothing waits in the content that could be read.",
    });
    expect(
      screen.getByText("Nothing waits in the content that could be read."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Nothing waits for you.")).toBeNull();
  });

  it("draws the host's own filter beside its own", () => {
    renderReview({ moreFilters: <button>Collection</button> });
    expect(within(slot("review-filters")!).getByText("Collection")).toBeInTheDocument();
  });

  it("clears what the address narrows it to", async () => {
    const onClear = vi.fn();
    renderReview({
      scopes: [{ id: "document", what: "Document", label: "docs/tracking.md", onClear }],
    });
    await userEvent.click(
      screen.getByRole("button", { name: "Stop showing only Document: docs/tracking.md" }),
    );
    expect(onClear).toHaveBeenCalled();
  });
});
