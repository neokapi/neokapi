import type { Meta, StoryObj } from "@storybook/react-vite";
import { ExploreMap } from "../explore/ExploreMap";
import { makeSliceSource } from "./slice-fixtures";

const meta: Meta<typeof ExploreMap> = {
  title: "Context/Explore/Map slices",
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

function at(groupBy: string, where: { axis: string; value: string }[] = []) {
  return {
    render: () => (
      <ExploreMap
        source={makeSliceSource()}
        project="KapiMart"
        slice={{ groupBy, where }}
        onOpen={noop}
      />
    ),
  };
}

/** No slice asked: the coarsest axis that splits the project (brand), with two tiles that need a look. */
export const Opening: Story = {
  render: () => <ExploreMap source={makeSliceSource()} project="KapiMart" onOpen={noop} />,
};

/** A category axis as a treemap, inside a brand filter, with the files on no channel. */
export const Category: Story = at("channel", [{ axis: "brand", value: "kapimart" }]);

/** An ordered axis as steps in declared order. */
export const Ordered: Story = at("lifecycle");

/** A range axis as bands as wide as their blocks, labelled by interval and unit. */
export const Range: Story = at("age");

/** A geo axis: countries and a city on the map, every place in its containment tree. */
export const Geo: Story = at("market");

/** The files of a slice, one tile per file. */
export const Files: Story = at("file", [{ axis: "brand", value: "bowmart" }]);
