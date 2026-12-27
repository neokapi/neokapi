import type { Meta, StoryObj } from "@storybook/react-vite";
import { Button } from "@neokapi/ui-primitives";
import { NeedsYou } from "../NeedsYou";

const meta: Meta<typeof NeedsYou> = {
  title: "Project screens/Needs you",
  component: NeedsYou,
  parameters: { layout: "padded" },
  args: {
    link: (_to, props) => <a href="#review" {...props} />,
  },
};

export default meta;
type Story = StoryObj<typeof NeedsYou>;

export const Several: Story = {
  args: {
    counts: {
      kinds: [
        { kind: "change", waiting: 1 },
        { kind: "suggestion", waiting: 5 },
        { kind: "conflict", waiting: 0 },
        { kind: "source", waiting: 2 },
        { kind: "translation", waiting: 40 },
      ],
      languages: [
        { locale: "fr", waiting: 14 },
        { locale: "ja", waiting: 14 },
        { locale: "de", waiting: 12 },
      ],
    },
  },
};

/** Work that is paused until the reader does something, which has no number. */
export const Paused: Story = {
  args: {
    ...Several.args,
    paused: [
      {
        id: "needs_ai_key",
        title: "AI drafting is paused",
        detail: "Push test · the AI provider refused the key",
        action: (
          <Button size="sm" variant="outline">
            AI settings
          </Button>
        ),
      },
    ],
  },
};

/** The first look at a project runs, and nothing it files is here yet. */
export const Looking: Story = {
  args: { counts: { kinds: [], languages: [] }, looking: true },
};

export const One: Story = {
  args: {
    counts: {
      kinds: [{ kind: "translation", waiting: 1 }],
      languages: [{ locale: "nb", waiting: 1 }],
    },
  },
};

export const Many: Story = {
  args: {
    counts: {
      kinds: [
        { kind: "suggestion", waiting: 1204 },
        { kind: "translation", waiting: 175_122 },
      ],
      languages: ["de", "fr", "ja", "es-419", "pt-BR", "zh-Hant", "nb"].map((locale, i) => ({
        locale,
        waiting: 35_054 - i * 4_000,
      })),
    },
  },
};

export const Nothing: Story = {
  args: { counts: { kinds: [{ kind: "translation", waiting: 0 }], languages: [] } },
};

export const CouldNotBeRead: Story = {
  args: { error: new Error("The server did not answer") },
};
