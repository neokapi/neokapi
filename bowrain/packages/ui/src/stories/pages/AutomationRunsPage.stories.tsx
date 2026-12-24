import type { Meta, StoryObj } from "@storybook/react-vite";
import { AutomationRunsPage } from "../../components/AutomationRunsPage";
import type { AutomationRun, AutomationStep } from "../../types/api";
import { createProvidersDecorator } from "../decorators";

const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString();

const run = (id: string, minutes: number, files: string[]): AutomationRun => ({
  id,
  project_id: "proj-demo-1",
  trigger_type: "connector.push.completed",
  trigger_id: `push-${id}`,
  trigger_data: { items: files.join(","), stream: "main" },
  status: "completed",
  step_count: 2,
  done_count: 2,
  started_at: minutesAgo(minutes),
  ended_at: minutesAgo(minutes - 1),
});

const step = (id: string, runId: string, action: string): AutomationStep => ({
  id,
  run_id: runId,
  rule_id: `rule-${id}`,
  rule_name: "On every push",
  action_type: action,
  status: "completed",
  total_jobs: 0,
  done_jobs: 0,
  started_at: minutesAgo(5),
  ended_at: minutesAgo(4),
});

/** Thirty files whose paths are longer than the card and the narrow detail. */
const manyFiles = Array.from(
  { length: 30 },
  (_, i) =>
    `documentation/product-guides/administrators/workspace-configuration/chapter-${i + 1}/how-to-invite-members-and-assign-roles.md`,
);

const holding = (runs: AutomationRun[]) =>
  createProvidersDecorator(undefined, {
    listAutomationRuns: async () => runs,
    getAutomationRun: async (_ws, _project, id) => ({
      run: runs.find((r) => r.id === id) ?? runs[0],
      steps: [step("1", id, "auto_translate"), step("2", id, "create_review_tasks")],
    }),
  });

const meta: Meta<typeof AutomationRunsPage> = {
  title: "Pages/Automation/AutomationRunsPage",
  component: AutomationRunsPage,
  tags: ["autodocs"],
  args: { projectId: "proj-demo-1" },
  decorators: [
    (Story) => (
      <div style={{ maxWidth: 960, height: 600, padding: 24 }}>
        <Story />
      </div>
    ),
  ],
};

export default meta;
type Story = StoryObj<typeof AutomationRunsPage>;

export const Empty: Story = { decorators: [holding([])] };

export const OneFile: Story = { decorators: [holding([run("run-one", 4, ["docs/billing.md"])])] };

/** A push of thirty files with long paths: the card counts them, the detail names them. */
export const ManyFiles: Story = {
  decorators: [
    holding([
      run("run-many", 3, manyFiles),
      run("run-one", 40, ["docs/billing.md"]),
      run("run-none", 90, []),
    ]),
  ],
};
