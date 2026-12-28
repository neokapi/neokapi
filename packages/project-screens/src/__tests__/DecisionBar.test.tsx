// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { ChangesOff } from "@neokapi/ui-primitives";
import { DecisionBar, type DecisionAction } from "../DecisionBar";

function acts(over: Partial<DecisionAction> = {}) {
  const onApprove = vi.fn();
  const onReject = vi.fn();
  const actions: DecisionAction[] = [
    { id: "approve", label: "Approve", role: "confirm", shortcut: "a", onAct: onApprove, ...over },
    { id: "reject", label: "Reject", role: "refuse", shortcut: "r", onAct: onReject },
    { id: "later", label: "Later", role: "other", shortcut: "l", onAct: vi.fn() },
  ];
  return { actions, onApprove, onReject };
}

const press = (key: string, target: Element = document.body) => fireEvent.keyDown(target, { key });

describe("the decision bar", () => {
  it("puts the confirming act last, whatever order the acts come in", () => {
    render(<DecisionBar title="Rename the plans" actions={acts().actions} />);
    expect(screen.getAllByRole("button").map((b) => b.getAttribute("data-slot"))).toEqual([
      "later",
      "reject",
      "approve",
    ]);
  });

  it("says under an answer what it does, and none of equal answers accepts the item", () => {
    const choice = (id: string, effect: string): DecisionAction => ({
      id,
      label: id,
      role: "choice",
      effect,
      onAct: vi.fn(),
    });
    render(
      <DecisionBar
        title="Two texts"
        actions={[
          choice("Keep the first", "The second stays in its file."),
          { ...choice("Remove both", "Their translations go too."), role: "refuse" },
          choice("Take the second", "Its translations are drafted again."),
          { id: "later", label: "Later", role: "other", onAct: vi.fn() },
        ]}
      />,
    );
    expect(screen.getAllByRole("button").map((b) => b.textContent)).toEqual([
      "Later",
      "Remove both",
      "Keep the first",
      "Take the second",
    ]);
    const [, , first, second] = screen.getAllByRole("button");
    expect(first).toHaveAccessibleDescription("The second stays in its file.");
    expect(second).toHaveAccessibleDescription("Its translations are drafted again.");
    expect(first.className).toBe(second.className);
  });

  it("asks what is wrong before it takes an act that asks, on its button and on its key", async () => {
    const { actions, onReject } = acts();
    const asking = actions.map((a) => (a.id === "reject" ? { ...a, asksWhy: true } : a));
    render(<DecisionBar title="Rename the plans" actions={asking} />);
    press("r");
    await screen.findByRole("dialog", { name: "What is wrong?" });
    expect(onReject).not.toHaveBeenCalled();
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(onReject).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: /Reject/ }));
    const asks = within(await screen.findByRole("dialog", { name: "What is wrong?" }));
    // The Enter that opened the question answers nothing while it is held.
    const go = asks.getByRole("button", { name: "Reject" });
    expect(fireEvent.keyDown(go, { key: "Enter", repeat: true })).toBe(false);
    fireEvent.click(go);
    expect(onReject).toHaveBeenCalledExactlyOnceWith({});
  });

  it("takes an act by its key, and leaves the keys of a field, a dialog and a menu", () => {
    const { actions, onApprove } = acts();
    render(
      <>
        <DecisionBar title="Rename the plans" actions={actions} />
        <input aria-label="name" />
        <div role="dialog" aria-label="dialog" tabIndex={-1} />
      </>,
    );
    press("a", screen.getByRole("textbox"));
    press("a", screen.getByRole("dialog"));
    fireEvent.keyDown(document.body, { key: "a", metaKey: true });
    expect(onApprove).not.toHaveBeenCalled();
    press("a");
    expect(onApprove).toHaveBeenCalledTimes(1);
  });

  // The next item is drawn as soon as one is decided, and nobody has read it.
  it("takes one act of a key that is held", () => {
    const { actions, onApprove } = acts();
    render(<DecisionBar title="Rename the plans" actions={actions} />);
    press("a");
    fireEvent.keyDown(document.body, { key: "a", repeat: true });
    fireEvent.keyDown(document.body, { key: "a", repeat: true });
    expect(onApprove).toHaveBeenCalledTimes(1);
    const button = screen.getByRole("button", { name: /Approve/ });
    // A browser presses a button again for each repeat that is not prevented.
    expect(fireEvent.keyDown(button, { key: "Enter" })).toBe(true);
    expect(fireEvent.keyDown(button, { key: "Enter", repeat: true })).toBe(false);
  });

  it("takes no act that changes something while changes are off", () => {
    const { actions, onApprove } = acts();
    const onEdit = vi.fn();
    const onLater = vi.fn();
    render(
      <ChangesOff reason="The trial has ended">
        <DecisionBar
          title="Rename the plans"
          actions={[
            ...actions.filter((a) => a.id !== "later"),
            { id: "why", label: "Refuse", role: "refuse", asksWhy: true, onAct: vi.fn() },
            {
              id: "edit",
              label: "Edit",
              role: "other",
              startsChange: true,
              shortcut: "e",
              onAct: onEdit,
            },
            { id: "later", label: "Later", role: "other", shortcut: "l", onAct: onLater },
          ]}
        />
      </ChangesOff>,
    );
    for (const name of [/Approve/, /Reject/, /Refuse/, /Edit/]) {
      const button = screen.getByRole("button", { name });
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("title", "The trial has ended");
    }
    press("a");
    press("e");
    expect(onApprove).not.toHaveBeenCalled();
    expect(onEdit).not.toHaveBeenCalled();
    // The reader still goes from item to item.
    press("l");
    fireEvent.click(screen.getByRole("button", { name: /Later/ }));
    expect(onLater).toHaveBeenCalledTimes(2);
  });

  it("takes no act that is disabled, nor any while one is recorded", () => {
    const { actions, onApprove, onReject } = acts({ disabled: true, title: "You wrote this" });
    const { rerender } = render(<DecisionBar title="Rename the plans" actions={actions} />);
    press("a");
    expect(onApprove).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /Approve/ })).toHaveAttribute(
      "title",
      "You wrote this",
    );
    rerender(<DecisionBar title="Rename the plans" actions={actions} busy />);
    press("r");
    expect(onReject).not.toHaveBeenCalled();
    for (const b of screen.getAllByRole("button")) expect(b).toBeDisabled();
  });
});
