// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "@testing-library/react";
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
