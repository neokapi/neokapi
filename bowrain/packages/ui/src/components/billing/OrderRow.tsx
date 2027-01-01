import type { ReactNode } from "react";

/** One line of what a person buys: its label on the left, and its value on the right. */
export function OrderRow({
  label,
  hint,
  strong = false,
  children,
}: {
  label: string;
  /** A few words under the row. */
  hint?: string;
  strong?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-baseline justify-between gap-x-6 py-3 text-sm">
      <dt className={strong ? "font-medium" : "text-muted-foreground"}>{label}</dt>
      <dd className={strong ? "text-xl font-semibold tabular-nums" : "text-right tabular-nums"}>
        {children}
      </dd>
      {hint && <dd className="basis-full text-right text-xs text-muted-foreground">{hint}</dd>}
    </div>
  );
}
