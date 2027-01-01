import { NO_PLAN } from "@neokapi/bowrain-client";
import type { BillingPlan, BillingStatus } from "../../types/api";
import { cn } from "@neokapi/ui-primitives";
import { planName } from "./plans";

export interface SubscriptionBadgeProps {
  /** Absent where the name of the plan stands beside the badge. */
  plan?: BillingPlan;
  /** The name of the plan, where the page has the list of the plans. */
  name?: string;
  status?: BillingStatus;
  className?: string;
}

const statusColors: Record<BillingStatus, string> = {
  active: "bg-success/10 text-success dark:bg-success/20 dark:text-success",
  trialing: "bg-warning/10 text-warning-ink dark:bg-warning/20",
  trial_offered: "bg-muted text-muted-foreground",
  past_due: "bg-destructive/10 text-destructive dark:bg-destructive/20 dark:text-destructive",
  unpaid: "bg-destructive/10 text-destructive dark:bg-destructive/20 dark:text-destructive",
  paused: "bg-muted text-muted-foreground",
  canceled: "bg-muted text-muted-foreground",
};

const statusLabels: Record<BillingStatus, string> = {
  active: "Active",
  trialing: "Trial",
  trial_offered: "Trial not started",
  past_due: "Past Due",
  unpaid: "Unpaid",
  paused: "Paused",
  canceled: "Canceled",
};

export function SubscriptionBadge({ plan, name, status, className }: SubscriptionBadgeProps) {
  return (
    <span className={cn("inline-flex items-center gap-1.5", className)}>
      {plan && (
        <span
          className={cn(
            "inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium",
            plan === NO_PLAN
              ? "bg-muted text-muted-foreground"
              : "bg-purple-100 text-purple-800 dark:bg-purple-900/40 dark:text-purple-300",
          )}
        >
          {name ?? planName(plan)}
        </span>
      )}
      {status && (
        <span
          className={cn(
            "inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium",
            statusColors[status],
          )}
        >
          {statusLabels[status]}
        </span>
      )}
    </span>
  );
}
