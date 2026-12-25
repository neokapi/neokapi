// Review: everything that waits for the reader, as one queue, and beside it the
// item in its document with what decides it. The filters, the picked project and
// the open item are in the address.

import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import { useNavigate, useRouteContext, useSearch } from "@tanstack/react-router";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
  type InfiniteData,
} from "@tanstack/react-query";
import {
  ApprovePassing,
  ReviewLanguagesDialog,
  pendingTranslationQueryOptions,
  useApi,
  type Answered,
  type ReviewQueueQuery,
} from "@neokapi/ui";
import {
  Button,
  ListDetailEmpty,
  ListDetailPane,
  LoadingSpinner,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@neokapi/ui-primitives";
import {
  QUEUE_KINDS,
  ReviewView,
  queueKey,
  type QueueCounts,
  type QueueEntry,
  type QueueFilter,
  type QueuePage,
  type QueueScope,
} from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import {
  invalidateReviewLanguages,
  projectQueryOptions,
  reviewCountsQueryOptions,
} from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";
import { ReviewEntry } from "./review-entry";
import { ReviewPlanButton } from "./review-plan-panel";
import { changeAddress, entryAt, itemAddress, type ReviewSearch } from "./review-address";

/** How many items one read of the queue answers. */
const PAGE = 50;

type Pages = InfiniteData<QueuePage, string | undefined>;

/** The counts with one item of the queue decided. */
function countsWithout(counts: QueueCounts | undefined, e: QueueEntry): QueueCounts | undefined {
  if (!counts) return counts;
  const less = <T extends { waiting: number }>(x: T): T => ({
    ...x,
    waiting: Math.max(0, x.waiting - 1),
  });
  return {
    kinds: counts.kinds.map((k) => (k.kind === e.kind ? less(k) : k)),
    languages:
      e.kind === "translation"
        ? counts.languages.map((l) => (l.locale === e.locale ? less(l) : l))
        : counts.languages,
  };
}

export function ReviewRoute() {
  const navigate = useNavigate();
  const api = useApi();
  const qc = useQueryClient();
  const search = useSearch({ strict: false }) as ReviewSearch;
  const { projectId, stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const { kind, locale, assigned, document: doc, collection, pinned, written, item, of } = search;

  const { data: project } = useQuery({
    ...projectQueryOptions(api, ws, projectId ?? "", stream),
    enabled: !!projectId,
  });
  useEffect(() => {
    document.title = [t("Review"), project?.name, "Bowrain"].filter(Boolean).join(" · ");
  }, [project?.name]);

  // The parts of a project are asked for with the project.
  const part = projectId ? { document: doc, collection, pinned, written } : {};
  const query: ReviewQueueQuery = {
    project: projectId,
    stream: projectId ? stream : undefined,
    kind,
    locale,
    assigned,
    ...part,
  };
  const queryKey = ["review-queue", ws, query];
  const queue = useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam }) =>
      api.getReviewQueue(ws, { ...query, limit: PAGE, cursor: pageParam }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next,
    staleTime: 15_000,
  });
  const pages = queue.data?.pages;

  // What the reader put off, until the page is opened again: later records
  // nothing.
  const [later, setLater] = useState<ReadonlySet<string>>(() => new Set());
  const [notice, setNotice] = useState<ReactNode>();
  const [following, setFollowing] = useState(false);
  const entries = useMemo(() => {
    if (!pages) return null;
    // A page read after the queue moved can hold an item of the page before.
    const seen = new Set<string>(later);
    return pages
      .flatMap((p) => p.entries)
      .filter((e) => {
        const key = queueKey(e);
        return !seen.has(key) && seen.add(key);
      });
  }, [pages, later]);
  const putOff = pages
    ? pages.flatMap((p) => p.entries).filter((e) => later.has(queueKey(e))).length
    : 0;

  const select = useCallback(
    (e: QueueEntry | undefined) =>
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({
          ...prev,
          item: e && itemAddress(e),
          of: e && !projectId ? e.project : undefined,
        }),
        replace: true,
      }),
    [navigate, projectId],
  );
  const narrow = useCallback(
    (next: Partial<ReviewSearch>) => {
      setNotice(undefined);
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({
          ...prev,
          ...next,
          item: undefined,
          of: undefined,
        }),
      });
    },
    [navigate],
  );

  // The open item: the one the address names, else the first that waits.
  const listed = item && entries?.find((e) => itemAddress(e) === item && (!of || e.project === of));
  const addressed = useMemo(
    () => (item && !listed ? entryAt(item, of ?? projectId, stream) : undefined),
    [item, listed, of, projectId, stream],
  );
  const open = listed || (entries && (addressed ?? entries[0])) || undefined;
  // The address names what is open, so an item that joins the queue above it
  // does not take its place while it is read.
  const unnamed = !!open && itemAddress(open) !== item;
  useEffect(() => {
    if (unnamed) select(open);
  }, [unnamed, open, select]);

  // The queue answers whether an addressed change still waits, and holds all
  // there is to read of a conflict. It lists one kind after another, so one that
  // no page read so far holds can be ahead until a later kind has begun.
  const last = entries?.[entries.length - 1];
  const mayBeAhead =
    (addressed?.kind === "change" || addressed?.kind === "conflict") &&
    (!last || QUEUE_KINDS.indexOf(last.kind) <= QUEUE_KINDS.indexOf(addressed.kind)) &&
    queue.hasNextPage;
  const { fetchNextPage, isFetchingNextPage } = queue;
  const pagesRead = pages?.length;
  // The list asks for the next page as well, and one read answers both.
  const more = useCallback(() => void fetchNextPage({ cancelRefetch: false }), [fetchNextPage]);
  useEffect(() => {
    if (mayBeAhead && !isFetchingNextPage) more();
  }, [mayBeAhead, isFetchingNextPage, pagesRead, more]);

  const next = useMemo(() => {
    if (!entries || !open) return undefined;
    const at = entries.findIndex((e) => queueKey(e) === queueKey(open));
    return entries[at + 1] ?? (at > 0 ? entries[at - 1] : undefined);
  }, [entries, open]);
  // The next translation is read ahead, so a decision draws it at once.
  useEffect(() => {
    if (next?.kind !== "translation" || !next.project) return;
    void qc.prefetchQuery(
      pendingTranslationQueryOptions(api, ws, {
        projectId: next.project,
        stream: next.stream ?? "main",
        blockId: next.block_id ?? "",
        locale: next.locale ?? "",
      }),
    );
  }, [qc, api, ws, next]);

  const answered = (e: QueueEntry, { outcome, message }: Answered) => {
    setNotice(message);
    if (outcome === "moved") {
      void qc.invalidateQueries({ queryKey: ["review-queue", ws] });
      return;
    }
    // A message about the item stays with the queue, and the next item opens.
    select(next);
    if (outcome === "later") {
      setLater((s) => new Set(s).add(queueKey(e)));
      return;
    }
    const gone = queueKey(e);
    qc.setQueryData<Pages>(
      queryKey,
      (held) =>
        held && {
          ...held,
          pages: held.pages.map((p) => ({
            ...p,
            entries: p.entries.filter((x) => queueKey(x) !== gone),
            counts: countsWithout(p.counts, e),
          })),
        },
    );
    qc.setQueryData<QueueCounts>(
      reviewCountsQueryOptions(api, ws, projectId, stream).queryKey,
      (counts) => countsWithout(counts, e),
    );
    // Such an answer can settle or raise other items, and a translation's
    // cannot.
    if (e.kind === "change" || e.kind === "suggestion" || e.kind === "conflict") {
      void qc.invalidateQueries({ queryKey: ["review-queue", ws] });
      void qc.invalidateQueries({ queryKey: ["review-counts", ws] });
    }
  };

  const openChange = (id: string) =>
    void navigate({
      to: "/$workspace/review",
      params: { workspace: ws },
      search: { ...inProject(projectId, stream), item: changeAddress(id) },
    });

  const gone = (
    <ListDetailEmpty
      title={t("This no longer waits.")}
      action={
        entries?.length ? (
          <Button size="sm" variant="outline" onClick={() => select(undefined)}>
            Open the first that does
          </Button>
        ) : undefined
      }
    />
  );

  const scopes: QueueScope[] = [];
  const scope = (key: "document" | "collection" | "pinned", what: string, label: string) =>
    scopes.push({ id: key, what, label, onClear: () => narrow({ [key]: undefined }) });
  if (projectId && doc) scope("document", t("Document"), doc.split("/").pop() || doc);
  if (projectId && collection !== undefined) {
    scope(
      "collection",
      t("Collection"),
      collection === ""
        ? t("No collection")
        : (project?.collections?.find((c) => c.id === collection)?.name ?? t("One collection")),
    );
  }
  if (projectId && pinned) {
    scope("pinned", t("Pinned collection"), pages?.[0]?.pinned?.name ?? t("One pinned collection"));
  }

  const counts = pages?.[0]?.counts;
  const translations = kind === "translation" && !!projectId;
  const filter: QueueFilter = { kind, locale, assigned };
  return (
    <>
      <ReviewView
        entries={entries}
        counts={counts}
        error={queue.isError && !pages ? queue.error : undefined}
        onRetry={() => void queue.refetch()}
        filter={filter}
        onFilter={(f) =>
          narrow({
            ...f,
            // Who wrote it is asked of translations.
            written: f.kind === "translation" ? written : undefined,
          })
        }
        moreFilters={
          translations && (
            <WrittenBy value={written} onChange={(next) => narrow({ written: next })} />
          )
        }
        // Each project has its own languages to choose from.
        onFollow={projectId ? () => setFollowing(true) : undefined}
        scopes={scopes}
        onShowAll={() =>
          narrow({
            kind: undefined,
            locale: undefined,
            assigned: undefined,
            document: undefined,
            collection: undefined,
            pinned: undefined,
            written: undefined,
          })
        }
        selected={open ? queueKey(open) : null}
        onSelect={(key) => {
          setNotice(undefined);
          select(entries?.find((e) => queueKey(e) === key));
        }}
        showProjects={!projectId}
        onMore={queue.hasNextPage ? more : undefined}
        loadingMore={isFetchingNextPage}
        notice={notice}
        later={putOff > 0 ? { count: putOff, onShow: () => setLater(new Set()) } : undefined}
        actions={
          projectId && (
            <div className="flex flex-wrap items-center justify-end gap-2">
              <ReviewPlanButton ws={ws} projectId={projectId} stream={stream ?? "main"} />
              {translations && (
                <ApprovePassing
                  projectId={projectId}
                  scope={{
                    stream,
                    locales: locale ? [locale] : undefined,
                    item: doc,
                    collection,
                    pinned,
                    coauthored: written,
                  }}
                  onApproved={(res) => {
                    setNotice(
                      <Approved
                        count={res.approved}
                        onOpenRuns={
                          res.review_completed
                            ? () =>
                                void navigate({
                                  to: "/$workspace/runs",
                                  params: { workspace: ws },
                                  search: inProject(projectId, stream),
                                })
                            : undefined
                        }
                      />,
                    );
                    select(undefined);
                    void qc.invalidateQueries({ queryKey: ["review-queue", ws] });
                    void qc.invalidateQueries({ queryKey: ["review-counts", ws] });
                  }}
                />
              )}
            </div>
          )
        }
        emptyAction={
          <Button
            size="sm"
            variant="outline"
            onClick={() =>
              void navigate({
                to: "/$workspace",
                params: { workspace: ws },
                search: inProject(projectId, stream),
              })
            }
          >
            Go to Home
          </Button>
        }
        detail={
          open && (
            <ReviewEntry
              // The questions of one project are read once, so their pane stays.
              key={
                open.kind === "suggestion" && !open.term && !open.correction
                  ? "question"
                  : queueKey(open)
              }
              ws={ws}
              entry={open}
              picked={projectId ? { projectId, stream } : undefined}
              waits={!!listed || open !== addressed}
              onAnswered={(answer) => answered(open, answer)}
              onOpenChange={openChange}
              gone={
                mayBeAhead ? (
                  <ListDetailPane>
                    <LoadingSpinner />
                  </ListDetailPane>
                ) : (
                  gone
                )
              }
            />
          )
        }
      />
      {projectId && (
        <ReviewLanguagesDialog
          workspaceSlug={ws}
          projectId={projectId}
          open={following}
          onClose={() => setFollowing(false)}
          onSaved={() => invalidateReviewLanguages(qc, ws, projectId)}
        />
      )}
    </>
  );
}

/** Who wrote the translations that are listed. */
function WrittenBy({
  value,
  onChange,
}: {
  value: ReviewSearch["written"];
  onChange: (next: ReviewSearch["written"]) => void;
}) {
  return (
    <Select
      value={value ?? "anyone"}
      onValueChange={(v) => onChange(v === "agent" || v === "mine" ? v : undefined)}
    >
      <SelectTrigger size="sm" aria-label={t("Written by")} data-slot="review-written">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value="anyone">Written by anyone</SelectItem>
        <SelectItem value="agent">Written by an agent</SelectItem>
        <SelectItem value="mine">Written by an agent for me</SelectItem>
      </SelectContent>
    </Select>
  );
}

/** What approving everything that passes did. */
function Approved({ count, onOpenRuns }: { count: number; onOpenRuns?: () => void }) {
  return (
    <>
      {t("{count, plural, one {# translation approved.} other {# translations approved.}}", {
        count,
      })}
      {onOpenRuns && (
        <>
          {" "}
          <Button size="sm" variant="link" className="h-auto p-0" onClick={onOpenRuns}>
            Follow the run that delivers them
          </Button>
        </>
      )}
    </>
  );
}
