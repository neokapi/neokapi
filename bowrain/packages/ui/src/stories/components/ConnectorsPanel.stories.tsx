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
