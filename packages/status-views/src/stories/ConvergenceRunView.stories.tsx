import type { Meta, StoryObj } from "@storybook/react-vite";
import { ConvergenceRunView } from "../ConvergenceRunView";
import type { ConvergenceLocaleRow, ConvergenceRunModel } from "../convergence-model";

const meta: Meta<typeof ConvergenceRunView> = {
  title: "Status/ConvergenceRunView",
  component: ConvergenceRunView,
  parameters: { layout: "padded" },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 720 }}>
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof ConvergenceRunView>;

/** A row, by what it holds: texts, drafted, then with AI, recycled and from before. */
const row = (
  locale: string,
  state: ConvergenceLocaleRow["state"],
  [units, done, viaAI, viaMemory, viaDraft]: number[],
): ConvergenceLocaleRow => ({ locale, state, units, done, viaAI, viaMemory, viaDraft });

/** One language is done, one is worked on and one waits. */
const runningModel: ConvergenceRunModel = {
  passes: [
    {
      pass: 1,
      maxPasses: 6,
      rows: [
        row("de-DE", "done", [42, 42, 12, 30, 0]),
        row("ja-JP", "running", [42, 18, 12, 6, 0]),
        row("nb-NO", "queued", [0, 0, 0, 0, 0]),
      ],
    },
  ],
};

/** Two passes: the second drafted what the first left, and two texts still fail a check. */
const settledModel: ConvergenceRunModel = {
  passes: [
    {
      pass: 1,
      maxPasses: 6,
      failing: { "ja-JP": 5 },
      rows: [row("de-DE", "done", [42, 42, 7, 30, 5]), row("ja-JP", "done", [42, 38, 30, 8, 0])],
    },
    {
      pass: 2,
      maxPasses: 6,
      failing: { "ja-JP": 2 },
      rows: [row("ja-JP", "done", [42, 42, 4, 0, 38])],
    },
  ],
};

/** A run that is still working. */
export const Running: Story = {
  args: { model: runningModel, running: true },
};

/** An outcome waiting for review, with deep-link chips (kapi-desktop's structured result). */
export const WaitingForReview: Story = {
  args: {
    model: settledModel,
    result: {
      converged: false,
      passes: 2,
      parked_scopes: [
        { locale: "ja-JP", collection: "docs" },
        { locale: "ja-JP", collection: "marketing" },
      ],
    },
    onOpenReview: (scope) => console.log("open review", scope),
  },
};

/** A converged outcome with materialized-file count. */
export const Converged: Story = {
  args: {
    model: settledModel,
    result: { converged: true, passes: 2, materialized_files: 6 },
  },
};

/** A server run whose pull could not write two translations. Every other one was written. */
export const UnwrittenTranslations: Story = {
  args: {
    model: settledModel,
    result: {
      converged: true,
      passes: 2,
      run: { id: "run-8f2a1c0e", state: "converged", passes: 2 },
      watch: { complete: true, reason: "done" },
      unwritten: [
        {
          file: "site/locales/fr.json",
          block: "footer.legal",
          language: "fr-FR",
          reason:
            "unsupported: site/locales/en.json marks block footer.legal as content an edit does not change, such as code",
        },
        {
          file: "docs/ja/guide.md",
          block: "intro",
          language: "ja-JP",
          reason: "writing docs/ja/guide.md in the markdown format leaves it as it was",
        },
      ],
    },
  },
};

/** A server run that was still settling its source when the watch on it ended. */
export const WatchEndedEarly: Story = {
  args: {
    model: settledModel,
    result: {
      converged: false,
      passes: 0,
      run: { id: "run-8f2a1c0e", state: "running", passes: 0, stage: "settle_source" },
      watch: { complete: false, reason: "timeout", stage: "settle_source" },
    },
  },
};

/** A run on the server, with a link to the texts that fail a check, and a log. */
export const WithLogs: Story = {
  args: {
    model: {
      ...settledModel,
      done: true,
      materializedFiles: 3,
      logs: ["Extracted 128 blocks from 4 files", "Transport: streamed 2 passes"],
    },
    link: ({ locale }, props) => <a href={`#failing-${locale}`} {...props} />,
  },
};
