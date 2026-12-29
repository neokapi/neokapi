import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn, userEvent, within } from "storybook/test";
import { VoiceProfileWizard } from "../../voice/VoiceProfileWizard";
import { withProviders } from "../decorators";
import { sampleProfile } from "./fixtures";

const meta: Meta<typeof VoiceProfileWizard> = {
  title: "Brand/VoiceProfileWizard",
  component: VoiceProfileWizard,
  tags: ["autodocs"],
  decorators: [
    withProviders,
    (Story) => (
      <div style={{ maxWidth: 960, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof VoiceProfileWizard>;

/** Start from a blank profile — first step (Identity) shown. */
export const CreateNew: Story = {
  args: {
    onSave: fn(),
    onCancel: fn(),
  },
};

/** Edit an existing profile with all fields pre-filled. */
export const EditExisting: Story = {
  args: {
    profile: sampleProfile,
    onSave: fn(),
    onCancel: fn(),
  },
};

/** What the voice sets for a language, with one list of its own and one turned off. */
export const Languages: Story = {
  args: {
    profile: {
      ...sampleProfile,
      locales: {
        de: {
          formality: "formal",
          cultural_notes: "Address the reader as Sie.",
          prohibited_patterns: [{ regex: "\\beinfach\\b", description: "Plays the task down" }],
        },
        ja: { sentence_length: "short", prohibited_patterns: [] },
      },
    },
    onSave: fn(),
    onCancel: fn(),
  },
  play: async ({ canvasElement }) => {
    await userEvent.click(within(canvasElement).getByRole("button", { name: /Languages/ }));
  },
};
