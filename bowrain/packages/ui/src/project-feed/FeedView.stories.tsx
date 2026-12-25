import type { Meta, StoryObj } from "@storybook/react-vite";
import type { Decorator } from "@storybook/react";
import type { FeedEntry } from "@neokapi/bowrain-client";
import { SectionHeading } from "@neokapi/ui-primitives";
import { FeedView } from "./FeedView";
import { feedEveryKind, feedFolded, feedLong, feedMany, feedPushes } from "./fixtures";
import { createProvidersDecorator } from "../stories/decorators";

// What changed, as a column of cards: who did what, when, and the texts or the
// rules it changed. The fixtures are dated from now, so they read under Today and
// Yesterday.

/** A feed served page by page and filtered the way the server filters it. */
function withFeed(entries: FeedEntry[], pageSize = 50): Decorator {
  return createProvidersDecorator(undefined, {
    listFeed: async (_ws, query) => {
      const matching = entries.filter(
        (e) =>
          (!query?.kinds?.length || query.kinds.includes(e.kind as never)) &&
          (!query?.actorKind || e.actor.kind === query.actorKind) &&
          (!query?.locale || (e.locales ?? []).includes(query.locale)),
      );
      const start = query?.cursor ? Number(query.cursor) : 0;
      const end = Math.min(matching.length, start + Math.min(pageSize, query?.limit ?? 50));
      return {
        entries: matching.slice(start, end),
        next_cursor: end < matching.length ? String(end) : undefined,
      };
    },
  });
}

const meta: Meta<typeof FeedView> = {
  title: "Pages/Home/What changed",
  component: FeedView,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    workspace: "acme",
    heading: <SectionHeading>What changed</SectionHeading>,
    languages: ["nb", "de", "fr"],
    link: (_to, props) => <a href="#open" {...props} />,
  },
  decorators: [
    (Story) => (
      <div style={{ padding: 16, maxWidth: 760 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof FeedView>;

/** One card of each kind: push, run, agent context change, review, milestone, recipe and change set. */
export const EveryKind: Story = {
  decorators: [withFeed(feedEveryKind)],
  globals: { theme: "light" },
};

export const EveryKindDark: Story = {
  decorators: [withFeed(feedEveryKind)],
  globals: { theme: "dark" },
};

/** The feed of one project, which names no project on its cards. */
export const OneProject: Story = {
  args: { projectId: "p-help" },
  decorators: [withFeed(feedEveryKind)],
};

/** Three runs close together fold into one card; the quiet run is left out. */
export const FoldedRuns: Story = {
  decorators: [withFeed(feedFolded)],
  globals: { theme: "light" },
};

/** The pushes of a day are one card, which adds up their texts and opens to each push. */
export const PushesOfADay: Story = {
  decorators: [withFeed(feedPushes)],
  globals: { theme: "light" },
};

/** One card. */
export const OneEntry: Story = {
  decorators: [withFeed(feedEveryKind.slice(0, 1))],
  globals: { theme: "light" },
};

/** A busy project read a page at a time, with Show older activity at the foot. */
export const ManyEntries: Story = {
  decorators: [withFeed(feedMany, 40)],
  globals: { theme: "light" },
};

/** Long names, a long stream and a recipe change with every axis. */
export const LongContent: Story = {
  decorators: [withFeed(feedLong)],
  globals: { theme: "light" },
};

export const LongContentDark: Story = {
  decorators: [withFeed(feedLong)],
  globals: { theme: "dark" },
};

export const Empty: Story = {
  decorators: [withFeed([])],
  globals: { theme: "light" },
};
