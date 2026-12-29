import type { ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";

/** What a deletion does, before the person confirms it. */
export function GoesList({ children }: { children: ReactNode }) {
  return (
    <ul className="divide-y divide-border/50 rounded-md border border-border/50 text-sm">
      {children}
    </ul>
  );
}

/** One thing a deletion is about, what happens to it, and what the person can do first. */
export function Goes({ what, means, action }: { what: string; means: string; action?: ReactNode }) {
  return (
    <li className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3 py-2">
      <span className="min-w-0">
        <span className="font-medium">{what}</span>
        <span className="block text-xs text-muted-foreground">{means}</span>
      </span>
      {action && <span className="flex gap-2">{action}</span>}
    </li>
  );
}

/** What happens to the month of a subscription that is paid already. */
export const paidMonth = () => t("Ends today. The rest of the month is not paid back.");
