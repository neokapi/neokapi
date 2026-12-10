import type { Meta, StoryObj } from "@storybook/react-vite";
import { PromptOutputSplit, QuotaBars, TokensOverTime, TopJobsTable } from "./AIUsageCharts";
import type { AIUsagePoint, AIUsageReport } from "../api";

// A night with an entity_extract burst between 22:00 and 01:30 UTC.
function series(): AIUsagePoint[] {
  const out: AIUsagePoint[] = [];
  const start = Date.UTC(2026, 11, 9, 12);
  for (let h = 0; h < 24; h++) {
    const at = new Date(start + h * 3_600_000).toISOString();
    const hour = (12 + h) % 24;
    const burst = hour >= 22 || hour <= 1 ? 2_600_000 : 0;
    out.push({
      at,
      key: "translate",
      calls: 40,
      prompt_tokens: 60_000,
      output_tokens: 30_000,
      total_tokens: 90_000,
    });
    if (burst)
      out.push({
        at,
        key: "entity_extract",
        calls: 900,
        prompt_tokens: burst * 0.9,
        output_tokens: burst * 0.1,
        total_tokens: burst,
      });
    if (h % 6 === 0)
      out.push({
        at,
        key: "context_scan",
        calls: 12,
        prompt_tokens: 150_000,
        output_tokens: 20_000,
        total_tokens: 170_000,
      });
  }
  return out;
}

function report(points: AIUsagePoint[]): AIUsageReport {
  const totals = points.reduce(
    (t, p) => ({
      calls: t.calls + p.calls,
      prompt_tokens: t.prompt_tokens + p.prompt_tokens,
      output_tokens: t.output_tokens + p.output_tokens,
      total_tokens: t.total_tokens + p.total_tokens,
    }),
    { calls: 0, prompt_tokens: 0, output_tokens: 0, total_tokens: 0 },
  );
  return {
    from: "2026-12-09T12:00:00Z",
    to: "2026-12-10T12:00:00Z",
    bucket: "hour",
    split: "operation",
    series: points,
    totals,
    top_jobs: points.length
      ? [
          {
            job_id: "job-entity-extract-uek630Q5",
            operation: "entity_extract",
            project_id: "uek630Q5",
            workspace: "bowrain-hq",
            first_call: "2026-12-09T22:00:00Z",
            last_call: "2026-12-10T01:30:00Z",
            calls: 3600,
            prompt_tokens: 9_360_000,
            output_tokens: 1_040_000,
            total_tokens: 10_400_000,
          },
        ]
      : [],
    quotas: points.length
      ? [
          { workspace: "bowrain-hq", used_tokens: 26_800_000, monthly_limit: 30_000_000 },
          { workspace: "acme", used_tokens: 1_200_000, monthly_limit: 10_000_000 },
        ]
      : [],
  };
}

function All({ data }: { data: AIUsageReport }) {
  return (
    <div className="w-full max-w-5xl space-y-8">
      <TokensOverTime report={data} />
      <PromptOutputSplit report={data} />
      <QuotaBars quotas={data.quotas} />
      <TopJobsTable jobs={data.top_jobs} />
    </div>
  );
}

const meta: Meta<typeof All> = {
  title: "Ctrl/AIUsageCharts",
  component: All,
  parameters: { layout: "padded" },
};

export default meta;
type Story = StoryObj<typeof All>;

export const Burst: Story = { args: { data: report(series()) } };

export const Empty: Story = { args: { data: report([]) } };
