import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { SourceProposalsDialog } from "../../components/review/SourceProposalsDialog";
import { createProvidersDecorator } from "../decorators";
import type { SourceProposal } from "../../types/api";

const now = new Date(0).toISOString();
const sampleProposals: SourceProposal[] = [
  {
    id: "sp-1",
    workspace_id: "ws",
    project_id: "proj-1",
    stream: "main",
    item_name: "ui.json",
    block_id: "b1",
    kind: "text-fix",
    original_source: "Colour picker",
    proposed_source: "Color picker",
    rationale: "House style is US English.",
    found_in_locale: "fr-FR",
    finder_user: "reviewer-1",
    status: "open",
    created_at: now,
    updated_at: now,
  },
  {
    id: "sp-2",
    workspace_id: "ws",
    project_id: "proj-1",
    item_name: "marketing.json",
    block_id: "b7",
    kind: "mark-dnt",
    original_source: "kubectl",
    proposed_source: "kubectl",
    found_in_locale: "de-DE",
    status: "open",
    created_at: now,
    updated_at: now,
  },
];

const sampleApprovals: SourceProposal[] = [
  {
    id: "sa-1",
    workspace_id: "ws",
    project_id: "proj-1",
    stream: "main",
    item_name: "locales/en/account.json",
    block_id: "b3",
    kind: "approve",
    original_source: "Reset your password",
    proposed_source: "",
    finder_user: "writer-1",
    unit: "reset",
    source_revision: "r:0123456789abcdef",
    push_job_id: "job-42",
    wrote_source: true,
    status: "open",
    created_at: now,
    updated_at: now,
  },
  {
    id: "sa-2",
    workspace_id: "ws",
    project_id: "proj-1",
    stream: "main",
    item_name: "locales/en/billing.json",
    block_id: "b9",
    kind: "approve",
    original_source:
      "Your plan renews on the first day of each month. You can change or cancel it at any time from the billing page, and the change applies at the next renewal.",
    proposed_source: "",
    finder_user: "writer-2",
    unit: "renewal",
    source_revision: "r:fedcba9876543210",
    push_job_id: "job-43",
    status: "open",
    created_at: now,
    updated_at: now,
  },
];

const meta: Meta<typeof SourceProposalsDialog> = {
  title: "Review/SourceProposalsDialog",
  component: SourceProposalsDialog,
  args: {
    open: true,
    onOpenChange: fn(),
    projectId: "proj-1",
    localeName: (c: string) => (c === "fr-FR" ? "French" : c === "de-DE" ? "German" : c),
    onDone: fn(),
  },
};
export default meta;
type Story = StoryObj<typeof SourceProposalsDialog>;

/** A source owner reviewing two open proposals. */
export const WithProposals: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listSourceProposals: async () => sampleProposals,
    }),
  ],
};

/** Nothing to review. */
export const Empty: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listSourceProposals: async () => [],
    }),
  ],
};

/** Source approvals a push sent for review, beside a wording proposal. */
export const WithSourceApprovals: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listSourceProposals: async () => [...sampleApprovals, sampleProposals[0]],
    }),
  ],
};

/** One source approval and nothing else. */
export const OneSourceApproval: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listSourceProposals: async () => [sampleApprovals[0]],
    }),
  ],
};
