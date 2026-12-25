// The address of the list of documents: what it is narrowed to, and the
// document whose preview is open. The words a person looks for are in none: they
// can be in the name of something that is not public yet, and an address is
// logged and shared.

import { PASSAGE_STANDINGS, type PassageStanding } from "@neokapi/contract-types";

export interface DocumentsSearch {
  /** A collection's id. Empty is the documents in no collection. */
  collection?: string;
  /** The language shown first. */
  locale?: string;
  /** How a text of the document has to stand in `locale`. */
  show?: PassageStanding;
  /** The document whose preview is open, by name. */
  preview?: string;
}

/** Reads the list's search. A value it does not know is left out. */
export function documentsSearch(search: Record<string, unknown>): DocumentsSearch {
  const out: DocumentsSearch = {};
  // The router reads a bare number in an address as a number.
  const text = (key: string) => {
    const value = search[key];
    return typeof value === "string" || typeof value === "number" ? String(value) : undefined;
  };
  const collection = text("collection");
  if (collection !== undefined) out.collection = collection;
  for (const key of ["locale", "preview"] as const) {
    const value = text(key);
    if (value) out[key] = value;
  }
  if (out.locale && PASSAGE_STANDINGS.includes(search.show as PassageStanding)) {
    out.show = search.show as PassageStanding;
  }
  return out;
}
