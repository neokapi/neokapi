import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { AddTermDialog } from "../../components/AddTermDialog";
import { createProvidersDecorator, withProviders } from "../decorators";
import { sampleProject } from "../fixtures";

/** Adds words a reader selected in the original to the terms of the project. */
const meta: Meta<typeof AddTermDialog> = {
  title: "Components/AddTermDialog",
  component: AddTermDialog,
  args: {
    projectId: sampleProject.id,
    words: "click and collect",
    sourceLocale: "en-US",
    locale: "fr-FR",
    onClose: fn(),
    onAdded: fn(),
  },
};
export default meta;
type Story = StoryObj<typeof AddTermDialog>;

/** Beside a translation, for a person who writes the terms. */
export const BesideATranslation: Story = { decorators: [withProviders] };

/** A name that stays as it is in every language waits for approval. */
export const DoNotTranslate: Story = {
  decorators: [withProviders],
  play: async ({ canvasElement, userEvent }) => {
    const page = canvasElement.ownerDocument;
    await userEvent.click(
      [...page.querySelectorAll("button")].find((b) => b.textContent === "Do not translate")!,
    );
  },
};

/** On the original there is no language to give a translation in. */
export const OnTheOriginal: Story = { args: { locale: undefined }, decorators: [withProviders] };

/** The project uses the term, and French has no word for it yet. */
export const WithNoTranslationYet: Story = {
  args: { known: [{ id: "c-1", term: "click and collect" }] },
  decorators: [withProviders],
};

/** What a translator adds is a suggestion. */
export const FromATranslator: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      getCallerPermissions: async () => ({
        permissions: ["view_content", "translate"],
        languages: [],
      }),
    }),
  ],
};
