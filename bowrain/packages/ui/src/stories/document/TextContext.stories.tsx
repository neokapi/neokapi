import type { Meta, StoryObj } from "@storybook/react-vite";
import type { PlaceText } from "@neokapi/ui-primitives/passage";
import { fn } from "storybook/test";
import { TextContext } from "../../components/document/TextContext";
import { ApiError } from "../../errors/ApiError";
import { createProvidersDecorator } from "../decorators";
import { sampleProject } from "../fixtures";

const ref = { doc: "messages.json", block: "u-1" };
const at: PlaceText = {
  document: { doc: ref.doc, title: "Messages", language: "en-US" },
  unit: { ref, id: "blk-1", role: "paragraph", source: { rev: "r:1", runs: [{ text: "Open" }] } },
  ref: { ...ref, edition: "fr-FR" },
  text: { rev: "r:2", runs: [{ text: "Ouvert" }], waiting: true },
  locale: "fr-FR",
  marks: [
    {
      kind: "note",
      id: "note-1",
      ref,
      title: "This is a button. Use the verb.",
      by: "Maria Schmidt",
      at: "2026-12-20T09:00:00Z",
    },
  ],
};

/**
 * What the page of a document says about the text its reader is at: the
 * recycled translation, what it said before, the rules and the terms that hold
 * for it, how it was written, how other languages say it, and the notes on it.
 */
const meta: Meta<typeof TextContext> = {
  title: "Document/This block",
  component: TextContext,
  args: {
    projectId: sampleProject.id,
    stream: "main",
    at,
    onUse: fn(),
    onOpen: fn(),
    onNote: async () => {},
    onRemoveNote: async () => {},
  },
  decorators: [
    (Story) => (
      <div className="w-72 p-4">
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof TextContext>;

export const ATranslation: Story = { decorators: [createProvidersDecorator()] };

/** While its reader types, the translation of a term is a button that writes it. */
export const WhileWriting: Story = {
  args: { onInsert: fn() },
  decorators: [createProvidersDecorator()],
};

/** What it said before, and what it says in the other languages, unfolded. */
export const VersionsAndLanguages: Story = {
  decorators: [createProvidersDecorator()],
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Earlier versions" }));
    await userEvent.click(await canvas.findByRole("button", { name: "Other languages" }));
    await canvas.findByText("Willkommen bei Neokapi");
  },
};

/** The original has no rules of its own language here, and takes notes. */
export const TheOriginal: Story = {
  args: { at: { ...at, ref, text: at.unit.source, locale: "en-US" }, onUse: undefined },
  decorators: [createProvidersDecorator()],
};

/** The rest is there when the rules and the history cannot be read. */
export const NotRead: Story = {
  decorators: [
    createProvidersDecorator(undefined, {
      getReviewContext: () =>
        Promise.reject(new ApiError({ message: "no answer", status: 503, bodyText: "" })),
    }),
  ],
};
