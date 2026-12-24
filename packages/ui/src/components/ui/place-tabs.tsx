// The tabs of one place: the pages inside Home, Review, Content or Context, in
// a row under the top bar. Each tab is an address, so the row is a navigation
// landmark whose current entry is marked `aria-current`, and not a tab list
// that swaps panels in place.

import { useEffect, useRef, type ReactNode } from "react";
import { cn } from "../../lib/utils";

export interface PlaceTab {
  id: string;
  /** The tab's name, already translated by the caller. */
  label: string;
  /** How many items wait behind the tab. Zero draws nothing. */
  count?: number;
}

export interface PlaceTabsProps {
  /** The accessible name of the row: the place the tabs belong to. */
  label: string;
  tabs: readonly PlaceTab[];
  /** The tab the page is on. */
  active?: string;
  onSelect: (id: string) => void;
  /** Drawn at the end of the row, or under it on a narrow screen. */
  trailing?: ReactNode;
  className?: string;
}

/** The count pill of a navigation entry. Nothing renders at zero. */
export function NavCount({ count, className }: { count?: number; className?: string }) {
  if (!count || count <= 0) return null;
  return (
    <span
      data-slot="nav-count"
      className={cn(
        "shrink-0 rounded-full bg-primary/10 px-1.5 py-0.5 text-[11px] leading-none font-medium text-primary tabular-nums",
        className,
      )}
    >
      {count > 99 ? "99+" : count}
    </span>
  );
}

export function PlaceTabs({ label, tabs, active, onSelect, trailing, className }: PlaceTabsProps) {
  // On a narrow screen the row scrolls sideways, and the open tab can start
  // outside it.
  const open = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    open.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [active]);

  return (
    <div
      data-slot="place-tabs"
      className={cn(
        "flex shrink-0 flex-col border-b border-border px-4 sm:flex-row sm:items-center sm:gap-3",
        className,
      )}
    >
      <nav aria-label={label} className="no-scrollbar min-w-0 overflow-x-auto">
        <ul className="flex items-center gap-1">
          {tabs.map((tab) => (
            <li key={tab.id} className="shrink-0">
              <button
                ref={active === tab.id ? open : undefined}
                type="button"
                translate="no"
                aria-current={active === tab.id ? "page" : undefined}
                data-testid={`tab-${tab.id}`}
                onClick={() => onSelect(tab.id)}
                className={cn(
                  "flex cursor-pointer items-center gap-1.5 border-b-2 px-3 py-2 text-sm whitespace-nowrap transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
                  active === tab.id
                    ? "border-primary font-medium text-foreground"
                    : "border-transparent text-muted-foreground hover:text-foreground",
                )}
              >
                {tab.label}
                <NavCount count={tab.count} />
              </button>
            </li>
          ))}
        </ul>
      </nav>
      {/* Beside the tabs it adds no height of its own, so the row stays the same from page to page. */}
      {trailing && (
        <div className="flex shrink-0 items-center py-1.5 sm:ml-auto sm:py-0">{trailing}</div>
      )}
    </div>
  );
}
