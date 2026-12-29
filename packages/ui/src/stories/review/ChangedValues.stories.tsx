import type { Meta, StoryObj } from "@storybook/react-vite";
import { ChangedValues } from "../../components/review";

const meta: Meta<typeof ChangedValues> = {
  title: "Review/ChangedValues",
  component: ChangedValues,
  tags: ["autodocs"],
  parameters: {
    docs: {
      description: {
        component:
          "The numbers and dates that a proposed wording changes, beside the two wordings. It compares values and makes no statement about the rest of the text.",
      },
    },
  },
  render: (args) => (
    <div className="w-[28rem]">
      <ChangedValues {...args} />
    </div>
  ),
};

export default meta;
type Story = StoryObj<typeof ChangedValues>;

export const Changed: Story = {
  args: {
    values: [
      { kind: "number", was: "40 seconds", now: "30 seconds" },
      { kind: "date", was: "12 January 2027" },
      { kind: "number", now: "€12" },
    ],
  },
};

export const Same: Story = { args: { values: [] } };
