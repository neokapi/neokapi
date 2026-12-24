import type { Meta, StoryObj } from "@storybook/react-vite";
import { ProjectClaimEmail } from "./project-claim";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof ProjectClaimEmail> = {
  title: "Emails/Project claim",
  component: ProjectClaimEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <ProjectClaimEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof ProjectClaimEmail>;

export const Default: Story = {
  args: { claimURL: "https://bowrain.example/claim/clm_abc123" },
};
