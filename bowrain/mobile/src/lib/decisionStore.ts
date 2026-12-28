// The person's own work on this device: the decision log, the notices about
// decisions that did not land, and the order in which the waiting ones go
// out. It is stored apart from the cached server responses, because the two
// have different lives. A response can be read again, so it expires and is
// dropped when an update runs for the first time. A decision that waits to be
// sent exists nowhere else, so it is kept until it is sent, whatever its age.
//
// Every entry is checked when it is read back, on its own. An entry another
// version of the app wrote in a shape this one cannot use stays on the device,
// is reported to the person (UnreadableDecisions), and is checked again at
// each start, so an update that understands it can take it back.
//
// The record belongs to one account on one server and carries its id. Without a
// confirmed account id nothing is stored or read: the decisions stay in
// memory, and the person sees that they are not saved (DecisionStorage.tsx).
// When the server ends the session, the record stays until the same person
// signs in again. Signing out removes it, after the question in signOut.ts.
import type { BowrainClient, DeckCard, DeckCopy, ProjectScope } from "@neokapi/bowrain-client";
import type { Mutation, QueryClient } from "@tanstack/react-query";

import {
  clearDecisions,
  DECISION_KEY,
  LOG_KEY,
  NOTICES_KEY,
  readLog,
  readNotices,
  sendWaiting,
  setDecisionClient,
  WITHDRAW_KEY,
  type DecisionNotice,
  type DecisionPhase,
  type DecisionVars,
  type LoggedDecision,
  type QueuedStep,
  type WithdrawVars,
} from "./decisions";
import { DECISIONS_PREFIX, decisionsKey, savedData } from "./savedData";

/** The version of the record's shape. Its entries are checked one by one whatever it is. */
export const DECISIONS_VERSION = 1;

/** How long a record that could not be read waits before it is read again. */
const READ_AGAIN_MS = 100;
const READ_AGAIN_MOST_MS = 5000;

/** The entries this version of the app could not read. */
export const UNREADABLE_KEY = ["decisions-unreadable"] as const;

/** An entry that could not be read, as it was stored. */
export interface UnreadableEntry {
  /** What the entry was stored as, so a later version checks it as the same. */
  part: "log" | "notices" | "queue" | "record";
  raw: unknown;
}

/**
 * Whether new decisions are in memory only, because the account is not
 * confirmed or its record is not read yet.
 */
export const UNSAVED_KEY = ["decisions-unsaved"] as const;

/** The signed-in session, and the account it is for once the server has confirmed it. */
export interface DecisionOwner {
  /** The session's number in this run of the app. The one the app started with is 0. */
  run: number;
  serverUrl: string;
  userId?: string;
  email?: string;
}

/** The account a record belongs to. */
interface RecordOwner {
  serverUrl: string;
  userId: string;
  email?: string;
}

interface StoredDecisions {
  version: number;
  owner: RecordOwner;
  log: unknown[];
  notices: unknown[];
  queue: unknown[];
  unreadable: UnreadableEntry[];
}

type Fields = Record<string, unknown>;

const isObject = (v: unknown): v is Fields =>
  typeof v === "object" && v !== null && !Array.isArray(v);
const isText = (v: unknown): v is string => typeof v === "string";
const isName = (v: unknown): v is string => isText(v) && v !== "";
const isOptionalText = (v: unknown) => v === undefined || isText(v);
const isRuns = (v: unknown) => Array.isArray(v) && v.every(isObject);
const isList = (v: unknown): v is unknown[] => Array.isArray(v);

const isScope = (v: unknown): v is ProjectScope =>
  isObject(v) && isName(v.workspace) && isName(v.project);

const isCopy = (v: unknown): v is DeckCopy =>
  isObject(v) &&
  isName(v.blockId) &&
  isText(v.item) &&
  isText(v.targetRevision) &&
  isOptionalText(v.sourceRevision);

/**
 * The card of a stored decision. The fields a change set is built from must
 * be there. A field that only describes the card gets an empty value, because
 * a screen that draws the card reads it.
 */
function readCard(v: unknown): DeckCard | undefined {
  if (
    !isObject(v) ||
    !isName(v.key) ||
    !isName(v.blockId) ||
    !isText(v.item) ||
    !isName(v.locale) ||
    !isText(v.targetRevision) ||
    !isOptionalText(v.sourceRevision) ||
    !isRuns(v.source) ||
    !isRuns(v.target) ||
    !(v.copies === undefined || (isList(v.copies) && v.copies.every(isCopy)))
  ) {
    return undefined;
  }
  const card = v as unknown as DeckCard;
  return {
    ...card,
    collectionId: isText(v.collectionId) ? v.collectionId : "",
    group: isText(v.group) ? card.group : "unsorted",
    place: isObject(v.place) ? card.place : undefined,
    preReview: isObject(v.preReview) ? card.preReview : undefined,
    notes: isList(v.notes) ? card.notes.filter((n) => isObject(n) && isText(n.text)) : [],
    findingsCount: Number(v.findingsCount) || 0,
    failingFindingsCount: Number(v.failingFindingsCount) || 0,
    ownWork: v.ownWork === true,
  };
}

function readVars(v: unknown): DecisionVars | undefined {
  if (!isObject(v) || !isName(v.id) || !isScope(v.scope) || typeof v.madeAt !== "number") {
    return undefined;
  }
  if (v.kind !== "approve" && v.kind !== "reject" && v.kind !== "fix") return undefined;
  // A correction without its words would approve the text as it stood.
  if (v.kind === "fix" ? !isRuns(v.runs) : v.runs !== undefined && !isRuns(v.runs)) {
    return undefined;
  }
  if (!(v.reasons === undefined || (isList(v.reasons) && v.reasons.every(isText)))) {
    return undefined;
  }
  if (!isOptionalText(v.note)) return undefined;
  const card = readCard(v.card);
  return card && ({ ...v, card } as unknown as DecisionVars);
}

const PHASES: readonly DecisionPhase[] = ["held", "queued", "done", "undoing", "undone"];
const OUTCOMES = ["applied", "partial", "held", "self_reviewed", "stale", "refused"];
const NOTICE_KINDS = ["stale", "partial", "held", "self_reviewed", "refused"];

function readLogged(v: unknown): LoggedDecision | undefined {
  if (!isObject(v) || !PHASES.includes(v.phase as DecisionPhase)) return undefined;
  const vars = readVars(v.vars);
  if (!vars) return undefined;
  const result =
    isObject(v.result) && OUTCOMES.includes(String(v.result.outcome)) ? v.result : undefined;
  return { ...v, vars, result } as unknown as LoggedDecision;
}

function readNotice(v: unknown): DecisionNotice | undefined {
  if (!isObject(v) || !isName(v.id) || !NOTICE_KINDS.includes(String(v.kind))) return undefined;
  const card = readCard(v.card);
  if (!card) return undefined;
  const vars = v.vars === undefined ? undefined : readVars(v.vars);
  if (v.vars !== undefined && !vars) return undefined;
  return { ...v, card, vars } as unknown as DecisionNotice;
}

function readWithdrawal(v: unknown): WithdrawVars | undefined {
  if (!isObject(v) || !isName(v.id) || !isScope(v.scope) || !isText(v.revision)) return undefined;
  if (!(v.copyRevisions === undefined || isObject(v.copyRevisions))) return undefined;
  const card = readCard(v.card);
  return card && ({ ...v, card } as unknown as WithdrawVars);
}

function readStep(v: unknown): QueuedStep | undefined {
  if (!isObject(v)) return undefined;
  if (isName(v.send)) return { send: v.send };
  const withdraw = readWithdrawal(v.withdraw);
  return withdraw && { withdraw };
}

/** What a record holds, read entry by entry. */
export interface ReadDecisions {
  log: LoggedDecision[];
  notices: DecisionNotice[];
  queue: QueuedStep[];
  unreadable: UnreadableEntry[];
}

/** Whether an entry of the log is known to have been sent or taken back. */
const isSettled = (v: unknown) => isObject(v) && (v.phase === "done" || v.phase === "undone");

/** Read a stored record. Each entry is checked on its own, so one that fails leaves the others. */
export function readDecisions(stored: Partial<StoredDecisions>): ReadDecisions {
  const out: ReadDecisions = { log: [], notices: [], queue: [], unreadable: [] };
  const readers: Partial<Record<string, (raw: unknown) => boolean>> = {
    log: (raw: unknown) => push(out.log, readLogged(raw)),
    notices: (raw: unknown) => push(out.notices, readNotice(raw)),
    queue: (raw: unknown) => push(out.queue, readStep(raw)),
  };
  const take = (part: UnreadableEntry["part"], raw: unknown) => {
    if (readers[part]?.(raw)) return;
    // A settled entry is history: nothing of the person's waits on it.
    if (part === "log" && isSettled(raw)) return;
    out.unreadable.push({ part, raw });
  };
  for (const part of ["log", "notices", "queue"] as const) {
    const entries = stored[part];
    if (isList(entries)) for (const raw of entries) take(part, raw);
    else if (entries !== undefined && entries !== null) out.unreadable.push({ part, raw: entries });
  }
  if (isList(stored.unreadable)) {
    for (const e of stored.unreadable) if (isObject(e)) take(e.part, e.raw);
  }
  return out;
}

function push<T>(list: T[], entry: T | undefined): boolean {
  if (entry === undefined) return false;
  list.push(entry);
  return true;
}

/** Parse a record, or undefined when it is not one. */
function parseRecord(raw: string | null): Partial<StoredDecisions> | undefined {
  try {
    const v: unknown = JSON.parse(raw ?? "");
    return isObject(v) ? (v as Partial<StoredDecisions>) : undefined;
  } catch {
    return undefined;
  }
}

/** A record as one entry nobody can read. */
const unreadableRecord = (raw: unknown): ReadDecisions => ({
  log: [],
  notices: [],
  queue: [],
  unreadable: [{ part: "record", raw }],
});

/** The entries that could not be read, for the screens that report them. */
export function readUnreadable(qc: QueryClient): UnreadableEntry[] {
  return qc.getQueryData<UnreadableEntry[]>(UNREADABLE_KEY) ?? [];
}

/** Forget the entries that could not be read, once the person has seen them. */
export function dismissUnreadable(qc: QueryClient): void {
  qc.setQueryData<UnreadableEntry[]>(UNREADABLE_KEY, []);
}

/** The account of a session, or undefined until the server has confirmed it. */
const accountOf = (o: DecisionOwner | null): RecordOwner | undefined =>
  o?.userId ? { serverUrl: o.serverUrl, userId: o.userId, email: o.email } : undefined;

/** Whether the record belongs to this account. */
const isRecordOf = (record: Partial<StoredDecisions>, account: RecordOwner) =>
  isObject(record.owner) &&
  record.owner.serverUrl === account.serverUrl &&
  record.owner.userId === account.userId;

/** The waiting steps in the order they go out: decisions and withdrawals share one queue. */
function waitingSteps(qc: QueryClient): QueuedStep[] {
  return qc
    .getMutationCache()
    .getAll()
    .filter((m) => m.state.status === "pending" && m.state.variables)
    .flatMap((m): QueuedStep[] => {
      const key = m.options.mutationKey?.[0];
      if (key === DECISION_KEY[0]) return [{ send: (m.state.variables as DecisionVars).id }];
      if (key === WITHDRAW_KEY[0]) return [{ withdraw: m.state.variables as WithdrawVars }];
      return [];
    });
}

const KEPT = new Set<unknown>([LOG_KEY[0], NOTICES_KEY[0], UNREADABLE_KEY[0]]);
const isKept = (key: readonly unknown[]) => KEPT.has(key[0]);

/** Keeps a query client's decisions on the device for the account that is signed in. */
export interface DecisionStore {
  /**
   * Start or continue a session. A new session begins with nothing in memory,
   * then reads what its account has on the device and sends what waits.
   */
  open(session: DecisionOwner, client: BowrainClient): void;
  /**
   * Take over decisions another version of the app stored with the cached
   * responses. They carry no owner, so only the session the app started with
   * takes them: it is the one they were stored in.
   */
  adopt(found: Partial<StoredDecisions>): void;
  /**
   * End the session and clear the memory. With `discard`, the account's record
   * leaves the device, also when the session had already ended.
   */
  close(discard: boolean): Promise<void>;
  /** Resolves when everything is on the device: false when it cannot be yet. */
  flush(): Promise<boolean>;
}

export function createDecisionStore(qc: QueryClient): DecisionStore {
  let session: DecisionOwner | null = null;
  /** The account whose record could not be read yet. It is read before it is written. */
  let unread: RecordOwner | undefined;
  let readAgain: ReturnType<typeof setTimeout> | undefined;
  /** The account whose session ended last, until the next session. */
  let left: RecordOwner | undefined;
  let sessions = 0;
  let dirty = false;
  let scheduled = false;
  let writes: Promise<void> = Promise.resolve();

  const write = () => {
    scheduled = false;
    const account = accountOf(session);
    if (!dirty || !account || unread) return;
    dirty = false;
    const key = decisionsKey(account);
    const record: StoredDecisions = {
      version: DECISIONS_VERSION,
      owner: account,
      log: readLog(qc),
      notices: readNotices(qc),
      queue: waitingSteps(qc),
      unreadable: readUnreadable(qc),
    };
    const empty = [record.log, record.notices, record.queue, record.unreadable].every(
      (part) => part.length === 0,
    );
    const text = JSON.stringify(record);
    writes = writes
      .then(() => (empty ? savedData.removeItem(key) : savedData.setItem(key, text)))
      .catch(() => {
        // The device refused the write (a full disk): the next change tries again.
        dirty = true;
      });
  };

  // One change of a decision touches the log and the queue, so the changes of
  // one turn are written together.
  const changed = () => {
    if (!session) return;
    dirty = true;
    if (scheduled) return;
    scheduled = true;
    queueMicrotask(write);
  };

  qc.getQueryCache().subscribe((e) => {
    if (e.type === "updated" && e.action.type === "success" && isKept(e.query.queryKey)) changed();
  });
  qc.getMutationCache().subscribe((e) => {
    const key = (e.mutation as Mutation | undefined)?.options.mutationKey?.[0];
    if (key === DECISION_KEY[0] || key === WITHDRAW_KEY[0]) changed();
  });

  const merge = (found: ReadDecisions) => {
    const known = new Set(readLog(qc).map((e) => e.vars.id));
    const log = found.log.filter((e) => !known.has(e.vars.id));
    if (log.length > 0) {
      qc.setQueryData<LoggedDecision[]>(LOG_KEY, (prev = []) =>
        [...log, ...prev].sort((a, b) => a.vars.madeAt - b.vars.madeAt),
      );
    }
    const told = new Set(readNotices(qc).map((n) => n.id));
    const notices = found.notices.filter((n) => !told.has(n.id));
    if (notices.length > 0) {
      qc.setQueryData<DecisionNotice[]>(NOTICES_KEY, (prev = []) => [...notices, ...prev]);
    }
    if (found.unreadable.length > 0) {
      qc.setQueryData<UnreadableEntry[]>(UNREADABLE_KEY, (prev = []) => [
        ...prev,
        ...found.unreadable,
      ]);
    }
    sendWaiting(qc, found.queue);
  };

  /** Write what the session holds, end it, and leave nothing of it in memory. */
  const leave = () => {
    clearTimeout(readAgain);
    // The last try to read the record. Without it, nothing is written over it.
    if (unread) take(unread);
    clearTimeout(readAgain);
    write();
    unread = undefined;
    left = accountOf(session) ?? left;
    session = null;
    dirty = false;
    setDecisionClient(null);
    clearDecisions(qc);
    qc.setQueryData<UnreadableEntry[]>(UNREADABLE_KEY, []);
  };

  /**
   * What the account has on the device. The decisions in a record without this
   * account's id are left out, and the person sees that something could not be
   * read.
   */
  const read = (account: RecordOwner): ReadDecisions | undefined => {
    const raw = savedData.getItemSync(decisionsKey(account));
    if (!raw) return undefined;
    const record = parseRecord(raw);
    if (!record) return unreadableRecord(raw);
    return isRecordOf(record, account) ? readDecisions(record) : unreadableRecord(null);
  };

  /** Add what the account has on the device to the session, as soon as it can be read. */
  function take(account: RecordOwner, wait = READ_AGAIN_MS) {
    let found: ReadDecisions | undefined;
    try {
      found = read(account);
      unread = undefined;
    } catch {
      unread = account;
      readAgain = setTimeout(() => take(account, Math.min(wait * 2, READ_AGAIN_MOST_MS)), wait);
    }
    qc.setQueryData<boolean>(UNSAVED_KEY, !!unread);
    if (unread) return;
    if (found) merge(found);
    changed();
  }

  return {
    open(next, client) {
      const continues =
        session !== null &&
        session.run === next.run &&
        session.serverUrl === next.serverUrl &&
        (session.userId === undefined || session.userId === next.userId);
      if (!continues) {
        leave();
        left = undefined;
        sessions += 1;
      }
      const confirmed = !!next.userId && !(continues && session?.userId);
      session = next;
      setDecisionClient(client, String(sessions));
      qc.setQueryData<boolean>(UNSAVED_KEY, !next.userId);
      const account = accountOf(next);
      if (confirmed && account) take(account);
    },
    adopt(found) {
      if (session?.run === 0) merge(readDecisions(found));
    },
    async close(discard) {
      leave();
      const account = left;
      if (discard) left = undefined;
      await writes;
      if (discard && account) await savedData.removeItem(decisionsKey(account));
    },
    async flush() {
      write();
      await writes;
      return accountOf(session) !== undefined && !dirty;
    },
  };
}

/** The decisions of an ended session that wait on this device, for the sign-in screen. */
export function waitingForSignIn(serverUrl: string): { count: number; email?: string } | undefined {
  try {
    for (const key of savedData.getAllKeysSync()) {
      if (!key.startsWith(`${DECISIONS_PREFIX}${serverUrl}|`)) continue;
      const record = parseRecord(savedData.getItemSync(key));
      if (!record) continue;
      const { log } = readDecisions(record);
      const count = log.filter((e) => e.phase === "held" || e.phase === "queued").length;
      const email = isObject(record.owner) ? record.owner.email : undefined;
      if (count > 0) return { count, email: isText(email) ? email : undefined };
    }
  } catch {
    // The database cannot be read now. The person can sign in without this line.
  }
  return undefined;
}
