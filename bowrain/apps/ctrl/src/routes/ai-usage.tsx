import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  PageContainer,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  useSetBreadcrumb,
} from "@neokapi/ui";
import { getAIUsage, type AIUsageRange } from "../api";
import {
  PromptOutputSplit,
  QuotaBars,
  TokensOverTime,
  TopJobsTable,
  formatTokens,
} from "../components/AIUsageCharts";
import type { AIUsageSearch } from "./index";

const RANGES: { value: AIUsageRange; label: string }[] = [
  { value: "24h", label: "Last 24 hours" },
  { value: "7d", label: "Last 7 days" },
  { value: "30d", label: "Last 30 days" },
];
const ALL = "all";

export function AIUsageRoute() {
  useSetBreadcrumb("AI usage");
  const search = useSearch({ strict: false }) as AIUsageSearch;
  const navigate = useNavigate();
  const range = search.range ?? "24h";
  const workspace = search.workspace;
  const setSearch = (next: AIUsageSearch) =>
    void navigate({ to: "/ai-usage", search: { range, workspace, ...next }, replace: true });

  const { data, isLoading, error } = useQuery({
    queryKey: ["admin", "ai-usage", range, workspace ?? ""],
    queryFn: () => getAIUsage({ range, workspace }),
  });
  // The workspace list comes from the month's quotas, which the filter never
  // narrows, so a picked workspace stays listed.
  const { data: all } = useQuery({
    queryKey: ["admin", "ai-usage", range, ""],
    queryFn: () => getAIUsage({ range }),
  });
  const workspaces = (all ?? data)?.quotas.map((q) => q.workspace) ?? [];

  const totals = data?.totals;
  const stats = [
    { label: "Tokens", value: totals?.total_tokens },
    { label: "Prompt tokens", value: totals?.prompt_tokens },
    { label: "Output tokens", value: totals?.output_tokens },
    { label: "Calls", value: totals?.calls },
  ];

  return (
    <PageContainer width="wide" className="space-y-6">
      <div className="flex flex-wrap items-center gap-3">
        <Select value={range} onValueChange={(v) => setSearch({ range: v as AIUsageRange })}>
          <SelectTrigger className="w-44" aria-label="Range">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {RANGES.map((r) => (
              <SelectItem key={r.value} value={r.value}>
                {r.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select
          value={workspace ?? ALL}
          onValueChange={(v) => setSearch({ workspace: v === ALL ? undefined : v })}
        >
          <SelectTrigger className="w-56" aria-label="Workspace">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>All workspaces</SelectItem>
            {workspaces.map((w) => (
              <SelectItem key={w} value={w}>
                {w}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      {error && (
        <p className="text-sm text-destructive">Could not load AI usage: {String(error)}</p>
      )}

      <dl className="grid grid-cols-2 gap-4 md:grid-cols-4" data-slot="ai-usage-totals">
        {stats.map((s) => (
          <div key={s.label} className="space-y-1 rounded-lg border p-4">
            <dt className="text-sm text-muted-foreground">{s.label}</dt>
            <dd className="text-2xl font-semibold tabular-nums">
              {isLoading || s.value === undefined ? "–" : formatTokens(s.value)}
            </dd>
          </div>
        ))}
      </dl>

      <Card>
        <CardHeader>
          <CardTitle>Tokens by operation, per {data?.bucket ?? "hour"} (UTC)</CardTitle>
        </CardHeader>
        <CardContent>{data && <TokensOverTime report={data} />}</CardContent>
      </Card>

      <div className="grid gap-6 xl:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>Prompt and output</CardTitle>
          </CardHeader>
          <CardContent>{data && <PromptOutputSplit report={data} />}</CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>This month against quota</CardTitle>
          </CardHeader>
          <CardContent>{data && <QuotaBars quotas={data.quotas} />}</CardContent>
        </Card>
      </div>

      <section className="space-y-3">
        <h2 className="text-base font-semibold">Top jobs</h2>
        {data && <TopJobsTable jobs={data.top_jobs} />}
      </section>
    </PageContainer>
  );
}
