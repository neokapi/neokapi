import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  DashboardSkeleton,
  HomeSkeleton,
  EditorSkeleton,
  TablePageSkeleton,
  VoiceProfilesSkeleton,
  SettingsSkeleton,
  ExplorerSkeleton,
} from "../../components/skeletons";

const meta: Meta = {
  title: "Foundations/Skeletons",
  tags: ["autodocs"],
  parameters: {
    layout: "fullscreen",
  },
};

export default meta;
type Story = StoryObj;

export const Dashboard: Story = {
  render: () => <DashboardSkeleton />,
};

export const Home: Story = {
  render: () => <HomeSkeleton />,
};

export const Editor: Story = {
  render: () => (
    <div style={{ height: 600 }}>
      <EditorSkeleton />
    </div>
  ),
};

export const TablePage: Story = {
  render: () => <TablePageSkeleton />,
};

export const VoiceProfiles: Story = {
  render: () => <VoiceProfilesSkeleton />,
};

export const Settings: Story = {
  render: () => <SettingsSkeleton />,
};

export const Explorer: Story = {
  render: () => <ExplorerSkeleton />,
};
