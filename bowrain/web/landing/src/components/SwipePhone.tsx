import { ArrowUp, BatteryFull, Check, ChevronLeft, Pencil, Undo2, Wifi, X } from "lucide-react";
import type { ReactNode } from "react";
import { useSwipe } from "../useSwipe";

const SIZES = {
  s: "h-8 w-8 sm:h-9 sm:w-9",
  m: "h-9 w-9 sm:h-10 sm:w-10",
  l: "h-11 w-11 sm:h-12 sm:w-12",
};

/** A round button under the deck, as in the app. */
function Round({
  children,
  size,
  tone,
}: {
  children: ReactNode;
  size: keyof typeof SIZES;
  tone: string;
}) {
  return (
    <span
      className={`flex shrink-0 items-center justify-center rounded-full border border-border bg-card shadow-md shadow-foreground/5 ${SIZES[size]} ${tone}`}
    >
      {children}
    </span>
  );
}

/** What a swipe does to a card, stamped on it while it is on its way to that side. */
function Stamp({ side, children }: { side: "left" | "right"; children: ReactNode }) {
  return (
    <span
      aria-hidden
      className={`absolute top-4 rounded-xl border-4 bg-card px-2.5 py-0.5 text-lg font-extrabold uppercase tracking-widest ${
        side === "right"
          ? "swipe-right left-4 -rotate-[14deg] border-success text-success"
          : "swipe-left right-4 rotate-[14deg] border-destructive text-destructive"
      }`}
    >
      {children}
    </span>
  );
}

/**
 * The deck of the phone app. While the page scrolls, the top card goes from the
 * left, where it is rejected, to the right, where it is approved: tilted, tinted
 * and stamped, as the app draws a card under a thumb.
 */
export function SwipePhone({
  approve,
  reject,
  position,
  total,
  canFix = false,
  children,
}: {
  /** What a swipe to the right does to this card, and one to the left. */
  approve: string;
  reject: string;
  /** The number of the card, and how many the deck has. */
  position: number;
  total: number;
  /** Whether the card offers a correction, as a translation does. */
  canFix?: boolean;
  children: ReactNode;
}) {
  const ref = useSwipe();
  return (
    <div
      ref={ref}
      data-swipe-phone
      className="mx-auto flex aspect-[9/19.5] w-full max-w-[19.5rem] flex-col rounded-[3.1rem] border border-border bg-card p-2 shadow-xl shadow-foreground/5"
    >
      <div className="relative flex flex-1 flex-col overflow-clip rounded-[2.6rem] bg-secondary/60 px-3 sm:px-4 pb-3 pt-3">
        <div aria-hidden translate="no" className="flex h-7 items-center justify-between px-4">
          <span className="w-12 text-sm font-semibold">9:41</span>
          <span className="h-6 w-20 rounded-full bg-neutral-950" />
          <span className="flex w-12 items-center justify-end gap-1">
            <Wifi className="h-3.5 w-3.5" />
            <BatteryFull className="h-4 w-4" />
          </span>
        </div>
        <div className="mt-3 flex items-center justify-between">
          <span
            aria-hidden
            className="flex h-8 w-8 items-center justify-center rounded-full border border-border bg-card"
          >
            <ChevronLeft className="h-4 w-4" />
          </span>
          <p className="text-sm font-semibold">Review</p>
          <span className="w-8" />
        </div>
        <p className="mt-3 text-xs font-semibold">
          {position} of {total}
        </p>
        <div aria-hidden className="mt-1.5 h-1 overflow-hidden rounded-full bg-border">
          <div
            className="h-full rounded-full bg-primary"
            style={{ width: `${((position - 1) / total) * 100}%` }}
          />
        </div>

        <div className="flex flex-1 flex-col justify-center py-5">
          <div className="relative">
            <div
              aria-hidden
              className="absolute inset-0 origin-bottom translate-y-5 scale-90 rounded-3xl border border-border bg-card"
            />
            <div
              aria-hidden
              className="absolute inset-0 origin-bottom translate-y-2.5 scale-95 rounded-3xl border border-border bg-card"
            />
            <div className="swipe-card relative rounded-3xl border border-border bg-card px-4 pb-4 pt-[4.5rem] shadow-xl shadow-foreground/10">
              {children}
              <div
                aria-hidden
                className="swipe-right pointer-events-none absolute inset-0 rounded-3xl bg-success/8"
              />
              <div
                aria-hidden
                className="swipe-left pointer-events-none absolute inset-0 rounded-3xl bg-destructive/8"
              />
              <Stamp side="right">{approve}</Stamp>
              <Stamp side="left">{reject}</Stamp>
            </div>
          </div>
        </div>

        <div aria-hidden className="flex items-center justify-center gap-1.5 pb-3 sm:gap-2.5">
          <Round size="s" tone="text-muted-foreground/60">
            <Undo2 className="h-4 w-4" />
          </Round>
          <Round size="l" tone="text-destructive">
            <X className="h-6 w-6" />
          </Round>
          {canFix && (
            <Round size="m" tone="text-muted-foreground">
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
        <span aria-hidden className="mx-auto h-1 w-24 shrink-0 rounded-full bg-foreground/40" />
      </div>
    </div>
  );
}
