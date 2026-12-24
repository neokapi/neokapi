// Small shared presentational atoms for the Brand hub (AD-021): status badges,
// relation labels, an empty-state, and date helpers. Kept in the shell so every
// section renders the same vocabulary consistently.
import type { ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { Badge, cn, formatWhen, relativeTime } from "@neokapi/ui-primitives";
import type { TermStatus, RelationType, ChangeSetStatus } from "../../types/brand-graph";

// ── Term status ─────────────────────────────────────────────────────────────

const TERM_STATUS_CLASS: Record<TermStatus, string> = {
  preferred: "border-transparent bg-success/15 text-success [a&]:hover:bg-success/25",
  approved: "border-transparent bg-primary/15 text-primary [a&]:hover:bg-primary/25",
  admitted: "border-transparent bg-warning/15 text-warning-ink [a&]:hover:bg-warning/25",
  proposed: "border-border bg-muted text-muted-foreground",
  deprecated: "border-border bg-muted text-muted-foreground line-through",
  forbidden: "border-transparent bg-destructive/15 text-destructive [a&]:hover:bg-destructive/25",
};

export function TermStatusBadge({ status, className }: { status: TermStatus; className?: string }) {
  return (
    <Badge className={cn("font-medium capitalize", TERM_STATUS_CLASS[status], className)}>
      {status}
    </Badge>
  );
}

// ── Where a change stands ───────────────────────────────────────────────────

const CHANGESET_STATUS_CLASS: Record<ChangeSetStatus, string> = {
  draft: "border-border bg-muted text-muted-foreground",
  in_review: "border-transparent bg-warning/15 text-warning-ink",
  approved: "border-transparent bg-primary/15 text-primary",
  merged: "border-transparent bg-success/15 text-success",
  abandoned: "border-border bg-muted text-muted-foreground/70 line-through",
  superseded: "border-border bg-muted text-muted-foreground/70",
};

/** Where a change stands. */
export function changeSetStatusLabel(status: ChangeSetStatus): string {
  switch (status) {
    case "draft":
      return t("Draft", "where a change stands");
    case "in_review":
      return t("Waits for approval", "where a change stands");
    case "approved":
      return t("Approved, not applied yet", "where a change stands");
    case "merged":
      return t("Applied", "where a change stands");
    case "abandoned":
      return t("Discarded", "where a change stands");
    case "superseded":
      return t("Replaced by a newer change", "where a change stands");
  }
}

export function ChangeSetStatusBadge({
  status,
  className,
}: {
  status: ChangeSetStatus;
  className?: string;
}) {
  return (
    <Badge className={cn("font-medium", CHANGESET_STATUS_CLASS[status], className)}>
      {changeSetStatusLabel(status)}
    </Badge>
  );
}

// ── Relations ───────────────────────────────────────────────────────────────

const RELATION_LABEL: Record<RelationType, string> = {
  BROADER: "broader than",
  NARROWER: "narrower than",
  PART_OF: "part of",
  HAS_PART: "has part",
  RELATED: "related to",
  REPLACED_BY: "replaced by",
  USE_INSTEAD: "use instead",
  EXACT_MATCH: "exact match",
  CLOSE_MATCH: "close match",
  COMPETITOR: "competitor",
};

export const relationLabel = (type: RelationType): string => RELATION_LABEL[type];

export function RelationBadge({ type, className }: { type: RelationType; className?: string }) {
  const governed = type === "REPLACED_BY";
  return (
    <Badge
      variant="outline"
      className={cn("font-medium", governed && "border-primary/40 text-primary", className)}
    >
      {RELATION_LABEL[type]}
    </Badge>
  );
}

// ── Empty state ─────────────────────────────────────────────────────────────

export function EmptyState({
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
        "flex flex-col items-center justify-center gap-3 rounded-lg border border-dashed bg-muted/20 px-6 py-14 text-center",
        className,
      )}
    >
      {icon && <div className="text-muted-foreground [&_svg]:size-7">{icon}</div>}
      <div className="space-y-1">
        <p className="text-sm font-medium text-foreground">{title}</p>
        {description && (
          <p className="mx-auto max-w-sm text-sm text-muted-foreground">{description}</p>
        )}
      </div>
      {action}
    </div>
  );
}

// ── Date helpers ────────────────────────────────────────────────────────────

/** A date in the UI language, or "·" when there is none. */
export function formatDate(iso?: string): string {
  const when = formatWhen(iso, { timeStyle: "none" });
  return when.valid ? when.text : "·";
}

const WEEK_MS = 7 * 86_400_000;

/**
 * How long ago, in the UI language ("3 hours ago", "yesterday"); the date
 * itself once it is more than a week old.
 */
export function formatRelative(iso?: string): string {
  const when = formatWhen(iso, { timeStyle: "none" });
  if (!when.valid) return "·";
  if (Date.now() - new Date(when.iso).getTime() >= WEEK_MS) return when.text;
  return relativeTime(iso);
}
