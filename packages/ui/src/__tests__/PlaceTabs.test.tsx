// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { PlaceTabs } from "../components/ui/place-tabs";

const tabs = [
  { id: "translations", label: "Translations" },
  { id: "changes", label: "Changes", count: 120 },
  { id: "suggestions", label: "Suggestions", count: 0 },
];

describe("PlaceTabs", () => {
  afterEach(cleanup);

  it("is a landmark named after the place, with the open page marked", () => {
    render(<PlaceTabs label="Review" tabs={tabs} active="changes" onSelect={vi.fn()} />);
    const row = screen.getByRole("navigation", { name: "Review" });
    const open = within(row).getAllByRole("button", { current: "page" });
    expect(open).toHaveLength(1);
    expect(open[0].textContent).toBe("Changes99+");
  });

  it("draws no count at zero", () => {
    render(<PlaceTabs label="Review" tabs={tabs} onSelect={vi.fn()} />);
    expect(screen.getByTestId("tab-suggestions").textContent).toBe("Suggestions");
    expect(screen.queryByRole("button", { current: "page" })).toBeNull();
  });

  it("opens a tab from the keyboard", async () => {
    const onSelect = vi.fn();
    render(<PlaceTabs label="Review" tabs={tabs} active="changes" onSelect={onSelect} />);
    screen.getByTestId("tab-suggestions").focus();
    await userEvent.keyboard("{Enter}");
    expect(onSelect).toHaveBeenCalledWith("suggestions");
  });
});
