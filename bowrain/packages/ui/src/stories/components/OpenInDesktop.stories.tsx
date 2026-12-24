import type { Meta, StoryObj } from "@storybook/react-vite";
import { OpenInDesktop } from "../../components/OpenInDesktop";

const meta: Meta<typeof OpenInDesktop> = {
  title: "Components/OpenInDesktop",
  component: OpenInDesktop,
  tags: ["autodocs"],
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 800, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof OpenInDesktop>;

export const Default: Story = {
  args: {
    page: "http://localhost:8080/acme/content?project=proj-1",
  },
};
