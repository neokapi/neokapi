import type { Meta, StoryObj } from "@storybook/react-vite";
import { AppPage, drawPage } from "../../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Context",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

export const Explore: Story = { args: { path: "/acme/context?project=help" } };

export const Pinned: Story = { args: { path: "/acme/context/explorer/pinned?project=help" } };

export const Terms: Story = { args: { path: "/acme/context/terms?project=help" } };

export const OneTerm: Story = { args: { path: "/acme/context/terms/c-1?project=help" } };

export const Rules: Story = { args: { path: "/acme/context/rules?project=help" } };

export const Memory: Story = { args: { path: "/acme/context/memory?project=help" } };

export const Scan: Story = { args: { path: "/acme/context/scan?project=help" } };

export const ScanResult: Story = { args: { path: "/acme/context/scan/scan-1?project=help" } };

export const Voice: Story = { args: { path: "/acme/context/voice?project=help" } };

export const OneVoice: Story = { args: { path: "/acme/context/voice/vp-1?project=help" } };

export const VoiceApplies: Story = { args: { path: "/acme/context/voice/applies?project=help" } };

export const VoiceAppliesOneProfile: Story = {
  args: { path: "/acme/context/voice/applies/default?project=help" },
};

export const VoiceCompliance: Story = {
  args: { path: "/acme/context/voice/compliance?project=help" },
};

export const Explorer: Story = { args: { path: "/acme/context/explorer?project=help" } };
