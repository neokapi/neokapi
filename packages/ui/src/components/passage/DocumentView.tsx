import type { Passage, PassageAddress } from "@neokapi/contract-types";
import { PanelRight } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { PageHeader } from "../PageHeader";
import { Button } from "../ui/button";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "../ui/sheet";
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
   * `at` is the text at the place, once it is read.
   */
  render: (close: () => void, at?: PlaceText) => React.ReactNode;
}

export interface DocumentViewProps extends Omit<
  PassageAtProps,
  "extent" | "onRead" | "onOpenDocument" | "titled" | "onPlace"
> {
  /** Told where the reader goes in the document, so that the page's address can follow. */
  onPlace: (at: PassageAddress) => void;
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
  backButton,
  actions,
  panel,
  showStatus,
  ...view
}: DocumentViewProps): React.ReactElement {
  const root = React.useRef<HTMLDivElement>(null);
  const beside = useRoom(root);
  const [passage, setPassage] = React.useState<Passage | undefined>();
  const name = at.doc.split("/").pop() || at.doc;
  const title = passage?.ref.doc === at.doc ? passage.document.title : name;
  const text = React.useMemo(() => {
    const { ref, units = [] } = passage ?? {};
    const unit =
      ref?.block && units.find((u) => u.ref.doc === ref.doc && u.ref.block === ref.block);
    return passage && unit ? placeText(passage, { unit }) : undefined;
  }, [passage]);
  return (
    // The title is content too, and a host's session recording masks content.
    <div ref={root} data-slot="document-view" data-sensitive="" className="flex min-w-0 flex-col">
      <PageHeader
        title={title}
        subtitle={
          title !== at.doc && (
            <span translate="no" className="font-mono text-[11px] break-all">
              {at.doc}
            </span>
          )
        }
        // The document opens in its middle, so its name stays in view.
        className="sticky top-0 z-20 mb-4 bg-background py-3"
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
      <div className={cn(panel && beside && "flex items-start gap-10")}>
        <PassageAt
          {...view}
          className="min-w-0 max-w-3xl flex-1"
          at={at}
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
            className="sticky top-20 max-h-[calc(100dvh-6rem)] w-72 shrink-0 overflow-y-auto"
          >
            {panel.render(() => {}, text)}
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
        data-sensitive=""
      >
        <SheetTitle>{label}</SheetTitle>
        <div className="min-h-0 overflow-y-auto">{render(() => setOpen(false), at)}</div>
      </SheetContent>
    </Sheet>
  );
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
