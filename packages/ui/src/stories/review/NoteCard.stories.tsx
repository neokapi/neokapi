import type { Meta, StoryObj } from "@storybook/react-vite";
import { NoteCard } from "../../components/review";

const meta: Meta<typeof NoteCard> = {
  title: "Review/NoteCard",
  component: NoteCard,
  tags: ["autodocs"],
  parameters: {
    docs: {
      description: {
        component:
          "What the developer wrote about the block in its document, such as the comment above an Android string. The card is left out when there is no note.",
      },
    },
  },
  render: (args) => (
    <div className="w-[28rem]">
      <NoteCard {...args} />
    </div>
  ),
};

export default meta;
type Story = StoryObj<typeof NoteCard>;

export const OneNote: Story = {
  args: { note: "Verb: opens the selected file" },
};

export const TwoNotes: Story = {
  args: { note: "Verb: opens the selected file\nShown in the menu, so keep it short" },
};

export const Dark: Story = {
  globals: { theme: "dark" },
  args: { note: "Verb: opens the selected file" },
};
