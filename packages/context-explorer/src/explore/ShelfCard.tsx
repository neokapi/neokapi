// One shelf of a Focus page (Apache-2.0): a kind of connection, its count and
// a page of what it reaches. Each row opens that node's own page. A shelf
// with more than one page offers the next one in place.

import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { Badge, Button, CoordinateChip, SectionHeading, cn } from "@neokapi/ui-primitives";
import { isBannedStatus } from "@neokapi/concept-ui";
import type { TermStatus } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { NavItem, NodeKind, RelationSubject, Shelf } from "../types";
import { History } from "lucide-react";
import { KIND_ICON, shelfTitle } from "./labels";
import { lastSegment, nodeLabel, pointAxes } from "./model";

export interface ShelfCardProps {
  shelf: Shelf;
  /** The kind of the page's subject, which decides how the relation reads. */
  subject: NodeKind;
  /** Open an item's page. */
  onOpen: (ref: RelationSubject) => void;
  /** The next page of the shelf, from `offset`. Absent when the venue cannot page it. */
  loadMore?: (offset: number) => Promise<Shelf>;
  /** Overrides the shelf's title. */
  title?: string;
  /** Drawn under the title: a shelf's own controls, such as mode chips. */
  controls?: ReactNode;
  /** Drawn in place of the rows, for a shelf with its own body. */
  children?: ReactNode;
  /** What to say when the shelf is empty and carries no note. */
  emptyText?: string;
  className?: string;
}

/** What an item's weight counts on a given shelf, or undefined to hide it. */
function weightPhrase(relation: string, weight: number | undefined): string | undefined {
  if (!weight) return undefined;
  switch (relation) {
    case "uses_term":
    case "used_in":
      return t("{count, plural, one {# use} other {# uses}}", { count: weight });
    case "used_with":
      return t("{count, plural, one {# block together} other {# blocks together}}", {
        count: weight,
      });
    case "similar_wording":
      return t("{count, plural, one {# word in common} other {# words in common}}", {
        count: weight,
      });
    case "same_terms":
      return t("{count, plural, one {# term in common} other {# terms in common}}", {
        count: weight,
      });
    case "holds":
    case "in_collection":
    case "governs":
      return t("{count, plural, one {# block} other {# blocks}}", { count: weight });
    default:
      return undefined;
  }
}

/** One item: its mark, a primary line and a meta line of at most three facts. */
export function ShelfRow({
  item,
  relation,
  onOpen,
}: {
  item: NavItem;
  relation: string;
  onOpen: (ref: RelationSubject) => void;
}) {
  // A previous version is listed on a shelf but is not a node, so it has no kind mark.
  const Icon = KIND_ICON[item.ref.kind] ?? History;
  const facts: string[] = [];
  if (item.ref.kind === "block") {
    if (item.kind) facts.push(item.kind);
    // A file's own blocks and a block's neighbours share its file; it is not repeated.
    if (item.document && relation !== "same_document" && relation !== "holds") {
      facts.push(lastSegment(item.document));
    }
  } else if (item.ref.kind === "decision") {
    if (item.locale) facts.push(item.locale);
    if (item.document) facts.push(lastSegment(item.document));
  } else if (item.ref.kind === "collection" || item.ref.kind === "document") {
    if (item.collection && item.ref.kind === "document") facts.push(item.collection);
  }
  const weight = weightPhrase(relation, item.weight);
  if (weight) facts.push(weight);
  const axes = item.ref.kind === "point" ? pointAxes(item.ref.id) : [];
  const discouraged = item.ref.kind === "concept" && isDiscouraged(item.status);

  return (
    <li>
      <button
        type="button"
        onClick={() => onOpen(item.ref)}
        className="flex w-full min-w-0 items-start gap-2.5 rounded-md px-2 py-2 text-left hover:bg-muted focus-visible:outline-2 focus-visible:outline-ring"
        data-testid="shelf-row"
      >
        <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden />
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          {axes.length > 0 ? (
            <span className="flex flex-wrap gap-1">
              {axes.map((a) => (
                <CoordinateChip key={a.axis} axis={a.axis} value={a.value} />
              ))}
            </span>
          ) : (
            <span
              className={cn(
                "truncate text-sm text-foreground",
                discouraged && "line-through decoration-destructive/60",
              )}
              title={nodeLabel(item)}
            >
              {item.ref.kind === "decision" ? item.status || item.ref.id : nodeLabel(item)}
            </span>
          )}
          {facts.length > 0 && (
            <span className="truncate text-[11px] text-muted-foreground">
              {facts.slice(0, 3).join(" · ")}
            </span>
          )}
        </span>
        {item.ref.kind === "concept" && item.status && (
          <Badge
            variant="outline"
            className={cn("shrink-0 font-normal", discouraged && "text-destructive")}
          >
            {item.status}
          </Badge>
        )}
      </button>
    </li>
  );
}

/** True for a term status a writer must stop using. */
export function isDiscouraged(status: string | undefined): boolean {
  return isBannedStatus((status ?? "") as TermStatus);
}

export function ShelfCard({
  shelf,
  subject,
  onOpen,
  loadMore,
  title,
  controls,
  children,
  emptyText,
  className,
}: ShelfCardProps) {
  const [extra, setExtra] = useState<NavItem[]>([]);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | undefined>(undefined);

  // A new answer for the shelf replaces what was paged in under the old one.
  useEffect(() => {
    setExtra([]);
    setFailed(undefined);
  }, [shelf]);

  const items = [...shelf.items, ...extra];
  const shown = (shelf.offset ?? 0) + items.length;
  const more = loadMore && shown < shelf.total;
  const total = shelf.floor ? `${shelf.total}+` : shelf.total;

  const next = async () => {
    if (!loadMore) return;
    setBusy(true);
    setFailed(undefined);
    try {
      const page = await loadMore(shown);
      setExtra((prev) => [...prev, ...page.items]);
    } catch (err) {
      setFailed(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      className={cn("flex min-w-0 flex-col gap-2 rounded-xl border bg-card p-3", className)}
      data-testid="shelf"
      data-relation={shelf.relation}
    >
      <SectionHeading count={total}>{title ?? shelfTitle(shelf.relation, subject)}</SectionHeading>
      {controls}
      {children ??
        (items.length > 0 ? (
          <ul className="-mx-1 flex flex-col">
            {items.map((item) => (
              <ShelfRow
                key={`${item.ref.kind}:${item.ref.id}`}
                item={item}
                relation={shelf.relation}
                onOpen={onOpen}
              />
            ))}
          </ul>
        ) : (
          <p className="px-1 py-2 text-xs text-muted-foreground">
            {shelf.note || emptyText || t("Nothing here.")}
          </p>
        ))}
      {items.length > 0 && shelf.note && !children && (
        <p className="px-1 text-[11px] text-muted-foreground">{shelf.note}</p>
      )}
      {failed && <p className="px-1 text-[11px] text-destructive">{failed}</p>}
      {more && !children && (
        <Button variant="ghost" size="sm" className="self-start" onClick={next} disabled={busy}>
          {t("Show more")}
        </Button>
      )}
    </section>
  );
}
