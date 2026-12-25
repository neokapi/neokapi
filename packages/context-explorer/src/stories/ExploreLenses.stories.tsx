import type { Meta, StoryObj } from "@storybook/react-vite";
import { ExploreMap } from "../explore/ExploreMap";
import { FocusPage } from "../explore/FocusPage";
import { VOICES_LENS_UNANSWERED, makeLensSource } from "./lens-fixtures";
import { linkTo } from "./fixtures";

const meta: Meta<typeof ExploreMap> = {
  title: "Context/Explore/Lenses",
  component: ExploreMap,
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story) => (
      <div style={{ padding: 24, maxWidth: 1100 }}>
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof ExploreMap>;

const noop = () => {};

function through(lens: "places" | "terms" | "voices" | "people" | "time", period?: "week") {
  return {
    render: () => (
      <ExploreMap
        source={makeLensSource()}
        project="KapiMart"
        slice={{ where: [], lens: lens === "places" ? undefined : lens, period }}
        onOpen={noop}
        onOpenPeriod={noop}
      />
    ),
  };
}

/** The places lens: the map itself, with the lens chips beside the axis picker. */
export const Places: Story = through("places");

/** Terms grouped by status, sized by blocks, shaded by breaks and suggestions. */
export const Terms: Story = through("terms");

/** Voice profiles sized by the blocks they govern, shaded by findings, failing tone rules and suggestions. */
export const Voices: Story = through("voices");

/** A venue that records no check per file: findings and failing tone are not answered. */
export const VoicesNotAnswered: Story = {
  render: () => (
    <ExploreMap
      source={makeLensSource({ voices: VOICES_LENS_UNANSWERED })}
      project="KapiMart"
      slice={{ where: [], lens: "voices" }}
      onOpen={noop}
    />
  ),
};

/** People, agents and tools by kind, sized by decisions; agents and tools carry a tool marker. */
export const People: Story = through("people");

/** The time strip by day, coloured by kind of change. */
export const TimeByDay: Story = through("time");

/** The time strip by week. */
export const TimeByWeek: Story = through("time", "week");

/** Terms within a filter kept from the places lens. */
export const TermsFiltered: Story = {
  render: () => (
    <ExploreMap
      source={makeLensSource()}
      project="KapiMart"
      slice={{ where: [{ axis: "brand", value: "kapimart" }], lens: "terms" }}
      onOpen={noop}
    />
  ),
};

/** A voice profile's page. */
export const VoicePage: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeLensSource()}
      node={{ kind: "voice", id: "kapimart" }}
      project="KapiMart"
      scope={{}}
      onOpen={noop}
    />
  ),
};
