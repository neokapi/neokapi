// What the device keeps for the signed-in person: the server responses, what
// they opened last, their decisions and how they read a text. Every read and
// write of it goes through here, and so does the end of a session:
//
// - A key reads as absent from the moment its removal is requested, and the
//   removal is tried until it succeeds.
// - When a session ends, the keys to remove are written to the keychain before
//   the session is deleted there. A later start continues with them.
// - The database file is compacted after the end of a session.
// - Nothing is written for a session that has ended.
import * as SecureStore from "expo-secure-store";
import { openDatabaseSync, type SQLiteDatabase } from "expo-sqlite";
import Storage from "expo-sqlite/kv-store";

export const RESPONSES_KEY = "bowrain.query-cache";
export const RECENT_PROJECT_KEY = "bowrain.recent-project";
export const LAST_OPENED_KEY = "bowrain.last-opened";
export const DECISIONS_PREFIX = "bowrain.decisions:";
const READING_PREFIX = "bowrain.reading.";

export const decisionsKey = (o: { serverUrl: string; userId: string }) =>
  `${DECISIONS_PREFIX}${o.serverUrl}|${o.userId}`;

/** How one person reads a text; outside a session every reader shares one. */
export const readingKey = (userId: string | undefined) => READING_PREFIX + (userId || "anonymous");

/** What leaves the device at the end of every session. */
const EVERY_END = [RESPONSES_KEY, RECENT_PROJECT_KEY, LAST_OPENED_KEY];

/**
 * What leaves the device when a session ends. When the server ended it, the
 * person's decisions and settings stay for their next sign-in.
 */
export function keysOfSession(
  who: { serverUrl: string; userId?: string } | null,
  signedOut: boolean,
): string[] {
  if (!signedOut) return EVERY_END;
  // Until the server has confirmed the account, the reading is kept without its id.
  const keys = [...EVERY_END, readingKey(undefined)];
  const { serverUrl, userId } = who ?? {};
  if (serverUrl && userId) keys.push(decisionsKey({ serverUrl, userId }), readingKey(userId));
  return keys;
}

/** Where the keychain has what the end of a session has not finished. */
const UNFINISHED_KEY = "bowrain.unfinished-end";

interface Unfinished {
  /** The session has ended, and its own entry in the keychain may still be there. */
  session: boolean;
  keys: string[];
  /** The database file is not compacted yet. */
  file: boolean;
}

const FIRST_WAIT_MS = 100;
const LONGEST_WAIT_MS = 30 * 1000;

/** The keys to remove. */
const removals = new Set<string>();
/** The keys the ended session no longer writes, until the next session starts. */
const closed = new Set<string>();
let sessionLeft = false;
/** The database file is to be compacted when no removal is left. */
let fileLeft = false;
/** What the keychain has under UNFINISHED_KEY. */
let noted: string | null = null;

try {
  noted = SecureStore.getItem(UNFINISHED_KEY);
  const { session, keys, file } = JSON.parse(noted ?? '{"keys":[]}') as Unfinished;
  sessionLeft = session === true;
  fileLeft = file === true;
  for (const key of keys) removals.add(key);
} catch {
  // Without a readable note there is nothing to continue.
}

/** The key-value store's database file. Opened by its name, it is the store's own connection. */
let store: SQLiteDatabase | undefined;
function openStore(): SQLiteDatabase {
  store ??= openDatabaseSync("ExpoSQLiteStorage");
  store.execSync("PRAGMA secure_delete = ON");
  return store;
}

try {
  openStore();
} catch {
  // It is opened again before the file is compacted.
}

/** Compact the database file. It gives an error while another call uses the database. */
async function compactFile(): Promise<void> {
  await openStore().execAsync("VACUUM");
  fileLeft = false;
}

/** The note for what is not finished, or null when all of it is. */
function wanted(): string | null {
  if (!sessionLeft && removals.size === 0 && !fileLeft) return null;
  const unfinished: Unfinished = { session: sessionLeft, keys: [...removals], file: fileLeft };
  return JSON.stringify(unfinished);
}

let noting: Promise<void> = Promise.resolve();

/** Bring the keychain's note in line with what is not finished. */
function note(): Promise<void> {
  noting = noting
    .catch(() => undefined)
    .then(async () => {
      const next = wanted();
      if (next === noted) return;
      if (next === null) await SecureStore.deleteItemAsync(UNFINISHED_KEY);
      else await SecureStore.setItemAsync(UNFINISHED_KEY, next);
      noted = next;
    });
  return noting;
}

/** Bring a note that is in the keychain, or on its way there, in line. */
async function updateNote(): Promise<void> {
  await noting.catch(() => undefined);
  if (noted !== null) await note();
}

/** The last write or removal asked for, by key: a write another request followed is dropped. */
const latest = new Map<string, number>();
let requests = 0;
function ask(key: string): number {
  latest.set(key, ++requests);
  return requests;
}

/** The writes under way, by key. */
const writes = new Map<string, Set<Promise<void>>>();

function write(key: string, value: string): Promise<void> {
  const running = writes.get(key) ?? new Set();
  writes.set(key, running);
  const one = Storage.setItem(key, value);
  running.add(one);
  const done = () => void running.delete(one);
  one.then(done, done);
  return one;
}

/** The removals under way, by key. No write of the key starts before its removal succeeded. */
const attempts = new Map<string, Promise<void>>();

/** Try to remove a key once. */
function remove(key: string): Promise<void> {
  if (!removals.has(key)) return Promise.resolve();
  const underWay = attempts.get(key);
  if (underWay) return underWay;
  const attempt = (async () => {
    const before = [...(writes.get(key) ?? [])];
    await Storage.removeItem(key);
    // The database can run a write that was under way after this removal.
    if (before.length > 0) {
      await Promise.allSettled(before);
      await Storage.removeItem(key);
    }
    removals.delete(key);
  })().finally(() => attempts.delete(key));
  attempts.set(key, attempt);
  return attempt;
}

/** Ask for a removal. The first try starts at once. */
function askRemoval(key: string): void {
  ask(key);
  removals.add(key);
  void remove(key).catch(() => undefined);
}

/** Write a value whose key waits for its removal. */
async function replace(key: string, value: string): Promise<void> {
  const request = ask(key);
  await remove(key);
  // The key leaves the note first, so that no later start removes the new value.
  await updateNote();
  if (latest.get(key) === request) await write(key, value);
}

let removing: Promise<void> | undefined;
/** A removal was asked for while the others are tried. */
let again = false;
/** Ends the wait before the next try. */
let tryNow: (() => void) | undefined;

/** Try the removals until none is left, then compact the file. */
function removeAll(): Promise<void> {
  again = true;
  tryNow?.();
  removing ??= (async () => {
    for (let wait = FIRST_WAIT_MS; ; wait = Math.min(wait * 2, LONGEST_WAIT_MS)) {
      again = false;
      await Promise.allSettled([...removals].map(remove));
      if (removals.size === 0 && fileLeft) await compactFile().catch(() => undefined);
      await updateNote().catch(() => undefined);
      // A removal can end while the note is written.
      const inLine = noted === null || noted === wanted();
      if (removals.size === 0 && !fileLeft && inLine) break;
      if (!again) {
        await new Promise<void>((resolve) => {
          const timer = setTimeout(resolve, wait);
          tryNow = () => {
            clearTimeout(timer);
            resolve();
          };
        });
        tryNow = undefined;
      }
    }
    removing = undefined;
  })();
  return removing;
}

if (removals.size > 0 || fileLeft) void removeAll();

const isGone = (key: string) => removals.has(key) || closed.has(key);

/** The key-value store of the device, for what belongs to the signed-in person. */
export const savedData = {
  async getItem(key: string): Promise<string | null> {
    if (isGone(key)) return null;
    const value = await Storage.getItem(key);
    // The session can end while the value is read.
    return isGone(key) ? null : value;
  },
  getItemSync: (key: string): string | null => (isGone(key) ? null : Storage.getItemSync(key)),
  getAllKeysSync: (): string[] => Storage.getAllKeysSync().filter((key) => !isGone(key)),
  setItem(key: string, value: string): Promise<void> {
    if (closed.has(key)) return Promise.resolve();
    if (removals.has(key) || noted !== null) return replace(key, value);
    ask(key);
    return write(key, value);
  },
  /** Resolves or rejects with the first try. After a failure, the tries go on. */
  removeItem(key: string): Promise<void> {
    askRemoval(key);
    const first = remove(key);
    void removeAll();
    return first;
  },
};

/** Whether the last run has left the end of a session to finish. */
export const hasEndedSession = () => sessionLeft;

/** Remove the keys, and write nothing to them until the next session starts. */
export function closeSavedData(keys: string[]): void {
  for (const key of keys) {
    closed.add(key);
    askRemoval(key);
  }
  fileLeft = true;
  void removeAll();
}

let ending: Promise<void> = Promise.resolve();

/**
 * End a session: `keys` leave the device, and `deleteSession` deletes its entry
 * in the keychain. The keys are gone for the app when this returns. The promise
 * resolves when the session is deleted; the removals that failed go on.
 */
export function endSavedData(keys: string[], deleteSession: () => Promise<void>): Promise<void> {
  sessionLeft = true;
  closeSavedData(keys);
  const end = (async () => {
    await note().catch(() => undefined);
    await deleteSession();
    sessionLeft = false;
    await note().catch(() => undefined);
  })();
  ending = end.catch(() => undefined);
  return end;
}

/** Start a session, whose data is written again. */
export async function startSavedData(): Promise<void> {
  await ending;
  closed.clear();
  sessionLeft = false;
  // A note that still has the ended session would end the new one at the next start.
  await updateNote();
}
