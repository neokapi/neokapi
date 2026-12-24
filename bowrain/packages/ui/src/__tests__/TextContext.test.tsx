import { describe, expect, it, vi } from "vite-plus/test";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { TextContext, type TextContextProps } from "../components/document/TextContext";
import { createMockAdapter } from "../stories/mock-adapter";
import { emptyReviewContext } from "../stories/fixtures";
import type { ReviewContext } from "../types/api";
import { renderPane } from "./reviewPane";

const ref = { doc: "messages.json", block: "u-1" };
const french: PlaceText = {
  document: { doc: ref.doc, title: "Messages", language: "en" },
  unit: { ref, id: "b1", role: "paragraph", source: { rev: "r:1", runs: [{ text: "Open" }] } },
  ref: { ...ref, edition: "fr" },
  text: { rev: "r:2", runs: [{ text: "Ouvert" }] },
  locale: "fr",
  marks: [],
};
const original: PlaceText = { ...french, ref, text: french.unit.source, locale: "en" };

function show(at: PlaceText, props: Partial<TextContextProps> = {}, read?: Promise<ReviewContext>) {
  const adapter = createMockAdapter();
  const ask = vi.spyOn(adapter, "getReviewContext").mockReturnValue(
    read ??
      Promise.resolve({
        ...emptyReviewContext("b1", ref.doc, "fr"),
        history: { match: { score: 100, source: "Open", target: "Ouvrir", kind: "exact" } },
      }),
  );
  renderPane(adapter, <TextContext projectId="p1" stream="main" at={at} {...props} />);
  return ask;
}

const use = () => screen.queryByRole("button", { name: "Use this wording" });

describe("what is known about a text", () => {
  it("reads a translation by the block the server names it with, and offers its match", async () => {
    const onUse = vi.fn();
    const ask = show(french, { onUse });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(ask).toHaveBeenCalledWith("demo", "p1", ref.doc, "b1", "fr", "main");
    await userEvent.click(use()!);
    expect(onUse).toHaveBeenCalledWith([{ text: "Ouvrir" }]);
  });

  it("offers no match that the text says already", async () => {
    show({ ...french, text: { rev: "r:3", runs: [{ text: "Ouvrir" }] } }, { onUse: vi.fn() });
    expect(await screen.findByText("Ouvrir")).toBeTruthy();
    expect(use()).toBeNull();
  });

  it("asks nothing about an original", () => {
    expect(show(original)).not.toHaveBeenCalled();
    expect(document.querySelector("[data-slot='text-context']")?.textContent).toBe("");
  });

  it("keeps the notes when the rest cannot be read", async () => {
    const note = { kind: "note" as const, id: "n1", ref, title: "This is a button.", by: "Maria" };
    show({ ...french, marks: [note] }, {}, Promise.reject(new Error("no answer")));
    expect(await screen.findByText("The rules and the history could not be read")).toBeTruthy();
    expect(screen.getByText("This is a button.")).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("keeps a note that was not saved in its field", async () => {
    const onNote = vi
      .fn()
      .mockRejectedValueOnce(new Error("no answer"))
      .mockResolvedValue(undefined);
    show(original, { onNote });
    const field = screen.getByRole<HTMLInputElement>("textbox", { name: "New note" });
    await userEvent.type(field, " Is this so? {Enter}");
    expect(await screen.findByText("The note was not saved")).toBeTruthy();
    expect(field.value).toBe(" Is this so? ");
    await userEvent.click(screen.getByRole("button", { name: "Add" }));
    expect(onNote).toHaveBeenLastCalledWith("Is this so?");
    expect(field.value).toBe("");
  });
});
