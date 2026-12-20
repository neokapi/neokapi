import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { t, useNeokapi } from "@neokapi/i18n-react/runtime";
import { listOf } from "../../project-feed/labels";
import type { PinnedReviewScope } from "@neokapi/context-explorer";
import {
  ALL_LANGUAGES,
  Alert,
  AlertDescription,
  Button,
  ReviewLanguageSelect,
  cn,
} from "@neokapi/ui-primitives";
import { ConfirmDialog } from "../ConfirmDialog";
import { ChangePrompts } from "../editor/ChangePrompts";
import {
  savedTranslation,
  withSavedTranslation,
  decideTranslation,
  decisionOutcome,
  renderedRevision,
  revisionAfter,
  getTargetText,
  isSelfReviewed,
} from "@neokapi/editor";
import { translationOps } from "../../api/contentChanges";
import { blockEdition } from "../blockAdapter";
import { useContentChanges } from "../../hooks/useContentChanges";
import type {
  ApprovePassingResult,
  ProjectInfo,
  ReviewRung,
  TranslationDashboardStats,
  BlockInfo,
  CheckIssue,
  LocaleTranslationStats,
  PendingReviewPage,
} from "../../types/api";
import { useEditorApi } from "../../hooks/useEditorApi";
import { useLocales } from "../../hooks/useLocales";
import { useCallerPermissions } from "../../hooks/useCallerPermissions";
import { useWorkspace } from "../../context/WorkspaceContext";
import { ErrorNotice } from "../../errors";
import { type TargetSaveResult } from "../TargetEditor";
import { ArrowLeft, Rocket, CircleCheck, Sparkles, RefreshCw } from "../icons";
import { ReviewQueueList } from "./ReviewQueueList";
import { FocusedReviewer, type ReviewerCompliance } from "./FocusedReviewer";
import { MarkSourceTermDialog } from "./MarkSourceTermDialog";
import { SuggestVoiceRuleDialog } from "./SuggestVoiceRuleDialog";
import { ProposeSourceChangeDialog } from "./ProposeSourceChangeDialog";
import { SourceProposalsDialog } from "./SourceProposalsDialog";
import { useSourceProposals } from "../../hooks/useSourceProposalsApi";
import {
  entryKey,
  filterEntries,
  isPendingReview,
  approvePassingCount,
  approvePassingScope,
  queueCounts,
  VERDICT_LABELS,
  type ReviewEntry,
  type ReviewGroupBy,
  type ReviewQueueFilter,
  type ReviewQueueVerdict,
} from "./reviewQueue";

export interface ReviewSessionProps {
  project: ProjectInfo;
  /** The project's translation dashboard stats (source of pending counts). */
  dashboardStats: TranslationDashboardStats;
  /** The active stream/ref. */
  stream: string;
  /**
   * Filter the session opens on — how a collection carries into review from the
   * project overview. The reviewer can clear it like any other filter.
   *
   * The collection scope is applied by the server, so the queue loaded is the
   * collection's queue and its reported total is the collection's total. The
   * item and locale filters narrow the loaded slice in place.
   */
  initialFilter?: ReviewQueueFilter;
  /** Open the source proposals when the session opens. */
  initialShowProposals?: boolean;
  /** Navigate to the delivery dashboard (completion CTA + delivery link). */
  onOpenDelivery?: () => void;
  /** Navigate to the runs page (watch the delivering run). */
  onOpenRuns?: () => void;
  /** Navigate to a governance change-set (governed term marks open one). */
  onOpenChangeset?: (changesetId: string) => void;
  /** Optional back affordance in the header. */
  onBack?: () => void;
}

/** One (item, locale) scope that may hold pending-review blocks. */
interface ReviewScope {
  itemId: string;
  itemName: string;
  format?: string;
  locale: string;
  /** Dashboard says this scope has error-severity findings → run the checks for it. */
  failing: boolean;
}

const scopeKey = (s: { itemName: string; locale: string }) => `${s.itemName}::${s.locale}`;

/** How many pending entries one page of the queue carries. */
const QUEUE_PAGE_SIZE = 200;

/**
 * How many pending entries one session loads. The header reports the server's
 * total, so a queue larger than this is named in full and worked a slice at a
 * time — emptying the slice refetches the next one.
 */
const QUEUE_MAX_ENTRIES = 1000;

/** One page of the queue, plus the size of the queue it came from. */
interface QueueLoad {
  entries: ReviewEntry[];
  total: number;
  /** The pinned collection's block set, when the queue is narrowed to one. */
  pinned?: PinnedReviewScope;
  /** The queue by co-authorship, from a server that counts it. */
  counts?: PendingReviewPage["counts"];
}

/**
 * Derive the (item, locale) scopes that may hold pending-review blocks from the
 * dashboard stats — a scope is a candidate when it has translated blocks not
 * yet approved, or any failing check. `isPendingReview` is the authoritative
 * per-block filter once the blocks are fetched.
 */
function scopesFromStats(stats: TranslationDashboardStats, targetLocales: string[]): ReviewScope[] {
  const targets = new Set(targetLocales);
  const scopes: ReviewScope[] = [];
  for (const item of stats.item_stats) {
    for (const ls of item.locales) {
      if (!targets.has(ls.locale)) continue;
      const approved = ls.approved_blocks ?? 0;
      const failing = (ls.failing_checks ?? 0) > 0;
      if (ls.translated_blocks > approved || failing) {
        scopes.push({
          itemId: item.item_id,
          itemName: item.item_name,
          format: item.format,
          locale: ls.locale,
          failing,
        });
      }
    }
  }
  return scopes;
}

/**
 * Name the bars a bulk pass's skipped blocks missed, in the server's own
 * counts. "Skipped for failing checks, terminology, or the brand bar" named all
 * three every time and therefore none of them; the response now attributes each
 * skip to exactly one.
 */
function skipReasons(result: ApprovePassingResult, locale: string): string {
  const parts: string[] = [];
  const count = (n: number | undefined) => n ?? 0;
  if (result.skipped_failing_checks) {
    parts.push(
      t("{count, plural, one {# with failing checks} other {# with failing checks}}", {
        count: count(result.skipped_failing_checks),
      }),
    );
  }
  if (result.skipped_term_violations) {
    parts.push(
      t("{count, plural, one {# with terminology breaks} other {# with terminology breaks}}", {
        count: count(result.skipped_term_violations),
      }),
    );
  }
  if (result.skipped_terms_not_checked) {
    parts.push(
      t(
        "{count, plural, one {# with terminology not checked} other {# with terminology not checked}}",
        { count: count(result.skipped_terms_not_checked) },
      ),
    );
  }
  if (result.skipped_below_voice_bar) {
    parts.push(
      t("{count, plural, one {# below the voice bar} other {# below the voice bar}}", {
        count: count(result.skipped_below_voice_bar),
      }),
    );
  }
  if (result.skipped_voice_not_checked) {
    parts.push(
      t("{count, plural, one {# with voice not checked} other {# with voice not checked}}", {
        count: count(result.skipped_voice_not_checked),
      }),
    );
  }
  if (result.skipped_self_authored) {
    parts.push(
      t("{count, plural, one {# written by you} other {# written by you}}", {
        count: count(result.skipped_self_authored),
      }),
    );
  }
  return parts.length > 0 ? listOf(parts, locale) : t("no reason given");
}

/** Resolve the bound voice profile from the active stream, if any. */
function resolveVoiceProfile(project: ProjectInfo, stream: string): string | undefined {
  const s = project.streams?.find((x) => x.name === stream);
  return s?.properties?.voice_profile_id || project.properties?.voice_profile_id || undefined;
}

/** Per-locale compliance context for the reviewer header, from the dashboard. */
function complianceForLocale(
  stats: TranslationDashboardStats,
  locale: string,
): ReviewerCompliance | undefined {
  const ls: LocaleTranslationStats | undefined = stats.locale_stats.find(
    (l) => l.locale === locale,
  );
  if (!ls || ls.compliance_basis == null) return undefined;
  // A locale where no block has a verdict has no rate, and still has counts to show.
  if (ls.compliance_rate == null && !ls.not_checked_blocks && !ls.not_governed_blocks) {
    return undefined;
  }
  return {
    rate: ls.compliance_rate ?? undefined,
    basis: ls.compliance_basis,
    compliantBlocks: ls.compliant_blocks,
    translatedBlocks: ls.translated_blocks,
    notCheckedBlocks: ls.not_checked_blocks,
    notGovernedBlocks: ls.not_governed_blocks,
  };
}

/**
 * ReviewSession is the governed review experience: one focused flow that walks
 * every pending block across a project's items and locales. The left rail is
 * the grouped/filterable queue; the right pane is the bidirectional focused
 * reviewer; the header carries live counts, filters, and the solo-founder
 * "Approve all passing" fast path. It is keyboard-first (j/k move, a approve,
 * r reject, e edit) and, when the queue empties, reflects the server's
 * auto-continue to delivery rather than dead-ending.
 */
export function ReviewSession({
  project,
  dashboardStats,
  stream,
  initialFilter,
  initialShowProposals,
  onOpenDelivery,
  onOpenRuns,
  onOpenChangeset,
  onBack,
}: ReviewSessionProps) {
  const api = useEditorApi();
  const { locale } = useNeokapi();
  const changes = useContentChanges(project.id);
  const { getDisplayName } = useLocales();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  // Approving is the `review` permission, per language, so a translator gets a
  // disabled button rather than a 403 on click.
  const { can } = useCallerPermissions(project.id);
  const sourceLocale = project.default_source_language;
  const voiceProfileId = useMemo(() => resolveVoiceProfile(project, stream), [project, stream]);

  const targetLocales = useMemo(() => project.target_languages ?? [], [project.target_languages]);

  const scopes = useMemo(
    () => scopesFromStats(dashboardStats, targetLocales),
    [dashboardStats, targetLocales],
  );

  // Item metadata for the entries the server hands back — the dashboard names
  // the id and format a queue row is grouped by. The collection is NOT read
  // from here: the queue payload carries it, from the same join the server's
  // collection filter tests, so a row can never be filed under a collection the
  // filter would not have selected it for.
  const itemMeta = useMemo(() => {
    const m = new Map<string, { itemId: string; format?: string }>();
    for (const item of dashboardStats.item_stats) {
      m.set(item.item_name, { itemId: item.item_id, format: item.format });
    }
    return m;
  }, [dashboardStats]);

  // The (item, locale) scopes the dashboard reports error-severity findings
  // for — the only ones worth a check request.
  const failingScopes = useMemo(
    () => new Set(scopes.filter((s) => s.failing).map(scopeKey)),
    [scopes],
  );

  const [filter, setFilter] = useState<ReviewQueueFilter>(initialFilter ?? {});
  // The collection the queue is loaded for. It is a query scope, not a view
  // filter: the server pages that collection's queue and reports its total, so
  // a collection larger than the session's slice is worked a slice at a time
  // instead of being sieved out of the project's first thousand entries.
  const collectionScope = filter.collectionId;
  // A pinned collection is a query scope of the same kind: the server pages
  // the queue of the collection's blocks.
  const pinnedScope = filter.pinned;
  // Who wrote the translations is a query scope too: the server narrows the
  // queue to co-authored work, or to the reviewer's own directed work.
  const coauthoredScope = filter.coauthored;

  // The queue comes from the server's pending-review pages — one indexed
  // query, not a blocks fetch per item (978 items once meant minutes of
  // "gathering"). Both passes are bounded: the pages stop at the session's
  // slice, and the checks run only for the flagged scopes the slice actually holds.
  const buildQueue = useCallback(async (): Promise<QueueLoad> => {
    const loaded: (Omit<ReviewEntry, "id" | "itemId" | "format" | "issues"> & {
      itemName: string;
    })[] = [];
    const seen = new Set<string>();
    let total = 0;
    let pinned: PinnedReviewScope | undefined;
    let counts: PendingReviewPage["counts"];
    for (let offset = 0; offset < QUEUE_MAX_ENTRIES; offset += QUEUE_PAGE_SIZE) {
      const page = await api
        .getPendingReview(project.id, {
          locales: targetLocales,
          collectionId: collectionScope,
          pinned: pinnedScope,
          coauthored: coauthoredScope,
          limit: QUEUE_PAGE_SIZE,
          offset,
        })
        .catch(() => null);
      if (!page) break;
      total = page.total;
      pinned = page.pinned ?? pinned;
      counts = page.counts ?? counts;
      const pageEntries = page.entries ?? [];
      for (const e of pageEntries) {
        const key = `${e.item_name}::${e.block_id}::${e.locale}`;
        if (!e.block || seen.has(key)) continue;
        seen.add(key);
        loaded.push({
          itemName: e.item_name,
          locale: e.locale,
          collectionId: e.collection_id ?? "",
          block: e.block,
          // The bars beyond the checks, as the server judges them. Absent fields mean
          // "not applied", never "cleared".
          termCompliance: e.term_compliance ?? "",
          voiceScore: e.voice_score,
          voiceBar: e.voice_bar,
          preReview: e.pre_review,
          selfReview: e.self_review,
        });
      }
      if (pageEntries.length < QUEUE_PAGE_SIZE || offset + pageEntries.length >= page.total) break;
    }

    const checkScopes = new Set(
      loaded.map((e) => scopeKey(e)).filter((key) => failingScopes.has(key)),
    );
    const checksByScope = new Map<string, Map<string, CheckIssue[]>>();
    await Promise.all(
      [...checkScopes].map(async (key) => {
        const [itemName, locale] = key.split("::");
        const results = await api.runFileCheck(project.id, itemName, locale).catch(() => []);
        checksByScope.set(key, new Map((results ?? []).map((r) => [r.blockId, r.issues])));
      }),
    );

    const entries: ReviewEntry[] = [];
    for (const e of loaded) {
      if (!isPendingReview(e.block, e.locale)) continue;
      const meta = itemMeta.get(e.itemName);
      const itemId = meta?.itemId ?? e.itemName;
      entries.push({
        id: entryKey(itemId, e.block.id, e.locale),
        itemId,
        itemName: e.itemName,
        format: meta?.format,
        collectionId: e.collectionId,
        locale: e.locale,
        block: e.block,
        issues: checksByScope.get(scopeKey(e))?.get(e.block.id) ?? [],
        termCompliance: e.termCompliance,
        voiceScore: e.voiceScore,
        voiceBar: e.voiceBar,
        preReview: e.preReview,
        selfReview: e.selfReview,
      });
    }
    return { entries, total: Math.max(total, entries.length), pinned, counts };
  }, [
    api,
    project.id,
    targetLocales,
    collectionScope,
    pinnedScope,
    coauthoredScope,
    failingScopes,
    itemMeta,
  ]);

  const {
    data,
    isLoading,
    error: loadError,
    refetch,
    isFetching,
  } = useQuery({
    // The collection scope keys the query: clearing or changing it loads a
    // different queue from the server rather than re-sieving the loaded one.
    queryKey: [
      "review-session",
      ws,
      project.id,
      stream,
      scopes.length,
      collectionScope ?? null,
      pinnedScope ?? null,
      coauthoredScope ?? null,
    ],
    queryFn: buildQueue,
    staleTime: 15_000,
  });

  // Local mirror of the queue so approve/reject/edit apply optimistically, and
  // the server's queue size beside it — the loaded slice may be smaller.
  const [entries, setEntries] = useState<ReviewEntry[]>([]);
  const [pendingTotal, setPendingTotal] = useState(0);
  // One refill per emptied slice: a queue whose reported total never matches a
  // page must not spin the session in refetches.
  const sliceRefillRef = useRef(false);
  useEffect(() => {
    if (data) {
      setEntries(data.entries);
      setPendingTotal(data.total);
      if (data.entries.length > 0) sliceRefillRef.current = false;
    }
  }, [data]);
  // Read the queue again and show what it holds. A queue that reads as it did
  // before leaves `data` the same object, so the effect above does not bring
  // back an entry an action took out of the local mirror.
  const resync = useCallback(async () => {
    const { data: fresh } = await refetch();
    if (!fresh) return;
    setEntries(fresh.entries);
    setPendingTotal(fresh.total);
  }, [refetch]);

  const [groupBy, setGroupBy] = useState<ReviewGroupBy>("item");
  const [currentIndex, setCurrentIndex] = useState(0);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [recheckingId, setRecheckingId] = useState<string | null>(null);
  const [message, setMessage] = useState<string | null>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [delivering, setDelivering] = useState(false);
  const actedRef = useRef(false);

  // Dialog state for the source-side affordances.
  const [markTermText, setMarkTermText] = useState<string | null>(null);
  const [voiceRule, setVoiceRule] = useState<{ original: string; blockId?: string } | null>(null);
  // Back-to-source review (RV-F): the block whose source is being proposed for a
  // change, and whether the source-owner review surface is open.
  const [proposeSource, setProposeSource] = useState<{
    text: string;
    blockId: string;
    itemName: string;
    locale: string;
  } | null>(null);
  const [showProposals, setShowProposals] = useState(initialShowProposals ?? false);
  const { data: openProposals = [] } = useSourceProposals(project.id);
  const localeCount = project.target_languages?.length ?? 0;

  // The queue by co-authorship. The counts do not depend on the filter, so
  // the last ones read stay on the pills while another filter's queue loads.
  const [coCounts, setCoCounts] = useState<PendingReviewPage["counts"]>();
  useEffect(() => {
    if (data?.counts) setCoCounts(data.counts);
  }, [data?.counts]);
  const visible = useMemo(() => filterEntries(entries, filter), [entries, filter]);
  const counts = useMemo(() => queueCounts(entries), [entries]);
  // What "Approve all passing" will take: the passing entries the reviewer
  // can see, under every filter (approvePassingCount). The queue payload
  // carries all three bars the server applies (check findings, the
  // terminology verdict, and the voice score against its profile's bar), so
  // this is the count, not an upper bound on it. The response still reports
  // the split that happened: the queue is a snapshot, and a re-check in
  // between can move a block.
  const passing = useMemo(() => approvePassingCount(filter, entries), [entries, filter]);

  // "Approve all passing" spans every language the caller may review, so the
  // button asks whether any of the queue's languages is one of them.
  const canApproveAny = useMemo(() => {
    const locales = filter.locale ? [filter.locale] : [...new Set(entries.map((e) => e.locale))];
    return locales.length === 0 || locales.some((l) => can("review", l));
  }, [entries, filter.locale, can]);

  // Clamp the cursor whenever the visible list shrinks (filter change, removal).
  useEffect(() => {
    setCurrentIndex((i) => (visible.length === 0 ? 0 : Math.min(i, visible.length - 1)));
  }, [visible.length]);

  const current = visible[currentIndex] ?? null;

  const move = useCallback(
    (delta: number) => {
      setEditing(false);
      setCurrentIndex((i) => Math.min(Math.max(i + delta, 0), Math.max(visible.length - 1, 0)));
    },
    [visible.length],
  );

  const selectId = useCallback(
    (id: string) => {
      const idx = visible.findIndex((e) => e.id === id);
      if (idx >= 0) {
        setEditing(false);
        setCurrentIndex(idx);
      }
    },
    [visible],
  );

  // Approve / reject: optimistic removal (the next pending block slides into
  // place → "advance"); on failure, read the queue again to resync with server truth.
  const decide = useCallback(
    async (entry: ReviewEntry, reviewed: boolean, rung?: ReviewRung) => {
      if (busy) return;
      setBusy(true);
      setActionError(null);
      setEditing(false);
      actedRef.current = true;
      setEntries((prev) => prev.filter((e) => e.id !== entry.id));
      setPendingTotal((t) => Math.max(0, t - 1));
      // A rejection sends the translation back to draft, so it re-enters the
      // work queue. The decision binds to the wording the reviewer read: a
      // translation someone changed since is held for the stale prompt before
      // anything is recorded.
      const outcome = decisionOutcome(reviewed, reviewed ? rung : "draft");
      const fail = (e: unknown) => {
        // The approval is recorded as the reviewer's self-review of work they
        // directed: the entry leaves this queue and waits for another member.
        if (isSelfReviewed(e)) {
          setMessage("Recorded as your self-review. Another member approves it next.");
        } else {
          setActionError(e);
        }
        void resync();
      };
      try {
        await changes.sender.send(
          [
            decideTranslation(
              entry.itemName,
              entry.block,
              entry.locale,
              outcome,
              renderedRevision(entry.block, entry.locale),
            ),
          ],
          {
            context: { action: outcome, locale: entry.locale },
            // Kept: the entry comes back with the translation as it stands.
            onKept: () => void resync(),
            onRefused: fail,
          },
        );
      } catch (e) {
        fail(e);
      } finally {
        setBusy(false);
      }
    },
    [changes, busy, resync],
  );

  const approve = useCallback(() => {
    if (current) void decide(current, true);
  }, [current, decide]);
  const reject = useCallback(() => {
    if (current) void decide(current, false);
  }, [current, decide]);

  // Re-check a single block after an edit (or on demand), refreshing its
  // findings in place.
  const recheck = useCallback(
    async (entry: ReviewEntry) => {
      setRecheckingId(entry.id);
      try {
        const issues = await api.runCheck(project.id, entry.block.id, entry.locale);
        setEntries((prev) => prev.map((e) => (e.id === entry.id ? { ...e, issues } : e)));
      } catch {
        // Non-fatal: leave the prior findings.
      } finally {
        setRecheckingId(null);
      }
    },
    [api, project.id],
  );

  // Promote a marked source entity to a terms store concept (RV-F piece 3). The
  // resulting concept.created flows into the governed terminology re-check.
  const promoteEntity = useCallback(
    async (entry: ReviewEntry, entityKey: string) => {
      try {
        await api.promoteEntityToConcept(project.id, entry.itemName, entry.block.id, entityKey);
        setMessage("Promoted to a terms store concept.");
      } catch (e) {
        setActionError(e);
      }
    },
    [api, project.id],
  );

  // Persist an inline edit and carry the saved block into the entry.
  //
  // The block is RE-READ rather than rebuilt: what a write leaves behind is the
  // server's decision (a content change invalidates a review decision and
  // demotes to translated, plus whatever else the write recomputed), and the
  // client predicting it means a second copy of that rule which can disagree.
  //
  // The local reconstruction stays as the fallback, because the read is not
  // part of the save: a save that succeeded must not be reported as failed
  // because the follow-up GET did not land \u2014 offline, or against a server that
  // predates the single-block route.
  const saveEdit = useCallback(
    async (entry: ReviewEntry, result: TargetSaveResult) => {
      setBusy(true);
      setActionError(null);
      try {
        const content = savedTranslation(result);
        // A held change leaves the editor open on the reviewer's wording until
        // they answer the prompt.
        await changes.sender.send(
          translationOps(entry.itemName, entry.block, entry.locale, {
            runs: content.runs,
            edits: result.edits,
          }),
          {
            context: {
              action: "save",
              locale: entry.locale,
              mine: content.mine,
              mineStructures: content.mineStructures,
              codes: blockEdition(entry.block, entry.locale).content.codes,
            },
            onApplied: async (res) => {
              setEditing(false);
              let saved: BlockInfo;
              try {
                saved = await api.getBlock(project.id, entry.block.id);
              } catch {
                saved = withSavedTranslation(
                  entry.block,
                  entry.locale,
                  content,
                  revisionAfter(res),
                );
              }
              setEntries((prev) =>
                prev.map((e) => (e.id === entry.id ? { ...e, block: saved } : e)),
              );
              void recheck({ ...entry, block: saved });
            },
            // The reviewer kept the translation someone else saved: the entry
            // shows it as it stands.
            onKept: async () => {
              setEditing(false);
              const fresh = await api.getBlock(project.id, entry.block.id).catch(() => null);
              if (fresh) {
                setEntries((prev) =>
                  prev.map((e) => (e.id === entry.id ? { ...e, block: fresh } : e)),
                );
              } else {
                void refetch();
              }
            },
            onRefused: setActionError,
          },
        );
      } catch (e) {
        setActionError(e);
      } finally {
        setBusy(false);
      }
    },
    [api, changes, project.id, recheck, refetch],
  );

  // Bulk "Approve all passing": server promotes every pending block passing
  // checks + the compliance bar. review_completed → the queue emptied and
  // delivery kicked off.
  const [confirmBulk, setConfirmBulk] = useState(false);
  const runBulkApprove = useCallback(async () => {
    setConfirmBulk(false);
    setBusy(true);
    actedRef.current = true;
    try {
      // The pass is held to every filter the queue shows, so it approves
      // only what the reviewer is looking at (approvePassingScope).
      const result = await api.approvePassing(project.id, approvePassingScope(filter, entries));
      setMessage(
        result.skipped > 0
          ? t(
              "{count, plural, one {Approved # block} other {Approved # blocks}} · {skipped} skipped ({reasons})",
              {
                count: result.approved,
                skipped: result.skipped,
                reasons: skipReasons(result, locale),
              },
            )
          : t("{count, plural, one {Approved # block} other {Approved # blocks}}", {
              count: result.approved,
            }),
      );
      if (result.review_completed) setDelivering(true);
      await refetch();
    } catch (e) {
      setActionError(e);
    } finally {
      setBusy(false);
    }
  }, [api, project.id, filter, entries, refetch, locale]);

  // Auto-continue: when an action empties the loaded slice, either pull the
  // next one or — with nothing left pending anywhere — reflect the server's
  // completing run + delivery rather than dead-ending.
  useEffect(() => {
    if (isLoading || isFetching || entries.length > 0 || !actedRef.current) return;
    if (pendingTotal > 0 && !sliceRefillRef.current) {
      sliceRefillRef.current = true;
      void refetch();
      return;
    }
    setDelivering(true);
  }, [entries.length, isLoading, isFetching, pendingTotal, refetch]);

  // Keyboard model: j/k (or ↓/↑) move, a approve, r reject, e edit.
  // Suppressed while editing or when focus is in a field, so typing is never
  // intercepted.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (editing || busy) return;
      const el = e.target as HTMLElement | null;
      const tag = el?.tagName;
      if (tag === "INPUT" || tag === "TEXTAREA" || el?.isContentEditable) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      switch (e.key) {
        case "j":
        case "ArrowDown":
          e.preventDefault();
          move(1);
          break;
        case "k":
        case "ArrowUp":
          e.preventDefault();
          move(-1);
          break;
        case "a":
          e.preventDefault();
          approve();
          break;
        case "r":
          e.preventDefault();
          reject();
          break;
        case "e":
          if (current) {
            e.preventDefault();
            setEditing(true);
          }
          break;
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [editing, busy, move, approve, reject, current]);

  // The context the current unit is decided in. It is fetched for the unit
  // under the cursor rather than carried on every queue row: a page of the
  // queue already holds a full block payload each, and the neighbours, the
  // memory lookup and the term lookup are per-block work. Moving j/k re-asks
  // for one block; the query cache holds what has already been read, so moving
  // back is free.
  const { data: reviewContext = null, isFetching: contextLoading } = useQuery({
    queryKey: [
      "review-context",
      ws,
      project.id,
      stream,
      current?.itemName ?? "",
      current?.block.id ?? "",
      current?.locale ?? "",
    ],
    queryFn: () =>
      current
        ? api.getReviewContext(project.id, current.itemName, current.block.id, current.locale)
        : Promise.resolve(null),
    enabled: current != null,
    staleTime: 30_000,
  });

  const localeName = useCallback((code: string) => getDisplayName(code), [getDisplayName]);

  // ── Filter controls (one language selector, verdict pills, item select) ───
  //
  // One list holds every language the queue can be read in, the source among
  // them: choosing a target narrows the queue to it, and choosing the source
  // opens the proposals waiting on the source text. Each entry carries what it
  // is waiting on, so the choice is made on the counts rather than after it.
  const languageLanes = useMemo(() => {
    const pending = counts.byLocale;
    return [
      { language: sourceLocale, source: true, pending: openProposals.length },
      ...targetLocales
        .filter((l) => l !== sourceLocale)
        .map((language) => ({ language, pending: pending[language] ?? 0 })),
    ];
  }, [sourceLocale, targetLocales, counts.byLocale, openProposals.length]);

  const languageValue = filter.locale ?? ALL_LANGUAGES;
  const chooseLanguage = useCallback(
    (next: string) => {
      // The source has no queue of its own; what waits on it are the open
      // source proposals, so choosing it opens them and leaves the queue as
      // the reviewer had it.
      if (next === sourceLocale) {
        setShowProposals(true);
        return;
      }
      setFilter((f) => ({ ...f, locale: next === ALL_LANGUAGES ? undefined : next }));
    },
    [sourceLocale],
  );
  // The dashboard's rollups name the collection a scope filter came in with;
  // the empty id is the collection-less bucket, which has no name of its own.
  const collectionFilterName =
    filter.collectionId === ""
      ? "In no collection"
      : (dashboardStats.collection_stats.find((c) => c.collection_id === filter.collectionId)
          ?.collection_name ?? filter.collectionId);
  const verdictFilters: { value: ReviewQueueVerdict; label: string; count: number }[] = [
    { value: "failing", label: VERDICT_LABELS.failing, count: counts.failing },
    { value: "not_checked", label: VERDICT_LABELS.not_checked, count: counts.notChecked },
    { value: "passing", label: VERDICT_LABELS.passing, count: counts.passing },
  ];

  // ── Render ────────────────────────────────────────────────────────────────
  if (isLoading) {
    return (
      <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
        <RefreshCw className="mr-2 h-4 w-4 animate-spin" /> Gathering pending review…
      </div>
    );
  }

  if (loadError) {
    return (
      <div className="p-6">
        <ErrorNotice
          error={loadError}
          title="Couldn't load the review queue"
          variant="inline"
          onRetry={() => void refetch()}
        />
      </div>
    );
  }

  const allClear = entries.length === 0;

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="review-session">
      {/* Header: title, live counts, filters, bulk approve */}
      <div
        className="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2.5"
        data-slot="review-session-header"
      >
        {onBack && (
          <button
            onClick={onBack}
            className="flex items-center gap-1 text-xs text-muted-foreground hover:text-foreground"
            data-testid="review-back"
          >
            <ArrowLeft className="h-3.5 w-3.5" /> {project.name}
          </button>
        )}
        <span className="text-base font-semibold">Review</span>
        <span
          className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium tabular-nums text-muted-foreground"
          data-testid="review-pending-count"
        >
          {pendingTotal} pending
        </span>
        <div className="flex-1" />
        {!allClear && (
          <Button
            size="sm"
            variant="success"
            onClick={() => setConfirmBulk(true)}
            disabled={busy || passing === 0 || !canApproveAny}
            title={canApproveAny ? undefined : "Approving needs the review permission"}
            data-testid="approve-all-passing"
          >
            <Sparkles className="mr-1 h-4 w-4" /> Approve all passing
            <span className="ml-1.5 rounded-full bg-white/20 px-1.5 text-[11px] tabular-nums">
              {passing}
            </span>
          </Button>
        )}
      </div>

      {/* Filter bar */}
      {(!allClear || coauthoredScope) && (
        <div
          className="flex flex-wrap items-center gap-1.5 border-b border-border px-4 py-2"
          data-testid="review-filters"
        >
          <ReviewLanguageSelect
            value={languageValue}
            lanes={languageLanes}
            onChange={chooseLanguage}
            allowAll
            allPending={counts.total}
            size="sm"
            className="w-[220px]"
            data-testid="filter-language"
          />
          <span className="ml-3 text-[11px] uppercase tracking-wide text-muted-foreground">
            Verdict
          </span>
          {verdictFilters.map((cf) => (
            <button
              key={cf.value}
              type="button"
              onClick={() =>
                setFilter((f) => ({ ...f, verdict: f.verdict === cf.value ? undefined : cf.value }))
              }
              data-testid={`filter-verdict-${cf.value}`}
              className={cn(
                "rounded-md border px-2 py-0.5 text-xs transition-colors",
                filter.verdict === cf.value
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-card text-muted-foreground hover:text-foreground",
              )}
            >
              {cf.label} ({cf.count})
            </button>
          ))}
          {filter.collectionId !== undefined && (
            <>
              <span className="ml-3 text-[11px] uppercase tracking-wide text-muted-foreground">
                Collection
              </span>
              <span
                className="rounded-md border border-primary bg-primary px-2 py-0.5 text-xs text-primary-foreground"
                data-testid="filter-collection"
              >
                {collectionFilterName}
              </span>
            </>
          )}
          {filter.pinned && (
            <>
              <span className="ml-3 text-[11px] uppercase tracking-wide text-muted-foreground">
                {t("Pinned")}
              </span>
              <span
                className="rounded-md border border-primary bg-primary px-2 py-0.5 text-xs text-primary-foreground"
                data-testid="filter-pinned"
                title={data?.pinned?.notes.join(" ")}
              >
                {data?.pinned
                  ? t("{name} · {count, plural, one {# block} other {# blocks}}", {
                      name: data.pinned.name,
                      count: data.pinned.blocks,
                    }) + (data.pinned.capped ? "+" : "")
                  : t("Pinned collection")}
              </span>
            </>
          )}
          <span className="ml-3 text-[11px] uppercase tracking-wide text-muted-foreground">
            {t("Written")}
          </span>
          {(["agent", "mine"] as const).map((value) => (
            <button
              key={value}
              type="button"
              onClick={() =>
                setFilter((f) => ({
                  ...f,
                  coauthored: f.coauthored === value ? undefined : value,
                }))
              }
              aria-pressed={filter.coauthored === value}
              data-testid={`filter-coauthored-${value}`}
              className={cn(
                "rounded-md border px-2 py-0.5 text-xs transition-colors",
                filter.coauthored === value
                  ? "border-primary bg-primary text-primary-foreground"
                  : "border-border bg-card text-muted-foreground hover:text-foreground",
              )}
            >
              {coCounts
                ? value === "agent"
                  ? t("Co-authored ({count})", { count: coCounts.agent })
                  : t("Mine ({count})", { count: coCounts.mine })
                : value === "agent"
                  ? t("Co-authored")
                  : t("Mine")}
            </button>
          ))}
          {(filter.locale ||
            filter.verdict ||
            filter.itemId ||
            filter.pinned ||
            filter.coauthored ||
            filter.collectionId !== undefined) && (
            <button
              type="button"
              onClick={() => setFilter({})}
              className="ml-2 text-xs text-muted-foreground underline-offset-2 hover:underline"
              data-testid="filter-clear"
            >
              Clear
            </button>
          )}
        </div>
      )}

      {/* Messages */}
      {actionError != null && (
        <ErrorNotice
          error={actionError}
          title="The review action didn't go through"
          variant="inline"
          className="mx-4 mt-2"
        />
      )}
      <ChangePrompts sender={changes.sender} className="mx-4 mt-2 space-y-2" />
      {message && (
        <Alert className="mx-4 mt-2 border-success/25 text-success">
          <AlertDescription>{message}</AlertDescription>
        </Alert>
      )}

      {/* Body */}
      {allClear && coauthoredScope ? (
        <p className="p-8 text-center text-sm text-muted-foreground" data-testid="coauthored-empty">
          {coauthoredScope === "mine"
            ? t("No translation waits from an agent you directed.")
            : t("No translation an agent co-authored waits for review.")}
        </p>
      ) : allClear ? (
        <CompletionState
          delivering={delivering}
          onOpenDelivery={onOpenDelivery}
          onOpenRuns={onOpenRuns}
        />
      ) : (
        <div className="flex min-h-0 flex-1">
          <ReviewQueueList
            entries={visible}
            sourceLocale={sourceLocale}
            groupBy={groupBy}
            onGroupByChange={setGroupBy}
            currentId={current?.id ?? null}
            onSelect={selectId}
            localeName={localeName}
          />
          {current ? (
            <FocusedReviewer
              entry={current}
              projectId={project.id}
              onOpenBlock={(blockId) => {
                const target = visible.find(
                  (e) =>
                    e.block.id === blockId &&
                    e.locale === current.locale &&
                    e.itemName === current.itemName,
                );
                if (target) selectId(target.id);
              }}
              sourceLocale={sourceLocale}
              position={{ index: currentIndex + 1, total: visible.length }}
              localeName={localeName}
              compliance={complianceForLocale(dashboardStats, current.locale)}
              editing={editing}
              busy={busy}
              canApprove={can("review", current.locale)}
              reChecking={recheckingId === current.id}
              voiceProfileId={voiceProfileId}
              context={reviewContext}
              contextLoading={contextLoading}
              onApprove={approve}
              onReject={reject}
              onEditToggle={() => setEditing((v) => !v)}
              onSaveEdit={(result) => saveEdit(current, result)}
              onCancelEdit={() => setEditing(false)}
              onReCheck={() => void recheck(current)}
              onMarkTerm={(text) => setMarkTermText(text)}
              onSuggestVoiceRule={(text) =>
                setVoiceRule({ original: text, blockId: current.block.id })
              }
              onMakeRule={() =>
                setVoiceRule({
                  original: getTargetText(current.block, current.locale),
                  blockId: current.block.id,
                })
              }
              onProposeSourceChange={(text) =>
                setProposeSource({
                  text,
                  blockId: current.block.id,
                  itemName: current.itemName,
                  locale: current.locale,
                })
              }
              onEntityPromote={(entityKey) => void promoteEntity(current, entityKey)}
            />
          ) : (
            <div className="flex flex-1 items-center justify-center text-sm text-muted-foreground">
              Select a block to review.
            </div>
          )}
        </div>
      )}

      {/* Bulk approve confirmation */}
      <ConfirmDialog
        open={confirmBulk}
        onOpenChange={setConfirmBulk}
        title="Approve all passing?"
        description={
          (filter.locale
            ? t(
                "{count, plural, one {# block in {language} in this queue clears the checks, the terminology and the voice bar. The rest stay for review.} other {# blocks in {language} in this queue clear the checks, the terminology and the voice bar. The rest stay for review.}}",
                { count: passing, language: localeName(filter.locale) },
              )
            : t(
                "{count, plural, one {# block in this queue clears the checks, the terminology and the voice bar. The rest stay for review.} other {# blocks in this queue clear the checks, the terminology and the voice bar. The rest stay for review.}}",
                { count: passing },
              )) +
          // The bulk pass takes a stream and locales, not a collection, so with
          // a collection scope open the count above describes a narrower set
          // than the act. Saying so beats a count that quietly means something
          // else than the button does.
          (collectionScope !== undefined
            ? " " +
              t("This pass covers the whole project, not just {collection}.", {
                collection: collectionFilterName ?? "",
              })
            : coauthoredScope
              ? " " + t("This pass covers every translation, not just the co-authored ones.")
              : "")
        }
        confirmLabel="Approve passing"
        onConfirm={() => void runBulkApprove()}
        loading={busy}
      />

      {/* Source-side affordances */}
      <MarkSourceTermDialog
        open={markTermText !== null}
        onOpenChange={(o) => !o && setMarkTermText(null)}
        projectId={project.id}
        sourceLocale={sourceLocale}
        initialTerm={markTermText ?? ""}
        onDone={setMessage}
        onOpenChangeset={onOpenChangeset}
      />
      {voiceProfileId && (
        <SuggestVoiceRuleDialog
          open={voiceRule !== null}
          onOpenChange={(o) => !o && setVoiceRule(null)}
          projectId={project.id}
          stream={stream}
          profileId={voiceProfileId}
          initialOriginal={voiceRule?.original ?? ""}
          blockId={voiceRule?.blockId}
          onDone={setMessage}
        />
      )}

      {/* Back-to-source review (RV-F): propose a source change, and the source
          owner's surface for approving/rejecting open proposals. */}
      {proposeSource && (
        <ProposeSourceChangeDialog
          open={proposeSource !== null}
          onOpenChange={(o) => !o && setProposeSource(null)}
          projectId={project.id}
          blockId={proposeSource.blockId}
          itemName={proposeSource.itemName}
          sourceLocale={sourceLocale}
          foundInLocale={proposeSource.locale}
          initialSource={proposeSource.text}
          localeCount={localeCount}
          onDone={setMessage}
        />
      )}
      <SourceProposalsDialog
        open={showProposals}
        onOpenChange={setShowProposals}
        projectId={project.id}
        localeName={localeName}
        onDone={setMessage}
      />
    </div>
  );
}

/** Terminal state of the session: nothing pending, or all approved + delivering. */
function CompletionState({
  delivering,
  onOpenDelivery,
  onOpenRuns,
}: {
  delivering: boolean;
  onOpenDelivery?: () => void;
  onOpenRuns?: () => void;
}) {
  return (
    <div
      className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center"
      data-testid={delivering ? "review-delivering" : "review-all-clear"}
    >
      <div
        className={cn(
          "flex h-14 w-14 items-center justify-center rounded-full",
          delivering ? "bg-primary/10 text-primary" : "bg-success/10 text-success",
        )}
      >
        {delivering ? <Rocket className="h-7 w-7" /> : <CircleCheck className="h-7 w-7" />}
      </div>
      <div className="space-y-1">
        <p className="text-lg font-semibold">
          {delivering ? "All approved · delivering…" : "Nothing to review"}
        </p>
        <p className="max-w-sm text-sm text-muted-foreground">
          {delivering
            ? "Every pending block is approved. The loop is completing and delivery is on its way."
            : "This project has no blocks awaiting review right now."}
        </p>
      </div>
      {delivering && (
        <div className="flex items-center gap-2">
          {onOpenDelivery && (
            <Button size="sm" onClick={onOpenDelivery} data-testid="completion-delivery">
              Delivery dashboard
            </Button>
          )}
          {onOpenRuns && (
            <Button size="sm" variant="outline" onClick={onOpenRuns} data-testid="completion-runs">
              View the run
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
