import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { useNavigate, useSearch } from "@tanstack/react-router";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  LinesShape,
  LoadingFrame,
  PageContainer,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
  RowsShape,
  TextShape,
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
import { ListTableShape } from "../components/shapes";
import type { AIUsageSearch } from "./index";

const RANGES: AIUsageRange[] = ["24h", "7d", "30d"];

// Called at render, so the active UI language applies.
function rangeName(range: AIUsageRange): string {
  switch (range) {
    case "24h":
      return t("Last 24 hours");
    case "7d":
      return t("Last 7 days");
    case "30d":
      return t("Last 30 days");
  }
}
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
    { name: t("Tokens"), value: totals?.total_tokens },
    { name: t("Prompt tokens"), value: totals?.prompt_tokens },
    { name: t("Output tokens"), value: totals?.output_tokens },
    { name: t("Calls"), value: totals?.calls },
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
              <SelectItem key={r} value={r}>
                {rangeName(r)}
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
          <div key={s.name} className="space-y-1 rounded-lg border p-4">
            <dt className="text-sm text-muted-foreground">{s.name}</dt>
            <dd className="text-2xl font-semibold tabular-nums">
              {isLoading ? (
                <TextShape size="xl" className="w-20" />
              ) : s.value === undefined ? (
                "–"
              ) : (
                formatTokens(s.value)
              )}
            </dd>
          </div>
        ))}
      </dl>

      <Card>
        <CardHeader>
          <CardTitle>Tokens by operation, per {data?.bucket ?? "hour"} (UTC)</CardTitle>
        </CardHeader>
        <CardContent>
          {isLoading && (
            <LoadingFrame>
              <Skeleton className="h-72 w-full" />
            </LoadingFrame>
          )}
          {data && <TokensOverTime report={data} />}
        </CardContent>
      </Card>

      <div className="grid gap-6 xl:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>Prompt and output</CardTitle>
          </CardHeader>
          <CardContent>
            {isLoading && <LinesShape lines={2} />}
            {data && <PromptOutputSplit report={data} />}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>This month against quota</CardTitle>
          </CardHeader>
          <CardContent>
            {isLoading && <RowsShape rows={3} second trail />}
            {data && <QuotaBars quotas={data.quotas} />}
          </CardContent>
        </Card>
      </div>

      <section className="space-y-3">
        <h2 className="text-base font-semibold">Top jobs</h2>
        {isLoading && <ListTableShape columns={8} />}
        {data && <TopJobsTable jobs={data.top_jobs} />}
      </section>
    </PageContainer>
  );
}
