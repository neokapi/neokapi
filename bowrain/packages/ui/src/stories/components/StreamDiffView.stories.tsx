import type { Meta, StoryObj } from "@storybook/react-vite";
import { StreamDiffView } from "../../components/StreamDiffView";
import { emptyDiff, partOfADiff, sampleDiff } from "./fixtures";

const meta: Meta<typeof StreamDiffView> = {
  title: "Streams/StreamDiffView",
  component: StreamDiffView,
  tags: ["autodocs"],
  args: {
    sourceLocale: "en",
    link: (place, stream, props) => <a href={`#${stream}/${place.doc}`} {...props} />,
    onMore: () => {},
  },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 736, padding: 16 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof StreamDiffView>;

export const WithChanges: Story = { args: { diff: sampleDiff } };
export const FirstPart: Story = { args: { diff: partOfADiff } };
export const NoDifferences: Story = { args: { diff: emptyDiff } };
