// A term's page (Apache-2.0): where the term is used, by surface; the uses
// that break it; the terms it is often used with; the blocks it is in; the
// decisions on those blocks; and who decided the term's rules.

import type { ReactNode } from "react";
import { CoordinateChip, When } from "@neokapi/ui-primitives";
import { useResource } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextDataSource } from "../source";
import type { ScopeTuple } from "../scope";
import { RowText, type TextLink } from "../textLink";
import type {
  NeighboursAnswer,
  OccurrenceRow,
  RelationSubject,
  RelationsAnswer,
  Shelf,
} from "../types";
import { PaneError, PaneSkeleton } from "../atoms";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";
import { bars, lastSegment, pointAxes, shelfOf } from "./model";

export interface TermFocusProps {
  source: ContextDataSource;
  answer: NeighboursAnswer;
  /** Where the page stands, for the relations read. */
  scope: ScopeTuple;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
  /** Draws the link to a text in its document. */
  link: TextLink;
}

/** "Where it's used": one bar per surface, as long as its share of the uses. */
function WhereUsed({ shelf, onOpen }: { shelf: Shelf; onOpen: (ref: RelationSubject) => void }) {
  return (
    <ShelfCard shelf={shelf} subject="concept" onOpen={onOpen}>
      {shelf.items.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">{t("Not used anywhere yet.")}</p>
      ) : (
        <ul className="flex flex-col gap-1.5">
          {bars(shelf.items).map(({ item, share }) => {
            const axes = pointAxes(item.ref.id);
            return (
              <li key={item.ref.id}>
                <button
                  type="button"
                  onClick={() => onOpen(item.ref)}
                  className="flex w-full flex-col gap-1 rounded-md px-2 py-1.5 text-left hover:bg-muted"
                  data-testid="usage-bar"
                >
                  <span className="flex items-center justify-between gap-2">
                    <span className="flex min-w-0 flex-wrap gap-1">
                      {axes.length ? (
                        axes.map((a) => (
                          <CoordinateChip key={a.axis} axis={a.axis} value={a.value} />
                        ))
                      ) : (
                        <span className="text-sm">{item.ref.label || t("Project default")}</span>
                      )}
                    </span>
                    <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                      {t("{count, plural, one {# block} other {# blocks}}", {
                        count: item.weight ?? 0,
                      })}
                    </span>
                  </span>
                  <span className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                    <span
                      className="block h-full rounded-full bg-sky-500/70"
                      style={{ width: `${Math.max(share * 100, 4)}%` }}
                    />
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </ShelfCard>
  );
}

/** "Breaks the term": the uses that reach for a spelling the project discourages. */
function BreaksTheTerm({
  source,
  subject,
  scope,
  link,
}: {
  source: ContextDataSource;
  subject: RelationSubject;
  scope: ScopeTuple;
  link: TextLink;
}) {
  const { data, loading, error } = useResource<RelationsAnswer | null>(
    () => (source.relates ? source.relates(subject, { scope, limit: 50 }) : null),
    [source, subject.kind, subject.id, scope.project, scope.stream],
  );
  const breaks: OccurrenceRow[] = (data?.occurrences ?? []).filter((o) => o.discouraged);
  const shelf: Shelf = { relation: "breaks", kind: "block", total: breaks.length, items: [] };
  return (
    <ShelfCard shelf={shelf} subject="concept" title={t("Breaks the term")} onOpen={() => {}}>
      {loading ? (
        <PaneSkeleton rows={2} />
      ) : error ? (
        <PaneError error={error} />
      ) : breaks.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">
          {t("No use reaches for a discouraged spelling.")}
        </p>
      ) : (
        <ul className="-mx-1 flex flex-col">
          {breaks.slice(0, 8).map((o, i) => (
            <li key={`${o.block_id}:${o.locale}:${i}`}>
              <RowText
                row={o}
                link={link}
                className="flex w-full min-w-0 flex-col gap-0.5 rounded-md px-2 py-2 text-left hover:bg-muted"
                data-testid="breaks-the-term"
              >
                <span className="truncate text-sm">{o.snippet || o.matched}</span>
                <span className="truncate text-[11px] text-muted-foreground">
                  {[o.matched, o.locale, o.document && lastSegment(o.document)]
                    .filter(Boolean)
                    .join(" · ")}
                </span>
              </RowText>
            </li>
          ))}
        </ul>
      )}
    </ShelfCard>
  );
}

/** "Decided by": who proposed, kept, rejected or changed a rule on the term, newest first. */
function DecidedBy({ shelf, onOpen }: { shelf: Shelf; onOpen: (ref: RelationSubject) => void }) {
  return (
    <ShelfCard shelf={shelf} subject="concept" onOpen={onOpen}>
      {shelf.items.length === 0 ? (
        <p className="px-1 py-2 text-xs text-muted-foreground">
          {shelf.note || t("Nobody has decided a rule on this term yet.")}
        </p>
      ) : (
        <ul className="-mx-1 flex flex-col" data-testid="decided-by">
          {shelf.items.map((item, i) => (
            <li key={`${item.ref.id}:${item.at ?? i}`}>
              <button
                type="button"
                onClick={() => onOpen(item.ref)}
                className="flex w-full min-w-0 flex-col gap-0.5 rounded-md px-2 py-2 text-left hover:bg-muted"
              >
                <span className="truncate text-sm">{item.ref.label || item.ref.id}</span>
                <span className="truncate text-[11px] text-muted-foreground">
                  <span translate="no">
                    {[item.kind, item.text, item.status].filter(Boolean).join(" · ")}
                  </span>
                  {item.at && (
                    <>
                      {" · "}
                      <When iso={item.at} relative />
                    </>
                  )}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </ShelfCard>
  );
}

export function TermFocus({ source, answer, scope, onOpen, pager, actions, link }: TermFocusProps) {
  const subject = answer.subject;
  const where = shelfOf(answer.shelves, "sits_at");
  const withIt = shelfOf(answer.shelves, "used_with");
  const usedIn = shelfOf(answer.shelves, "used_in");
  const decided = shelfOf(answer.shelves, "decided");
  const decidedBy = shelfOf(answer.shelves, "decided_by");
  const stats = [
    { id: "blocks", value: usedIn?.total ?? subject.weight ?? 0, label: t("blocks") },
    where && { id: "places", value: where.total, label: t("places") },
  ].filter((s): s is { id: string; value: number; label: string } => Boolean(s));

  return (
    <div className="flex flex-col gap-4">
      <NodeCard subject={subject} stats={stats} actions={actions} />
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        {where && <WhereUsed shelf={where} onOpen={onOpen} />}
        {source.relates && (
          <BreaksTheTerm source={source} subject={subject.ref} scope={scope} link={link} />
        )}
        {withIt && (
          <ShelfCard
            shelf={withIt}
            subject="concept"
            onOpen={onOpen}
            loadMore={pager?.("used_with")}
            emptyText={t("No other term shares a block with it.")}
          />
        )}
        {usedIn && (
          <ShelfCard
            shelf={usedIn}
            subject="concept"
            onOpen={onOpen}
            loadMore={pager?.("used_in")}
          />
        )}
        {decidedBy && <DecidedBy shelf={decidedBy} onOpen={onOpen} />}
        {decided && (
          <ShelfCard
            shelf={decided}
            subject="concept"
            onOpen={onOpen}
            loadMore={pager?.("decided")}
            emptyText={t("Nothing decided on the blocks that use it yet.")}
          />
        )}
      </div>
    </div>
  );
}
