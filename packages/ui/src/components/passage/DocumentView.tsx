import type { Passage, PassageAddress, PassageOnly } from "@neokapi/contract-types";
import { PanelRight } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { PageHeader } from "../PageHeader";
import { Button } from "../ui/button";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "../ui/sheet";
import { PLACE_SELECTOR, scrollBox } from "./KeepPlace";
import { Narrow, narrowing, standsSo } from "./Narrow";
import { PassageAt, type PassageAtProps } from "./PassageAt";
import { placeText, type PlaceText } from "./PassageView";

/** The narrowest page, in pixels, with room for a readable line and a panel beside it. */
const ROOM_BESIDE = 860;

/** What a document has beside its text, such as the rules that hold for it. */
export interface DocumentPanel {
  /** Names the panel, and the button to it where it has no room. */
  label: string;
  /**
   * Draws the panel. `close` leads back to the text where the panel covers it.
   * `at` is the text at the place, once it is read. `closeThen` closes the panel
   * and calls `next` once it is gone: the focus is then its to set.
   */
  render: (
    close: () => void,
    at: PlaceText | undefined,
    closeThen: (next: () => void) => void,
  ) => React.ReactNode;
}

export interface DocumentViewProps extends Omit<
  PassageAtProps,
  "extent" | "only" | "onRead" | "onOpenDocument" | "titled" | "onPlace"
> {
  /** Told where the reader goes in the document, so that the page's address can follow. */
  onPlace: (at: PassageAddress) => void;
  /** What the reader narrowed the document to. The host holds it, as it holds the place. */
  only?: PassageOnly | undefined;
  /**
   * Takes what the reader narrows the document to, and the place to show it at.
   * With it the page offers to find words in the document and to show the texts
   * that stand in one way, where whoever holds the document can count them.
   */
  onOnly?: (only: PassageOnly | undefined, at: PassageAddress) => void;
  /** The way back to where the document was opened from. */
  backButton?: React.ReactNode;
  /** What else can be done with the document. */
  actions?: React.ReactNode;
  /** What holds for the whole document. It stands beside the text, or behind one button on a narrow page. */
  panel?: DocumentPanel;
}

/**
 * A document, opened at a place in it.
 *
 * It opens with the place in the middle of the page, and reads on as the reader
 * scrolls. A click on another text makes that the place, and the host answers
 * by giving its address as `at`. The place has the link that opens it.
 */
export function DocumentView({
  at,
  onPlace,
  only: asked,
  onOnly,
  backButton,
  actions,
  panel,
  showStatus,
  ...view
}: DocumentViewProps): React.ReactElement {
  const { doc, block, edition } = at;
  // How a text stands is asked of a translation, and not of the original.
  const only = narrowing({ ...asked, ...(!edition && { standing: undefined }) });
  const root = React.useRef<HTMLDivElement>(null);
  const head = React.useRef<HTMLDivElement>(null);
  const beside = useRoom(root);
  useHeights(root, head);
  const [passage, setPassage] = React.useState<Passage | undefined>();
  const name = at.doc.split("/").pop() || at.doc;
  const title = passage?.ref.doc === at.doc ? passage.document.title : name;
  const text = React.useMemo(() => {
    const { ref, units = [] } = passage ?? {};
    const unit =
      ref?.block && units.find((u) => u.ref.doc === ref.doc && u.ref.block === ref.block);
    return passage && unit ? placeText(passage, { unit }) : undefined;
  }, [passage]);

  // The text a narrowed document opened at by itself, and the one the reader
  // left for it. Taking the filter off leads back there, or stays at the text
  // the reader went on to.
  const opened = React.useRef<{ doc: string; at?: string; from?: string } | undefined>(undefined);
  const narrow = (next: PassageOnly | undefined) => {
    const led = opened.current?.doc === doc && opened.current.at === block;
    const from = led ? opened.current?.from : block;
    opened.current = next && { doc, ...(from && { from }) };
    const stays =
      text && next?.standing && next.text === only?.text
        ? standsSo(text.unit.edition, next.standing, text.marks)
        : false;
    const place = next ? stays && block : from;
    onOnly?.(next, { doc, ...(place && { block: place }), ...(edition && { edition }) });
  };
  // Before the reader can press anything, so that no answer undoes a press.
  React.useLayoutEffect(() => {
    const first = passage?.units[0]?.ref.block;
    if (!passage?.only || passage.ref.block || !first || !only || block) return;
    if (opened.current) opened.current.at = first;
    onPlace({ doc, block: first, ...(edition && { edition }) });
    // The answer decides, and not what the host calls it with.
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [passage]);

  const counts = passage?.ref.doc === at.doc ? passage.counts : undefined;
  return (
    // The title is content too, and a host's session recording masks content.
    <div ref={root} data-slot="document-view" data-sensitive="" className="flex min-w-0 flex-col">
      {/* The document opens in its middle, so its name stays in view. */}
      <div ref={head} className="sticky top-0 z-20 mb-4 flex flex-col gap-2 bg-background py-3">
        <PageHeader
          title={title}
          subtitle={
            title !== at.doc && (
              <span translate="no" className="font-mono text-[11px] break-all">
                {at.doc}
              </span>
            )
          }
          className="mb-0"
          {...(backButton ? { backButton } : {})}
          actions={
            (actions || (panel && !beside)) && (
              <>
                {actions}
                {panel && !beside && <PanelButton {...panel} at={text} />}
              </>
            )
          }
        />
        {onOnly && counts && (
          <Narrow
            counts={passage?.ref.edition === at.edition ? counts : undefined}
            translation={at.edition !== undefined}
            only={only}
            onOnly={narrow}
            onDown={() => root.current?.querySelector<HTMLElement>(PLACE_SELECTOR)?.focus()}
          />
        )}
      </div>
      <div className={cn(panel && beside && "flex items-start gap-10")}>
        <PassageAt
          {...view}
          className="min-w-0 max-w-3xl flex-1"
          at={at}
          only={only}
          extent="document"
          titled={false}
          // How a text stands is a question about a translation.
          showStatus={showStatus ?? at.edition !== undefined}
          onRead={setPassage}
          onPlace={onPlace}
          onOpenDocument={onPlace}
        />
        {panel && beside && (
          <aside
            aria-label={panel.label}
            data-slot="document-panel"
            className="sticky top-[calc(var(--document-head,4.5rem)+0.5rem)] max-h-[calc(var(--document-area,100dvh)-var(--document-head,4.5rem)-1.5rem)] w-72 shrink-0 overflow-y-auto"
          >
            {panel.render(
              () => {},
              text,
              (next) => next(),
            )}
          </aside>
        )}
      </div>
    </div>
  );
}

/** The panel of a document behind a button, over the text it is about. */
function PanelButton({
  label,
  render,
  at,
}: DocumentPanel & { at: PlaceText | undefined }): React.ReactElement {
  const [open, setOpen] = React.useState(false);
  const goOn = React.useRef<() => void>(undefined);
  const close = () => setOpen(false);
  const closeThen = (next: () => void) => {
    goOn.current = next;
    close();
  };
  return (
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetTrigger asChild>
        <Button variant="outline" size="sm">
          <PanelRight aria-hidden />
          <span className="max-sm:sr-only">{label}</span>
        </Button>
      </SheetTrigger>
      <SheetContent
        side="bottom"
        className="max-h-[80dvh] rounded-t-xl p-4"
        aria-describedby={undefined}
        data-slot="document-panel"
        // The panel holds the focus until it is gone.
        onCloseAutoFocus={(e) => {
          const next = goOn.current;
          goOn.current = undefined;
          if (!next) return;
          e.preventDefault();
          next();
        }}
      >
        <SheetTitle>{label}</SheetTitle>
        <div className="min-h-0 overflow-y-auto">{render(close, at, closeThen)}</div>
      </SheetContent>
    </Sheet>
  );
}

/**
 * Tells the page how tall the area that scrolls it is, and what stays at its
 * top, so that nothing goes under the one or past the end of the other. An app
 * has bars of its own, so the area is seldom as tall as the window.
 */
function useHeights(
  root: React.RefObject<HTMLElement | null>,
  head: React.RefObject<HTMLElement | null>,
) {
  React.useLayoutEffect(() => {
    const page = root.current;
    const top = head.current;
    if (!page || !top) return;
    let area: Element | null = null;
    const measure = () => {
      // A box scrolls once the text it holds is taller than it is.
      const now = scrollBox(page);
      if (now !== area) {
        if (area) seen?.unobserve(area);
        if (now) seen?.observe(now);
        area = now;
      }
      page.style.setProperty("--document-head", `${top.offsetHeight}px`);
      if (area) page.style.setProperty("--document-area", `${area.clientHeight}px`);
    };
    const seen = typeof ResizeObserver === "undefined" ? undefined : new ResizeObserver(measure);
    measure();
    seen?.observe(page);
    seen?.observe(top);
    window.addEventListener("resize", measure);
    return () => {
      seen?.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [root, head]);
}

/** Whether the page has room for a panel beside its text. */
function useRoom(root: React.RefObject<HTMLElement | null>): boolean {
  const [room, setRoom] = React.useState(false);
  React.useLayoutEffect(() => {
    const el = root.current;
    if (!el) return;
    const measure = () => setRoom(el.clientWidth >= ROOM_BESIDE);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const seen = new ResizeObserver(measure);
    seen.observe(el);
    return () => seen.disconnect();
  }, [root]);
  return room;
}
