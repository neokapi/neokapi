// The project's pinned collections as a list and a detail (Apache-2.0): the
// collections on the left, the selected one's items on the right with its
// actions in the toolbar. Each item opens its node's page. Collections are
// the team's: any member pins and unpins, and the creator or a project
// manager renames and deletes.

import { useState } from "react";
import type { ReactNode } from "react";
import {
  Button,
  Input,
  ListDetail,
  ListDetailEmpty,
  ListDetailItem,
  ListDetailList,
  ListDetailPane,
  ListDetailToolbar,
  When,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Pin, X } from "lucide-react";
import type { PinnedCollection, PinnedItem } from "../pinned";
import { pinnedRef } from "../pinned";
import type { RelationSubject } from "../types";
import { KIND_ICON, kindLabel } from "./labels";
import { lastSegment } from "./model";

export interface PinnedCollectionsProps {
  collections: PinnedCollection[];
  /** The selected collection's id. */
  selectedId?: string;
  onSelect: (id: string) => void;
  /** Open a pinned node's page. */
  onOpen: (ref: RelationSubject) => void;
  /** Unpin a node, named `kind:id`, from a collection. */
  onUnpin?: (collectionId: string, ref: string) => Promise<unknown>;
  /** Start a collection. */
  onCreate?: (name: string) => Promise<unknown>;
  /** Rename a collection; offered where `canManage` says the reader may. */
  onRename?: (id: string, name: string) => Promise<unknown>;
  /** Delete a collection; offered where `canManage` says the reader may. */
  onDelete?: (id: string) => Promise<unknown>;
  /** Whether the reader may rename and delete this collection. */
  canManage?: (collection: PinnedCollection) => boolean;
  /** What the collection can become, such as a review batch, in its toolbar. */
  actions?: (collection: PinnedCollection) => ReactNode;
  /** A member's display name, from the id a collection records. */
  memberName?: (id: string) => string;
}

/** What a pinned node is called in a row. */
function itemLabel(item: PinnedItem): string {
  const { ref } = item;
  if (ref.label) return ref.label;
  if (ref.kind === "document") return lastSegment(ref.id);
  // A block is named by its content key, a long hash; its start identifies it.
  if (ref.kind === "block" && ref.id.length > 16) return `${ref.id.slice(0, 12)}…`;
  return ref.id;
}

function NewCollection({ onCreate }: { onCreate: (name: string) => Promise<unknown> }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | undefined>(undefined);
  return (
    <form
      className="flex flex-col gap-1 px-2 pb-2"
      onSubmit={async (e) => {
        e.preventDefault();
        const trimmed = name.trim();
        if (!trimmed) return;
        setBusy(true);
        setFailed(undefined);
        try {
          await onCreate(trimmed);
          setName("");
        } catch (err) {
          setFailed(err instanceof Error ? err.message : String(err));
        } finally {
          setBusy(false);
        }
      }}
    >
      <div className="flex items-center gap-1.5">
        <Input
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder={t("New collection")}
          aria-label={t("New collection name")}
          className="h-7 text-xs"
        />
        <Button type="submit" size="sm" variant="outline" disabled={!name.trim() || busy}>
          {t("Create")}
        </Button>
      </div>
      {failed && <p className="text-[11px] text-destructive">{failed}</p>}
    </form>
  );
}

function CollectionDetail({
  collection,
  onOpen,
  onUnpin,
  onRename,
  onDelete,
  manage,
  actions,
  memberName,
}: {
  collection: PinnedCollection;
  onOpen: (ref: RelationSubject) => void;
  onUnpin?: (collectionId: string, ref: string) => Promise<unknown>;
  onRename?: (id: string, name: string) => Promise<unknown>;
  onDelete?: (id: string) => Promise<unknown>;
  manage: boolean;
  actions?: ReactNode;
  memberName: (id: string) => string;
}) {
  const [renaming, setRenaming] = useState(false);
  const [name, setName] = useState(collection.name);
  const [confirming, setConfirming] = useState(false);
  const [failed, setFailed] = useState<string | undefined>(undefined);

  const attempt = async (action: () => Promise<unknown>) => {
    setFailed(undefined);
    try {
      await action();
      return true;
    } catch (err) {
      setFailed(err instanceof Error ? err.message : String(err));
      return false;
    }
  };

  const title = renaming ? (
    <form
      className="flex items-center gap-1.5"
      onSubmit={async (e) => {
        e.preventDefault();
        const trimmed = name.trim();
        if (!trimmed || !onRename) return;
        if (await attempt(() => onRename(collection.id, trimmed))) setRenaming(false);
      }}
    >
      <Input
        value={name}
        onChange={(e) => setName(e.target.value)}
        aria-label={t("Collection name")}
        className="h-7 text-sm"
        autoFocus
      />
      <Button type="submit" size="sm" disabled={!name.trim()}>
        {t("Save")}
      </Button>
      <Button type="button" size="sm" variant="ghost" onClick={() => setRenaming(false)}>
        {t("Cancel")}
      </Button>
    </form>
  ) : (
    collection.name
  );

  const toolbarActions = (
    <>
      {actions}
      {manage && onRename && !renaming && (
        <Button
          size="sm"
          variant="ghost"
          onClick={() => {
            setName(collection.name);
            setRenaming(true);
          }}
        >
          {t("Rename")}
        </Button>
      )}
      {manage &&
        onDelete &&
        (confirming ? (
          <>
            <Button
              size="sm"
              variant="destructive"
              onClick={() => void attempt(() => onDelete(collection.id))}
            >
              {t("Delete collection")}
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>
              {t("Keep")}
            </Button>
          </>
        ) : (
          <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>
            {t("Delete")}
          </Button>
        ))}
    </>
  );

  return (
    <ListDetailPane
      toolbar={<ListDetailToolbar title={title} actions={toolbarActions} />}
      data-testid="pinned-detail"
    >
      <p className="text-[11px] text-muted-foreground">
        {t("Created by {name}", { name: memberName(collection.created_by) })}
        {" · "}
        <When iso={collection.created_at} relative />
      </p>
      {collection.description && <p className="text-sm">{collection.description}</p>}
      {failed && <p className="text-[11px] text-destructive">{failed}</p>}
      {collection.items.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          {t("Nothing pinned yet. Pin a block, a term or a feed item while you explore.")}
        </p>
      ) : (
        <ul className="-mx-2 flex flex-col" data-testid="pinned-items">
          {collection.items.map((item) => {
            const Icon = KIND_ICON[item.ref.kind];
            const ref = pinnedRef(item);
            return (
              <li key={ref} className="group flex items-start gap-1 rounded-md hover:bg-muted">
                <button
                  type="button"
                  onClick={() => onOpen(item.ref)}
                  className="flex min-w-0 flex-1 items-start gap-2.5 px-2 py-2 text-left focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="truncate text-sm" title={itemLabel(item)}>
                      {itemLabel(item)}
                    </span>
                    <span className="truncate text-[11px] text-muted-foreground">
                      {kindLabel(item.ref.kind)}
                      {" · "}
                      {memberName(item.added_by)}
                      {" · "}
                      <When iso={item.added_at} relative />
                      {item.note ? ` · ${item.note}` : ""}
                    </span>
                  </span>
                </button>
                {onUnpin && (
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    className="mt-1 mr-1 shrink-0"
                    aria-label={t("Unpin {name}", { name: itemLabel(item) })}
                    onClick={() => void attempt(() => onUnpin(collection.id, ref))}
                  >
                    <X className="size-3.5" aria-hidden />
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </ListDetailPane>
  );
}

export function PinnedCollections({
  collections,
  selectedId,
  onSelect,
  onOpen,
  onUnpin,
  onCreate,
  onRename,
  onDelete,
  canManage = () => false,
  actions,
  memberName = (id) => id,
}: PinnedCollectionsProps) {
  const selected = collections.find((c) => c.id === selectedId) ?? collections[0];

  const list = (
    <div className="flex flex-col">
      {collections.length > 0 && (
        <ListDetailList
          selectedId={selected?.id}
          onSelect={onSelect}
          aria-label={t("Pinned collections")}
        >
          {collections.map((c) => (
            <ListDetailItem
              key={c.id}
              id={c.id}
              leading={<Pin className="size-3.5" aria-hidden />}
              trailing={
                <span className="text-[11px] text-muted-foreground tabular-nums">
                  {c.items.length}
                </span>
              }
            >
              {c.name}
            </ListDetailItem>
          ))}
        </ListDetailList>
      )}
      {onCreate && <NewCollection onCreate={onCreate} />}
    </div>
  );

  const detail = selected ? (
    <CollectionDetail
      key={selected.id}
      collection={selected}
      onOpen={onOpen}
      onUnpin={onUnpin}
      onRename={onRename}
      onDelete={onDelete}
      manage={canManage(selected)}
      actions={actions?.(selected)}
      memberName={memberName}
    />
  ) : (
    <ListDetailEmpty
      title={t("No pinned collections yet")}
      description={t(
        "Pin a block, a term or a feed item while you explore, or start a collection.",
      )}
    />
  );

  return <ListDetail list={list} detail={detail} data-testid="pinned-collections" />;
}
