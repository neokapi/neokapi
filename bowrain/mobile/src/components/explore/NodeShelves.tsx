// A node's shelves as the server answers them, one per relation, each paging
// from the server as it is swiped to its end. A page with its own layout
// (a block, a term) draws the shelves it words itself and hands the rest here.
import type {
  NodeKind,
  ProjectScope,
  RelationSubject,
  Shelf as ShelfData,
} from "@neokapi/bowrain-client";
import { useTranslation } from "react-i18next";

import { useShelfPages } from "../../lib/explore";
import { Shelf, shelfTitle } from "./parts";

/** One shelf that reads its next pages when swiped to the end. */
export function PagedShelf({
  scope,
  node,
  subject,
  shelf,
  onOpen,
  title,
  empty,
}: {
  scope: ProjectScope;
  /** The node the shelf belongs to, written `kind:id`. */
  node: string;
  subject: NodeKind;
  shelf: ShelfData;
  onOpen: (ref: RelationSubject) => void;
  title?: string;
  empty?: string;
}) {
  const { t } = useTranslation();
  const first = (shelf.offset ?? 0) + shelf.items.length;
  const pages = useShelfPages(scope, node, shelf.relation, first, shelf.total);
  const more = (pages.data?.pages ?? []).flatMap((p) => p.items);
  const hasMore = first + more.length < shelf.total && !shelf.floor;
  return (
    <Shelf
      testID={`explore-shelf-${shelf.relation}`}
      shelf={shelf}
      title={title ?? shelfTitle(shelf.relation, subject, t)}
      onOpen={onOpen}
      empty={empty}
      more={more}
      loadingMore={pages.isFetching}
      onEndReached={() => {
        if (!hasMore || pages.isFetching) return;
        if (pages.data) void pages.fetchNextPage();
        else void pages.refetch();
      }}
    />
  );
}

/** Every shelf of a node, in the server's order. */
export function NodeShelves({
  scope,
  node,
  subject,
  shelves,
  onOpen,
}: {
  scope: ProjectScope;
  node: string;
  subject: NodeKind;
  shelves: ShelfData[];
  onOpen: (ref: RelationSubject) => void;
}) {
  return (
    <>
      {shelves.map((s) => (
        <PagedShelf
          key={s.relation}
          scope={scope}
          node={node}
          subject={subject}
          shelf={s}
          onOpen={onOpen}
        />
      ))}
    </>
  );
}
