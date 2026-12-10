import { useMemo } from "react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";
import {
  ChartContainer,
  ChartLegend,
  ChartLegendContent,
  ChartTooltip,
  ChartTooltipContent,
} from "@neokapi/ui";
import type { ChartConfig } from "@neokapi/ui";
import type { AIJobUsage, AIUsagePoint, AIUsageReport, AIWorkspaceQuota } from "../api";

// Each operation the server records keeps one hue, whatever the range shows,
// so a filter never repaints a series. Light and dark are separate steps of
// the same hues, each checked against its own surface with the dataviz
// palette validator. Operations outside the list fold into "Other", in grey.
const OPERATIONS: { key: string; light: string; dark: string }[] = [
  { key: "entity_extract", light: "#257de0", dark: "#338ced" },
  { key: "translate", light: "#f47230", dark: "#e76624" },
  { key: "context_scan", light: "#00b894", dark: "#00a888" },
  { key: "model_sweep", light: "#f2a600", dark: "#d28e05" },
  { key: "fix", light: "#ee7fac", dark: "#e24d8b" },
];
const OTHER = { key: "other", light: "#8a8f98", dark: "#7c828c" };
const KNOWN = new Set(OPERATIONS.map((o) => o.key));

// Recharts and CSS custom properties take a key without a colon or a space.
function seriesKey(operation: string): string {
  return KNOWN.has(operation) ? operation : OTHER.key;
}

const tokens = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const exact = new Intl.NumberFormat("en-US");

export function formatTokens(n: number): string {
  return tokens.format(n);
}

function bucketLabel(at: string, bucket: AIUsageReport["bucket"]): string {
  const d = new Date(at);
  return bucket === "hour"
    ? d.toLocaleString("en-GB", {
        timeZone: "UTC",
        day: "2-digit",
        hour: "2-digit",
        minute: "2-digit",
      })
    : d.toLocaleDateString("en-GB", { timeZone: "UTC", day: "2-digit", month: "short" });
}

/** One row per bucket, one column per operation present, tokens as values. */
function pivot(series: AIUsagePoint[]) {
  const rows = new Map<string, Record<string, number | string>>();
  const present = new Set<string>();
  for (const p of series) {
    const key = seriesKey(p.key);
    present.add(key);
    const row = rows.get(p.at) ?? { at: p.at };
    row[key] = ((row[key] as number | undefined) ?? 0) + p.total_tokens;
    rows.set(p.at, row);
  }
  const order = [...OPERATIONS, OTHER].filter((o) => present.has(o.key));
  return { rows: [...rows.values()], order };
}

export function TokensOverTime({ report }: { report: AIUsageReport }) {
  const { rows, order } = useMemo(() => pivot(report.series), [report.series]);
  const config = useMemo(
    () =>
      Object.fromEntries(
        order.map((o) => [o.key, { label: o.key, theme: { light: o.light, dark: o.dark } }]),
      ) satisfies ChartConfig,
    [order],
  );
  if (rows.length === 0) {
    return (
      <div className="flex h-64 items-center justify-center rounded-lg border text-sm text-muted-foreground">
        No AI calls in this range.
      </div>
    );
  }
  return (
    <ChartContainer config={config} className="h-72 w-full" data-slot="ai-usage-chart">
      <BarChart data={rows} barCategoryGap={2}>
        <CartesianGrid vertical={false} strokeOpacity={0.4} />
        <XAxis
          dataKey="at"
          tickLine={false}
          axisLine={false}
          minTickGap={24}
          tickFormatter={(v: string) => bucketLabel(v, report.bucket)}
        />
        <YAxis
          tickLine={false}
          axisLine={false}
          width={48}
          tickFormatter={(v: number) => formatTokens(v)}
        />
        <ChartTooltip
          content={
            <ChartTooltipContent
              labelFormatter={(label) => bucketLabel(String(label), report.bucket)}
            />
          }
        />
        <ChartLegend content={<ChartLegendContent />} />
        {order.map((o, i) => (
          <Bar
            key={o.key}
            dataKey={o.key}
            stackId="tokens"
            fill={`var(--color-${o.key})`}
            stroke="var(--background)"
            strokeWidth={1}
            radius={i === order.length - 1 ? [4, 4, 0, 0] : 0}
          />
        ))}
      </BarChart>
    </ChartContainer>
  );
}

/** Prompt against output tokens, as one bar of two labelled parts. */
export function PromptOutputSplit({ report }: { report: AIUsageReport }) {
  const { prompt_tokens: prompt, output_tokens: output } = report.totals;
  const total = prompt + output;
  const share = total === 0 ? 0 : prompt / total;
  return (
    <div className="space-y-2" data-slot="ai-usage-split">
      <div className="flex h-3 w-full gap-0.5 overflow-hidden rounded" aria-hidden>
        <div
          className="h-full rounded-l bg-[#257de0] dark:bg-[#338ced]"
          style={{ width: `${share * 100}%` }}
        />
        <div className="h-full flex-1 rounded-r bg-[#f47230] dark:bg-[#e76624]" />
      </div>
      <dl className="flex justify-between text-sm">
        <div className="flex items-center gap-1.5">
          <span className="size-2.5 rounded-sm bg-[#257de0] dark:bg-[#338ced]" />
          <dt className="text-muted-foreground">Prompt</dt>
          <dd className="font-medium tabular-nums">
            {`${formatTokens(prompt)} (${Math.round(share * 100)}%)`}
          </dd>
        </div>
        <div className="flex items-center gap-1.5">
          <span className="size-2.5 rounded-sm bg-[#f47230] dark:bg-[#e76624]" />
          <dt className="text-muted-foreground">Output</dt>
          <dd className="font-medium tabular-nums">
            {`${formatTokens(output)} (${total === 0 ? 0 : 100 - Math.round(share * 100)}%)`}
          </dd>
        </div>
      </dl>
    </div>
  );
}

/** Each workspace's tokens this month against its monthly limit. */
export function QuotaBars({ quotas }: { quotas: AIWorkspaceQuota[] }) {
  if (quotas.length === 0) {
    return <p className="text-sm text-muted-foreground">No AI calls this month.</p>;
  }
  return (
    <ul className="space-y-3" data-slot="ai-usage-quotas">
      {quotas.map((q) => {
        const used = q.monthly_limit > 0 ? q.used_tokens / q.monthly_limit : 0;
        const over = used >= 0.8;
        return (
          <li key={q.workspace} className="space-y-1">
            <div className="flex justify-between text-sm">
              <span className="font-medium">{q.workspace}</span>
              <span
                className={`tabular-nums ${over ? "text-warning-ink" : "text-muted-foreground"}`}
              >
                {`${formatTokens(q.used_tokens)} of ${formatTokens(q.monthly_limit)} (${Math.round(used * 100)}%)`}
              </span>
            </div>
            <div
              role="meter"
              aria-label={`${q.workspace} tokens this month`}
              aria-valuemin={0}
              aria-valuemax={q.monthly_limit}
              aria-valuenow={q.used_tokens}
              className="h-2 w-full overflow-hidden rounded bg-muted"
            >
              <div
                className={`h-full rounded ${over ? "bg-warning" : "bg-[#257de0] dark:bg-[#338ced]"}`}
                style={{ width: `${Math.min(used, 1) * 100}%` }}
              />
            </div>
          </li>
        );
      })}
    </ul>
  );
}

function when(iso: string): string {
  return new Date(iso).toLocaleString("en-GB", {
    timeZone: "UTC",
    month: "short",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** The jobs that used the most tokens in the range. */
export function TopJobsTable({ jobs }: { jobs: AIJobUsage[] }) {
  if (jobs.length === 0) {
    return (
      <div className="rounded-lg border p-8 text-center text-sm text-muted-foreground">
        No jobs in this range.
      </div>
    );
  }
  return (
    <div className="overflow-x-auto rounded-lg border" data-slot="ai-usage-jobs">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b bg-muted/50">
            <th className="px-4 py-2 text-left font-medium">Job</th>
            <th className="px-4 py-2 text-left font-medium">Operation</th>
            <th className="px-4 py-2 text-left font-medium">Workspace</th>
            <th className="px-4 py-2 text-left font-medium">Project</th>
            <th className="px-4 py-2 text-right font-medium">Calls</th>
            <th className="px-4 py-2 text-right font-medium">Tokens</th>
            <th className="px-4 py-2 text-left font-medium">First call (UTC)</th>
            <th className="px-4 py-2 text-left font-medium">Last call (UTC)</th>
          </tr>
        </thead>
        <tbody>
          {jobs.map((j) => (
            <tr
              key={`${j.job_id}/${j.operation}/${j.project_id}/${j.workspace}`}
              className="border-b last:border-0"
            >
              <td className="max-w-40 truncate px-4 py-2 font-mono text-xs" title={j.job_id}>
                {j.job_id || "none"}
              </td>
              <td className="px-4 py-2">{j.operation}</td>
              <td className="px-4 py-2">{j.workspace}</td>
              <td className="px-4 py-2 font-mono text-xs">{j.project_id || "none"}</td>
              <td className="px-4 py-2 text-right tabular-nums">{exact.format(j.calls)}</td>
              <td
                className="px-4 py-2 text-right tabular-nums"
                title={exact.format(j.total_tokens)}
              >
                {formatTokens(j.total_tokens)}
              </td>
              <td className="px-4 py-2 whitespace-nowrap">{when(j.first_call)}</td>
              <td className="px-4 py-2 whitespace-nowrap">{when(j.last_call)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
