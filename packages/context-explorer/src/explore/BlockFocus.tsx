// A block's page (Apache-2.0): the block's card, then a shelf for each kind of
// connection: the terms in it, the blocks like it, what was decided on it,
// what sits next to it in its file, and where it is shown.

import { useState } from "react";
import type { ReactNode } from "react";
import { cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { NavItem, NeighboursAnswer, RelationSubject, Shelf, SimilarMode } from "../types";
import { PaneError, PaneSkeleton } from "../atoms";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";
import { shelfOf } from "./model";
import { useSimilar } from "./useNav";

export interface BlockFocusProps {
  source: ContextDataSource;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
}

const MODES: SimilarMode[] = ["point", "wording", "terms"];

function modeLabel(mode: SimilarMode): string {
  switch (mode) {
    case "point":
      return t("Same place and kind");
    case "wording":
      return t("Similar wording");
    case "terms":
      return t("Same terms");
  }
}

/** "More like this": one shelf, three ways a block can be like another. */
function MoreLikeThis({
  source,
  block,
  onOpen,
}: {
  source: ContextDataSource;
  block: string;
  onOpen: (ref: RelationSubject) => void;
}) {
  const [mode, setMode] = useState<SimilarMode>("point");
  const { data, loading, error } = useSimilar(source, block, mode);
  const shelf: Shelf = data?.shelf ?? { relation: "similar", kind: "block", total: 0, items: [] };
  const controls = (
    <div className="flex flex-wrap gap-1" role="group" aria-label={t("Like it by")}>
      {MODES.map((m) => (
        <button
          key={m}
          type="button"
          aria-pressed={m === mode}
          onClick={() => setMode(m)}
          className={cn(
            "h-6 rounded-full border px-2.5 text-[11px] transition-colors",
            m === mode ? "border-foreground/30 bg-muted font-medium" : "hover:bg-muted",
          )}
        >
          {modeLabel(m)}
        </button>
      ))}
    </div>
  );
  return (
    <ShelfCard
      shelf={shelf}
      subject="block"
      title={t("More like this")}
      controls={controls}
      onOpen={onOpen}
      emptyText={t("No block is like this one.")}
    >
      {loading ? <PaneSkeleton rows={3} /> : error ? <PaneError error={error} /> : undefined}
    </ShelfCard>
  );
}

export function BlockFocus({ source, answer, onOpen, pager, actions }: BlockFocusProps) {
  const subject: NavItem = answer.subject;
  const terms = shelfOf(answer.shelves, "uses_term");
  const decided = shelfOf(answer.shelves, "blessed_by");
  const nextTo = shelfOf(answer.shelves, "same_document");
  const collection = shelfOf(answer.shelves, "in_collection");
  const point = shelfOf(answer.shelves, "sits_at");
  // Where a block is shown: the place it sits and the collection that puts it
  // there, on one shelf.
  const shownOn: Shelf | undefined =
    point || collection
      ? {
          relation: "sits_at",
          kind: "point",
          total: (point?.total ?? 0) + (collection?.total ?? 0),
          items: [...(point?.items ?? []), ...(collection?.items ?? [])],
          note: point?.note,
        }
      : undefined;

  const stats = [
    terms && { id: "terms", value: terms.total, label: t("terms") },
    decided && { id: "decided", value: decided.total, label: t("decisions") },
    nextTo && { id: "file", value: nextTo.total, label: t("in the same file") },
  ].filter((s): s is { id: string; value: number; label: string } => Boolean(s));

  return (
    <div className="flex flex-col gap-4">
      <NodeCard subject={subject} stats={stats} actions={actions} />
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        {terms && (
          <ShelfCard
            shelf={terms}
            subject="block"
            onOpen={onOpen}
            loadMore={pager?.("uses_term")}
            emptyText={t("No terms in this block.")}
          />
        )}
        {source.similar && <MoreLikeThis source={source} block={subject.ref.id} onOpen={onOpen} />}
        {decided && (
          <ShelfCard
            shelf={decided}
            subject="block"
            onOpen={onOpen}
            loadMore={pager?.("blessed_by")}
            emptyText={t("Nothing decided on this block yet.")}
          />
        )}
        {nextTo && (
          <ShelfCard
            shelf={nextTo}
            subject="block"
            onOpen={onOpen}
            loadMore={pager?.("same_document")}
          />
        )}
        {shownOn && <ShelfCard shelf={shownOn} subject="block" onOpen={onOpen} />}
      </div>
    </div>
  );
}
