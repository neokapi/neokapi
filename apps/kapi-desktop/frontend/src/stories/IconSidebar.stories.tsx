import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { IconSidebar } from "../components/IconSidebar";
import { DesktopGuide } from "../guide/DesktopGuide";

const meta: Meta<typeof IconSidebar> = {
  title: "Components/IconSidebar",
  component: IconSidebar,
  tags: ["autodocs"],
  args: {
    onOpen: fn(),
  },
  decorators: [
    (Story) => (
      <div style={{ height: 500, display: "flex" }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof IconSidebar>;

/** Home on view. */
export const Home: Story = { args: { place: "home" } };

/** Settings, at the foot, on view. */
export const Settings: Story = { args: { place: "settings" } };

/** Inside the guide, Help sits above Settings. */
export const WithHelp: Story = {
  args: { place: "content" },
  decorators: [
    (Story) => (
      <DesktopGuide navigate={fn()} hasProject onOpenUrl={fn()}>
        <Story />
      </DesktopGuide>
    ),
  ],
};
