// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it } from "vite-plus/test";
import { StepList, type StepItem, type StepState } from "../components/ui/step-list";

afterEach(cleanup);

const steps = (...states: StepState[]): StepItem[] =>
  states.map((state, i) => ({
    id: `s${i + 1}`,
    title: `Step ${i + 1}`,
    state,
    children: <p>Inside {i + 1}</p>,
  }));

describe("StepList", () => {
  it("opens the next step, and one step at a time", async () => {
    render(<StepList steps={steps("done", "next", "open")} />);
    expect(screen.getByText("Inside 2")).not.toBeNull();

    await userEvent.click(screen.getByRole("button", { name: /Step 3/ }));
    expect(screen.getByText("Inside 3")).not.toBeNull();
    expect(screen.queryByText("Inside 2")).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: /Step 3/ }));
    expect(screen.queryByText(/Inside/)).toBeNull();
  });

  it("opens the step after it when a step is done", async () => {
    const { rerender } = render(<StepList steps={steps("next", "open")} />);
    await userEvent.click(screen.getByRole("button", { name: /Step 1/ }));
    rerender(<StepList steps={steps("done", "next")} />);
    expect(screen.getByText("Inside 2")).not.toBeNull();
  });

  it("marks the state of each step for a screen reader", () => {
    render(<StepList steps={steps("done", "attention", "next")} progress />);
    const [first, second, third] = screen.getAllByRole("listitem");
    expect(within(first).getByRole("img", { name: "Done" })).not.toBeNull();
    expect(within(second).getByRole("img", { name: "Changed" })).not.toBeNull();
    expect(third.getAttribute("aria-current")).toBe("step");
    expect(screen.getByText("1 of 3 done")).not.toBeNull();
  });

  it("draws a step without content as a line that does not open", () => {
    render(<StepList steps={[{ id: "a", title: "Approve the rest", state: "waiting" }]} />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText("Approve the rest")).not.toBeNull();
  });
});
