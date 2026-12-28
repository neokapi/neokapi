import type { ModelUsage, RunnerUsage } from "../../types/api";
import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import { formatCount, formatCredits, formatTime } from "./format";

export interface ModelUsageTableProps {
  entries: ModelUsage[];
  runnerEntries?: RunnerUsage[];
  className?: string;
}

const operationLabels: Record<string, () => string> = {
  translate: () => t("Translation"),
  qa_check: () => t("Quality check"),
  review: () => t("Review"),
  entity_extract: () => t("Reading for terms"),
  context_scan: () => t("Context scan"),
  fix: () => t("Suggested rewrite"),
  terminology: () => t("Terms"),
  brand_voice: () => t("Voice"),
};

const runnerOperationLabels: Record<string, () => string> = {
  auto_translate: () => t("Translation"),
  auto_extract: () => t("Reading for terms"),
  automation: () => t("Automation"),
};

/** The name of an operation, or its id in plain words for one without a name. */
function labelOf(labels: Record<string, () => string>, operation: string): string {
  return labels[operation]?.() ?? operation.replace(/_/g, " ");
}

function formatDuration(seconds: number): string {
  if (seconds >= 3600) return formatTime(seconds / 3600, "hour");
  if (seconds >= 60) return formatTime(seconds / 60, "minute");
  return formatTime(Math.round(seconds), "second");
}

export function ModelUsageTable({ entries, runnerEntries, className }: ModelUsageTableProps) {
  const hasTokens = entries.length > 0;
  const hasRunner = (runnerEntries ?? []).length > 0;

  if (!hasTokens && !hasRunner) {
    return (
      <p className={cn("text-sm text-muted-foreground", className)}>
        {t("No AI usage recorded this period")}
      </p>
    );
  }

  return (
    <div className={cn("space-y-4", className)}>
      {hasTokens && (
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-border text-left text-muted-foreground">
                <th className="pb-2 pr-4 font-medium">{t("Model")}</th>
                <th className="pb-2 pr-4 font-medium">{t("Operation")}</th>
                <th className="hidden pb-2 pr-4 font-medium text-right sm:table-cell">
                  {t("Input")}
                </th>
                <th className="hidden pb-2 pr-4 font-medium text-right sm:table-cell">
                  {t("Output")}
                </th>
                <th className="pb-2 pr-4 font-medium text-right">{t("Total")}</th>
                <th className="pb-2 font-medium text-right">{t("Calls")}</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((mu, i) => (
                <tr key={i} className="border-b border-border/50 last:border-b-0">
                  <td className="py-2 pr-4 font-mono text-xs">{mu.model}</td>
                  <td className="py-2 pr-4 text-muted-foreground">
                    {labelOf(operationLabels, mu.operation)}
                  </td>
                  <td className="hidden py-2 pr-4 font-mono text-right text-xs sm:table-cell">
                    {formatCredits(mu.prompt_tokens)}
                  </td>
                  <td className="hidden py-2 pr-4 font-mono text-right text-xs sm:table-cell">
                    {formatCredits(mu.output_tokens)}
                  </td>
                  <td className="py-2 pr-4 font-mono text-right text-xs font-medium">
                    {formatCredits(mu.total_tokens)}
                  </td>
                  <td className="py-2 font-mono text-right text-xs text-muted-foreground">
                    {formatCount(mu.call_count)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {hasRunner && (
        <div className="overflow-x-auto">
          <h4 className="text-xs font-medium text-muted-foreground uppercase tracking-wide mb-2">
            {t("Automation time")}
          </h4>
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-border text-left text-muted-foreground">
                <th className="pb-2 pr-4 font-medium">{t("Operation")}</th>
                <th className="pb-2 pr-4 font-medium text-right">{t("Total time")}</th>
                <th className="pb-2 font-medium text-right">{t("Runs")}</th>
              </tr>
            </thead>
            <tbody>
              {(runnerEntries ?? []).map((ru, i) => (
                <tr key={i} className="border-b border-border/50 last:border-b-0">
                  <td className="py-2 pr-4 text-foreground">
                    {labelOf(runnerOperationLabels, ru.operation)}
                  </td>
                  <td className="py-2 pr-4 font-mono text-right text-xs font-medium">
                    {formatDuration(ru.total_seconds)}
                  </td>
                  <td className="py-2 font-mono text-right text-xs text-muted-foreground">
                    {formatCount(ru.count)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
