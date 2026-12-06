// The trail of places above the node a Focus page shows (Apache-2.0). It is
// the page's altitude: the project, the point, the file, the node. Each chip
// opens that place; the last is where the reader stands.

import { Fragment } from "react";
import { cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { ChevronRight, LayoutGrid } from "lucide-react";
import type { RelationSubject } from "../types";
import { KIND_ICON } from "./labels";
import type { TrailStep } from "./model";

export interface FocusTrailProps {
  /** The project's name, the first chip. */
  project: string;
  steps: TrailStep[];
  /** Open a step; undefined opens the project's map. */
  onOpen: (ref: RelationSubject | undefined) => void;
  className?: string;
}

export function FocusTrail({ project, steps, onOpen, className }: FocusTrailProps) {
  return (
    <nav aria-label={t("Trail")} className={cn("min-w-0", className)}>
      <ol className="flex flex-wrap items-center gap-1">
        <li>
          <button
            type="button"
            onClick={() => onOpen(undefined)}
            className="inline-flex h-7 items-center gap-1.5 rounded-full border bg-background px-2.5 text-xs hover:bg-muted"
          >
            <LayoutGrid className="size-3.5 text-muted-foreground" aria-hidden />
            <span className="max-w-40 truncate">{project}</span>
          </button>
        </li>
        {steps.map((step, i) => {
          const last = i === steps.length - 1;
          const Icon = step.ref ? KIND_ICON[step.ref.kind] : LayoutGrid;
          return (
            <Fragment key={`${step.ref?.kind}:${step.ref?.id}:${i}`}>
              <li aria-hidden className="text-muted-foreground">
                <ChevronRight className="size-3.5" />
              </li>
              <li className="min-w-0">
                <button
                  type="button"
                  onClick={() => onOpen(step.ref)}
                  aria-current={last ? "page" : undefined}
                  title={step.label}
                  className={cn(
                    "inline-flex h-7 max-w-64 items-center gap-1.5 rounded-full border px-2.5 text-xs",
                    last
                      ? "border-foreground/30 bg-muted font-medium"
                      : "bg-background hover:bg-muted",
                  )}
                >
                  <Icon className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                  <span className="truncate" translate="no">
                    {step.label}
                  </span>
                </button>
              </li>
            </Fragment>
          );
        })}
      </ol>
    </nav>
  );
}
