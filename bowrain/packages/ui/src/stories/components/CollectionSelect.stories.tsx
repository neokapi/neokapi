import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { CollectionSelect } from "../../components/CollectionSelect";
import type { CollectionInfo } from "../../types/api";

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

const meta: Meta<typeof CollectionSelect> = {
  title: "Components/CollectionSelect",
  component: CollectionSelect,
  tags: ["autodocs"],
  args: { onCreate: () => {}, onEdit: () => {}, onDelete: () => {} },
  render: function Pick(args) {
    const [value, setValue] = useState(args.value);
    return <CollectionSelect {...args} value={value} onChange={setValue} />;
  },
};

export default meta;
type Story = StoryObj<typeof CollectionSelect>;

const rest = collection("c0", "Default", 2, { is_default: true });

/** The recipe says which product each collection belongs to, and the list groups them by it. */
export const Grouped: Story = {
  args: {
    collections: [
      rest,
      ...["app", "docs", "emails"].map((channel, i) =>
        collection(`b${i}`, `bowrain-${channel}`, 12 * (i + 1), {
          kind: "connected",
          coordinates: { product: "bowrain", channel },
        }),
      ),
      ...["cli", "desktop"].map((channel, i) =>
        collection(`n${i}`, `neokapi-${channel}`, 7 * (i + 1), {
          coordinates: { product: "neokapi", channel },
        }),
      ),
    ],
  },
};

export const Picked: Story = {
  args: {
    collections: [rest, collection("c1", "Marketing pages for the spring launch", 40)],
    value: "c1",
  },
};

/** A project without a collection offers to make one. */
export const None: Story = { args: { collections: [rest] } };
