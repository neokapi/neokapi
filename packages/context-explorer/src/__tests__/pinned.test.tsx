// @vitest-environment jsdom
import { describe, expect, it, vi } from "vite-plus/test";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { PinMenu } from "../explore/PinMenu";
import { PinnedCollections } from "../explore/PinnedCollections";
import { collectionsHolding, pinnedBlocks, pinnedRef } from "../pinned";
import type { PinnedCollection } from "../pinned";

const AT = "2026-12-01T10:00:00Z";

const COLLECTIONS: PinnedCollection[] = [
  {
    id: "c1",
    name: "Checkout copy",
    created_by: "u-ana",
    created_at: AT,
    updated_at: AT,
    items: [
      { ref: { kind: "block", id: "k1_aa", label: "Pay now" }, added_by: "u-ana", added_at: AT },
      { ref: { kind: "concept", id: "c-cart", label: "cart" }, added_by: "u-ben", added_at: AT },
    ],
  },
  {
    id: "c2",
    name: "Legal",
    created_by: "u-ben",
    created_at: AT,
    updated_at: AT,
    items: [],
  },
];

describe("pinned helpers", () => {
  it("names items as the routes do and finds the collections holding a node", () => {
    expect(pinnedRef(COLLECTIONS[0]!.items[0]!)).toBe("block:k1_aa");
    expect(collectionsHolding(COLLECTIONS, { kind: "concept", id: "c-cart" })).toEqual([
      COLLECTIONS[0],
    ]);
    expect(collectionsHolding(COLLECTIONS, { kind: "block", id: "other" })).toEqual([]);
    expect(pinnedBlocks(COLLECTIONS[0]!)).toEqual(["k1_aa"]);
  });
});

describe("PinMenu", () => {
  it("checks the collections that hold the node and pins into another", async () => {
    const onPin = vi.fn(async () => undefined);
    const onUnpin = vi.fn(async () => undefined);
    render(
      <PinMenu
        target={{ kind: "block", id: "k1_aa" }}
        collections={COLLECTIONS}
        onPin={onPin}
        onUnpin={onUnpin}
        onCreate={vi.fn(async () => undefined)}
      />,
    );
    const button = screen.getByTestId("pin-menu");
    expect(button).toHaveTextContent("Pinned");
    await userEvent.click(button);
    expect(screen.getByLabelText("Checkout copy")).toBeChecked();
    expect(screen.getByLabelText("Legal")).not.toBeChecked();
    await userEvent.click(screen.getByLabelText("Legal"));
    expect(onPin).toHaveBeenCalledWith("c2");
    await userEvent.click(screen.getByLabelText("Checkout copy"));
    expect(onUnpin).toHaveBeenCalledWith("c1");
  });

  it("starts a collection with the node in it", async () => {
    const onCreate = vi.fn(async () => undefined);
    render(
      <PinMenu
        target={{ kind: "concept", id: "c-new" }}
        collections={[]}
        onPin={vi.fn(async () => undefined)}
        onUnpin={vi.fn(async () => undefined)}
        onCreate={onCreate}
      />,
    );
    expect(screen.getByTestId("pin-menu")).toHaveTextContent("Pin");
    await userEvent.click(screen.getByTestId("pin-menu"));
    expect(screen.getByText("No collections yet.")).toBeInTheDocument();
    await userEvent.type(screen.getByLabelText("New collection name"), "Launch");
    await userEvent.click(screen.getByRole("button", { name: "Create" }));
    expect(onCreate).toHaveBeenCalledWith("Launch");
  });
});

describe("PinnedCollections", () => {
  it("lists the selected collection's items and opens and unpins them", async () => {
    const onOpen = vi.fn();
    const onUnpin = vi.fn(async () => undefined);
    render(
      <PinnedCollections
        collections={COLLECTIONS}
        selectedId="c1"
        onSelect={() => {}}
        onOpen={onOpen}
        onUnpin={onUnpin}
        memberName={(id) => (id === "u-ana" ? "Ana" : "Ben")}
      />,
    );
    const items = screen.getByTestId("pinned-items");
    expect(within(items).getAllByRole("listitem")).toHaveLength(2);
    expect(screen.getByText(/Created by Ana/)).toBeInTheDocument();
    await userEvent.click(within(items).getByText("Pay now"));
    expect(onOpen).toHaveBeenCalledWith({ kind: "block", id: "k1_aa", label: "Pay now" });
    await userEvent.click(screen.getByRole("button", { name: "Unpin cart" }));
    expect(onUnpin).toHaveBeenCalledWith("c1", "concept:c-cart");
  });

  it("offers rename and delete only to who may manage the collection", async () => {
    const onDelete = vi.fn(async () => undefined);
    const { rerender } = render(
      <PinnedCollections
        collections={COLLECTIONS}
        selectedId="c2"
        onSelect={() => {}}
        onOpen={() => {}}
        onRename={vi.fn(async () => undefined)}
        onDelete={onDelete}
        canManage={() => false}
      />,
    );
    expect(screen.queryByRole("button", { name: "Rename" })).not.toBeInTheDocument();
    rerender(
      <PinnedCollections
        collections={COLLECTIONS}
        selectedId="c2"
        onSelect={() => {}}
        onOpen={() => {}}
        onRename={vi.fn(async () => undefined)}
        onDelete={onDelete}
        canManage={(c) => c.created_by === "u-ben"}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "Delete" }));
    await userEvent.click(screen.getByRole("button", { name: "Delete collection" }));
    expect(onDelete).toHaveBeenCalledWith("c2");
  });
});
