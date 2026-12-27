import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { createMemFS } from "./memfs.ts";
import {
  ANSWER_LIMIT_MS,
  NoAnswer,
  applyChanges,
  changesOf,
  describeStorage,
  openPool,
  storageName,
  takeLock,
} from "./storage.ts";
import type { OwnerLocks } from "./storage.ts";

const enc = new TextEncoder();
const dec = new TextDecoder();

/** Run a Node-style fs call to completion. */
function fsCall(fn: (cb: (e: unknown, v?: unknown) => void) => void): unknown {
  let out: unknown;
  fn((e, v) => {
    if (e) throw e;
    out = v;
  });
  return out;
}

describe("the engine's file system changes", () => {
  it("reports every path a write, a rename and a removal touch", () => {
    const seen: string[] = [];
    const mem = createMemFS({ onChange: (p) => seen.push(p) });
    seen.length = 0;
    mem.vol.mkdirp("/p/docs");
    const fd = fsCall((cb) => mem.fs.open("/p/docs/a.json", 0o1101, 0o644, cb)) as number;
    const data = enc.encode("{}");
    fsCall((cb) => mem.fs.write(fd, data, 0, data.length, null, cb));
    fsCall((cb) => mem.fs.rename("/p/docs/a.json", "/p/docs/b.json", cb));
    fsCall((cb) => mem.fs.unlink("/p/docs/b.json", cb));
    expect(new Set(seen)).toEqual(new Set(["/p", "/p/docs", "/p/docs/a.json", "/p/docs/b.json"]));
  });

  it("carries a renamed directory's tree to another file system", () => {
    const from = createMemFS();
    from.vol.mkdirp("/w/sub");
    from.vol.writeFile("/w/sub/x.txt", enc.encode("x"));
    from.setMtime("/w/sub/x.txt", 1234);
    const to = createMemFS();
    applyChanges(to, changesOf(from, ["/w", "/gone"]));
    expect(dec.decode(to.vol.readFile("/w/sub/x.txt"))).toBe("x");
    expect(to.mtime("/w/sub/x.txt")).toBe(1234);

    from.vol.remove("/w/sub");
    applyChanges(to, changesOf(from, ["/w/sub"]));
    expect(to.vol.exists("/w/sub")).toBe(false);
    expect(to.vol.isDir("/w")).toBe(true);
  });
});

describe("storage", () => {
  it("names a key stably and safely", () => {
    expect(storageName("kapi")).toBe(storageName("kapi"));
    expect(storageName("kapi")).not.toBe(storageName("/next/"));
    expect(storageName("/next/")).toMatch(/^kapi-[0-9a-f]{8}$/);
  });

  it("says where the workspace is", () => {
    expect(describeStorage({ kind: "opfs" })).toMatch(/kept in this browser/);
    expect(describeStorage({ kind: "memory", reason: "another-tab" })).toMatch(
      /open in another tab/,
    );
    expect(describeStorage({ kind: "memory", reason: "taken" })).toMatch(/took over/);
  });
});

/**
 * Exclusive Web Locks as the specification grants them: requests queue per
 * name, a signal that aborts a waiting request rejects it with AbortError,
 * and `steal` releases the held lock (its request rejects with AbortError)
 * and is granted at once. Node 22 has no navigator.locks; Node 24 does, and
 * the same cases run against it there.
 */
function specLocks(): OwnerLocks {
  type Waiter = { grant: () => void; reject: (e: Error) => void };
  const held = new Map<string, { reject: (e: Error) => void } | undefined>();
  const queues = new Map<string, Waiter[]>();
  const abort = () => Object.assign(new Error("aborted"), { name: "AbortError" });
  const next = (name: string) => {
    held.delete(name);
    const w = queues.get(name)?.shift();
    w?.grant();
  };
  return {
    request(name, options, callback) {
      return new Promise((resolve, reject) => {
        const run = () => {
          const slot = { reject };
          held.set(name, slot);
          callback().then(
            (v) => {
              if (held.get(name) !== slot) return;
              resolve(v);
              next(name);
            },
            (e: Error) => {
              if (held.get(name) !== slot) return;
              reject(e);
              next(name);
            },
          );
        };
        if (options.steal) {
          held.get(name)?.reject(abort());
          held.delete(name);
          run();
          return;
        }
        if (!held.has(name)) return run();
        const waiter: Waiter = { grant: run, reject };
        const q = queues.get(name) ?? [];
        q.push(waiter);
        queues.set(name, q);
        options.signal?.addEventListener("abort", () => {
          const i = q.indexOf(waiter);
          if (i >= 0) {
            q.splice(i, 1);
            reject(abort());
          }
        });
      });
    },
  };
}

const nodeLocks = (globalThis as { navigator?: { locks?: OwnerLocks } }).navigator?.locks;
const lockManagers: [string, OwnerLocks][] = [["the specification's locks", specLocks()]];
if (nodeLocks) lockManagers.push(["the runtime's navigator.locks", nodeLocks]);

describe.each(lockManagers)("the owner's lock, over %s", (_, locks) => {
  let n = 0;
  const unique = () => `kapi-test-${process.pid}-${++n}`;
  const never = () => {};

  it("is granted to the first tab, and a tab that runs in memory does not get it", async () => {
    const name = unique();
    await expect(takeLock(locks, name, "memory", never, 50)).resolves.toBe(true);
    await expect(takeLock(locks, name, "memory", never, 50)).resolves.toBe(false);
  });

  it("is taken over by a tab that asks to, and the owner is told it lost it", async () => {
    const name = unique();
    let lost = 0;
    await expect(takeLock(locks, name, "memory", () => lost++, 50)).resolves.toBe(true);
    await expect(takeLock(locks, name, "take", never, 50)).resolves.toBe(true);
    await vi.waitFor(() => expect(lost).toBe(1));
    // The tab that took it holds it now.
    await expect(takeLock(locks, name, "memory", never, 50)).resolves.toBe(false);
  });

  it("waits, when asked to, until the owner lets go", async () => {
    const name = unique();
    let release = () => {};
    await new Promise<void>((held) => {
      void locks.request(name, {}, () => {
        held();
        return new Promise<void>((r) => (release = r));
      });
    });
    let granted = false;
    const waiting = takeLock(locks, name, "wait", never).then((ok) => (granted = ok));
    await new Promise((r) => setTimeout(r, 50));
    expect(granted).toBe(false);
    release();
    await waiting;
    expect(granted).toBe(true);
  });

  it("is let go of when the workspace does not open", async () => {
    const name = unique();
    let lost = 0;
    let letGo = () => {};
    const until = new Promise<void>((r) => (letGo = r));
    await expect(takeLock(locks, name, "memory", () => lost++, 50, until)).resolves.toBe(true);
    letGo();
    await expect(takeLock(locks, name, "memory", never, 50)).resolves.toBe(true);
    expect(lost).toBe(0);
  });
});

describe("opening the pool", () => {
  const never = <T>() => new Promise<T>(() => {});
  /** What the browser answers when the Worker asks for one of the pool's files. */
  let openFile: () => Promise<{ close(): void }>;
  /** How many of them the Worker asked for, of the pool's two. */
  let asked: number;
  let locks: OwnerLocks;

  beforeEach(() => {
    vi.useFakeTimers();
    locks = specLocks();
    openFile = async () => ({ close() {} });
    asked = 0;
    const file = { kind: "file", createSyncAccessHandle: () => (asked++, openFile()) };
    const dir = {
      getDirectoryHandle: async () => dir,
      async *values() {
        yield file;
        yield file;
      },
    };
    vi.stubGlobal(
      "FileSystemFileHandle",
      class {
        createSyncAccessHandle() {}
      },
    );
    vi.stubGlobal("navigator", { locks, storage: { getDirectory: async () => dir } });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const lockIsFree = () => takeLock(locks, `${storageName("kapi")}:owner`, "memory", () => {}, 50);

  /** Open the pool and answer how that ended, with the time it took. */
  async function open(sqlite3: { installOpfsSAHPoolVfs(): Promise<unknown> }) {
    const from = Date.now();
    let end: { result?: unknown; error?: unknown } | null = null;
    void openPool(sqlite3 as never, "kapi").then(
      (result) => (end = { result }),
      (error: unknown) => (end = { error }),
    );
    for (let i = 0; !end && i < 200; i++) await vi.advanceTimersByTimeAsync(100);
    return { ...(end ?? {}), took: Date.now() - from } as {
      result?: unknown;
      error?: unknown;
      took: number;
    };
  }

  it("answers with the pool and keeps the lock", async () => {
    const pool = { reserveMinimumCapacity: async () => {} };
    const { result } = await open({ installOpfsSAHPoolVfs: async () => pool });
    expect(result).toMatchObject({ pool, info: { kind: "opfs" } });
    expect(vi.getTimerCount()).toBe(0);
    vi.useRealTimers();
    await expect(lockIsFree()).resolves.toBe(false);
  });

  it.each([
    ["checking the pool's files", () => (openFile = never), async () => ({})],
    ["installing the pool", () => {}, never],
    ["reserving its files", () => {}, async () => ({ reserveMinimumCapacity: never })],
  ])("gives up when the browser does not answer while %s", async (_, before, install) => {
    before();
    const { error, took } = await open({ installOpfsSAHPoolVfs: install });
    expect(error).toBeInstanceOf(NoAnswer);
    expect(took).toBeGreaterThanOrEqual(ANSWER_LIMIT_MS);
    expect(took).toBeLessThan(ANSWER_LIMIT_MS + 500);
  });

  it("gives the slow steps of one opening one limit", async () => {
    const slow = <T>(answer: T) =>
      new Promise<T>((r) => setTimeout(() => r(answer), ANSWER_LIMIT_MS * 0.6));
    const { error, took } = await open({
      installOpfsSAHPoolVfs: () => slow({ reserveMinimumCapacity: () => slow(undefined) }),
    });
    expect(error).toBeInstanceOf(NoAnswer);
    expect(took).toBeLessThan(ANSWER_LIMIT_MS + 500);
  });

  it("does nothing more when the answer comes after it gave up", async () => {
    let answer = (_: { close(): void }) => {};
    const close = vi.fn();
    openFile = () => new Promise((r) => (answer = r));
    const install = vi.fn(async () => ({}));
    const request = vi.spyOn(locks, "request");
    const { error } = await open({ installOpfsSAHPoolVfs: install });
    expect(error).toBeInstanceOf(NoAnswer);

    answer({ close });
    await vi.advanceTimersByTimeAsync(ANSWER_LIMIT_MS * 4);
    // It closes the file it was given, and asks for no other and no lock.
    expect(close).toHaveBeenCalledOnce();
    expect(asked).toBe(1);
    expect(install).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledOnce();
    expect(vi.getTimerCount()).toBe(0);
  });

  it("goes on in memory and lets go of the lock when the pool does not open", async () => {
    const { result } = await open({
      installOpfsSAHPoolVfs: async () => Promise.reject(new Error("no room")),
    });
    expect(result).toEqual({ kind: "memory", reason: "failed", detail: "no room" });
    vi.useRealTimers();
    await expect(lockIsFree()).resolves.toBe(true);
  });

  it("goes on in memory and lets go of the lock when another context has the files", async () => {
    openFile = async () => Promise.reject(new Error("NoModificationAllowedError"));
    const { result } = await open({ installOpfsSAHPoolVfs: never });
    expect(result).toMatchObject({ reason: "failed", detail: expect.stringMatching(/elsewhere/) });
    vi.useRealTimers();
    await expect(lockIsFree()).resolves.toBe(true);
  });
});

// A page without Web Locks (an older runtime, or a context that is not
// secure) cannot name an owner, so the workspace stays in memory.
describe("a page without Web Locks", () => {
  it("keeps the workspace in memory and says the browser cannot keep it", async () => {
    vi.stubGlobal(
      "FileSystemFileHandle",
      class {
        createSyncAccessHandle() {}
      },
    );
    vi.stubGlobal("navigator", { storage: { getDirectory: async () => ({}) } });
    try {
      await expect(openPool({} as never, "kapi")).resolves.toEqual({
        kind: "memory",
        reason: "unsupported",
      });
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
