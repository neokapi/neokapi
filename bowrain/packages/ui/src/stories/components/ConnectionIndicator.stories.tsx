import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ConnectionIndicator } from "../../components/ConnectionIndicator";

const meta: Meta<typeof ConnectionIndicator> = {
  title: "Components/ConnectionIndicator",
  component: ConnectionIndicator,
  tags: ["autodocs"],
  decorators: [
    (Story) => (
      <div style={{ display: "flex", alignItems: "center", gap: 12, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ConnectionIndicator>;

/** The ordinary state: a connected app says nothing about its connection. */
export const Connected: Story = {
  args: { connectionState: "connected" },
};

/** Offline, with Retry for a host that can attempt a reconnection now. */
export const Offline: Story = {
  args: { connectionState: "offline", onRetryConnection: fn() },
};

/** An attempt is in flight, either on the backoff or because Retry was pressed. */
export const Reconnecting: Story = {
  args: { connectionState: "reconnecting", onRetryConnection: fn() },
};

/** On the web there is no working copy, so the seam reports nothing. */
export const NoConnectivitySeam: Story = {
  args: {},
};
