// The address of an item of the review queue: `?item=<kind>:<id>`, beside the
// project it is in. Everything an address names can be read from the server, so
// a link opens an item that the first page of the queue does not hold.

import { QUEUE_KINDS, type QueueEntry } from "@neokapi/project-screens";

/** What the review page is opened on, beside the picked project and stream. */
export interface ReviewSearch {
  kind?: QueueEntry["kind"];
  locale?: string;
  /** The suggestions assigned to the reader. */
  assigned?: "me";
  /** One document, by its path. */
  document?: string;
  /** A collection's id. Empty is the documents in no collection. */
  collection?: string;
  /** A pinned collection's id. */
  pinned?: string;
  /** What an agent wrote, or the part of it the reader directed. */
  written?: "agent" | "mine";
  /** The item that is open. */
  item?: string;
  /** The project of `item`, where the page shows every project. */
  of?: string;
}

const KINDS: readonly string[] = QUEUE_KINDS;

/** Reads the review page's search. A value it does not know is left out. */
export function reviewSearch(search: Record<string, unknown>): ReviewSearch {
  const out: ReviewSearch = {};
  // The router reads a bare number in an address as a number.
  const text = (key: string) => {
    const value = search[key];
    return typeof value === "string" || typeof value === "number" ? String(value) : undefined;
  };
  for (const key of ["locale", "document", "pinned", "item", "of"] as const) {
    const value = text(key);
    if (value) out[key] = value;
  }
  const collection = text("collection");
  if (collection !== undefined) out.collection = collection;
  if (KINDS.includes(search.kind as string)) out.kind = search.kind as ReviewSearch["kind"];
  if (search.assigned === "me") out.assigned = "me";
  if (search.written === "agent" || search.written === "mine") out.written = search.written;
  return out;
}

/** The value of `item` for an entry of the queue. */
export function itemAddress(e: QueueEntry): string {
  if (e.kind !== "suggestion") return `${e.kind}:${e.id}`;
  if (e.correction) return `correction:${e.id}`;
  if (!e.term) return `question:${e.id}`;
  // A term that a member suggested is named by its operation in the log.
  return `${e.term.item.kind === "op" ? "suggested" : "term"}:${e.id}`;
}

/** The value of `item` for a change to the workspace's terms. */
export const changeAddress = (changeId: string): string => `change:${changeId}`;

/** The value of `item` for a proposed change to the source. */
export const sourceAddress = (proposalId: string): string => `source:${proposalId}`;

/** The value of `item` for a row of a project's suggestions, by the row's key. */
export const questionAddress = (row: string): string =>
  `question:${row.replace(/^(suggested|conflict):/, "")}`;

/**
 * The entry an address names, with what the address says of it. The pane that
 * draws it reads the rest. A rule from corrections and a conflict have no read
 * of their own, so their address opens them only while the queue holds them.
 */
export function entryAt(
  item: string,
  project: string | undefined,
  stream: string,
): QueueEntry | undefined {
  const at = item.indexOf(":");
  const kind = item.slice(0, at);
  const id = item.slice(at + 1);
  if (at < 1 || !id) return undefined;
  if (kind === "change") return { id, kind, line: "" };
  if (!project) return undefined;
  const place = { project, stream, line: "" };
  switch (kind) {
    case "question":
      return { ...place, id, kind: "suggestion" };
    case "term":
      return {
        ...place,
        id,
        kind: "suggestion",
        // The translation of a term is named by the concept and its language.
        term: { item: { kind: id.includes("/") ? "term_proposal" : "concept", id }, text: "" },
      };
    case "suggested":
      return { ...place, id, kind: "suggestion", term: { item: { kind: "op", id }, text: "" } };
    case "conflict":
    case "source":
      return { ...place, id, kind };
    case "translation": {
      const cut = id.lastIndexOf("::");
      if (cut < 1) return undefined;
      return { ...place, id, kind, block_id: id.slice(0, cut), locale: id.slice(cut + 2) };
    }
    default:
      return undefined;
  }
}
