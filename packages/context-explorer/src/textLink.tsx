// The place a row's text stands at, and the link to it (Apache-2.0).
// A surface knows how it opens a document, so it draws the link itself.

import type { ReactElement, ReactNode } from "react";
import { FileText } from "lucide-react";
import { buttonVariants } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";

/** A text in a document: which one, in which language, and in which project. */
export interface TextPlace {
  /** The project's id, on a surface that shows several. */
  project?: string;
  stream?: string;
  doc: string;
  /** The key the document marks the text with. Without one the place is the document. */
  block?: string;
  /** The language of the text, and nothing for the original. */
  edition?: string;
}

export interface TextLinkProps {
  className?: string;
  "data-testid"?: string;
  children: ReactNode;
}

/** Draws a link to a place around `props.children`. */
export type TextLink = (place: TextPlace, props: TextLinkProps) => ReactElement;

/** A row that says where its text stands: an occurrence or an item of content. */
interface PlacedRow {
  document?: string;
  block_id?: string;
  locale?: string;
  project_id?: string;
  stream?: string;
}

/** The text of a row, as a link to its place. A row without a document is text alone. */
export function RowText({
  row,
  link,
  ...props
}: { row: PlacedRow; link: TextLink } & TextLinkProps) {
  if (!row.document) return <span {...props} />;
  return link(
    {
      doc: row.document,
      ...(row.project_id && { project: row.project_id }),
      ...(row.stream && { stream: row.stream }),
      ...(row.block_id && { block: row.block_id }),
      ...(row.locale && { edition: row.locale }),
    },
    props,
  );
}

/** The link from a node's page to its place in the document. */
export function OpenInDocument({ place, link }: { place: TextPlace; link: TextLink }) {
  return link(place, {
    className: buttonVariants({ variant: "ghost", size: "sm", className: "h-7 gap-1.5 text-xs" }),
    "data-testid": "open-in-document",
    children: (
      <>
        <FileText className="size-3.5" aria-hidden />
        {t("Open in the document")}
      </>
    ),
  });
}
