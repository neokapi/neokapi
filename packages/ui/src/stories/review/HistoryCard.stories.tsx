import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { HistoryCard } from "../../components/review";

const meta: Meta<typeof HistoryCard> = {
  title: "Review/HistoryCard",
  component: HistoryCard,
  tags: ["autodocs"],
  parameters: {
    docs: {
      description: {
        component:
          "What was approved before: for this text, and for the same words elsewhere. Both halves carry their text; a prior approval whose governing context has moved is marked in muted ink, because the mark describes the context and the findings belong to the Checks card. A surface with a write offers the match's wording.",
      },
    },
  },
  args: { sourceLocale: "en-US", locale: "fr-FR" },
  render: (args) => (
    <div className="w-[28rem]">
      <HistoryCard {...args} />
    </div>
  ),
};

export default meta;
type Story = StoryObj<typeof HistoryCard>;

export const ContextUnchanged: Story = {
  name: "Approved before, under the current context",
  args: {
    history: {
      prior: { source: "Hello {name}", target: "Bonjour {name}", governed: true },
      match: { score: 100, source: "Hello {name}", target: "Bonjour {name}", kind: "exact" },
    },
  },
};

export const ContextMoved: Story = {
  name: "Approved before, under a context that has moved",
  args: {
    history: {
      prior: { source: "Hi {name}", target: "Salut {name}", governed: false },
      match: { score: 98, source: "Hello, {name}!", target: "Bonjour {name} !", kind: "fuzzy" },
    },
  },
};

export const MatchWithWrite: Story = {
  name: "The same words, on a surface that can take them (platform)",
  args: {
    history: {
      match: {
        score: 100,
        source: "Reset your password",
        target: "Réinitialisez votre mot de passe",
        kind: "exact",
      },
    },
    onUseMatch: fn(),
  },
};

export const Unread: Story = {
  name: "The content memory has not been read into this copy",
  args: { history: { unread: true } },
};

export const Empty: Story = {
  name: "Nothing approved before",
  args: { history: {} },
};

export const Loading: Story = {
  args: { loading: true },
};

export const Dark: Story = {
  globals: { theme: "dark" },
  args: {
    history: {
      prior: { source: "Hi {name}", target: "Salut {name}", governed: false },
      match: { score: 98, source: "Hello, {name}!", target: "Bonjour {name} !", kind: "fuzzy" },
    },
    onUseMatch: fn(),
  },
};
