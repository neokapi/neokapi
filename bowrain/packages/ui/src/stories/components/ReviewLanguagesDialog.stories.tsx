import type { Meta, StoryObj } from "@storybook/react-vite";
import { ReviewLanguagesDialog } from "../../components/review/ReviewLanguagesDialog";
import { withProviders } from "../decorators";

const meta: Meta<typeof ReviewLanguagesDialog> = {
  title: "Components/ReviewLanguagesDialog",
  component: ReviewLanguagesDialog,
  tags: ["autodocs"],
  decorators: [withProviders],
  args: { workspaceSlug: "demo", projectId: "p1", open: true, onClose: () => {} },
};

export default meta;
type Story = StoryObj<typeof ReviewLanguagesDialog>;

export const Default: Story = {};
