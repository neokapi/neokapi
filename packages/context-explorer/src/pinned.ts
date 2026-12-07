// Pinned collections: named sets of context nodes a project's team keeps at
// hand. They are project settings (core/pinned), a projection of the project's
// operation log, so kapi and every venue hold the same collections.
//
// The wire shapes mirror core/pinned (Collection, Item) and the routes in
// bowrain/server/handlers_pinned.go:
//
//   GET    /:ws/:id/context/pinned                     list
//   POST   /:ws/:id/context/pinned                     create
//   PATCH  /:ws/:id/context/pinned/:cid                rename
//   DELETE /:ws/:id/context/pinned/:cid                delete
//   POST   /:ws/:id/context/pinned/:cid/items          pin
//   POST   /:ws/:id/context/pinned/:cid/items/remove   unpin
//   GET    /:ws/:id/context/pinned/:cid/review         review batch
//
// Every collection is shared with the team: anyone who can read the project
// lists all of them, and any member who can write to it pins and unpins. There
// is no private collection and no share action; sharing one is sharing its
// link. Its creator, the author of the write that created it, or a project
// manager renames and deletes it. A push cannot write pinned collections, so
// `created_by` and `added_by` name the members the venue recorded.

import type { Awaitable } from "./source.ts";
import type { RelationSubject } from "./types.ts";

/** One pinned node. */
export interface PinnedItem {
  ref: RelationSubject;
  note?: string;
  /** The member who pinned it. */
  added_by: string;
  /** RFC 3339. */
  added_at: string;
}

/** A pinned collection and its items, oldest item first. */
export interface PinnedCollection {
  id: string;
  name: string;
  description?: string;
  /** The member who created it. */
  created_by: string;
  /** RFC 3339. */
  created_at: string;
  updated_by?: string;
  /** RFC 3339. */
  updated_at: string;
  items: PinnedItem[];
}

/** A node to pin, named `kind:id` (core/contextnav ParseRef). */
export interface PinnedItemInput {
  ref: string;
  note?: string;
}

/** The body of a create. */
export interface CreatePinnedInput {
  name: string;
  description?: string;
  items?: PinnedItemInput[];
}

/** The body of a rename. */
export interface RenamePinnedInput {
  name: string;
  description?: string;
}

/** The body of a list answer. */
export interface PinnedListAnswer {
  collections: PinnedCollection[];
}

/**
 * The pinned-collection half of a data source. Each change answers with the
 * collection as the project's log folds it after the change.
 */
export interface PinnedCollectionsSource {
  listPinned(): Awaitable<PinnedCollection[]>;
  createPinned(input: CreatePinnedInput): Awaitable<PinnedCollection>;
  renamePinned(id: string, input: RenamePinnedInput): Awaitable<PinnedCollection>;
  deletePinned(id: string): Awaitable<void>;
  pin(id: string, items: PinnedItemInput[]): Awaitable<PinnedCollection>;
  /** Unpins nodes named `kind:id`. */
  unpin(id: string, refs: string[]): Awaitable<PinnedCollection>;
}

/** The node a pinned item names, written `kind:id` as the routes take it. */
export function pinnedRef(item: Pick<PinnedItem, "ref">): string {
  return `${item.ref.kind}:${item.ref.id}`;
}

/** True when the collection holds the node. */
export function holdsNode(
  collection: PinnedCollection,
  ref: Pick<RelationSubject, "kind" | "id">,
): boolean {
  return collection.items.some((i) => i.ref.kind === ref.kind && i.ref.id === ref.id);
}

/** The collections that hold the node. */
export function collectionsHolding(
  collections: readonly PinnedCollection[],
  ref: Pick<RelationSubject, "kind" | "id">,
): PinnedCollection[] {
  return collections.filter((c) => holdsNode(c, ref));
}

/** The content keys of the blocks a collection holds, in the order they were pinned. */
export function pinnedBlocks(collection: PinnedCollection): string[] {
  return collection.items.filter((i) => i.ref.kind === "block").map((i) => i.ref.id);
}

/**
 * The block set a pinned collection makes as a review batch: each pinned
 * block by its content key, and each pinned term as the blocks that use it,
 * at most `term_cap` per term and `block_cap` in all. `capped` says a term
 * or the batch used more blocks than it holds. The review deck and the
 * pending-review queue take `pinned=<collection id>` to narrow to it.
 */
export interface PinnedReviewScope {
  collection: string;
  name: string;
  /** Content keys in the batch. */
  blocks: number;
  pinned_blocks: number;
  terms: number;
  /** Pinned items that name no blocks. */
  other: number;
  term_cap: number;
  block_cap: number;
  capped?: boolean;
  notes: string[];
}

/** One language of a batch, with what waits for review in it. */
export interface PinnedReviewLanguage {
  locale: string;
  waiting: number;
  fast: number;
  closer: number;
  desk: number;
  unclassified: number;
  held?: number;
}

/** A pinned collection as a review batch (GET …/context/pinned/:cid/review). */
export interface PinnedReview {
  scope: PinnedReviewScope;
  /** Each language the caller may review. */
  languages: PinnedReviewLanguage[];
}
