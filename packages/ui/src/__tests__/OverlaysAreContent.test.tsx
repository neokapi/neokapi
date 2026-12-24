// @vitest-environment jsdom
//
// What opens over a page is drawn at the end of the document, outside the part
// of the page that is marked as content. Each shared one carries the mark, so
// that a session recording masks what it shows.
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type * as React from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vite-plus/test";
import {
  Combobox,
  ComboboxContent,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  Dialog,
  DialogContent,
  DialogTitle,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
  FilterBar,
  Popover,
  PopoverContent,
  PopoverTrigger,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  Sheet,
  SheetContent,
  SheetTitle,
  SimpleTooltip,
} from "../index";

beforeAll(() => {
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
});
afterEach(cleanup);

const NAME = "Merger plan";
const open = () => <button type="button">Open</button>;
const click = async () => userEvent.click(screen.getByRole("button", { name: "Open" }));
const filters = (
  <FilterBar
    filters={[]}
    onFiltersChange={vi.fn()}
    search=""
    onSearchChange={vi.fn()}
    fields={[{ key: "project", label: NAME }]}
  />
);

const overlays: [string, React.ReactNode, (() => Promise<unknown>)?][] = [
  [
    "a dialog",
    <Dialog open>
      <DialogContent aria-describedby={undefined}>
        <DialogTitle>{NAME}</DialogTitle>
      </DialogContent>
    </Dialog>,
  ],
  [
    "a sheet",
    <Sheet open>
      <SheetContent aria-describedby={undefined}>
        <SheetTitle>{NAME}</SheetTitle>
      </SheetContent>
    </Sheet>,
  ],
  [
    "a popover",
    <Popover>
      <PopoverTrigger asChild>{open()}</PopoverTrigger>
      <PopoverContent>{NAME}</PopoverContent>
    </Popover>,
    click,
  ],
  [
    "a tooltip",
    <SimpleTooltip content={NAME}>{open()}</SimpleTooltip>,
    async () => userEvent.hover(screen.getByRole("button", { name: "Open" })),
  ],
  [
    "a menu",
    <DropdownMenu>
      <DropdownMenuTrigger asChild>{open()}</DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuItem>{NAME}</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>,
    click,
  ],
  [
    "a menu in a menu",
    <DropdownMenu open>
      <DropdownMenuTrigger asChild>{open()}</DropdownMenuTrigger>
      <DropdownMenuContent>
        <DropdownMenuSub open>
          <DropdownMenuSubTrigger>More</DropdownMenuSubTrigger>
          <DropdownMenuSubContent>
            <DropdownMenuItem>{NAME}</DropdownMenuItem>
          </DropdownMenuSubContent>
        </DropdownMenuSub>
      </DropdownMenuContent>
    </DropdownMenu>,
  ],
  [
    "a select",
    <Select open>
      <SelectTrigger />
      <SelectContent>
        <SelectItem value="p1">{NAME}</SelectItem>
      </SelectContent>
    </Select>,
  ],
  [
    "a combobox",
    <Combobox items={[NAME]} open>
      <ComboboxInput />
      <ComboboxContent>
        <ComboboxList>
          {(name: string) => <ComboboxItem value={name}>{name}</ComboboxItem>}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>,
  ],
  [
    "the menu of a filter bar",
    filters,
    async () => userEvent.click(screen.getByRole("button", { name: /Filters/ })),
  ],
  [
    "the suggestions of a filter bar",
    filters,
    async () => userEvent.type(screen.getByRole("textbox"), "pro"),
  ],
];

describe("what a session recording masks", () => {
  it.each(overlays)("covers %s", async (_, overlay, show) => {
    render(<>{overlay}</>);
    await show?.();
    const shown = await screen.findAllByText(new RegExp(NAME, "i"));
    expect(shown.filter((el) => !el.closest("[data-sensitive]"))).toEqual([]);
  });
});
