// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { ChangeButton, ChangeMenuItem, ChangesOff } from "../components/ui/change-button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../components/ui/dropdown-menu";

afterEach(cleanup);

const REASON = "The trial of this workspace has ended";

describe("ChangeButton", () => {
  it("is a button like any other while changes are on", () => {
    const onClick = vi.fn();
    render(
      <ChangesOff>
        <ChangeButton title="Starts a run" onClick={onClick}>
          Run now
        </ChangeButton>
        <ChangeButton asChild>
          <a href="/content">Add documents</a>
        </ChangeButton>
      </ChangesOff>,
    );
    const button = screen.getByRole("button", { name: "Run now" });
    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
    expect(button.getAttribute("title")).toBe("Starts a run");
    expect(screen.getByRole("link", { name: "Add documents" }).getAttribute("href")).toBe(
      "/content",
    );
  });

  it("is off with the reason as its title, and shows the title to a pointer", () => {
    const onClick = vi.fn();
    render(
      <ChangesOff reason={REASON}>
        <ChangeButton title="Starts a run" className="w-full" onClick={onClick}>
          Run now
        </ChangeButton>
      </ChangesOff>,
    );
    const button = screen.getByRole("button", { name: "Run now" });
    fireEvent.click(button);
    expect(onClick).not.toHaveBeenCalled();
    expect(button.matches(":disabled")).toBe(true);
    expect(button.getAttribute("title")).toBe(REASON);
    const classes = button.className.split(" ");
    expect(classes).toEqual(expect.arrayContaining(["w-full", "disabled:pointer-events-auto"]));
    expect(classes).not.toContain("disabled:pointer-events-none");
  });

  it("leads nowhere as a link", () => {
    render(
      <ChangesOff reason={REASON}>
        <ChangeButton asChild>
          <a href="/content">Add documents</a>
        </ChangeButton>
      </ChangesOff>,
    );
    expect(screen.queryByRole("link")).toBeNull();
    expect(screen.getByRole("button", { name: "Add documents" }).matches(":disabled")).toBe(true);
  });
});

describe("ChangeMenuItem", () => {
  const menu = (reason: string | undefined, onChange: () => void, onLook: () => void) =>
    render(
      <ChangesOff reason={reason}>
        <DropdownMenu open>
          <DropdownMenuTrigger>Stream</DropdownMenuTrigger>
          <DropdownMenuContent>
            <ChangeMenuItem onClick={onChange}>Create stream</ChangeMenuItem>
            <DropdownMenuItem onClick={onLook}>Compare</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </ChangesOff>,
    );

  it("starts nothing while changes are off, and leaves its neighbours alone", () => {
    const onChange = vi.fn();
    const onLook = vi.fn();
    menu(REASON, onChange, onLook);
    const item = screen.getByRole("menuitem", { name: "Create stream" });
    fireEvent.click(item);
    expect(onChange).not.toHaveBeenCalled();
    expect(item.getAttribute("aria-disabled")).toBe("true");
    expect(item.getAttribute("title")).toBe(REASON);
    fireEvent.click(screen.getByRole("menuitem", { name: "Compare" }));
    expect(onLook).toHaveBeenCalledOnce();
  });

  it("is an item like any other while changes are on", () => {
    const onChange = vi.fn();
    menu(undefined, onChange, vi.fn());
    const item = screen.getByRole("menuitem", { name: "Create stream" });
    expect(item.getAttribute("title")).toBeNull();
    fireEvent.click(item);
    expect(onChange).toHaveBeenCalledOnce();
  });
});
