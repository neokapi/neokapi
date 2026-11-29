import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { ReviewInbox } from "../../components/review/ReviewInbox";

const meta: Meta<typeof ReviewInbox> = {
  title: "Review/ReviewInbox",
  component: ReviewInbox,
  args: { onOpenReview: fn() },
};
export default meta;
type Story = StoryObj<typeof ReviewInbox>;

/** Several projects awaiting review, most-pending first. */
export const Default: Story = {
  args: {
    projects: [
      {
        projectId: "p1",
        projectName: "Marketing Website",
        stream: "main",
        pending: 12,
        established: 3,
        translated: 5,
      },
      {
        projectId: "p2",
        projectName: "Mobile App",
        stream: "main",
        pending: 4,
        established: 8,
        translated: 2,
      },
      {
        projectId: "p3",
        projectName: "Help Center",
        stream: "main",
        pending: 1,
        established: 10,
        translated: 0,
      },
    ],
  },
};

/** Nothing awaiting review across the workspace. */
export const Empty: Story = {
  args: {
    projects: [
      {
        projectId: "p1",
        projectName: "Marketing Website",
        stream: "main",
        pending: 0,
        established: 9,
        translated: 3,
      },
    ],
  },
};

export const Loading: Story = {
  args: { projects: [], loading: true },
};

/** Questions about suggestions waiting in two projects, beside the review standing. */
export const RulesWaiting: Story = {
  args: {
    onOpenRules: fn(),
    rules: [
      {
        projectId: "p1",
        projectName: "Marketing Website",
        stream: "main",
        waiting: 3,
        assigned: 1,
      },
      { projectId: "p2", projectName: "Mobile App", stream: "main", waiting: 2, assigned: 0 },
    ],
    projects: [
      {
        projectId: "p1",
        projectName: "Marketing Website",
        stream: "main",
        pending: 12,
        established: 3,
        translated: 5,
      },
    ],
  },
};

/** Source approvals a push sent for review in two projects. */
export const SourceApprovalsWaiting: Story = {
  args: {
    onOpenSourceApprovals: fn(),
    sourceApprovals: [
      {
        projectId: "p1",
        projectName: "Marketing Website",
        stream: "main",
        locale: "en",
        proposals: 4,
      },
      { projectId: "p2", projectName: "Mobile App", stream: "main", locale: "en-US", proposals: 1 },
    ],
    projects: [],
  },
};
