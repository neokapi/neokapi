// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { NeedsYou, type NeedsYouProps } from "../NeedsYou";
import { queueTotal, type QueueCounts } from "../queue";

afterEach(cleanup);

const COUNTS: QueueCounts = {
  kinds: [
    { kind: "change", waiting: 3 },
    { kind: "suggestion", waiting: 0 },
    { kind: "source", waiting: 1 },
    { kind: "translation", waiting: 1200 },
  ],
  languages: [
    { locale: "de", waiting: 200 },
    { locale: "fr", waiting: 1000 },
    { locale: "ja", waiting: 0 },
  ],
};

const show = (props: Partial<NeedsYouProps>) =>
  render(<NeedsYou link={(to, p) => <a href={`#${JSON.stringify(to)}`} {...p} />} {...props} />);

const rows = () =>
  Array.from(document.querySelectorAll<HTMLElement>('[data-slot="needs-you-row"]'));

describe("NeedsYou", () => {
  it("has a row for each kind that waits, whose numbers add up to the one in the menu", () => {
    show({ counts: COUNTS });
    const numbers = rows().map((r) => Number(r.firstElementChild!.textContent!.replace(/\D/g, "")));
    expect(numbers).toEqual([3, 1, 1200]);
    expect(numbers.reduce((a, b) => a + b, 0)).toBe(queueTotal(COUNTS));
    expect(screen.getByRole("heading").textContent).toContain("1,204");
  });

  it("says the number of a single row once", () => {
    show({ counts: { ...COUNTS, kinds: [{ kind: "change", waiting: 3 }] } });
    expect(rows()[0].textContent).toContain("3");
    expect(screen.getByRole("heading").textContent).toBe("Needs you");
  });

  it("keeps Review's order of the kinds, however many wait", () => {
    show({ counts: { ...COUNTS, kinds: [...COUNTS.kinds].reverse() } });
    expect(rows().map((r) => r.dataset.kind)).toEqual(["change", "source", "translation"]);
  });

  it("opens Review on the kind, and on a language of the translations", () => {
    show({ counts: COUNTS });
    const [change, , translations] = rows();
    expect(within(change).getByRole("link").getAttribute("href")).toBe('#{"kind":"change"}');
    expect(
      within(translations)
        .getAllByRole("link")
        .map((l) => l.getAttribute("href")),
    ).toEqual([
      '#{"kind":"translation"}',
      '#{"kind":"translation","locale":"fr"}',
      '#{"kind":"translation","locale":"de"}',
    ]);
  });

  it("shows paused work without a number, also where nothing waits", () => {
    show({
      counts: { kinds: [], languages: [] },
      paused: [{ id: "k", title: "AI drafting is paused", action: <button>AI settings</button> }],
    });
    expect(rows()).toEqual([]);
    expect(screen.getByText("AI drafting is paused")).toBeTruthy();
    expect(screen.getByRole("button", { name: "AI settings" })).toBeTruthy();
    expect(screen.queryByText("Nothing waits for you")).toBeNull();
  });

  it("does not say that nothing waits while the first look runs", () => {
    const { unmount } = show({ counts: { kinds: [], languages: [] }, looking: true });
    expect(screen.getByRole("status").textContent).toContain("Looking through your files");
    expect(screen.queryByText("Nothing waits for you")).toBeNull();
    unmount();
    show({ counts: COUNTS, looking: true });
    expect(rows().length).toBe(3);
    expect(screen.queryByText("Looking through your files")).toBeNull();
  });

  it("says that nothing waits, and tells it from counts that are not read yet", () => {
    const { unmount } = show({ counts: { kinds: [], languages: [] } });
    expect(screen.getByText("Nothing waits for you")).toBeTruthy();
    unmount();
    show({});
    expect(screen.queryByText("Nothing waits for you")).toBeNull();
  });
});
