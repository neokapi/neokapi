import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MAP_ALL_KEPT, MAP_EMPTY, MAP_PENDING } from "@neokapi/project-screens/fixtures";
import { DeeperLookRow, OverviewPage, type DeeperLookState } from "../components/OverviewPage";
import { ConnectAICard } from "../components/ConnectAICard";
import { EMPTY_FEED } from "./fixtures/contextFeed";
import { HOME_FEED, NOTHING_WAITING, WAITING, convergenceRead } from "./fixtures/home";

const TAB = "tab-fernwell";

/** The page reads through react-query; a story hands it the summary instead. */
function withClient(Story: React.ComponentType) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false, staleTime: Infinity } },
  });
  return (
    <QueryClientProvider client={client}>
      <div className="h-[56rem]">
        <Story />
      </div>
    </QueryClientProvider>
  );
}

const GIVEN = {
  summary: MAP_PENDING,
  waiting: WAITING,
  feed: HOME_FEED,
  convergence: convergenceRead(),
};

/** A project's Home: what needs the person, what changed, and the numbers at the side. */
const meta: Meta<typeof OverviewPage> = {
  title: "Pages/OverviewPage",
  component: OverviewPage,
  tags: ["autodocs"],
  args: {
    tabID: TAB,
    projectName: "Fernwell",
    languages: true,
    given: GIVEN,
    deeperLookModel: { connected: true, provider: "demo", model: "demo-stub" },
    onNavigate: fn(),
    onOpenReview: fn(),
  },
  decorators: [withClient],
  parameters: { layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof OverviewPage>;

const dark = { theme: "dark" };

/** Suggestions and translations wait. The person has checked the files, the one step done so far. */
export const SomethingWaits: Story = {
  args: {
    given: {
      ...GIVEN,
      summary: {
        ...MAP_PENDING,
        steps: [
          { id: "decide", done: false, count: MAP_PENDING.awaiting },
          { id: "check", done: true },
          { id: "fix", done: false, count: MAP_PENDING.findings ?? 0 },
          { id: "connect", done: false },
          { id: "share", done: false },
        ],
      },
    },
  },
};
export const SomethingWaitsDark: Story = { ...SomethingWaits, globals: dark };

/** A folder that was just opened: kapi looks through its files, and no step is done. */
export const LookingThroughTheFiles: Story = {
  args: {
    languages: false,
    given: {
      summary: {
        ...MAP_PENDING,
        looking: true,
        awaiting: 0,
        findings: null,
        steps: [
          { id: "decide", done: false },
          { id: "check", done: false },
          { id: "fix", done: false },
          { id: "connect", done: false },
          { id: "share", done: false },
        ],
      },
      waiting: NOTHING_WAITING,
      feed: EMPTY_FEED,
      convergence: convergenceRead(),
    },
  },
};
export const LookingThroughTheFilesDark: Story = { ...LookingThroughTheFiles, globals: dark };

/** Nothing waits, and the first steps are hidden. */
export const NothingWaits: Story = {
  args: { given: { ...GIVEN, summary: { ...MAP_ALL_KEPT, steps: [] }, waiting: NOTHING_WAITING } },
};

/** A connected assistant has files of an older kapi. */
export const AssistantFilesToUpdate: Story = {
  args: {
    given: { ...GIVEN, summary: { ...MAP_ALL_KEPT, steps: [], assistant: "outdated" } },
  },
};
export const AssistantFilesToUpdateDark: Story = { ...AssistantFilesToUpdate, globals: dark };

/** The last run failed and no target folder is set, so the translations stand still. */
export const WorkStandsStill: Story = {
  args: {
    given: {
      ...GIVEN,
      convergence: convergenceRead({
        lastRunError: { kind: "failed", message: "the provider rejected the request" } as never,
        plan: { plan: { no_targets: true } } as never,
      }),
    },
  },
};

/** A project in one language has no languages at the side. */
export const OneLanguage: Story = {
  args: {
    languages: false,
    given: {
      ...GIVEN,
      convergence: undefined,
      waiting: {
        kinds: WAITING.kinds.map((k) => (k.kind === "translation" ? { ...k, waiting: 0 } : k)),
        languages: [],
      },
    },
  },
};

/** No files yet: the page leads to adding them. */
export const NoFiles: Story = {
  args: {
    languages: false,
    given: { summary: MAP_EMPTY, waiting: NOTHING_WAITING, feed: EMPTY_FEED },
  },
};

/** The deeper look's row alone, in a given state. */
function DeeperLook({ state, connectAI }: { state: DeeperLookState; connectAI?: React.ReactNode }) {
  return (
    <div className="space-y-3 p-6">
      <DeeperLookRow state={state} onRun={fn()} />
      {connectAI}
    </div>
  );
}

/** No model connected: the deeper look's button opened the Connect your AI card. */
export const DeeperLookNoModel: Story = {
  render: () => (
    <DeeperLook
      state={{ model: null }}
      connectAI={
        <ConnectAICard
          detection={{ detected: [], configured: false }}
          description="Pick the model kapi reads your files with. You can change it any time in App settings."
        />
      }
    />
  ),
};

/** The connected model reads the files: the quiet progress state, with its name. */
export const DeeperLookRunning: Story = {
  render: () => <DeeperLook state={{ model: "demo-stub", running: true }} />,
};

/** The run filed three suggestions, which appear as rows; the line says so for a few seconds. */
export const DeeperLookDone: Story = {
  render: () => (
    <DeeperLook
      state={{
        model: "demo-stub",
        result: {
          provider: "demo",
          model: "demo-stub",
          filed: 3,
          asked: 251,
          blocks: 251,
          tokens: 1200,
        },
      }}
    />
  ),
};

/** The run found nothing the queue does not hold already. */
export const DeeperLookNothingMore: Story = {
  render: () => (
    <DeeperLook
      state={{
        model: "demo-stub",
        result: {
          provider: "demo",
          model: "demo-stub",
          filed: 0,
          asked: 251,
          blocks: 251,
          tokens: 900,
        },
      }}
    />
  ),
};

/** A long model name, and a run that failed. */
export const DeeperLookFailed: Story = {
  render: () => (
    <DeeperLook
      state={{
        model: "claude-sonnet-4-5-20250929",
        error: new Error("anthropic: API error 401: the API key was not accepted"),
      }}
    />
  ),
};
