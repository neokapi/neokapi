import type { Meta, StoryObj } from "@storybook/react-vite";
import {
  AppliesSkeleton,
  ArchivedProjectsSkeleton,
  AuditLogSkeleton,
  AutomationsSkeleton,
  BrowserSkeleton,
  ComplianceSkeleton,
  ConnectionsSkeleton,
  DocumentSkeleton,
  DocumentsSkeleton,
  EditorSkeleton,
  ExplorerSkeleton,
  FeedEntrySkeleton,
  FormSkeleton,
  HomeSkeleton,
  PinnedSkeleton,
  PlaceSkeleton,
  ProjectDocumentsSkeleton,
  ProjectExplorerSkeleton,
  ProjectPeopleSkeleton,
  ReviewSkeleton,
  RulesSkeleton,
  RunSkeleton,
  SettingsListSkeleton,
  SettingsSkeleton,
  SettingsTableSkeleton,
  VoiceProfileSkeleton,
  VoiceProfilesSkeleton,
} from "../../components/skeletons";

const meta: Meta = {
  title: "Foundations/Skeletons",
  tags: ["autodocs"],
  parameters: {
    layout: "fullscreen",
  },
  decorators: [
    (Story) => (
      <div style={{ height: 720 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj;

export const Applies: Story = {
  render: () => <AppliesSkeleton />,
};

export const AuditLog: Story = {
  render: () => <AuditLogSkeleton />,
};

export const Automations: Story = {
  render: () => <AutomationsSkeleton />,
};

export const Browser: Story = {
  render: () => <BrowserSkeleton />,
};

export const Compliance: Story = {
  render: () => <ComplianceSkeleton />,
};

export const Document: Story = {
  render: () => <DocumentSkeleton />,
};

export const Documents: Story = {
  render: () => <DocumentsSkeleton />,
};

export const Editor: Story = {
  render: () => <EditorSkeleton />,
};

export const Explorer: Story = {
  render: () => <ExplorerSkeleton />,
};

export const FeedEntry: Story = {
  render: () => <FeedEntrySkeleton />,
};

export const Form: Story = {
  render: () => <FormSkeleton />,
};

export const Home: Story = {
  render: () => <HomeSkeleton />,
};

export const Pinned: Story = {
  render: () => <PinnedSkeleton />,
};

export const Place: Story = {
  render: () => <PlaceSkeleton />,
};

export const ProjectExplorer: Story = {
  render: () => <ProjectExplorerSkeleton />,
};

export const Review: Story = {
  render: () => <ReviewSkeleton />,
};

export const Rules: Story = {
  render: () => <RulesSkeleton />,
};

export const Run: Story = {
  render: () => <RunSkeleton />,
};

export const SettingsList: Story = {
  render: () => <SettingsListSkeleton />,
};

export const Settings: Story = {
  render: () => <SettingsSkeleton />,
};

export const SettingsTable: Story = {
  render: () => <SettingsTableSkeleton />,
};

export const VoiceProfile: Story = {
  render: () => <VoiceProfileSkeleton />,
};

export const VoiceProfiles: Story = {
  render: () => <VoiceProfilesSkeleton />,
};

export const ArchivedProjects: Story = {
  render: () => <ArchivedProjectsSkeleton />,
};

export const Connections: Story = {
  render: () => <ConnectionsSkeleton />,
};

export const ProjectDocuments: Story = {
  render: () => <ProjectDocumentsSkeleton />,
};

export const ProjectPeople: Story = {
  render: () => <ProjectPeopleSkeleton />,
};
