import * as React from "react";

/** The element of the place, inside a passage view. */
export const PLACE_SELECTOR = "[data-passage-place]";

/** The box that scrolls `el` up and down, which is the page when no other does. */
export function scrollBox(el: Element): Element | null {
  for (let at = el.parentElement; at; at = at.parentElement) {
    const { overflowY } = getComputedStyle(at);
    if ((overflowY === "auto" || overflowY === "scroll") && at.scrollHeight > at.clientHeight) {
      return at;
    }
  }
  return document.scrollingElement;
}

/**
 * How far to scroll a table along its rows so that the place can be read. It
 * is as little as possible, and it ends at the edge of a column where one is in
 * reach: the first column stays in view, and half a word beside it reads as a
 * mistake.
 */
function alongTheRow(box: HTMLElement, place: HTMLElement): number {
  const rtl = getComputedStyle(box).direction === "rtl";
  const view = box.getBoundingClientRect();
  const stays = box.querySelector("[data-stays]")?.getBoundingClientRect().width ?? 0;
  const at = place.getBoundingClientRect();
  const width = view.width - stays;
  // Distances from the edge of the column that stays, along the reading.
  const from = (r: DOMRect) => (rtl ? view.right - stays - r.right : r.left - view.left - stays);
  const start = from(at);
  if (start >= -1 && start + at.width <= width + 1) return 0;
  const row = place.closest("tr");
  const edges = [...(row?.children ?? [])].map((c) => from(c.getBoundingClientRect()));
  const enough = edges.filter((e) => e <= start && start + at.width - e <= width);
  const by = enough.length > 0 ? Math.min(...enough) : start;
  return rtl ? -by : by;
}

/** Whether all of `place` is on screen, clear of what stays at its top. */
function onScreen(place: HTMLElement): boolean {
  const { top, bottom } = place.getBoundingClientRect();
  const covered = Number.parseFloat(getComputedStyle(place).scrollMarginTop) || 0;
  return top >= covered && bottom <= window.innerHeight;
}

/**
 * Where on the page a place goes: the middle, no further than it takes, or the
 * middle unless the reader sees it already.
 */
export type RevealTo = "center" | "nearest" | "seen";

/**
 * Brings the place into view: along the line inside a box of its own, such as a
 * wide table, and up or down the page when `page` says where to.
 */
export function revealPlace(root: HTMLElement | null, page: RevealTo | false): void {
  const place = root?.querySelector<HTMLElement>(PLACE_SELECTOR);
  if (!place) return;
  const box = place.closest<HTMLElement>("[data-scroll-box]");
  if (box && box.scrollWidth > box.clientWidth) {
    if (!place.closest("[data-stays]")) box.scrollLeft += alongTheRow(box, place);
  }
  if (!page || (page === "seen" && onScreen(place))) return;
  if (typeof place.scrollIntoView === "function") {
    place.scrollIntoView({ block: page === "seen" ? "center" : page, inline: "nearest" });
  }
}

interface KeepPlaceProps {
  /** Names the text that is drawn, and how. Nothing is held into another one. */
  within: string;
  /** The unit that is the place, by its `data-passage-unit`. */
  place: string | undefined;
  className?: string;
  children: React.ReactNode;
}

/**
 * Holds the place where it is on the screen while the text around it changes.
 *
 * Text added above the place would push it down and out of sight. The box
 * scrolls by the same distance, before the reader sees either. A text the reader
 * chooses as the place stays where it was, too.
 *
 * A class, because only `getSnapshotBeforeUpdate` can measure the page after
 * React knows what changes and before it changes it.
 */
export class KeepPlace extends React.Component<KeepPlaceProps> {
  readonly root = React.createRef<HTMLDivElement>();

  private top(): number | null {
    const { place } = this.props;
    if (place === undefined) return null;
    for (const unit of this.root.current?.querySelectorAll("[data-passage-unit]") ?? []) {
      if (unit.getAttribute("data-passage-unit") === place) return unit.getBoundingClientRect().top;
    }
    return null;
  }

  getSnapshotBeforeUpdate(previous: KeepPlaceProps): number | null {
    return previous.within === this.props.within ? this.top() : null;
  }

  componentDidUpdate(_props: KeepPlaceProps, _state: unknown, before: number | null): void {
    const after = this.top();
    if (before === null || after === null || Math.abs(after - before) < 1) return;
    if (!this.root.current) return;
    scrollBox(this.root.current)?.scrollBy({ top: after - before, behavior: "instant" });
  }

  render(): React.ReactNode {
    return (
      <div ref={this.root} className={this.props.className}>
        {this.props.children}
      </div>
    );
  }
}
