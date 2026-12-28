import { t } from "@neokapi/i18n-react/runtime";
import { cn } from "@neokapi/ui-primitives";
import { formatCredits, formatShare, formatTime } from "./format";

export interface UsageBarProps {
  creditsUsed: number;
  creditsTotal: number;
  /** When the monthly plan allowance resets (first of next month, UTC). */
  resetsAt: Date;
  className?: string;
}

function formatCountdown(resetsAt: Date): string {
  const now = new Date();
  const diff = resetsAt.getTime() - now.getTime();
  if (diff <= 0) return t("Resetting now");
  const days = Math.floor(diff / (1000 * 60 * 60 * 24));
  const hours = Math.floor((diff % (1000 * 60 * 60 * 24)) / (1000 * 60 * 60));
  if (days > 0) {
    const time = `${formatTime(days, "day")} ${formatTime(hours, "hour")}`;
    return t("Resets in {time}", { time });
  }
  if (hours > 0) return t("Resets in {time}", { time: formatTime(hours, "hour") });
  const minutes = Math.floor((diff % (1000 * 60 * 60)) / (1000 * 60));
  return t("Resets in {time}", { time: formatTime(minutes, "minute") });
}

export function UsageBar({ creditsUsed, creditsTotal, resetsAt, className }: UsageBarProps) {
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
      <div className="text-xs text-muted-foreground">{formatCountdown(resetsAt)}</div>
    </div>
  );
}
