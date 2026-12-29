// Review decisions: a log on the device, and TanStack Query mutations that
// send them. A new decision is held in the log for a few seconds (GRACE_MS),
// so a wrong swipe is taken back before anything reaches the server; then it
// becomes a mutation, its own change set, sent in the order it was made.
// Offline, it waits as a paused mutation. The log and the order of the queue
// are kept on the device by decisionStore.ts until each decision is sent, and
// sendWaiting puts them back in the queue after a restart.
//
// The log keeps every decision for a day after it is settled, with what
// became of it, so any of them can be undone from the Reviewed list: a held
// or queued decision is dropped, a sent one is withdrawn with a new decision.
import {
  ApiError,
  approveSet,
  confirmSet,
  decidedOf,
  sameContent,
  type Decided,
  fixSet,
  isNetworkError,
  readOutcome,
  rejectSet,
  revisionsOf,
  withdrawSet,
  type BowrainClient,
  type ChangeOutcome,
  type ContainerUnit,
  type DeckCard,
  type DeckCopy,
  type FixReason,
  type ProjectScope,
} from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import {
  MutationObserver,
  onlineManager,
  useMutationState,
  useQuery,
  useQueryClient,
  type Mutation,
  type QueryClient,
} from "@tanstack/react-query";

import { errorText, readOnlyOf } from "./serverError";

export const DECISION_KEY = ["decision"] as const;
export const LOG_KEY = ["decision-log"] as const;

/** How long a new decision waits on the device, undoable, before it is sent. */
export const GRACE_MS = 5000;

/** How long the log keeps a decision after it is settled. One that waits has no limit. */
export const LOG_MAX_AGE = 24 * 60 * 60 * 1000;
export const WITHDRAW_KEY = ["withdraw"] as const;

/** The query key of the decisions a review entry of the feed counts. */
export function feedDecisionsKey(ws: string, project: string, entry: string) {
  return ["feed-decisions", ws, project, entry] as const;
}

export type DecisionKind = "approve" | "reject" | "fix";

/** A decision as it waits in the queue. Plain data, so it persists. */
export interface DecisionVars {
  id: string;
  scope: ProjectScope;
  card: DeckCard;
  kind: DecisionKind;
  /** The corrected runs, for a fix. */
  runs?: Run[];
  reasons?: FixReason[];
  note?: string;
  madeAt: number;
}

/** What the server made of a decision. */
export interface DecisionResult {
  id: string;
  /**
   * applied: it landed. held: the correction landed and the approval waits for
   * a second reviewer. self_reviewed: the approval of work the person directed
   * was recorded as their self-review, and another member decides. stale: the
   * text moved after the card was read. refused: the server refused it, with
   * the message.
   */
  outcome: "applied" | "partial" | "held" | "self_reviewed" | "stale" | "refused";
  /** The revision the decision left, which an undo names. */
  revision?: string;
  /** The revision it left on each copy the card stood for, by block. */
  copyRevisions?: Record<string, string>;
  message?: string;
  /** For stale: it is the original that moved, and not the translation. */
  originalMoved?: boolean;
}

export interface WithdrawVars {
  id: string;
  scope: ProjectScope;
  card: DeckCard;
  revision: string;
  copyRevisions?: Record<string, string>;
}

/** A notice the deck shows about a decision that did not land as made. */
export interface DecisionNotice {
  id: string;
  kind: "stale" | "partial" | "held" | "self_reviewed" | "refused";
  card: DeckCard;
  message?: string;
  /** For stale: it is the original that moved, and not the translation. */
  originalMoved?: boolean;
  /** The decision as the person made it, with the words of a correction. */
  vars?: DecisionVars;
}

export const NOTICES_KEY = ["decision-notices"] as const;

let activeClient: BowrainClient | null = null;
let activeOwner: string | null = null;

/**
 * The client queued decisions are sent with, and the session it belongs to.
 * `owner` changes with every session, so one session's decisions are never
 * sent as another person.
 */
export function setDecisionClient(client: BowrainClient | null, owner: string | null = null): void {
  activeClient = client;
  activeOwner = owner;
}

/** The session each queued decision and withdrawal was queued in, by its variables. */
const queuedIn = new WeakMap<object, string | null>();

/** The session a decision was queued in has ended, so nothing more is done with it. */
class SessionEnded extends Error {}

const isOurs = (v: object) => (queuedIn.get(v) ?? null) === activeOwner;

/** The client to send `v` with, while the session it was queued in is the current one. */
function clientFor(v: object): BowrainClient {
  if (!isOurs(v)) throw new SessionEnded("the session of this decision has ended");
  if (!activeClient) throw new TypeError("not signed in");
  return activeClient;
}

/** Forget every decision in memory. What is on the device stays there. */
export function clearDecisions(qc: QueryClient): void {
  const mutations = qc.getMutationCache();
  for (const key of [DECISION_KEY, WITHDRAW_KEY]) {
    for (const m of mutations.findAll({ mutationKey: key })) mutations.remove(m);
  }
  qc.setQueryData<LoggedDecision[]>(LOG_KEY, []);
  qc.setQueryData<DecisionNotice[]>(NOTICES_KEY, []);
}

/** What became of a decision on a text that moved after the card was read. */
function staleResult(
  v: DecisionVars,
  outcome: Extract<ChangeOutcome, { status: "stale" }>,
): DecisionResult {
  return {
    id: v.id,
    outcome: "stale",
    message: errorText(outcome.op.error),
    ...(outcome.field === "basis" && { originalMoved: true }),
  };
}

/** Send one decision as its change set and read the result. */
export async function sendDecision(c: BowrainClient, v: DecisionVars): Promise<DecisionResult> {
  let set;
  if (v.kind === "approve") set = approveSet(v.card);
  else if (v.kind === "reject") set = rejectSet(v.card, v.reasons ?? [], v.note);
  else set = fixSet(v.card, v.runs ?? v.card.target, v.reasons ?? [], v.note);
  const outcome = readOutcome(await c.applyChanges(v.scope, set));
  switch (outcome.status) {
    case "applied": {
      const revisions = revisionsOf(set, outcome.result);
      const { [v.card.blockId]: own, ...copyRevisions } = revisions;
      return {
        id: v.id,
        outcome: "applied",
        revision: own ?? outcome.revision,
        ...(Object.keys(copyRevisions).length > 0 ? { copyRevisions } : {}),
      };
    }
    case "held":
      return { id: v.id, outcome: "held", message: errorText(outcome.error) };
    case "self_reviewed":
      return { id: v.id, outcome: "self_reviewed", message: errorText(outcome.error) };
    case "stale":
      // A correction sent again after its first answer was lost is refused
      // by its own first attempt: the edition already holds its text.
      if (v.kind === "fix") {
        const confirmed = await confirmStanding(c, v);
        if (confirmed) return confirmed;
      }
      return staleResult(v, outcome);
    case "refused":
      return { id: v.id, outcome: "refused", message: errorText(outcome.error) };
  }
}

/**
 * A correction refused as stale whose text may already stand: its own first
 * attempt, when that answer was lost, or someone else's identical edit. Each
 * block the correction covers (the card's and each copy's) is read again, and
 * the person's approval, with their reasons and note, is sent for each block
 * whose translation is the correction's content run for run, at the revision
 * the server holds. A block whose content differs (a code, a plural, other
 * words) is left for the person to look at, and so is one whose original is
 * another one now: they approve a translation for the original they read.
 * Undefined when no block matches: the text changed, and the card comes back to
 * the deck.
 */
async function confirmStanding(
  c: BowrainClient,
  v: DecisionVars,
): Promise<DecisionResult | undefined> {
  const runs = v.runs ?? v.card.target;
  const matched: Decided[] = [];
  let unmatched = 0;
  for (const d of decidedOf(v.card)) {
    const container = await c.reviewContainer(v.scope, d.blockId, v.card.locale);
    const unit = container.units.find((u) => u.blockId === d.blockId);
    if (unit && sameContent(runs, unit.target) && readOriginal(v.card, d, unit)) {
      matched.push({
        ...d,
        targetRevision: unit.targetRevision,
        sourceRevision: unit.sourceRevision,
      });
    } else {
      unmatched++;
    }
  }
  if (matched.length === 0) return undefined;
  // The reads above took time, and the session may have ended meanwhile.
  if (!isOurs(v)) throw new SessionEnded("the session of this decision has ended");
  const set = confirmSet(v.card, matched, v.reasons ?? [], v.note);
  const confirmed = readOutcome(await c.applyChanges(v.scope, set));
  switch (confirmed.status) {
    case "applied": {
      const { [v.card.blockId]: own, ...copyRevisions } = revisionsOf(set, confirmed.result);
      return {
        id: v.id,
        // A copy whose content another edit changed is not this person's
        // decision, and the card says the correction stands only in part.
        outcome: unmatched > 0 ? "partial" : "applied",
        revision: own,
        ...(Object.keys(copyRevisions).length > 0 ? { copyRevisions } : {}),
      };
    }
    case "held":
      return { id: v.id, outcome: "held", message: errorText(confirmed.error) };
    case "self_reviewed":
      return { id: v.id, outcome: "self_reviewed", message: errorText(confirmed.error) };
    case "stale":
      return staleResult(v, confirmed);
    case "refused":
      return { id: v.id, outcome: "refused", message: errorText(confirmed.error) };
  }
}

/** Whether the original of a block is still the one the person read on the card. */
function readOriginal(card: DeckCard, d: Decided, now: ContainerUnit): boolean {
  return d.sourceRevision
    ? d.sourceRevision === now.sourceRevision
    : sameContent(card.source, now.source);
}

/** The texts a refused correction was for, as they stand now. */
export interface Standing {
  /** The card with the text and the revisions the server holds. */
  card: DeckCard;
  /** Each different translation there is now: the card's own, and a copy's that changed. */
  texts: { blockId: string; item: string; name?: string; target: Run[]; reviewed: boolean }[];
  /** Whether a translation differs from the one the person corrected. */
  changed: boolean;
  /** Whether the original differs from the one the person read. */
  originalChanged: boolean;
}

/**
 * Read what stands now where a refused correction was meant to go: the card's
 * own text and each copy's. A copy that is gone, or whose original is another
 * one now, is no longer the same text, and saving again leaves it alone. A
 * card's own text that is gone throws the server's 404.
 */
export async function readStanding(c: BowrainClient, v: DecisionVars): Promise<Standing> {
  const unitOf = async (blockId: string) => {
    const container = await c.reviewContainer(v.scope, blockId, v.card.locale);
    const unit = container.units.find((u) => u.blockId === blockId);
    if (!unit) throw new ApiError(404, "the text is no longer in the project", null);
    return unit;
  };
  const own = await unitOf(v.card.blockId);
  const texts: Standing["texts"] = [];
  const changed = !sameContent(own.target, v.card.target);
  const show = (d: { blockId: string; item: string; name?: string }, unit: ContainerUnit) => {
    if (texts.some((x) => sameContent(x.target, unit.target))) return;
    const { blockId, item, name } = d;
    texts.push({ blockId, item, name, target: unit.target, reviewed: !unit.waiting });
  };
  const copies: DeckCopy[] = [];
  const moved: [DeckCopy, ContainerUnit][] = [];
  for (const copy of v.card.copies ?? []) {
    const unit = await unitOf(copy.blockId).catch((err: unknown) => {
      if (err instanceof ApiError && err.status === 404) return null;
      throw err;
    });
    if (!unit || !sameContent(unit.source, own.source)) continue;
    copies.push({
      ...copy,
      targetRevision: unit.targetRevision,
      sourceRevision: unit.sourceRevision,
    });
    if (!sameContent(unit.target, v.card.target)) moved.push([copy, unit]);
  }
  show(v.card, own);
  for (const [copy, unit] of moved) show(copy, unit);
  return {
    card: {
      ...v.card,
      source: own.source,
      target: own.target,
      targetRevision: own.targetRevision,
      sourceRevision: own.sourceRevision,
      copies,
    },
    texts,
    changed: changed || moved.length > 0,
    originalChanged: !sameContent(own.source, v.card.source),
  };
}

/**
 * Whether a failed send should be tried again: only when the server was not
 * reached, or failed itself. Without a connection the attempts do not count,
 * because a decision waits until it can be sent.
 */
export function shouldRetry(failureCount: number, error: unknown): boolean {
  return isNetworkError(error) && (failureCount < 5 || !onlineManager.isOnline());
}

function addNotice(qc: QueryClient, notice: DecisionNotice): void {
  qc.setQueryData<DecisionNotice[]>(NOTICES_KEY, (prev = []) => [
    ...prev.filter((n) => n.id !== notice.id),
    notice,
  ]);
}

/** The notices about decisions made on this device, oldest first. */
export function readNotices(qc: QueryClient): DecisionNotice[] {
  return qc.getQueryData<DecisionNotice[]>(NOTICES_KEY) ?? [];
}

/** Whether a notice holds the words of a correction that was not saved. */
export function keepsWords(n: DecisionNotice): boolean {
  return (
    (n.kind === "stale" || n.kind === "refused") &&
    n.vars?.kind === "fix" &&
    (n.vars.runs?.length ?? 0) > 0
  );
}

/** Keep what the person typed on in a correction that was not saved. */
export function keepWords(qc: QueryClient, id: string, runs: Run[]): void {
  qc.setQueryData<DecisionNotice[]>(NOTICES_KEY, (prev = []) =>
    prev.map((n) => (n.id === id && n.vars ? { ...n, vars: { ...n.vars, runs } } : n)),
  );
}

export function dismissNotice(qc: QueryClient, id: string): void {
  qc.setQueryData<DecisionNotice[]>(NOTICES_KEY, (prev = []) => prev.filter((n) => n.id !== id));
}

/** Register how decisions and withdrawals send themselves. Call before the cache is restored. */
export function registerDecisionDefaults(qc: QueryClient): void {
  // The log and the notices are the person's own work: never collected.
  qc.setQueryDefaults(LOG_KEY, { gcTime: Infinity });
  qc.setQueryDefaults(NOTICES_KEY, { gcTime: Infinity });
  qc.setMutationDefaults(DECISION_KEY, {
    onMutate: (v: DecisionVars) => void queuedIn.set(v, activeOwner),
    mutationFn: async (v: DecisionVars) => sendDecision(clientFor(v), v),
    // One queue: decisions go out in the order they were made.
    scope: { id: "decisions" },
    retry: shouldRetry,
    onSuccess: (res: DecisionResult, v: DecisionVars) => {
      if (!isOurs(v)) return;
      settle(qc, v.id, res);
      if (res.outcome !== "applied") {
        addNotice(qc, {
          id: v.id,
          kind: res.outcome,
          card: v.card,
          message: res.message,
          ...(res.originalMoved && { originalMoved: true }),
          vars: v,
        });
      }
      readDeckAgain(qc, v.scope);
    },
    onError: (err: unknown, v: DecisionVars) => {
      if (!isOurs(v)) return;
      settle(qc, v.id, {
        id: v.id,
        outcome: "refused",
        message: errorText(err),
      });
      addNotice(qc, {
        id: v.id,
        kind: "refused",
        card: v.card,
        message: errorText(err),
        vars: v,
      });
      // The inbox has the read-only workspaces, whose buttons take no press.
      if (readOnlyOf(err)) void qc.invalidateQueries({ queryKey: ["review-inbox"] });
    },
  });
  qc.setMutationDefaults(WITHDRAW_KEY, {
    onMutate: (v: WithdrawVars | undefined) => {
      if (v) queuedIn.set(v, activeOwner);
    },
    mutationFn: async (v: WithdrawVars | undefined) => {
      if (!v) throw new Error("nothing to withdraw");
      const outcome = readOutcome(
        await clientFor(v).applyChanges(v.scope, withdrawSet(v.card, v.revision, v.copyRevisions)),
      );
      if (outcome.status !== "applied") {
        throw new Error(
          (outcome.status === "refused" && errorText(outcome.error)) ||
            "the decision could not be undone",
        );
      }
      return outcome;
    },
    scope: { id: "decisions" },
    retry: shouldRetry,
    onSuccess: (_r: unknown, v: WithdrawVars | undefined) => {
      if (v && isOurs(v)) setPhase(qc, v.id, "undone");
    },
    onError: (err: unknown, v: WithdrawVars | undefined) => {
      if (!v || !isOurs(v)) return;
      // The decision stands: show it as sent again, and say why.
      setPhase(qc, v.id, "done");
      addNotice(qc, {
        id: `${v.id}:withdraw`,
        kind: "refused",
        card: v.card,
        message: errorText(err),
      });
    },
    onSettled: (_r: unknown, _e: unknown, v: WithdrawVars | undefined) => {
      if (!v || !isOurs(v)) return;
      void qc.invalidateQueries({
        queryKey: ["feed-decisions", v.scope.workspace, v.scope.project],
      });
      void qc.invalidateQueries({ queryKey: ["feed", v.scope.workspace, v.scope.project] });
      readDeckAgain(qc, v.scope);
    },
  });
}

/** How long the server may take to count again after a change. */
const COUNTED_MS = 3_000;
let countAgain: ReturnType<typeof setTimeout> | undefined;

/**
 * What a sent decision changes: the cards, the pages and the inbox. The inbox is read
 * twice, because its counts come from a snapshot that the server renews after a change.
 */
function readDeckAgain(qc: QueryClient, { workspace, project }: ProjectScope) {
  clearTimeout(countAgain);
  countAgain = setTimeout(
    () => void qc.invalidateQueries({ queryKey: ["review-inbox"] }),
    COUNTED_MS,
  );
  void qc.invalidateQueries({ queryKey: ["deck", workspace, project] });
  void qc.invalidateQueries({ queryKey: ["deck-pages", workspace, project] });
  void qc.invalidateQueries({ queryKey: ["review-inbox"] });
}

type DecisionMutation = Mutation<DecisionResult, unknown, DecisionVars>;

function decisionMutations(qc: QueryClient): DecisionMutation[] {
  return qc
    .getMutationCache()
    .findAll({ mutationKey: DECISION_KEY })
    .map((m) => m as unknown as DecisionMutation)
    .filter((m) => m.state.variables);
}

function mutationOf(qc: QueryClient, id: string): DecisionMutation | undefined {
  return decisionMutations(qc).find((m) => m.state.variables?.id === id);
}

/**
 * Where a decision is. held: on the device, undoable, not sent yet. queued:
 * handed to the send queue (offline it waits there). done: the server
 * answered, and `result` says how. undoing: a withdrawal is on its way.
 * undone: taken back.
 */
export type DecisionPhase = "held" | "queued" | "done" | "undoing" | "undone";

export interface LoggedDecision {
  vars: DecisionVars;
  phase: DecisionPhase;
  result?: DecisionResult;
  /** When the server's answer arrived. */
  settledAt?: number;
}

/** The decisions made on this device, oldest first. */
export function readLog(qc: QueryClient): LoggedDecision[] {
  return qc.getQueryData<LoggedDecision[]>(LOG_KEY) ?? [];
}

function writeLog(qc: QueryClient, f: (log: LoggedDecision[]) => LoggedDecision[]): void {
  const cutoff = Date.now() - LOG_MAX_AGE;
  qc.setQueryData<LoggedDecision[]>(LOG_KEY, (prev = []) =>
    f(prev).filter(
      (e) => (e.settledAt ?? e.vars.madeAt) >= cutoff || e.phase === "held" || e.phase === "queued",
    ),
  );
}

function update(qc: QueryClient, id: string, f: (e: LoggedDecision) => LoggedDecision): void {
  writeLog(qc, (log) => log.map((e) => (e.vars.id === id ? f(e) : e)));
}

function setPhase(qc: QueryClient, id: string, phase: DecisionPhase): void {
  update(qc, id, (e) => ({ ...e, phase }));
}

function settle(qc: QueryClient, id: string, result: DecisionResult): void {
  update(qc, id, (e) =>
    e.phase === "undone" ? e : { ...e, phase: "done", result, settledAt: Date.now() },
  );
}

/** Record a decision. It waits GRACE_MS on the device before it is sent. */
export function holdDecision(qc: QueryClient, vars: DecisionVars): void {
  writeLog(qc, (log) => [...log, { vars, phase: "held" }]);
}

function send(qc: QueryClient, vars: DecisionVars): void {
  void new MutationObserver<DecisionResult, unknown, DecisionVars>(qc, {
    mutationKey: DECISION_KEY,
  })
    .mutate(vars)
    .catch(() => undefined);
}

/**
 * Send the held decisions whose grace has passed, oldest first, or every held
 * decision when `all` is set (the app is leaving the foreground). Returns how
 * many were sent.
 */
export function releaseDue(qc: QueryClient, now: number, all = false): number {
  const due = readLog(qc).filter(
    (e) => e.phase === "held" && (all || e.vars.madeAt + GRACE_MS <= now),
  );
  if (due.length === 0) return 0;
  const ids = new Set(due.map((e) => e.vars.id));
  writeLog(qc, (log) =>
    log.map((e) => (ids.has(e.vars.id) ? { ...e, phase: "queued" as const } : e)),
  );
  for (const e of due) send(qc, e.vars);
  return due.length;
}

/** One step of the queue as it is kept on the device: a logged decision by id, or a withdrawal. */
export type QueuedStep = { send: string } | { withdraw: WithdrawVars };

/**
 * After a restart: put the waiting steps back in the queue, in the order they
 * were in, then any decision the log handed to the queue that has no step.
 */
export function sendWaiting(qc: QueryClient, steps: readonly QueuedStep[]): void {
  const queued = new Map(
    readLog(qc).flatMap((e) => (e.phase === "queued" ? [[e.vars.id, e.vars] as const] : [])),
  );
  for (const step of steps) {
    if ("withdraw" in step) {
      void new MutationObserver<unknown, unknown, WithdrawVars>(qc, { mutationKey: WITHDRAW_KEY })
        .mutate(step.withdraw)
        .catch(() => undefined);
      continue;
    }
    const vars = queued.get(step.send);
    if (vars && !mutationOf(qc, vars.id)) send(qc, vars);
  }
  resendLost(qc);
}

/**
 * After a restart: send again any decision the log handed to the queue but
 * whose mutation was not persisted (it was in flight when the app stopped).
 * Sending twice is safe: a decision names the revision it saw, so a repeat
 * is the same verdict or a stale one.
 */
export function resendLost(qc: QueryClient): void {
  for (const e of readLog(qc)) {
    if (e.phase === "queued" && !mutationOf(qc, e.vars.id)) send(qc, e.vars);
  }
}

/** The decisions not yet sent, held or queued, oldest first. */
export function queuedDecisions(qc: QueryClient): DecisionVars[] {
  const waiting = new Set(
    decisionMutations(qc)
      .filter((m) => m.state.status === "pending" || m.state.isPaused)
      .map((m) => m.state.variables?.id),
  );
  return readLog(qc)
    .filter((e) => e.phase === "held" || (e.phase === "queued" && waiting.has(e.vars.id)))
    .map((e) => e.vars);
}

/** What undoing one decision does, or null when it cannot be undone. */
export type UndoPlan =
  | { kind: "drop" }
  | { kind: "unqueue" }
  | { kind: "withdraw"; revision: string; copyRevisions?: Record<string, string> }
  | null;

export function planUndo(qc: QueryClient, entry: LoggedDecision): UndoPlan {
  switch (entry.phase) {
    case "held":
      return { kind: "drop" };
    case "queued": {
      // A decision on its way to the server can be undone once it lands.
      const m = mutationOf(qc, entry.vars.id);
      return m?.state.isPaused ? { kind: "unqueue" } : null;
    }
    case "done": {
      // A correction that landed is not withdrawn: its content stays, so the
      // undo of a sent fix is a new edit.
      const r = entry.result;
      if (r?.outcome === "applied" && r.revision && entry.vars.kind !== "fix") {
        return { kind: "withdraw", revision: r.revision, copyRevisions: r.copyRevisions };
      }
      return null;
    }
    default:
      return null;
  }
}

/**
 * Undo one decision: drop it while it is held or queued, or withdraw it with
 * a new decision once it landed. Returns the card that comes back, or null.
 */
export function undoDecision(
  qc: QueryClient,
  id: string,
  withdraw: (v: WithdrawVars) => void,
): DeckCard | null {
  const entry = readLog(qc).find((e) => e.vars.id === id);
  if (!entry) return null;
  const plan = planUndo(qc, entry);
  if (!plan) return null;
  const { vars } = entry;
  if (plan.kind === "withdraw") {
    setPhase(qc, id, "undoing");
    withdraw({
      id,
      scope: vars.scope,
      card: vars.card,
      revision: plan.revision,
      copyRevisions: plan.copyRevisions,
    });
  } else {
    const m = mutationOf(qc, id);
    if (m) qc.getMutationCache().remove(m as unknown as Mutation);
    setPhase(qc, id, "undone");
  }
  return vars.card;
}

/** The most recent decision a filter selects that is not taken back, or null. */
export function lastDecision(
  log: readonly LoggedDecision[],
  where: (e: LoggedDecision) => boolean,
): LoggedDecision | null {
  for (let i = log.length - 1; i >= 0; i--) {
    const e = log[i];
    if (e.phase === "undone" || e.phase === "undoing") continue;
    if (where(e)) return e;
  }
  return null;
}

/**
 * Whether a decision keeps its card out of the deck: while it is held or on
 * its way, and once it landed or was recorded as a self-review. A stale or
 * refused one gives the card back.
 */
export function hidesCard(e: LoggedDecision): boolean {
  if (e.phase === "held" || e.phase === "queued") return true;
  if (e.phase === "done") {
    const o = e.result?.outcome;
    return o === "applied" || o === "held" || o === "self_reviewed";
  }
  return false;
}

/**
 * The decision log, kept current. It also follows the send queue, so an
 * undo plan that depends on whether a decision is still waiting is read
 * again when that changes.
 */
export function useDecisionLog(): LoggedDecision[] {
  const qc = useQueryClient();
  useMutationState({
    filters: { mutationKey: DECISION_KEY },
    select: (m) => `${m.state.status}:${m.state.isPaused}`,
  });
  return useQuery<LoggedDecision[]>({
    queryKey: LOG_KEY,
    queryFn: () => readLog(qc),
    initialData: [],
    staleTime: Infinity,
  }).data;
}
