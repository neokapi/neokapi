import { beforeEach, expect, it, vi } from "vite-plus/test";
import type { OwnEngineOptions } from "@neokapi/kapi-playground/runtime";
import { createPageEngine } from "./pageEngine";

type Start = (exec: string, wasm: string, opts: OwnEngineOptions) => Promise<{ name: string }>;
const { start, bootShared } = vi.hoisted(() => ({
  start: vi.fn<Start>(),
  bootShared: vi.fn(),
}));

vi.mock("@neokapi/kapi-playground/runtime", () => ({
  startKapiRuntime: start,
  bootKapiRuntime: bootShared,
}));

const URLS = { wasmExecUrl: "/wasm_exec.js", wasmUrl: "/kapi-cli.wasm" };

beforeEach(() => {
  start.mockReset();
  start.mockImplementation(async () => ({ name: "engine" }));
});

it("starts one engine of the page's own, and never the one the labs share", async () => {
  const engine = createPageEngine();
  const first = await engine.runtime(URLS);
  expect(await engine.runtime(URLS)).toBe(first);
  expect(start).toHaveBeenCalledTimes(1);
  expect(bootShared).not.toHaveBeenCalled();
});

it("tells how far the download is while it runs", async () => {
  let ready = (_: { name: string }) => {};
  start.mockImplementation((_e, _w, opts) => {
    opts.onProgress?.({ loaded: 1, total: 4 });
    return new Promise((resolve) => (ready = resolve));
  });
  const engine = createPageEngine();
  const changed = vi.fn();
  engine.subscribe(changed);
  const running = engine.runtime(URLS);
  await vi.waitFor(() => expect(engine.progress()).toEqual({ loaded: 1, total: 4 }));
  ready({ name: "engine" });
  await running;
  expect(engine.progress()).toBeNull();
  expect(changed).toHaveBeenCalledTimes(2);
});

it("stops the engine, and starts another when a file is opened again", async () => {
  const engine = createPageEngine();
  await engine.runtime(URLS);
  const { signal } = start.mock.calls[0][2];
  engine.stop();
  expect(signal?.aborted).toBe(true);
  await engine.runtime(URLS);
  expect(start).toHaveBeenCalledTimes(2);
  expect(start.mock.calls[1][2].signal?.aborted).toBe(false);
});

it("tries again after an engine that failed to start", async () => {
  start.mockRejectedValueOnce(new Error("offline"));
  const engine = createPageEngine();
  await expect(engine.runtime(URLS)).rejects.toThrow("offline");
  await expect(engine.runtime(URLS)).resolves.toEqual({ name: "engine" });
});
