// The card a Focus page starts with (Apache-2.0): what the node is, where it
// sits, its counts as labelled numbers, and the page's actions.

import type { ReactNode } from "react";
import { Badge, CoordinateChip, StatRow, cn } from "@neokapi/ui-primitives";
import type { StatItem } from "@neokapi/ui-primitives";
import type { NavItem } from "../types";
import { KIND_ICON, kindLabel } from "./labels";
import { lastSegment, nodeLabel, pointAxes } from "./model";

export interface NodeCardProps {
  subject: NavItem;
  /** The node's labelled counts. */
  stats?: StatItem[];
  /** The page's actions, at the card's trailing edge. */
  actions?: ReactNode;
  /** Replaces the title, for a node whose name is not a line of text. */
  title?: ReactNode;
  /** Drawn under the title. */
  children?: ReactNode;
  className?: string;
}

export function NodeCard({ subject, stats, actions, title, children, className }: NodeCardProps) {
  const Icon = KIND_ICON[subject.ref.kind];
  const axes = pointAxes(subject.point);
  return (
    <section
      className={cn("flex flex-col gap-3 rounded-xl border bg-card p-4", className)}
      data-testid="node-card"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <Badge variant="secondary" className="gap-1 font-normal">
          <Icon className="size-3" aria-hidden />
          {kindLabel(subject.ref.kind)}
        </Badge>
        {subject.kind && (
          <Badge variant="outline" className="font-normal">
            {subject.kind}
          </Badge>
        )}
        {subject.ref.kind !== "point" &&
          axes.map((a) => <CoordinateChip key={a.axis} axis={a.axis} value={a.value} />)}
        {subject.document && subject.ref.kind !== "document" && (
          <span className="text-[11px] text-muted-foreground" title={subject.document}>
            {lastSegment(subject.document)}
          </span>
        )}
        {actions && <div className="ml-auto flex items-center gap-2">{actions}</div>}
      </div>
      {title ?? (
        <h2 className="text-base leading-relaxed font-medium text-foreground [overflow-wrap:anywhere]">
          {nodeLabel(subject)}
        </h2>
      )}
      {children}
      {stats && stats.length > 0 && <StatRow items={stats} />}
    </section>
  );
}
