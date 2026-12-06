// A point's page (Apache-2.0): the place's card, its files and its kinds of
// block by size, the collections it holds and the voice profile bound there.

import type { ReactNode } from "react";
import { CoordinateChip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { MapSummary, NeighboursAnswer, RelationSubject, Shelf } from "../types";
import { PaneError, PaneSkeleton } from "../atoms";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";
import { lastSegment, pointAxes, shelfOf } from "./model";
import { useMap } from "./useNav";

export interface PointFocusProps {
  source: ContextDataSource;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
}

/** A zoomed map as a shelf of bars: files open their page, kinds only count. */
function TileShelf({
  title,
  summary,
  loading,
  error,
  onOpen,
}: {
  title: string;
  summary: MapSummary | null | undefined;
  loading: boolean;
  error?: Error;
  onOpen: (ref: RelationSubject) => void;
}) {
  const tiles = summary?.tiles ?? [];
  const largest = tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0);
  const shelf: Shelf = { relation: "tiles", kind: "document", total: tiles.length, items: [] };
  return (
    <ShelfCard shelf={shelf} subject="point" title={title} onOpen={onOpen}>
      {loading ? (
        <PaneSkeleton rows={3} />
      ) : error ? (
        <PaneError error={error} />
      ) : tiles.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">{t("No blocks here yet.")}</p>
      ) : (
        <ul className="flex flex-col gap-1">
          {tiles.slice(0, 12).map((tile) => {
            const isDoc = tile.ref.kind === "document";
            const name = isDoc ? lastSegment(tile.ref.id) : tile.ref.id || t("No kind");
            const body = (
              <>
                <span className="flex items-center justify-between gap-2">
                  <span className="truncate text-sm" title={tile.ref.id}>
                    {name}
                  </span>
                  <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                    {t("{count, plural, one {# block} other {# blocks}}", { count: tile.blocks })}
                  </span>
                </span>
                <span className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <span
                    className="block h-full rounded-full bg-sky-500/70"
                    style={{
                      width: `${Math.max(largest ? (tile.blocks / largest) * 100 : 0, 4)}%`,
                    }}
                  />
                </span>
              </>
            );
            return (
              <li key={`${tile.ref.kind}:${tile.ref.id}`}>
                {isDoc ? (
                  <button
                    type="button"
                    onClick={() => onOpen({ kind: "document", id: tile.ref.id })}
                    className="flex w-full flex-col gap-1 rounded-md px-2 py-1.5 text-left hover:bg-muted"
                  >
                    {body}
                  </button>
                ) : (
                  <div className="flex flex-col gap-1 px-2 py-1.5">{body}</div>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </ShelfCard>
  );
}

export function PointFocus({ source, answer, onOpen, pager, actions }: PointFocusProps) {
  const subject = answer.subject;
  const point = subject.ref.id;
  const files = useMap(source, { point, by: "document" });
  const kinds = useMap(source, { point, by: "kind" });
  const holds = shelfOf(answer.shelves, "holds");
  const binds = shelfOf(answer.shelves, "binds");
  const axes = pointAxes(point);

  const stats = [
    { id: "blocks", value: subject.weight ?? files.data?.blocks ?? 0, label: t("blocks") },
    holds && { id: "collections", value: holds.total, label: t("collections") },
    files.data && { id: "files", value: files.data.tiles.length, label: t("files") },
  ].filter((s): s is { id: string; value: number; label: string } => Boolean(s));

  const title = axes.length ? (
    <div className="flex flex-wrap gap-1.5">
      {axes.map((a) => (
        <CoordinateChip key={a.axis} axis={a.axis} value={a.value} size="md" />
      ))}
    </div>
  ) : (
    <h2 className="text-base font-medium">{subject.ref.label || t("Project default")}</h2>
  );

  return (
    <div className="flex flex-col gap-4">
      <NodeCard subject={subject} title={title} stats={stats} actions={actions} />
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        <TileShelf
          title={t("Files")}
          summary={files.data}
          loading={files.loading}
          error={files.error}
          onOpen={onOpen}
        />
        <TileShelf
          title={t("Kinds of block")}
          summary={kinds.data}
          loading={kinds.loading}
          error={kinds.error}
          onOpen={onOpen}
        />
        {holds && (
          <ShelfCard shelf={holds} subject="point" onOpen={onOpen} loadMore={pager?.("holds")} />
        )}
        {binds && (
          <ShelfCard
            shelf={binds}
            subject="point"
            onOpen={onOpen}
            emptyText={t("No voice profile is bound here.")}
          />
        )}
      </div>
    </div>
  );
}
