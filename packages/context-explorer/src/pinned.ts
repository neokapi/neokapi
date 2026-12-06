// Pinned collections: named sets of context nodes a project's team keeps at
// hand. They are project settings (core/pinned), a projection of the project's
// operation log, so kapi and every venue hold the same collections.
//
// The wire shapes mirror core/pinned (Collection, Item) and the routes in
// bowrain/server/handlers_pinned.go:
//
//   GET    /:ws/:id/context/pinned                     list
//   POST   /:ws/:id/context/pinned                     create
//   DELETE /:ws/:id/context/pinned/:cid                delete
//   POST   /:ws/:id/context/pinned/:cid/items          pin
//   POST   /:ws/:id/context/pinned/:cid/items/remove   unpin
//   POST   /:ws/:id/context/pinned/:cid/share          share or take back
//
// A collection that is not shared is listed to its creator alone. A shared one
// takes pins from every member; its creator or a project manager shares,
// unshares and deletes it.

import type { Awaitable } from "./source";
import type { RelationSubject } from "./types";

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
  created_by: string;
  /** RFC 3339. */
  created_at: string;
  updated_by?: string;
  /** RFC 3339. */
  updated_at: string;
  /** Shared with the project's team; otherwise its creator's alone. */
  shared: boolean;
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
  shared: boolean;
  items?: PinnedItemInput[];
}

/** The body of a list answer. */
export interface PinnedListAnswer {
  collections: PinnedCollection[];
}

/**
 * The pinned-collection half of a data source. A surface that implements it
 * answers each call with the collection as the project's log folds it after
 * the change.
 */
export interface PinnedCollectionsSource {
  listPinned(): Awaitable<PinnedCollection[]>;
  createPinned(input: CreatePinnedInput): Awaitable<PinnedCollection>;
  deletePinned(id: string): Awaitable<void>;
  pin(id: string, items: PinnedItemInput[]): Awaitable<PinnedCollection>;
  /** Unpins nodes named `kind:id`. */
  unpin(id: string, refs: string[]): Awaitable<PinnedCollection>;
  sharePinned(id: string, shared: boolean): Awaitable<PinnedCollection>;
}
