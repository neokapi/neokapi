import type { Meta, StoryObj } from "@storybook/react-vite";
import { EmailChangedEmail } from "./email-changed";
import { EmailPreview } from "./storybook-decorator";

const meta: Meta<typeof EmailChangedEmail> = {
  title: "Emails/Email Changed",
  component: EmailChangedEmail,
  tags: ["autodocs"],
  parameters: { layout: "padded" },
  decorators: [
    (_, { args }) => (
      <EmailPreview>
        <EmailChangedEmail {...args} />
      </EmailPreview>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof EmailChangedEmail>;

export const Default: Story = {
  args: { newEmail: "d***@new.example" },
};
