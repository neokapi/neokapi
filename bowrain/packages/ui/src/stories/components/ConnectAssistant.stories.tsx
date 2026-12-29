import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ConnectAssistant } from "../../components/ConnectAssistant";

const meta: Meta<typeof ConnectAssistant> = {
  title: "Components/ConnectAssistant",
  component: ConnectAssistant,
  tags: ["autodocs"],
  args: { onCreateToken: fn() },
  decorators: [
    (Story) => (
      <div style={{ width: 860, maxWidth: "100%", padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ConnectAssistant>;

/** A workspace on Bowrain Cloud. */
export const Hosted: Story = {};

/** A workspace on a server of its own, which the sign-in command has to have. */
export const OwnServer: Story = { args: { serverUrl: "https://bowrain.example.com" } };
