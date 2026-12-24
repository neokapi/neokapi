// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import type { Passage, PassageRequest } from "@neokapi/contract-types";
import { PassagePlaces, type PassagePlacesProps } from "../components/passage";
import { passage, unit } from "../stories/preview/passages";

afterEach(cleanup);

/** Answers each block with a paragraph that names it. */
const read = vi.fn(async ({ ref }: PassageRequest): Promise<Passage> => {
  const at = { doc: ref.doc, block: ref.block! };
  return passage({
    ref: at,
    units: [unit(at.block, "paragraph", `Paragraph ${at.block}`, {}, at.doc)],
  });
});
afterEach(() => read.mockClear());

const at = (...blocks: string[]) => blocks.map((block) => ({ doc: "docs/guide.md", block }));
const position = () =>
  document.querySelector<HTMLElement>("[data-passage-position]")?.textContent ?? null;
const button = (name: string) => screen.getByRole("button", { name });
const show = (over: Partial<PassagePlacesProps> = {}) => (
  <PassagePlaces label="What becomes a finding" places={at("a", "b", "c")} read={read} {...over} />
);

describe("PassagePlaces", () => {
  it("reads the places one at a time, under what they have in common", async () => {
    render(show());
    const section = screen.getByRole("region", { name: "What becomes a finding" });
    expect(await within(section).findByText("Paragraph a")).toBeTruthy();
    expect(position()).toBe("1 of 3");
    expect(read).toHaveBeenCalledTimes(1);

    await userEvent.click(button("Next place"));
    expect(await screen.findByText("Paragraph b")).toBeTruthy();
    expect(screen.queryByText("Paragraph a")).toBeNull();
    expect(position()).toBe("2 of 3");
    await userEvent.click(button("Previous place"));
    expect(await screen.findByText("Paragraph a")).toBeTruthy();
  });

  it("stops at either end, and keeps the keyboard on the button there", async () => {
    render(show({ places: at("a", "b") }));
    expect(button("Previous place").getAttribute("aria-disabled")).toBe("true");
    const next = button("Next place");
    next.focus();
    await userEvent.keyboard("{Enter}{Enter}{Enter}");
    expect(position()).toBe("2 of 2");
    expect(next.getAttribute("aria-disabled")).toBe("true");
    expect(document.activeElement).toBe(next);
  });

  it("starts again at other places, and stays where it is when the same list is built afresh", async () => {
    const { rerender } = render(show());
    await userEvent.click(button("Next place"));
    rerender(show({ places: at("a", "b", "c") }));
    expect(position()).toBe("2 of 3");
    rerender(show({ places: at("d", "e") }));
    expect(position()).toBe("1 of 2");
    expect(await screen.findByText("Paragraph d")).toBeTruthy();
  });

  it("says how many there are when only the first are listed", () => {
    render(show({ total: 4046 }));
    expect(position()).toBe("1 of the first 3, 4,046 in all");
  });

  it("draws one place with no way to another", async () => {
    render(show({ places: at("a") }));
    expect(await screen.findByText("Paragraph a")).toBeTruthy();
    expect(position()).toBeNull();
    expect(screen.queryByRole("button", { name: "Next place" })).toBeNull();
  });
});
