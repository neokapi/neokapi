import type { ReactNode } from "react";

/** One fact about the plan: its label, its value, and at most one act. */
export function Fact({
  label,
  help,
  action,
  children,
}: {
  label: string;
  help?: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div className="grid gap-1 py-3 text-sm sm:grid-cols-[minmax(8rem,14rem)_minmax(0,1fr)_auto] sm:items-center sm:gap-6">
      <dt className="font-medium">{label}</dt>
      <dd className="min-w-0">
        {children}
        {help && <span className="block text-[11px] text-muted-foreground">{help}</span>}
      </dd>
      {action && <dd className="sm:justify-self-end">{action}</dd>}
    </div>
  );
}
