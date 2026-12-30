import type { CreditLedgerEntry } from "../../types/api";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, cn, RowsShape } from "@neokapi/ui-primitives";
import {
  formatCount,
  formatCreditChange,
  formatCredits,
  formatMoment,
  isUnlimited,
} from "./format";

/** The chip value that clears the operation filter. */
export const ALL_OPERATIONS = "all";

export interface CreditLedgerProps {
  /** The current page of entries, already narrowed by `operation` server-side. */
  entries: CreditLedgerEntry[];
  /**
   * The operations the chip row offers. A caller reading a page hands the
   * server's whole-window operation set, so the chips stay put as the pages
   * turn; a caller holding a complete ledger may derive them from its rows.
   */
  operations?: string[];
  /** The selected operation, or {@link ALL_OPERATIONS}. */
  operation?: string;
  onOperationChange?: (operation: string) => void;
  /** Entries the current filter matches over the whole window. */
  total?: number;
  limit?: number;
  offset?: number;
  onOffsetChange?: (offset: number) => void;
  loading?: boolean;
  className?: string;
}

const operationLabels: Record<string, () => string> = {
  ai_translation: () => t("AI translation"),
  ai_quality_check: () => t("AI quality check"),
  ai_flow_run: () => t("AI flow run"),
  ai_extraction: () => t("Reading for terms"),
  ai_fix: () => t("Suggested rewrite"),
  context_scan: () => t("Context scan"),
  automation_run: () => t("Automation run"),
  // Older ledger rows name the same operation bravo_container.
  bravo_container: () => t("Automation run"),
  purchase: () => t("Credit pack"),
  grant: () => t("Credit grant"),
  trial_grant: () => t("Trial credits"),
  expire: () => t("Expired"),
  plan_reset: () => t("Monthly reset"),
  payment: () => t("Plan credits"),
  seats: () => t("Seats added"),
  withdrawal: () => t("Withdrawn purchase"),
  refund: () => t("Refunded payment"),
};

/** The name of an operation, or its id in plain words for one without a name. */
export function operationLabel(operation: string): string {
  return operationLabels[operation]?.() ?? operation.replace(/_/g, " ");
}

function chipClass(active: boolean): string {
  return cn(
    "rounded-full px-2.5 py-0.5 text-xs font-medium transition-colors",
    active
      ? "bg-primary text-primary-foreground"
      : "bg-muted text-muted-foreground hover:bg-muted/80",
  );
}

export function CreditLedger({
  entries,
  operations = [],
  operation = ALL_OPERATIONS,
  onOperationChange,
  total = entries.length,
  limit = 0,
  offset = 0,
  onOffsetChange,
  loading,
  className,
}: CreditLedgerProps) {
  const pageEnd = offset + entries.length;
  const canPage = limit > 0 && onOffsetChange !== undefined;
  const hasPrev = canPage && offset > 0;
  const hasNext = canPage && pageEnd < total;

  return (
    <div className={cn("space-y-3", className)}>
      {operations.length > 1 && onOperationChange && (
        <div className="flex flex-wrap gap-1">
          <button
            type="button"
            onClick={() => onOperationChange(ALL_OPERATIONS)}
            className={chipClass(operation === ALL_OPERATIONS)}
          >
            {t("All")}
          </button>
          {operations.map((op) => (
            <button
              key={op}
              type="button"
              onClick={() => onOperationChange(op)}
              className={chipClass(operation === op)}
            >
              {operationLabel(op)}
            </button>
          ))}
        </div>
      )}
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead>
            <tr className="border-b border-border text-left">
              <th className="py-2 pr-4 font-medium text-muted-foreground">{t("Date")}</th>
              <th className="py-2 pr-4 font-medium text-muted-foreground">{t("Operation")}</th>
              <th className="py-2 pr-4 text-right font-medium text-muted-foreground">
                {t("Amount")}
              </th>
              <th className="py-2 text-right font-medium text-muted-foreground sm:pr-4">
                {t("Balance")}
              </th>
              <th className="hidden py-2 font-medium text-muted-foreground sm:table-cell">
                {t("Reference")}
              </th>
            </tr>
          </thead>
          <tbody>
            {entries.map((entry) => (
              <tr key={entry.id} className="border-b border-border/50">
                <td className="py-2 pr-4 text-xs text-muted-foreground">
                  {formatMoment(entry.createdAt)}
                </td>
                <td className="py-2 pr-4 text-foreground">{operationLabel(entry.operation)}</td>
                <td
                  className={cn(
                    "py-2 pr-4 text-right font-mono text-xs font-medium",
                    entry.amount > 0
                      ? "text-success dark:text-success"
                      : "text-destructive dark:text-destructive",
                  )}
                >
                  {formatCreditChange(entry.amount)}
                </td>
                <td className="py-2 text-right font-mono text-xs text-muted-foreground sm:pr-4">
                  {isUnlimited(entry.balanceAfter)
                    ? t("Unlimited")
                    : formatCredits(entry.balanceAfter)}
                </td>
                <td className="hidden py-2 text-xs text-muted-foreground sm:table-cell">
                  {entry.referenceId ? (
                    <span className="font-mono">{entry.referenceId.slice(0, 8)}</span>
                  ) : (
                    <span className="italic">--</span>
                  )}
                </td>
              </tr>
            ))}
            {entries.length === 0 && (
              <tr>
                {loading ? (
                  <td colSpan={5}>
                    <RowsShape rows={4} trail />
                  </td>
                ) : (
                  <td colSpan={5} className="py-6 text-center text-sm text-muted-foreground">
                    {t("No transactions found")}
                  </td>
                )}
              </tr>
            )}
          </tbody>
        </table>
      </div>
      {(hasPrev || hasNext) && (
        <div className="flex items-center justify-between">
          <span className="text-xs text-muted-foreground" data-testid="ledger-range">
            {t("{from}–{to} of {total}", {
              from: formatCount(offset + 1),
              to: formatCount(pageEnd),
              total: formatCount(total),
            })}
          </span>
          <div className="flex gap-2">
            <Button
              variant="outline"
              size="sm"
              disabled={!hasPrev || loading}
              onClick={() => onOffsetChange?.(Math.max(0, offset - limit))}
              data-testid="ledger-prev"
            >
              {t("Previous")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={!hasNext || loading}
              onClick={() => onOffsetChange?.(offset + limit)}
              data-testid="ledger-next"
            >
              {t("Next")}
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
