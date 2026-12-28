import type { Meta, StoryObj } from "@storybook/react-vite";
import { ConnectorsPanel } from "../../components/ConnectorsPanel";
import { createProvidersDecorator } from "../decorators";

const meta: Meta<typeof ConnectorsPanel> = {
  title: "Components/ConnectorsPanel",
  component: ConnectorsPanel,
  args: {
    title: "Docs site · Connections",
    workspaceSlug: "acme",
    projectId: "proj-1",
  },
  decorators: [
    createProvidersDecorator(undefined, {
      listConnectors: async () => [
        {
          id: "gh-site",
          name: "acme/site",
          category: "code",
          type: "forge",
          config: { repo: "https://github.com/acme/site.git", branch: "main" },
        },
        { id: "wp-blog", name: "Blog", category: "cms", type: "wordpress" },
      ],
    }),
  ],
};
export default meta;

type Story = StoryObj<typeof ConnectorsPanel>;

/** A repository connection carries the pull request comment setting. */
export const WithRepositoryConnection: Story = {};

/** A first import is not read for names and terms until a person starts it. */
export const WithFilesNotRead: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listConnectors: async () => [
        { id: "gh-site", name: "acme/site", category: "code", type: "forge" },
      ],
      getConnectorStatuses: async (_ws, ids) => ({
        statuses: Object.fromEntries(
          ids.map((id) => [
            id,
            {
              connectorId: id,
              lastSync: "2026-12-28T09:30:00Z",
              itemCount: 212,
              fileCount: 212,
              wordCount: 0,
              pendingPull: 0,
              pendingPush: 0,
              errors: [],
              filesNotRead: 212,
            },
          ]),
        ),
        unknown: [],
      }),
    }),
  ],
};

/** The server can't open the stored password, so the connector needs it again. */
export const NeedsItsPasswordAgain: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      listConnectors: async () => [
        {
          id: "wp-blog",
          name: "Blog",
          category: "cms",
          type: "wordpress",
          config: { url: "https://blog.example.com", username: "ada", password: "" },
          needs_secrets: ["password"],
        },
        { id: "figma", name: "Product design", category: "design", type: "figma" },
      ],
    }),
  ],
};
