import * as React from "react";
import { Check, ChevronDown } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";

import { cn } from "../../lib/utils";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "./collapsible";
import { Progress } from "./progress";

/**
 * StepList: a task of a few steps, one line each, with one step open at a time.
 *
 * A closed step shows its name and at most one short fact, such as "5 to
 * decide". The next step is open when the list appears, and holds the one main
 * button of the list. A person opens any other step to look ahead or back.
 *
 * A step has no sentence that explains it. What a step is for belongs behind the
 * info button of the panel or in the docs.
 */

/**
 * `next` is the step to do now, and a list has one at most. `attention` was done
 * and changed since. `waiting` needs something else to happen first.
 */
export type StepState = "done" | "next" | "open" | "waiting" | "attention";

export interface StepItem {
  id: string;
  /** What the person does, in their language. */
  name: string;
  state: StepState;
  /** A few words at the end of the line. A done step often needs none. */
  fact?: React.ReactNode;
  /** What an open step shows. A step without it is a line that does not open. */
  children?: React.ReactNode;
}

export interface StepListProps extends Omit<React.ComponentProps<"ol">, "children"> {
  steps: readonly StepItem[];
  /** The step that is open at first. The next step, unless this is set. */
  defaultOpen?: string | null;
  /** Shows how many steps are done, over the list. */
  progress?: boolean;
}

function Marker({ n, state }: { n: number; state: StepState }) {
  return (
    <span
      className={cn(
        "flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-semibold",
        state === "done" && "bg-success/15 text-success",
        state === "next" && "bg-primary text-primary-foreground",
        state === "attention" && "bg-warning text-warning-foreground",
        (state === "open" || state === "waiting") && "bg-muted text-muted-foreground",
      )}
    >
      {state === "done" ? (
        <Check className="size-3.5" role="img" aria-label={t("Done")} />
      ) : state === "attention" ? (
        <span role="img" aria-label={t("Changed")}>
          !
        </span>
      ) : (
        n
      )}
    </span>
  );
}

/** The steps of a task, one open at a time. */
export function StepList({
  steps,
  defaultOpen,
  progress = false,
  className,
  ...props
}: StepListProps) {
  const next = steps.find((s) => s.state === "next")?.id ?? null;
  // Null is every step closed, and undefined is no choice yet: the list then
  // follows the next step, which moves on when a step is done.
  const [chosen, setChosen] = React.useState(defaultOpen);
  const open = chosen === undefined ? next : chosen;
  const [following, setFollowing] = React.useState(next);
  if (following !== next) {
    setFollowing(next);
    setChosen(undefined);
  }
  const done = steps.filter((s) => s.state === "done").length;

  return (
    <div data-slot="step-list">
      {progress && (
        <div className="mb-3 flex items-center gap-3">
          <Progress value={(done / steps.length) * 100} aria-label={t("Steps done")} />
          <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
            {t("{done, number} of {total, number} done", { done, total: steps.length })}
          </span>
        </div>
      )}
      {/* An unstyled list loses its role in Safari, so it is spelt out. */}
      <ol role="list" className={cn("divide-y", className)} {...props}>
        {steps.map((step, i) => {
          const isOpen = open === step.id && step.children != null;
          const line = (
            <>
              <Marker n={i + 1} state={step.state} />
              <span
                className={cn(
                  "min-w-0 flex-1 truncate text-sm",
                  step.state === "done" || step.state === "waiting"
                    ? "text-muted-foreground"
                    : "font-medium",
                )}
              >
                {step.name}
              </span>
              {step.fact != null && (
                <span
                  data-slot="step-fact"
                  className={cn(
                    "shrink-0 text-xs text-muted-foreground tabular-nums",
                    step.state === "attention" && "text-warning-ink",
                  )}
                >
                  {step.fact}
                </span>
              )}
            </>
          );
          return (
            <li
              key={step.id}
              data-slot="step"
              data-testid={`step-${step.id}`}
              data-state={step.state}
              aria-current={step.state === "next" ? "step" : undefined}
            >
              {step.children == null ? (
                <div className="flex min-h-12 items-center gap-3 px-1 py-2 pr-8">{line}</div>
              ) : (
                <Collapsible
                  open={isOpen}
                  onOpenChange={(value) => setChosen(value ? step.id : null)}
                >
                  <CollapsibleTrigger className="flex min-h-12 w-full cursor-pointer items-center gap-3 rounded-md px-1 py-2 text-left transition-colors hover:bg-muted/60 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-ring">
                    {line}
                    <ChevronDown
                      aria-hidden
                      className={cn(
                        "size-4 shrink-0 text-muted-foreground transition-transform",
                        isOpen && "rotate-180",
                      )}
                    />
                  </CollapsibleTrigger>
                  <CollapsibleContent className="space-y-3 pr-1 pb-5 pl-10 text-sm">
                    {step.children}
                  </CollapsibleContent>
                </Collapsible>
              )}
            </li>
          );
        })}
      </ol>
    </div>
  );
}
