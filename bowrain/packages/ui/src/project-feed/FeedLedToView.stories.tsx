import type { Meta, StoryObj } from "@storybook/react-vite";
import type { Decorator } from "@storybook/react";
import { FEED_LED_SHOWS, type FeedLedText, type FeedLedTo } from "@neokapi/bowrain-client";
import { FeedLedToView } from "./FeedLedToView";
import { feedEveryKind } from "./fixtures";
import { createProvidersDecorator } from "../stories/decorators";

// The texts behind the numbers of a decision's card: "42 texts checked, 9 drafted
// again, 3 wait for you".

const entry = feedEveryKind.find((e) => e.id === "e-context-approved");

const sentences: [string, string][] = [
  ["Open the dashboard to see your plan.", "Åpne oversikten for å se abonnementet ditt."],
  ["Your dashboard is empty.", "Oversikten din er tom."],
  [
    "The dashboard shows what you spent this month, what you spent last month, and how much of your plan is left until it renews on the first day of the next month.",
    "Oversikten viser hva du har brukt denne måneden, hva du brukte forrige måned, og hvor mye som er igjen av abonnementet til det fornyes den første dagen i neste måned.",
  ],
];

/** Serves as many texts as each number says. */
function withTexts(led: FeedLedTo): Decorator {
  return createProvidersDecorator(undefined, {
    getFeedLedTo: async (_ws, _entry, { show, limit = 50, offset = 0 }) => {
      const total = led[show] ?? 0;
      const items = Array.from({ length: total }, (_, i): FeedLedText => {
        const [source, text] = sentences[i % sentences.length];
        return {
          project: { id: "p-help", name: "Help Center" },
          stream: "main",
          place: { doc: "guides/getting-started.md", block: `u-${i}`, edition: "nb" },
          locale: "nb",
          source: [{ text: source }],
          text: [{ text }],
        };
      });
      return { led_to: led, total, items: items.slice(offset, offset + limit) };
    },
  });
}

const meta: Meta<typeof FeedLedToView> = {
  title: "Pages/Home/What a decision led to",
  component: FeedLedToView,
  tags: ["autodocs"],
  parameters: { layout: "fullscreen" },
  args: {
    workspace: "acme",
    entryId: "e-context-approved",
    entry,
    show: "checked",
    link: (_text, props) => <a href="#open" {...props} />,
  },
  argTypes: { show: { control: "radio", options: FEED_LED_SHOWS } },
  decorators: [
    (Story) => (
      <div style={{ padding: 16 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof FeedLedToView>;

export const Checked: Story = {
  decorators: [withTexts({ checked: 42, drafted: 9, waiting: 3 })],
  globals: { theme: "light" },
};

/** The texts drafted again, on dark. */
export const DraftedAgain: Story = {
  args: { show: "drafted" },
  decorators: [withTexts({ checked: 42, drafted: 9, waiting: 3 })],
  globals: { theme: "dark" },
};

/** Fifty at a time, in one project, whose name the rows leave out. */
export const Many: Story = {
  args: { projectId: "p-help" },
  decorators: [withTexts({ checked: 420 })],
};

/** Nothing waits any more by the time the page is opened. */
export const Empty: Story = {
  args: { show: "waiting" },
  decorators: [withTexts({ checked: 42, drafted: 9 })],
};
