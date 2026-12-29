import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import { formatCredits, formatShare } from "./format";

export interface UsageBarProps {
  creditsUsed: number;
  creditsTotal: number;
  /** When the next credits come, or when these end. */
  note?: string;
  className?: string;
}

export function UsageBar({ creditsUsed, creditsTotal, note, className }: UsageBarProps) {
  const pct = creditsTotal > 0 ? Math.min((creditsUsed / creditsTotal) * 100, 100) : 0;

  const barColor =
    pct > 80
      ? "bg-destructive dark:bg-destructive"
      : pct > 60
        ? "bg-warning dark:bg-warning"
        : "bg-success dark:bg-success";

  return (
    <div className={cn("space-y-1.5", className)}>
      <div className="flex items-center justify-between text-xs">
        <span className="font-medium text-foreground">
          {t("{used} / {total} credits", {
            used: formatCredits(creditsUsed),
            total: formatCredits(creditsTotal),
          })}
        </span>
        <span className="text-muted-foreground">{formatShare(pct / 100)}</span>
      </div>
      <div className="h-2 w-full overflow-hidden rounded-full bg-muted">
        <div
          className={cn("h-full rounded-full transition-all duration-300", barColor)}
          style={{ width: `${pct}%` }}
        />
      </div>
      {note && <div className="text-xs text-muted-foreground">{note}</div>}
    </div>
  );
}
