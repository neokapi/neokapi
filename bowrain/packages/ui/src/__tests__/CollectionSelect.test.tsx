import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { CollectionSelect } from "../components/CollectionSelect";
import type { CollectionInfo } from "../types/api";

const collection = (
  id: string,
  name: string,
  item_count: number,
  over: Partial<CollectionInfo> = {},
): CollectionInfo => ({
  id,
  project_id: "p1",
  name,
  kind: "uploaded",
  item_label: "file",
  is_default: false,
  item_count,
  created_at: "",
  updated_at: "",
  ...over,
});

const rest = collection("c0", "Default", 2, { is_default: true });
const app = collection("c1", "bowrain-app", 3, {
  kind: "connected",
  coordinates: { product: "bowrain", channel: "app" },
});
const cli = collection("c2", "neokapi-cli", 4, {
  coordinates: { product: "neokapi", channel: "cli" },
});
const docs = collection("c3", "neokapi-docs", 5, {
  coordinates: { product: "neokapi", channel: "docs" },
});
const all = [rest, app, cli, docs];
const open = () => userEvent.click(screen.getByRole("combobox", { name: "Collection" }));

describe("CollectionSelect", () => {
  it("groups the collections and names each by what the group does not say", async () => {
    render(<CollectionSelect collections={all} value={undefined} onChange={vi.fn()} />);
    expect(screen.getByRole("combobox", { name: "Collection" })).toHaveTextContent(
      "All collections",
    );
    await open();
    expect(screen.getByText("neokapi")).toBeInTheDocument();
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual([
      "All collections",
      "app3",
      "cli4",
      "docs5",
      "No collection2",
    ]);
  });

  it("picks a collection, the documents in none, and all of them again", async () => {
    const onChange = vi.fn();
    render(<CollectionSelect collections={all} value="c1" onChange={onChange} />);
    expect(screen.getByRole("combobox", { name: "Collection" })).toHaveTextContent("bowrain-app");
    for (const [name, id] of [
      [/^cli/, "c2"],
      [/^No collection/, ""],
      [/^All collections/, undefined],
    ] as const) {
      await open();
      await userEvent.click(screen.getByRole("option", { name }));
      expect(onChange).toHaveBeenLastCalledWith(id);
    }
  });

  it("finds a collection by its name and by its group", async () => {
    render(<CollectionSelect collections={all} value={undefined} onChange={vi.fn()} />);
    await open();
    await userEvent.type(screen.getByPlaceholderText("Search collections"), "bowrain");
    expect(screen.getAllByRole("option").map((o) => o.textContent)).toEqual(["app3"]);
  });

  it("changes a collection a person can change, and no connected one", async () => {
    const onEdit = vi.fn();
    const acts = { onChange: vi.fn(), onCreate: vi.fn(), onEdit, onDelete: vi.fn() };
    const { rerender } = render(<CollectionSelect collections={all} value="c2" {...acts} />);
    await userEvent.click(
      screen.getByRole("button", { name: "Change the collection neokapi-cli" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Edit" }));
    expect(onEdit).toHaveBeenCalledWith(cli);

    rerender(<CollectionSelect collections={all} value="c1" {...acts} />);
    expect(screen.queryByRole("button", { name: /^Change the collection/ })).toBeNull();
  });

  it("is there where a project has collections or a person can add one", async () => {
    const { rerender } = render(
      <CollectionSelect collections={[rest]} value={undefined} onChange={vi.fn()} />,
    );
    expect(screen.queryByRole("combobox")).toBeNull();
    const onCreate = vi.fn();
    rerender(
      <CollectionSelect
        collections={[rest]}
        value={undefined}
        onChange={vi.fn()}
        onCreate={onCreate}
      />,
    );
    await open();
    await userEvent.click(screen.getByRole("button", { name: "New collection" }));
    expect(onCreate).toHaveBeenCalledOnce();
  });
});
