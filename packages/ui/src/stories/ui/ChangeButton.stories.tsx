import type { Meta, StoryObj } from "@storybook/react-vite";
import { Plus } from "lucide-react";
import { Button } from "../../components/ui/button";
import { ChangeButton, ChangesOff } from "../../components/ui/change-button";

/**
 * A button that starts a change. The host turns all of them off in one place
 * while nothing can be changed, and the reason is the title of each.
 */
const meta: Meta<typeof ChangesOff> = {
  title: "Foundations/Change Button",
  component: ChangesOff,
  parameters: { layout: "padded" },
  render: ({ reason }) => (
    <ChangesOff reason={reason}>
      <div className="flex flex-wrap items-center gap-2">
        <ChangeButton>
          <Plus />
          New project
        </ChangeButton>
        <ChangeButton variant="outline">Run now</ChangeButton>
        <ChangeButton variant="ghost">Add a term</ChangeButton>
        <Button variant="outline">Export</Button>
      </div>
    </ChangesOff>
  ),
};
export default meta;

type Story = StoryObj<typeof ChangesOff>;

export const On: Story = {};

/** Export changes nothing, so it still works. */
export const Off: Story = { args: { reason: "The trial of this workspace has ended" } };

export const OffDark: Story = {
  args: Off.args,
  decorators: [
    (Story) => (
      <div className="dark">
        <div className="rounded-lg border bg-background p-4 text-foreground">
          <Story />
        </div>
      </div>
    ),
  ],
};
