import type { Passage, PassageAddress } from "@neokapi/contract-types";
import * as React from "react";
import { PageHeader } from "../PageHeader";
import { PassageAt, type PassageAtProps } from "./PassageAt";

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
  showStatus,
  ...view
}: DocumentViewProps): React.ReactElement {
  const [read, setRead] = React.useState<{ doc: string; title: string } | undefined>();
  const onRead = React.useCallback(({ document: { title }, ref: { doc } }: Passage) => {
    setRead((was) => (was?.doc === doc && was.title === title ? was : { doc, title }));
  }, []);
  const name = at.doc.split("/").pop() || at.doc;
  const title = read?.doc === at.doc ? read.title : name;
  return (
    // The title is content too, and a host's session recording masks content.
    <div data-slot="document-view" data-sensitive="" className="flex min-w-0 flex-col">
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
        {...(actions ? { actions } : {})}
      />
      <PassageAt
        {...view}
        at={at}
        extent="document"
        titled={false}
        // How a text stands is a question about a translation.
        showStatus={showStatus ?? at.edition !== undefined}
        onRead={onRead}
        onPlace={onPlace}
        onOpenDocument={onPlace}
      />
    </div>
  );
}
