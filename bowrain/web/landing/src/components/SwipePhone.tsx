import { ArrowUp, Check, Pencil, X } from "lucide-react";
import type { ReactNode } from "react";

/** A round button under the deck, one for each direction a card can go. */
function Round({ children, size, tone }: { children: ReactNode; size: "s" | "l"; tone: string }) {
  return (
    <span
      className={`flex shrink-0 items-center justify-center rounded-full border border-border bg-card shadow-md shadow-foreground/5 ${
        size === "l" ? "h-13 w-13" : "h-10 w-10"
      } ${tone}`}
    >
      {children}
    </span>
  );
}

/**
 * The phone app's deck with the top card on its way out to the right, as the
 * app draws a card that is swiped to approve it: tilted, tinted and stamped,
 * with the next cards behind it.
 */
export function SwipePhone({
  stamp,
  canFix = false,
  children,
}: {
  /** What a swipe to the right does to this card. */
  stamp: string;
  /** Whether the card offers a correction, as a translation does. */
  canFix?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="mx-auto max-w-[21rem] rounded-[2.2rem] border border-border bg-card p-2.5 shadow-xl shadow-foreground/5">
      <div className="overflow-hidden rounded-[1.7rem] bg-secondary/60 px-4 pb-5 pt-6">
        <div className="relative">
          <div
            aria-hidden
            className="absolute inset-0 origin-bottom translate-y-6 scale-90 rounded-3xl border border-border bg-card"
          />
          <div
            aria-hidden
            className="absolute inset-0 origin-bottom translate-y-3 scale-95 rounded-3xl border border-border bg-card"
          />
          <div className="relative translate-x-5 rotate-[5deg] rounded-3xl border border-border bg-card px-5 pb-5 pt-[5.5rem] shadow-xl shadow-foreground/10">
            {children}
            <div
              aria-hidden
              className="pointer-events-none absolute inset-0 rounded-3xl bg-success/8"
            />
            <span
              aria-hidden
              className="absolute left-5 top-5 -rotate-[14deg] rounded-xl border-4 border-success bg-card px-3 py-0.5 text-xl font-extrabold uppercase tracking-widest text-success"
            >
              {stamp}
            </span>
          </div>
        </div>
        <div aria-hidden className="mt-12 flex items-center justify-center gap-3 sm:gap-4">
          <Round size="l" tone="text-destructive">
            <X className="h-6 w-6" />
          </Round>
          {canFix && (
            <Round size="s" tone="text-muted-foreground">
              <Pencil className="h-4 w-4" />
            </Round>
          )}
          <Round size="l" tone="text-success">
            <Check className="h-6 w-6" />
          </Round>
          <Round size="s" tone="text-muted-foreground">
            <ArrowUp className="h-4 w-4" />
          </Round>
        </div>
      </div>
    </div>
  );
}
