import { render, screen, waitFor } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { IconSidebar } from "../components/IconSidebar";
import { DesktopGuide } from "../guide/DesktopGuide";

const names = () => screen.getAllByRole("button").map((b) => b.textContent);

describe("IconSidebar", () => {
  it("draws the five places, each with its name under its icon", () => {
    render(<IconSidebar place="home" onOpen={vi.fn()} />);
    expect(names()).toEqual(["Home", "Review", "Content", "Context", "Settings"]);
  });

  it("puts Help above Settings inside the guide", async () => {
    render(
      <DesktopGuide navigate={vi.fn()} hasProject={false} onOpenUrl={vi.fn()}>
        <IconSidebar place="home" onOpen={vi.fn()} />
      </DesktopGuide>,
    );
    expect(names().slice(-2)).toEqual(["Help", "Settings"]);
    await userEvent.click(screen.getByRole("button", { name: "Help" }));
    await waitFor(() => expect(document.querySelector('[data-slot="help-panel"]')).not.toBeNull());
  });

  it("marks the place on view, and only that one", () => {
    render(<IconSidebar place="context" onOpen={vi.fn()} />);
    expect(
      screen
        .getAllByRole("button")
        .filter((b) => b.getAttribute("aria-current") === "page")
        .map((b) => b.textContent),
    ).toEqual(["Context"]);
  });

  it("opens a place on click, with no project picked too", async () => {
    const onOpen = vi.fn();
    render(<IconSidebar place="home" onOpen={onOpen} />);
    for (const name of ["Review", "Settings"]) {
      expect(screen.getByRole("button", { name })).toBeEnabled();
      await userEvent.click(screen.getByRole("button", { name }));
    }
    expect(onOpen.mock.calls).toEqual([["review"], ["settings"]]);
  });
});
