import type { Meta, StoryObj } from "@storybook/react-vite";
import { WorkspaceMembers } from "../../components/WorkspaceMembers";
import { createProvidersDecorator } from "../decorators";
import type { Membership } from "../../types/api";
import { sampleWorkspace, viewerWorkspace } from "./fixtures";
import { editorSeats } from "../billing/billingFixtures";

const member = (id: string, name: string, role: Membership["role"]): Membership => ({
  user_id: id,
  workspace_id: "ws-1",
  role,
  joined_at: "2026-11-14T09:00:00Z",
  user: { id, name },
});

const ada = member("u-1", "Ada Lovelace", "owner");
const team = [
  ada,
  member("u-2", "Sam Okafor", "admin"),
  member("u-3", "Maria Schmidt", "member"),
  member("u-4", "Kenji Ito", "viewer"),
];

const holding = (members: Membership[]) =>
  createProvidersDecorator(undefined, { listMembers: async () => members });

const meta: Meta<typeof WorkspaceMembers> = {
  title: "Workspace/Access/WorkspaceMembers",
  component: WorkspaceMembers,
  tags: ["autodocs"],
  args: { workspace: sampleWorkspace },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 800, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};
export default meta;
type Story = StoryObj<typeof WorkspaceMembers>;

/** An owner changes roles and removes people. */
export const Team: Story = { decorators: [holding(team)] };

export const OnePerson: Story = { decorators: [holding([ada])] };

/** In a read-only workspace, the role Owner opens the dialog that hands it over. */
export const ReadOnly: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listMembers: async () => [ada, member("u-2", "Sam Okafor", "member")],
      billingGetEditors: async () => editorSeats(1),
      getWorkspacePermissions: async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "trial_ended", message: "" },
      }),
    }),
  ],
};

/** With more editors than paid seats, the owner changes roles and removes people. */
export const TooManyEditors: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listMembers: async () => [ada, member("u-2", "Sam Okafor", "admin")],
      billingGetEditors: async () => editorSeats(2, { paidSeats: 1 }),
      getWorkspacePermissions: async () => ({
        permissions: [],
        languages: [],
        suggests_voices: false,
        read_only: { reason: "too_many_editors", message: "", editors: 2, seats: 1 },
      }),
    }),
  ],
};

/** A viewer reads the list. */
export const Viewer: Story = {
  decorators: [holding(team)],
  args: { workspace: viewerWorkspace },
};

export const Many: Story = {
  decorators: [
    holding([
      ada,
      ...Array.from({ length: 40 }, (_, i) => member(`m-${i}`, `Person ${i + 1}`, "member")),
    ]),
  ],
};

/** A name longer than the row, and an account without a name. */
export const LongContent: Story = {
  decorators: [
    holding([
      ada,
      member("u-5", "Wolfeschlegelsteinhausenbergerdorff ".repeat(4).trim(), "member"),
      member("u-0f3a77c1", "", "member"),
    ]),
  ],
};
