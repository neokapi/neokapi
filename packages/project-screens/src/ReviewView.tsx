// Review: everything that waits for a person's decision, as one queue
// (page-patterns "List and detail"). The kinds are filters over one list, and
// every kind is decided in the pane beside it, in its document.
//
// The view draws the filters, the list and the frame of the pane. The host
// reads the queue, keeps the filter in its address, and draws the selected
// item in `detail`, whose DecisionBar holds the acts.
//
// j and k (and the arrows) move the selection from anywhere on the page. The
// keys of a decision belong to the item's own bar.

import { useEffect, useRef, type ReactNode } from "react";
import { FileDiff, FileText, Languages, Lightbulb, Pencil, X, type LucideIcon } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  ALL_LANGUAGES,
  Button,
  CountToggle,
  EmptyState,
  ErrorNotice,
  ListDetail,
  ListDetailEmpty,
  ListDetailGroup,
  ListDetailItem,
  ListDetailList,
  LocaleLabel,
  PageContainer,
  PageHeader,
  ReviewLanguageSelect,
  SimpleTooltip,
  cn,
  useListNavigation,
} from "@neokapi/ui-primitives";
import { isPageKey, usePageKeys } from "./DecisionBar";
import { LookingAtFiles } from "./NeedsYou";
import {
  entryLine,
  queueKey,
  queueTotal,
  type QueueCounts,
  type QueueEntry,
  type QueueFilter,
  type QueueKind,
} from "./queue";
import { ReviewFiltersShape, ReviewQueueShape } from "./shapes";

const KIND_ICON: Record<QueueKind, LucideIcon> = {
  change: Pencil,
  suggestion: Lightbulb,
  conflict: FileDiff,
  source: FileText,
  translation: Languages,
};

/** What a kind of item is called, for several of them. */
export function queueKindLabel(kind: QueueKind): string {
  switch (kind) {
    case "change":
      return t("Changes", "review queue kind");
    case "suggestion":
      return t("Suggestions", "review queue kind");
    case "conflict":
      return t("Conflicts", "review queue kind");
    case "source":
      return t("Source text", "review queue kind");
    case "translation":
      return t("Translations", "review queue kind");
  }
}

/** Something the queue is narrowed to by the address, which the reader can clear. */
export interface QueueScope {
  id: string;
  /** What it is, for its tooltip: "Document". */
  what: string;
  label: string;
  onClear: () => void;
}

export interface ReviewViewProps {
  /** The items read so far, null while the first page is in flight. */
  entries: readonly QueueEntry[] | null;
  /** What waits, by kind and language. A kind the reader may not decide is absent. */
  counts: QueueCounts | undefined;
  error?: unknown;
  onRetry?: () => void;
  filter: QueueFilter;
  onFilter: (next: QueueFilter) => void;
  /** A filter of the host's own, after the language. */
  moreFilters?: ReactNode;
  /** Suggestions are assigned to people here. False leaves out that filter. */
  assigns?: boolean;
  /** Opens the choice of the languages the reader reviews. */
  onFollow?: () => void;
  /** What else the queue is narrowed to. */
  scopes?: readonly QueueScope[];
  /** Clears the filter and every scope. */
  onShowAll: () => void;
  /** The key of the selected item (queueKey). */
  selected: string | null;
  onSelect: (key: string) => void;
  /** The selected item, drawn with what decides it. */
  detail?: ReactNode;
  /** Name the project of each group: the queue covers several. */
  showProjects?: boolean;
  /** Reads the next page. Absent on the last. */
  onMore?: () => void;
  loadingMore?: boolean;
  /** The first look at the project runs, so an empty list is not the whole of it. */
  looking?: boolean;
  /** An act on the whole list, beside the title. */
  actions?: ReactNode;
  /** What the last act did, in one line, or what the queue could not read. */
  notice?: ReactNode;
  /** The items the reader put off, which the list leaves out until it is asked. */
  later?: { count: number; onShow: () => void };
  /** What is said when nothing waits, for a queue that could not read everything. */
  emptyTitle?: string;
  /** Where the reader goes when nothing waits. */
  emptyAction?: ReactNode;
  /** Take j, k and the arrows, unless the detail holds an open editor (`data-editing`). */
  keyboard?: boolean;
  className?: string;
}

/** How near its end the list reads the next page. */
const READ_AHEAD = 5;

export function ReviewView({
  entries,
  counts,
  error,
  onRetry,
  filter,
  onFilter,
  moreFilters,
  assigns = true,
  onFollow,
  scopes = [],
  onShowAll,
  selected,
  onSelect,
  detail,
  showProjects = false,
  onMore,
  loadingMore = false,
  looking = false,
  actions,
  notice,
  later,
  emptyTitle,
  emptyAction,
  keyboard = true,
  className,
}: ReviewViewProps) {
  const keys = (entries ?? []).map(queueKey);
  const at = selected === null ? -1 : keys.indexOf(selected);

  const nearEnd = !!onMore && !loadingMore && entries !== null && at >= keys.length - READ_AHEAD;
  const more = useRef(onMore);
  more.current = onMore;
  useEffect(() => {
    if (nearEnd) more.current?.();
  }, [nearEnd, keys.length]);

  const root = useRef<HTMLDivElement>(null);
  const nav = useListNavigation({ ids: keys, selectedId: selected, onSelect });
  usePageKeys((e) => {
    // The arrows scroll a pane or move inside a control that has the focus.
    const arrow = e.key === "ArrowDown" || e.key === "ArrowUp";
    if (e.key !== "j" && e.key !== "k" && !(arrow && e.target === document.body)) return;
    // Another item would take the text that is being written.
    if (root.current?.querySelector("[data-editing]")) return;
    if (isPageKey(e) && nav.handleKey(e)) e.preventDefault();
  }, keyboard);

  // A list that opens on an item shows its row. The list itself follows the
  // selection from there.
  const read = entries !== null;
  useEffect(() => {
    if (!read) return;
    root.current
      ?.querySelector('[role="option"][aria-selected="true"]')
      ?.scrollIntoView?.({ block: "nearest" });
  }, [read]);

  const narrowed = !!(filter.kind || filter.locale || filter.assigned || scopes.length > 0);
  const kinds = counts?.kinds ?? [];
  // The filters are there where they narrow something, or to leave one.
  const filters =
    !!counts && (kinds.length > 0 || scopes.length > 0) && (queueTotal(counts) > 0 || narrowed);
  // A kind the reader may not decide has no filter, and an address can still
  // name it.
  const refused = !!filter.kind && !!counts && !kinds.some((k) => k.kind === filter.kind);

  return (
    // Every wording here is content, which a host's session recording masks.
    <div
      ref={root}
      data-slot="review"
      data-sensitive=""
      className={cn("flex h-full min-h-0 flex-col", className)}
    >
      <PageHeader className="mb-0 shrink-0 px-6 pt-5 pb-3" title={t("Review")} actions={actions} />
      {filters && (
        <div
          data-slot="review-filters"
          className="flex shrink-0 items-center gap-1.5 overflow-x-auto px-6 py-1 pb-3 sm:flex-wrap"
        >
          <KindFilters counts={counts} filter={filter} onFilter={onFilter} assigns={assigns} />
          {(counts.languages.length > 1 || filter.locale) && (
            <ReviewLanguageSelect
              size="sm"
              className="ml-2 w-52 shrink-0"
              data-slot="review-language"
              value={filter.locale ?? ALL_LANGUAGES}
              lanes={counts.languages.map((l) => ({ language: l.locale, pending: l.waiting }))}
              allowAll
              allPending={counts.languages.reduce((n, l) => n + l.waiting, 0)}
              onFollow={onFollow}
              onChange={(l) => onFilter({ ...filter, locale: l === ALL_LANGUAGES ? undefined : l })}
            />
          )}
          {moreFilters}
          {scopes.map((s) => (
            <Button
              key={s.id}
              size="sm"
              variant="outline"
              data-slot="review-scope"
              data-scope={s.id}
              title={s.what}
              aria-label={t("Stop showing only {what}: {name}", {
                what: s.what,
                name: s.label,
              })}
              onClick={s.onClear}
              className="max-w-64"
            >
              <span className="truncate" translate="no">
                {s.label}
              </span>
              <X aria-hidden />
            </Button>
          ))}
        </div>
      )}
      {!counts && !error && <ReviewFiltersShape />}
      <div role="status" data-slot="review-notice" className="px-6 text-sm empty:hidden">
        {notice && <div className="pb-3">{notice}</div>}
      </div>
      <div className="min-h-0 flex-1 border-t border-border">
        {error ? (
          <div className="p-6">
            <ErrorNotice error={error} title={t("The queue could not be read")} />
            {onRetry && (
              <Button size="sm" variant="outline" className="mt-3" onClick={onRetry}>
                Try again
              </Button>
            )}
          </div>
        ) : entries === null || (entries.length === 0 && !detail && onMore) ? (
          <ReviewQueueShape />
        ) : entries.length === 0 && !detail && looking ? (
          <div className="p-6">
            <LookingAtFiles />
          </div>
        ) : entries.length === 0 && !detail ? (
          <PageContainer width="narrow" data-slot="review-empty">
            {later && later.count > 0 ? (
              <EmptyState
                title={t("You left the rest for later.")}
                action={<ShowLater {...later} />}
              />
            ) : refused ? (
              <EmptyState
                title={refusedTitle(filter.kind!)}
                description={t("An administrator can give you the permission.")}
                action={<ShowAll onClick={onShowAll} />}
              />
            ) : narrowed ? (
              <EmptyState
                title={t("Nothing waits here.")}
                action={<ShowAll onClick={onShowAll} />}
              />
            ) : (
              <EmptyState title={emptyTitle ?? t("Nothing waits for you.")} action={emptyAction} />
            )}
          </PageContainer>
        ) : (
          <ListDetail
            listWidth={340}
            list={
              <ListDetailList
                selectedId={selected}
                onSelect={onSelect}
                aria-label={t("Waiting for a decision")}
              >
                <QueueRows
                  entries={entries}
                  counts={counts}
                  whole={!filter.assigned && scopes.length === 0}
                  showProjects={showProjects}
                  showLanguage={!filter.locale}
                />
                {onMore && (
                  <Button
                    size="sm"
                    variant="ghost"
                    data-slot="review-more"
                    disabled={loadingMore}
                    onClick={onMore}
                    className="mx-2 mt-1"
                  >
                    {loadingMore ? t("Reading more…") : t("Show more")}
                  </Button>
                )}
                {later && later.count > 0 && <ShowLater {...later} />}
              </ListDetailList>
            }
            detail={
              detail ?? <ListDetailEmpty title={t("Pick an item to read it in its document.")} />
            }
          />
        )}
      </div>
    </div>
  );
}

function ShowAll({ onClick }: { onClick: () => void }) {
  return (
    <Button size="sm" variant="outline" data-slot="review-show-all" onClick={onClick}>
      Show everything that waits
    </Button>
  );
}

function ShowLater({ count, onShow }: { count: number; onShow: () => void }) {
  return (
    <Button size="sm" variant="ghost" data-slot="review-show-later" onClick={onShow}>
      {t("{count, plural, one {Show # left for later} other {Show # left for later}}", { count })}
    </Button>
  );
}

/** Why a kind named in the address shows nothing: the reader may not decide it. */
function refusedTitle(kind: QueueKind): string {
  switch (kind) {
    case "change":
      return t("You can’t decide changes here.");
    case "suggestion":
      return t("You can’t decide suggestions here.");
    case "conflict":
      return t("You can’t decide conflicts here.");
    case "source":
      return t("You can’t decide changes to the source text here.");
    case "translation":
      return t("You can’t review translations here.");
  }
}

/** The kinds as filters, each with what waits, and what is assigned to the reader. */
function KindFilters({
  counts,
  filter,
  onFilter,
  assigns,
}: {
  counts: QueueCounts;
  filter: QueueFilter;
  onFilter: (next: QueueFilter) => void;
  assigns: boolean;
}) {
  // What is assigned to a reader is always a suggestion.
  const kinds = counts.kinds.filter((k) => k.waiting > 0 || k.kind === filter.kind);
  const assignable = assigns && (kinds.some((k) => k.kind === "suggestion") || !!filter.assigned);
  return (
    <div role="group" aria-label={t("Show")} className="flex items-center gap-1.5 sm:flex-wrap">
      <CountToggle
        data-slot="review-kind-all"
        pressed={!filter.kind && !filter.assigned}
        count={queueTotal(counts)}
        onPress={() => onFilter({ ...filter, kind: undefined, assigned: undefined })}
      >
        {t("All", "review queue: every kind")}
      </CountToggle>
      {kinds.map(({ kind, waiting }) => {
        const Icon = KIND_ICON[kind];
        const pressed = filter.kind === kind && !filter.assigned;
        return (
          <CountToggle
            key={kind}
            data-slot={`review-kind-${kind}`}
            pressed={pressed}
            count={waiting}
            onPress={() =>
              onFilter({ ...filter, kind: pressed ? undefined : kind, assigned: undefined })
            }
          >
            <Icon aria-hidden />
            {queueKindLabel(kind)}
          </CountToggle>
        );
      })}
      {assignable && (
        <CountToggle
          data-slot="review-assigned"
          pressed={!!filter.assigned}
          onPress={() =>
            onFilter({
              ...filter,
              kind: undefined,
              assigned: filter.assigned ? undefined : "me",
            })
          }
        >
          {t("Assigned to me")}
        </CountToggle>
      )}
    </div>
  );
}

/** The rows, under a header for each kind and, over several projects, each project. */
function QueueRows({
  entries,
  counts,
  whole,
  showProjects,
  showLanguage,
}: {
  entries: readonly QueueEntry[];
  counts: QueueCounts | undefined;
  /** The counts by kind are the counts of these groups. */
  whole: boolean;
  showProjects: boolean;
  showLanguage: boolean;
}) {
  const groups: { key: string; kind: QueueKind; project?: string; rows: QueueEntry[] }[] = [];
  for (const e of entries) {
    const project = showProjects ? e.project_name : undefined;
    const last = groups[groups.length - 1];
    if (last && last.kind === e.kind && last.project === project) last.rows.push(e);
    else groups.push({ key: queueKey(e), kind: e.kind, project, rows: [e] });
  }
  return groups.map((g) => (
    <ListDetailGroup
      key={g.key}
      label={
        g.project ? (
          <>
            {queueKindLabel(g.kind)} · <span translate="no">{g.project}</span>
          </>
        ) : (
          // Without its project, an item of the whole workspace stands apart.
          [queueKindLabel(g.kind), showProjects && t("Whole workspace")].filter(Boolean).join(" · ")
        )
      }
      count={
        whole && !showProjects
          ? t("{count, number}", "a count beside a filter", {
              count: counts?.kinds.find((k) => k.kind === g.kind)?.waiting ?? g.rows.length,
            })
          : undefined
      }
    >
      {g.rows.map((e) => (
        <QueueRow key={queueKey(e)} entry={e} showLanguage={showLanguage} />
      ))}
    </ListDetailGroup>
  ));
}

function QueueRow({ entry: e, showLanguage }: { entry: QueueEntry; showLanguage: boolean }) {
  const Icon = KIND_ICON[e.kind];
  const who = e.assignee
    ? e.assignee.me
      ? t("Assigned to you")
      : t("Assigned to {name}", { name: e.assignee.name })
    : undefined;
  return (
    <ListDetailItem
      id={queueKey(e)}
      data-slot="review-item"
      data-kind={e.kind}
      data-id={e.id}
      leading={<Icon aria-hidden className="size-3.5" />}
      trailing={
        <>
          {e.assignee && (
            <span
              data-slot="review-assignee"
              title={who}
              className="max-w-24 truncate text-[11px] text-muted-foreground"
            >
              {e.assignee.me ? t("You") : <span translate="no">{e.assignee.name}</span>}
            </span>
          )}
          {e.own ? (
            <span data-slot="review-own" className="text-[11px] text-muted-foreground">
              {t("Yours, with another member", "a change its author cannot approve")}
            </span>
          ) : (
            e.mine &&
            !e.assignee && (
              <SimpleTooltip content={t("You wrote this")}>
                <span data-slot="review-mine" className="text-[11px] text-muted-foreground">
                  {t("Yours", "the reader wrote the item")}
                </span>
              </SimpleTooltip>
            )
          )}
          {showLanguage && e.locale && (
            <LocaleLabel locale={e.locale} compact className="text-[11px]" />
          )}
        </>
      }
    >
      <span translate="no" dir="auto" className="line-clamp-2 whitespace-normal">
        {entryLine(e)}
      </span>
    </ListDetailItem>
  );
}
