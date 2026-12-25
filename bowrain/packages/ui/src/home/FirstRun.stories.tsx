import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { FirstRun } from "./FirstRun";

const meta: Meta<typeof FirstRun> = {
  title: "Pages/Home/First run",
  component: FirstRun,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    workspaceName: "Acme",
    serverUrl: "https://bowrain.cloud",
    pendingFileCount: 0,
    onStartCreate: fn(),
    onDropFiles: fn(),
    onCreateSampleProject: fn(),
    onScanVoice: fn(),
    onInviteTeam: fn(),
  },
};

export default meta;
type Story = StoryObj<typeof FirstRun>;

export const Empty: Story = {};

/** Files were dropped, and wait for the project they go into. */
export const FilesReady: Story = { args: { pendingFileCount: 3 } };

/** A server that runs no scan, without a sample project. */
export const WithoutExtras: Story = {
  args: { onScanVoice: undefined, onCreateSampleProject: undefined },
};
