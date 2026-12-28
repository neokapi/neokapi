import type { Meta, StoryObj } from "@storybook/react-vite";
import { AppPage, drawPage } from "../../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Content",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

export const EveryProject: Story = { args: { path: "/acme/content" } };

export const OneProject: Story = { args: { path: "/acme/content?project=help" } };

export const Read: Story = { args: { path: "/acme/p/help/s/main/read/messages.json" } };

export const Translate: Story = { args: { path: "/acme/p/help/s/main/translate/messages.json" } };

export const PreProcess: Story = {
  args: { path: "/acme/p/help/s/main/pre-process/messages.json" },
};

export const Passage: Story = { args: { path: "/acme/p/help/s/main/at/messages.json" } };
