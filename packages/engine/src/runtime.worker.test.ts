// The facade over an engine in a Worker, against a stand-in Worker that speaks
// the protocol (protocol.ts): what a tab does when another tab takes its
// workspace over, and when it takes the workspace over itself.
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import type { FromWorker, ToWorker, WorkerBoot } from "./protocol.ts";
import type { StorageInfo } from "./storage.ts";

const enc = new TextEncoder();
const dec = new TextDecoder();

/**
 * What each stand-in Worker reports as its storage when it boots, or
 * "no-answer" when the browser leaves it waiting for the workspace.
 */
let storageFor: (boot: WorkerBoot) => StorageInfo | "no-answer";

class FakeWorker {
  static all: FakeWorker[] = [];
  onmessage: ((ev: { data: FromWorker }) => void) | null = null;
  onerror: ((ev: { message: string }) => void) | null = null;
  received: ToWorker[] = [];
  boot: WorkerBoot | null = null;
  terminated = false;

  constructor() {
    FakeWorker.all.push(this);
  }

  postMessage(msg: ToWorker): void {
    this.received.push(msg);
    if (msg.t === "boot") {
      this.boot = msg.boot;
      const storage = storageFor(msg.boot);
      if (storage === "no-answer") {
        queueMicrotask(() => this.emit({ t: "no-answer", detail: "the browser did not answer" }));
        return;
      }
      // A Worker that opened the kept workspace finds its files there.
      const ops =
        storage.kind === "opfs"
          ? [
              { op: "dir" as const, path: "/kept" },
              { op: "file" as const, path: "/kept/a.txt", data: enc.encode("kept"), mtime: 1 },
            ]
          : [];
      queueMicrotask(() =>
        this.emit({
          t: "ready",
          storage,
          ops,
          cwd: "/",
          abi: { abi: 1, version: "test", functions: ["kapiRun", "kapiPreview", "labInspect"] },
        }),
      );
    }
  }

  emit(msg: FromWorker): void {
    this.onmessage?.({ data: msg });
  }

  /** Answer the call with this id. */
  answer(id: number, value: unknown): void {
    this.emit({ t: "result", id, ok: true, value, cwd: "/" });
  }

  calls(): Extract<ToWorker, { t: "call" }>[] {
    return this.received.filter((m): m is Extract<ToWorker, { t: "call" }> => m.t === "call");
  }

  terminate(): void {
    this.terminated = true;
  }
}

beforeEach(() => {
  vi.resetModules();
  FakeWorker.all = [];
  vi.stubGlobal("Worker", FakeWorker);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

async function boot(opts: { whenHeld?: "memory" | "wait" | "take" } = {}) {
  const { bootKapiRuntime } = await import("./runtime.ts");
  return bootKapiRuntime("http://test/wasm_exec.js", "http://test/kapi-cli.wasm", opts);
}

describe("an engine in a Worker", () => {
  it("is told when another tab takes its workspace over, and carries on in memory with its files", async () => {
    storageFor = (b) => (b.persist ? { kind: "opfs", name: "kapi-x" } : { kind: "memory" });
    const rt = await boot();
    expect(rt.storage.kind).toBe("opfs");
    const owner = FakeWorker.all[0];
    rt.vol.mkdirp("/notes");
    rt.vol.writeFile("/notes/b.txt", enc.encode("mine"));

    const seen: StorageInfo[] = [];
    rt.onStorageChange((info) => seen.push(info));
    const inFlight = rt.run(["status"]);
    await vi.waitFor(() => expect(owner.calls()).toHaveLength(1));

    owner.emit({ t: "lost" });
    await expect(inFlight).rejects.toThrow(/another tab took over the workspace/);
    expect(owner.terminated).toBe(true);
    expect(rt.storage).toEqual({ kind: "memory", reason: "taken" });
    expect(seen).toEqual([{ kind: "memory", reason: "taken" }]);

    // A Worker in memory takes its place and gets the page's files.
    await vi.waitFor(() => expect(FakeWorker.all).toHaveLength(2));
    const next = FakeWorker.all[1];
    expect(next.boot?.persist).toBeNull();
    await vi.waitFor(() => expect(next.received.some((m) => m.t === "vol")).toBe(true));
    const handed = next.received.find((m) => m.t === "vol") as Extract<ToWorker, { t: "vol" }>;
    expect(handed.ops).toContainEqual(
      expect.objectContaining({ op: "file", path: "/notes/b.txt" }),
    );
    expect(dec.decode(rt.vol.readFile("/notes/b.txt"))).toBe("mine");

    // Calls go to it.
    const after = rt.run(["status"]);
    await vi.waitFor(() => expect(next.calls()).toHaveLength(1));
    next.answer(next.calls()[0].id, 0);
    await expect(after).resolves.toBe(0);
  });

  it("takes the workspace over from the tab that holds it", async () => {
    storageFor = (b) =>
      b.whenHeld === "take"
        ? { kind: "opfs", name: "kapi-x" }
        : { kind: "memory", reason: "another-tab" };
    const rt = await boot();
    expect(rt.storage).toEqual({ kind: "memory", reason: "another-tab" });
    const first = FakeWorker.all[0];
    rt.vol.writeFile("/scratch.txt", enc.encode("in memory"));

    // A call in flight finishes on the engine it started on.
    const inFlight = rt.run(["status"]);
    await vi.waitFor(() => expect(first.calls()).toHaveLength(1));
    const seen: StorageInfo[] = [];
    rt.onStorageChange((info) => seen.push(info));
    const taking = rt.takeOver();
    await new Promise((r) => setTimeout(r, 30));
    expect(FakeWorker.all).toHaveLength(1);
    first.answer(first.calls()[0].id, 0);
    await expect(inFlight).resolves.toBe(0);

    await expect(taking).resolves.toEqual({ kind: "opfs", name: "kapi-x" });
    const owner = FakeWorker.all[1];
    expect(owner.boot?.whenHeld).toBe("take");
    expect(first.terminated).toBe(true);
    expect(seen).toEqual([{ kind: "opfs", name: "kapi-x" }]);
    // The kept workspace's files replace the ones the tab held in memory.
    expect(rt.vol.exists("/scratch.txt")).toBe(false);
    expect(dec.decode(rt.vol.readFile("/kept/a.txt"))).toBe("kept");
    // A tab that holds it already resolves at once.
    await expect(rt.takeOver()).resolves.toEqual({ kind: "opfs", name: "kapi-x" });
    expect(FakeWorker.all).toHaveLength(2);
  });

  it("stays as it was when the workspace cannot be taken over", async () => {
    storageFor = (b) =>
      b.whenHeld === "take"
        ? { kind: "memory", reason: "failed", detail: "the pool's files are held elsewhere" }
        : { kind: "memory", reason: "another-tab" };
    const rt = await boot();
    rt.vol.writeFile("/scratch.txt", enc.encode("in memory"));
    await expect(rt.takeOver()).rejects.toThrow(/held elsewhere/);
    expect(FakeWorker.all[1].terminated).toBe(true);
    expect(FakeWorker.all[0].terminated).toBe(false);
    expect(rt.storage).toEqual({ kind: "memory", reason: "another-tab" });
    expect(rt.vol.exists("/scratch.txt")).toBe(true);
  });

  it("starts again in memory when the browser does not answer about the workspace", async () => {
    storageFor = (b) => (b.persist ? "no-answer" : { kind: "memory", reason: "disabled" });
    const rt = await boot();
    expect(rt.storage).toEqual({
      kind: "memory",
      reason: "failed",
      detail: "the browser did not answer",
    });
    // The first Worker is gone, and with it its lock and its hold on the files.
    expect(FakeWorker.all[0].terminated).toBe(true);
    expect(FakeWorker.all[1].boot?.persist).toBeNull();
    expect(FakeWorker.all[1].terminated).toBe(false);
    const running = rt.run(["status"]);
    await vi.waitFor(() => expect(FakeWorker.all[1].calls()).toHaveLength(1));
    FakeWorker.all[1].answer(FakeWorker.all[1].calls()[0].id, 0);
    await expect(running).resolves.toBe(0);

    // What the first Worker had on its way changes nothing.
    FakeWorker.all[0].emit({
      t: "ready",
      storage: { kind: "opfs", name: "kapi-x" },
      ops: [{ op: "dir", path: "/late" }],
      cwd: "/late",
      abi: null,
    });
    FakeWorker.all[0].emit({ t: "vol", ops: [{ op: "dir", path: "/late" }] });
    FakeWorker.all[0].emit({ t: "lost" });
    await new Promise((r) => setTimeout(r, 0));
    expect(rt.storage.reason).toBe("failed");
    expect(rt.vol.exists("/late")).toBe(false);
    expect(FakeWorker.all).toHaveLength(2);
    expect(FakeWorker.all[1].terminated).toBe(false);
  });

  it("stays as it was when the browser does not answer a takeover", async () => {
    storageFor = (b) =>
      b.whenHeld === "take" ? "no-answer" : { kind: "memory", reason: "another-tab" };
    const rt = await boot();
    await expect(rt.takeOver()).rejects.toThrow(/could not take over .* did not answer/);
    expect(FakeWorker.all[1].terminated).toBe(true);
    expect(FakeWorker.all[0].terminated).toBe(false);
    expect(rt.storage).toEqual({ kind: "memory", reason: "another-tab" });
  });

  it("asks the Worker to wait or take over at boot when the page says so", async () => {
    storageFor = () => ({ kind: "opfs", name: "kapi-x" });
    await boot({ whenHeld: "wait" });
    expect(FakeWorker.all[0].boot?.whenHeld).toBe("wait");
  });

  it("runs in memory when the workspace is taken while it starts", async () => {
    storageFor = () => ({ kind: "memory" });
    const { bootKapiRuntime } = await import("./runtime.ts");
    const origPost = FakeWorker.prototype.postMessage;
    let firstBoot = true;
    vi.spyOn(FakeWorker.prototype, "postMessage").mockImplementation(function (
      this: FakeWorker,
      msg: ToWorker,
    ) {
      if (msg.t === "boot" && firstBoot) {
        firstBoot = false;
        this.received.push(msg);
        this.boot = msg.boot;
        queueMicrotask(() => this.emit({ t: "lost" }));
        return;
      }
      origPost.call(this, msg);
    });
    const rt = await bootKapiRuntime("http://test/wasm_exec.js", "http://test/kapi-cli.wasm");
    expect(rt.storage).toEqual({ kind: "memory", reason: "taken" });
    expect(FakeWorker.all[0].terminated).toBe(true);
    expect(FakeWorker.all[1].boot?.persist).toBeNull();
  });
});

describe("an engine of a page's own", () => {
  const URLS = ["http://test/wasm_exec.js", "http://test/kapi-cli.wasm"] as const;

  it("keeps nothing in the browser, and leaves the shared engine and its workspace alone", async () => {
    storageFor = (b) =>
      b.persist ? { kind: "opfs", name: "kapi-x" } : { kind: "memory", reason: "disabled" };
    const { bootKapiRuntime, startKapiRuntime } = await import("./runtime.ts");
    const own = await startKapiRuntime(...URLS);
    expect(own.storage).toEqual({ kind: "memory", reason: "disabled" });

    const shared = await bootKapiRuntime(...URLS, { persist: "docs" });
    expect(shared).not.toBe(own);
    expect(shared.storage.kind).toBe("opfs");
    expect(FakeWorker.all.map((w) => w.boot?.persist)).toEqual([null, "docs"]);

    own.vol.mkdirp("/tmp");
    own.vol.writeFile("/tmp/mine.txt", enc.encode("mine"));
    expect(shared.vol.exists("/tmp/mine.txt")).toBe(false);
  });

  it("reports its download to its caller alone", async () => {
    storageFor = () => ({ kind: "memory", reason: "disabled" });
    const { onBootProgress, startKapiRuntime } = await import("./runtime.ts");
    const everyone = vi.fn();
    onBootProgress(everyone);
    const mine = vi.fn();
    const starting = startKapiRuntime(...URLS, { onProgress: mine });
    FakeWorker.all[0].emit({ t: "progress", progress: { loaded: 1, total: 2 } });
    await starting;
    expect(mine).toHaveBeenCalledWith({ loaded: 1, total: 2 });
    expect(everyone).not.toHaveBeenCalled();
  });

  it("ends with its signal: the Worker stops and calls fail", async () => {
    storageFor = () => ({ kind: "memory", reason: "disabled" });
    const { startKapiRuntime } = await import("./runtime.ts");
    const end = new AbortController();
    const own = await startKapiRuntime(...URLS, { signal: end.signal });
    const inFlight = own.run(["status"]);
    await vi.waitFor(() => expect(FakeWorker.all[0].calls()).toHaveLength(1));
    end.abort();
    await expect(inFlight).rejects.toThrow(/ended this engine/);
    expect(FakeWorker.all[0].terminated).toBe(true);
    await expect(own.run(["status"])).rejects.toThrow(/not running/);
  });

  it("ends while it is still starting", async () => {
    storageFor = () => ({ kind: "memory", reason: "disabled" });
    const { startKapiRuntime } = await import("./runtime.ts");
    const end = new AbortController();
    const starting = startKapiRuntime(...URLS, { signal: end.signal });
    end.abort();
    await expect(starting).rejects.toThrow(/ended this engine/);
    expect(FakeWorker.all[0].terminated).toBe(true);
    await expect(startKapiRuntime(...URLS, { signal: end.signal })).rejects.toThrow(
      /ended this engine/,
    );
    expect(FakeWorker.all).toHaveLength(1);
  });
});
