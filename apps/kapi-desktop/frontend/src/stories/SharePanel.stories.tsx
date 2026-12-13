import type { Decorator, Meta, StoryObj } from "@storybook/react-vite";
import { SharePanel } from "../components/SharePanel";
import {
  DECIDE_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
} from "@neokapi/project-screens/fixtures";
import {
  BOWRAIN_NEVER_SYNCED_VIEW,
  BOWRAIN_PUSHES_WAITING_VIEW,
  BOWRAIN_SPLIT_VIEW,
  BOWRAIN_UNREACHABLE_VIEW,
  BOWRAIN_VIEW,
  BROKEN_PLACE_VIEW,
  LOCAL_VIEW,
  LOCAL_VIEW_WITH_PLUGIN,
} from "./fixtures/sharing";

/** The panel at the hub's reading width, once in each theme. */
const BothThemes: Decorator = (Story) => (
  <div className="grid gap-4 p-6">
    {[false, true].map((dark) => (
      <div key={String(dark)} className={dark ? "dark" : undefined}>
        <div className="mx-auto max-w-3xl rounded-lg border bg-background p-6 text-foreground">
          <Story />
        </div>
      </div>
    ))}
  </div>
);

const meta: Meta<typeof SharePanel> = {
  title: "Components/SharePanel",
  component: SharePanel,
  tags: ["autodocs"],
  args: {
    tabID: "story",
    projectName: "Fernwell",
    view: LOCAL_VIEW,
    // Preview reads the Fernwell fixtures, as the tab's own bindings would.
    previewPort: {
      overviewSummary: async () => MAP_PENDING,
      readerFile: async () => READER_WITH_FIXES,
      decideView: async () => DECIDE_VIEW,
      keptRules: async () => KEPT_RULES,
    },
  },
  decorators: [BothThemes],
};

export default meta;
type Story = StoryObj<typeof SharePanel>;

/** On this Mac: the first rung is current, with the workspace. */
export const OnThisMac: Story = {};

/** On this Mac because kapi.yaml names a retired backend: the error, word for word. */
export const BrokenPlace: Story = { args: { view: BROKEN_PLACE_VIEW } };

/** On this Mac, with the kapi-bowrain plugin installed: Bowrain's rung names the command alone. */
export const PluginInstalled: Story = { args: { view: LOCAL_VIEW_WITH_PLUGIN } };

/** Managed on Bowrain: the second rung is current, with the server, the counts and Sync now. */
export const ManagedOnBowrain: Story = { args: { view: BOWRAIN_VIEW } };

/** On Bowrain, with two operations this Mac has not pushed yet. */
export const PushesWaiting: Story = { args: { view: BOWRAIN_PUSHES_WAITING_VIEW } };

/** On Bowrain and never synced from this Mac, so what waits to pull is not known. */
export const NeverSynced: Story = { args: { view: BOWRAIN_NEVER_SYNCED_VIEW } };

/** On Bowrain, whose server could not be reached at the last attempt. */
export const Unreachable: Story = { args: { view: BOWRAIN_UNREACHABLE_VIEW } };

/** Connected to Bowrain while kapi.yaml keeps the context on this Mac: the error and its fix. */
export const ContextKeptHere: Story = { args: { view: BOWRAIN_SPLIT_VIEW } };

/** A tab over the context alone: the rungs, and why sharing needs a checkout. */
export const ContextOnly: Story = { args: { contextOnly: true } };
