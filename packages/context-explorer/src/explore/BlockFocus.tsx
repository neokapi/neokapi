// A block's page (Apache-2.0): the block's card with its text in each
// language, drawn from its runs, and each edition's limit, then a shelf for each kind of
// connection: the terms in it, the blocks like it, what was decided on it,
// its previous versions, what sits next to it in its file, and where it is
// shown.

import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Badge, Button, SectionHeading, When, cn } from "@neokapi/ui-primitives";
import { FileText } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { Run } from "@neokapi/kapi-format";
import type { ContextDataSource } from "../source";
import type {
  BlockContent,
  BlockLimit,
  NavItem,
  NeighboursAnswer,
  RelationSubject,
  Shelf,
  SimilarMode,
} from "../types";
import { PaneError, PaneSkeleton } from "../atoms";
import { EditionRuns } from "./EditionRuns";
import { NodeCard } from "./NodeCard";
import { ShelfCard } from "./ShelfCard";
import { shelfOf } from "./model";
import { useSimilar } from "./useNav";

/** Where a block sits in its document: the file, and the key it is marked by there. */
export interface DocumentPlace {
  document: string;
  unit?: string;
}

export interface BlockFocusProps {
  source: ContextDataSource;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  pager?: (relation: string) => (offset: number) => Promise<Shelf>;
  actions?: ReactNode;
  /** Open the block's document at the block. Unset, the page offers no link. */
  onViewInDocument?: (place: DocumentPlace) => void;
  /** Open the document as soon as the page has the block, as a link may ask. */
  openDocument?: boolean;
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

/**
 * One edition's text: its language, its status, and a mark where the text was
 * cut. With runs the text draws formatted (EditionRuns); a cut text, or one
 * from a server that sends no runs, draws as plain text.
 */
function EditionText({
  locale,
  text,
  runs,
  status,
  truncated,
  cap,
  markdown,
  source,
}: {
  locale?: string;
  text: string;
  runs?: Run[];
  status?: string;
  truncated?: boolean;
  cap: number;
  markdown?: boolean;
  source?: boolean;
}) {
  return (
    <div
      className="flex min-w-0 flex-col gap-1 border-t py-2 first:border-t-0"
      data-testid="edition"
    >
      <div className="flex flex-wrap items-center gap-1.5">
        {locale && (
          <Badge variant="outline" className="font-mono font-normal" translate="no">
            {locale}
          </Badge>
        )}
        {source && <span className="text-[11px] text-muted-foreground">{t("Source")}</span>}
        {status && (
          <Badge variant="secondary" className="font-normal">
            {status}
          </Badge>
        )}
      </div>
      {runs?.length && !truncated ? (
        <EditionRuns runs={runs} markdown={markdown} />
      ) : (
        <p className="text-sm whitespace-pre-wrap [overflow-wrap:anywhere]" translate="no">
          {text}
          {truncated && <span aria-hidden>…</span>}
        </p>
      )}
      {truncated && (
        <p className="text-[11px] text-muted-foreground" data-testid="edition-cut">
          {t("Cut at {count, plural, one {# character} other {# characters}}", { count: cap })}
        </p>
      )}
    </div>
  );
}

/** The block's text in its source and each translation it holds. */
function TextShelf({ content, onView }: { content: BlockContent; onView?: () => void }) {
  const markdown = content.markup === "markdown";
  return (
    <section
      className="flex min-w-0 flex-col gap-1 rounded-xl border bg-card p-3"
      data-testid="block-text"
    >
      <div className="flex items-center justify-between gap-2">
        <SectionHeading count={content.targets.length}>{t("Text and translations")}</SectionHeading>
        {onView && (
          <Button
            variant="ghost"
            size="sm"
            className="h-7 gap-1.5 text-xs"
            onClick={onView}
            data-testid="block-view-in-document"
          >
            <FileText className="size-3.5" aria-hidden />
            {t("View in document")}
          </Button>
        )}
      </div>
      <EditionText {...content.source} cap={content.cap} markdown={markdown} source />
      {content.targets.map((target) => (
        <EditionText key={target.locale ?? ""} {...target} cap={content.cap} markdown={markdown} />
      ))}
    </section>
  );
}

/** What an edition's limit allows, as one phrase. */
function allowance(limit: BlockLimit["limit"]): string {
  const parts: string[] = [];
  if (limit.max_chars) {
    parts.push(
      t("{count, plural, one {# character} other {# characters}}", { count: limit.max_chars }),
    );
  }
  if (limit.max_lines) {
    parts.push(t("{count, plural, one {# line} other {# lines}}", { count: limit.max_lines }));
  }
  const guide = limit.guide;
  if (!parts.length && guide?.max_chars) {
    parts.push(
      t("{count, plural, one {# character} other {# characters}} as guidance", {
        count: guide.max_chars,
      }),
    );
  }
  return parts.join(" · ") || t("No hard limit");
}

/** Each edition measured against the limit it is held to, over-limit rows first. */
function LimitsShelf({ limits }: { limits: BlockLimit[] }) {
  const rank = (l: BlockLimit) => (l.over ? 2 : l.over_guidance ? 1 : 0);
  const rows = [...limits].sort((a, b) => rank(b) - rank(a));
  const over = limits.filter((l) => l.over).length;
  return (
    <section
      className="flex min-w-0 flex-col gap-2 rounded-xl border bg-card p-3"
      data-testid="block-limits"
    >
      <SectionHeading count={over > 0 ? `${over}/${limits.length}` : limits.length}>
        {over > 0 ? t("Limits, over") : t("Limits")}
      </SectionHeading>
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead>
            <tr className="text-left text-[11px] text-muted-foreground">
              <th className="py-1.5 pr-3 font-medium">{t("Language")}</th>
              <th className="py-1.5 pr-3 font-medium">{t("Length")}</th>
              <th className="py-1.5 pr-3 font-medium">{t("Allowed")}</th>
              <th className="py-1.5 font-medium">{t("Judgement")}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((l, i) => (
              <tr
                key={`${l.locale ?? "source"}:${i}`}
                className="border-t"
                data-locale={l.locale ?? ""}
              >
                <td className="py-2 pr-3 font-mono text-xs" translate="no">
                  {l.locale || t("Source")}
                </td>
                <td className="py-2 pr-3 tabular-nums">
                  {t("{count, plural, one {# character} other {# characters}}", { count: l.chars })}
                  {l.lines > 1 && (
                    <span className="text-muted-foreground">
                      {" · "}
                      {t("{count, plural, one {# line} other {# lines}}", { count: l.lines })}
                    </span>
                  )}
                </td>
                <td className="py-2 pr-3 text-muted-foreground">{allowance(l.limit)}</td>
                <td className="py-2">
                  {l.over ? (
                    <Badge variant="destructive" data-testid="over-limit">
                      {l.fails ? t("Over the limit, fails") : t("Over the limit")}
                    </Badge>
                  ) : l.over_guidance ? (
                    <Badge variant="warning">{t("Past the guidance")}</Badge>
                  ) : (
                    <span className="text-muted-foreground">{t("Within")}</span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

/** The answers the content memory holds for the block, newest first. Listed, never opened. */
function VersionsShelf({
  shelf,
  loadMore,
}: {
  shelf: Shelf;
  loadMore?: (offset: number) => Promise<Shelf>;
}) {
  return (
    <ShelfCard
      shelf={shelf}
      subject="block"
      title={t("Previous versions")}
      onOpen={() => {}}
      loadMore={loadMore}
      emptyText={t("No earlier answer recorded for this block.")}
    >
      {shelf.items.length > 0 ? (
        <ul className="-mx-1 flex flex-col" data-testid="versions">
          {shelf.items.map((v) => (
            <li key={v.ref.id} className="flex flex-col gap-0.5 rounded-md px-2 py-2">
              <span className="text-sm [overflow-wrap:anywhere]" translate="no">
                {v.target}
              </span>
              <span className="truncate text-[11px] text-muted-foreground">
                <span translate="no">{v.locale}</span>
                {v.at && (
                  <>
                    {" · "}
                    <When iso={v.at} relative />
                  </>
                )}
                {v.text ? ` · ${v.text}` : ""}
              </span>
            </li>
          ))}
        </ul>
      ) : undefined}
    </ShelfCard>
  );
}

export function BlockFocus({
  source,
  answer,
  onOpen,
  pager,
  actions,
  onViewInDocument,
  openDocument,
}: BlockFocusProps) {
  const subject: NavItem = answer.subject;
  const viewDocument =
    onViewInDocument && subject.document
      ? () => onViewInDocument({ document: subject.document!, unit: answer.content?.unit })
      : undefined;
  // A link that asks for the document opens it once, when the block arrives.
  const opened = useRef(false);
  useEffect(() => {
    if (!openDocument || opened.current || !viewDocument) return;
    opened.current = true;
    viewDocument();
  }, [openDocument, viewDocument]);
  const terms = shelfOf(answer.shelves, "uses_term");
  const decided = shelfOf(answer.shelves, "blessed_by");
  const versions = shelfOf(answer.shelves, "previous_versions");
  const over = (answer.limits ?? []).filter((l) => l.over).length;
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
    (answer.limits?.length ?? 0) > 0 && { id: "over", value: over, label: t("over a limit") },
  ].filter((s): s is { id: string; value: number; label: string } => Boolean(s));

  return (
    <div className="flex flex-col gap-4">
      <NodeCard subject={subject} stats={stats} actions={actions} />
      {(answer.content || (answer.limits?.length ?? 0) > 0) && (
        <div className="grid items-start gap-3 @3xl:grid-cols-2">
          {answer.content && <TextShelf content={answer.content} onView={viewDocument} />}
          {answer.limits && answer.limits.length > 0 && <LimitsShelf limits={answer.limits} />}
        </div>
      )}
      <div className="grid items-start gap-3 @2xl:grid-cols-2 @5xl:grid-cols-3">
        {terms && (
          <ShelfCard
            shelf={terms}
            subject="block"
            onOpen={onOpen}
            loadMore={pager?.("uses_term")}
            emptyText={
              terms.empty === "no_terms"
                ? t("No terms in this workspace yet.")
                : t("No terms in this block.")
            }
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
        {versions && <VersionsShelf shelf={versions} loadMore={pager?.("previous_versions")} />}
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
