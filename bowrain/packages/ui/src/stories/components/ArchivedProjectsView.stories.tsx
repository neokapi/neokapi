import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ArchivedProjectsView } from "../../components/ArchivedProjectsView";
import { sampleArchivedProjects } from "./fixtures";

const meta: Meta<typeof ArchivedProjectsView> = {
  title: "Components/ArchivedProjectsView",
  component: ArchivedProjectsView,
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
type Story = StoryObj<typeof ArchivedProjectsView>;

export const Empty: Story = {
  args: { projects: [], onRestoreProject: fn(), onPermanentlyDelete: fn() },
};

export const WithProjects: Story = {
  args: { projects: sampleArchivedProjects, onRestoreProject: fn(), onPermanentlyDelete: fn() },
};

export const Loading: Story = {
  args: { projects: [], loading: true, onRestoreProject: fn(), onPermanentlyDelete: fn() },
};
