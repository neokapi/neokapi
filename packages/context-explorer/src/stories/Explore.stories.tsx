import type { Meta, StoryObj } from "@storybook/react-vite";
import { FocusPage } from "../explore/FocusPage";
import { ImpactPreview } from "../explore/ImpactPreview";
import { ProjectMap } from "../explore/ProjectMap";
import { WhyPanel } from "../explore/WhyPanel";
import type { MapSummary } from "../types";
import { EXPLORE_MAP, makeExploreSource } from "./explore-fixtures";
import { linkTo } from "./fixtures";

const meta: Meta<typeof FocusPage> = {
  title: "Context/Explore",
  component: FocusPage,
  parameters: { layout: "fullscreen" },
  decorators: [
    (Story) => (
      <div style={{ padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof FocusPage>;

const scope = { project: "kapimart" };
const noop = () => {};

/** A block: its terms, blocks like it, decisions, its file and where it is shown. */
export const Block: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      node={{ kind: "block", id: "faq" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

/** A term: where it is used, the uses that break it, the terms beside it. */
export const Term: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      node={{ kind: "concept", id: "km-100" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

/** A place: its files and kinds of block, its collections and its voice. */
export const Place: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      node={{ kind: "point", id: "kapimart/web" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

/** No node chosen: the project map is the page. */
export const ProjectMapPage: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

/** A node the venue does not hold. */
export const NotFound: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      node={{ kind: "block", id: "missing" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

const ONE: MapSummary = { ...EXPLORE_MAP, tiles: EXPLORE_MAP.tiles.slice(1, 2) };
const MANY: MapSummary = {
  ...EXPLORE_MAP,
  tiles: Array.from({ length: 24 }, (_, i) => ({
    ref: {
      kind: "point" as const,
      id: `product-with-a-long-name-${i}/channel-${i}`,
      label: `product-with-a-long-name-${i}/channel-${i}`,
    },
    blocks: Math.round(400 / (i + 1)),
    translatable: 1,
    health: i % 7 === 3 ? { stale: 2 } : i % 9 === 4 ? { over_limit: 1 } : {},
  })),
};
const EMPTY: MapSummary = { ...EXPLORE_MAP, tiles: [], blocks: 0 };

/** The map with one tile, many tiles with long names, and none. */
export const MapStates: StoryObj<typeof ProjectMap> = {
  render: () => (
    <div style={{ display: "grid", gap: 32 }}>
      <ProjectMap summary={ONE} />
      <ProjectMap summary={MANY} />
      <ProjectMap summary={EMPTY} />
      <div style={{ width: 224 }}>
        <ProjectMap summary={EXPLORE_MAP} current="kapimart/web" compact />
      </div>
    </div>
  ),
};

/** A decision on a venue that cannot reconstruct its context: every rule says so. */
export const DecidedUnderServer: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource()}
      node={{ kind: "decision", id: "web/en/faq.md|u-faq|fr" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
    />
  ),
};

/** A decision whose voice profile has moved since, on a venue that reads the operation log. */
export const DecidedUnderLocal: Story = {
  render: () => (
    <FocusPage
      link={linkTo}
      source={makeExploreSource({ venue: "local" })}
      node={{ kind: "decision", id: "web/en/faq.md|u-faq|fr" }}
      project="KapiMart"
      scope={scope}
      onOpen={noop}
      onSendBack={noop}
    />
  ),
};

/** The Why panel where the recipe is read and one binding wins. */
export const WhyLocal: StoryObj<typeof WhyPanel> = {
  render: () => (
    <div style={{ maxWidth: 320 }}>
      <WhyPanel source={makeExploreSource({ venue: "local" })} block="faq" />
    </div>
  ),
};

/** A proposed term rule, before it is previewed. */
export const Impact: StoryObj<typeof ImpactPreview> = {
  render: () => (
    <ImpactPreview
      source={makeExploreSource()}
      initial={{ term: "prod", replacement: "production" }}
    />
  ),
};
