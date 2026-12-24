// Small shared presentational atoms for concept views (Apache-2.0): a locale
// pill, an empty hint and an error hint, in @neokapi/ui-primitives design tokens.
import type { ReactNode } from "react";
import { cn } from "@neokapi/ui-primitives";
import { TriangleAlert } from "lucide-react";

// ── Locale ───────────────────────────────────────────────────────────────────

export function LocalePill({ locale, className }: { locale: string; className?: string }) {
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-sm bg-muted px-1.5 py-0.5 font-mono text-[11px] leading-none text-muted-foreground",
        className,
      )}
    >
      {locale}
    </span>
  );
}

// ── Empty hint ───────────────────────────────────────────────────────────────

export function EmptyHint({
  icon,
  title,
  description,
  action,
  className,
}: {
  icon?: ReactNode;
  title: string;
  description?: string;
  action?: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed bg-muted/20 px-6 py-10 text-center",
        className,
      )}
    >
      {icon && <div className="text-muted-foreground [&_svg]:size-6">{icon}</div>}
      <div className="space-y-0.5">
        <p className="text-sm font-medium text-foreground">{title}</p>
        {description && (
          <p className="mx-auto max-w-xs text-xs text-muted-foreground">{description}</p>
        )}
      </div>
      {action}
    </div>
  );
}

// ── Error hint ───────────────────────────────────────────────────────────────

/**
 * The destructive-toned sibling of EmptyHint, shown when a data-source read
 * FAILS (a rejected fetch). It is visually distinct from the empty state so a
 * fetch error never masquerades as "no data" — the reader can tell a genuine
 * absence from a load that did not complete.
 */
export function ErrorHint({
  title,
  description,
  className,
}: {
  title: string;
  description?: string;
  className?: string;
}) {
  return (
    <div
      role="alert"
      className={cn(
        "flex flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-destructive/40 bg-destructive/5 px-6 py-10 text-center",
        className,
      )}
    >
      <div className="text-destructive [&_svg]:size-6">
        <TriangleAlert aria-hidden />
      </div>
      <div className="space-y-0.5">
        <p className="text-sm font-medium text-foreground">{title}</p>
        {description && (
          <p className="mx-auto max-w-xs text-xs text-muted-foreground">{description}</p>
        )}
      </div>
    </div>
  );
}
