// @vitest-environment jsdom
import React from "react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { LabState } from "@neokapi/kapi-playground/plugins";
import KapiStatus from "./KapiStatus";

const { probe, held } = vi.hoisted(() => ({
  probe: vi.fn(async () => {}),
  held: { state: null as unknown },
}));
vi.mock("@neokapi/kapi-playground/plugins", async (original) => ({
  ...(await original<object>()),
  probePluginCaches: probe,
  usePluginManager: () => ({
    state: held.state,
    descriptors: [],
    modelDescriptors: [],
    counts: { ready: 0, total: 0 },
    ensure: async () => {},
    ensureModel: async () => {},
    bootEngine: async () => {},
  }),
}));
const idle = {
  engine: { phase: "idle" },
  plugins: { pdfium: { phase: "cached" }, "okapi-bridge": { phase: "unavailable" } },
  models: {},
} as unknown as LabState;
const show = (state: Partial<LabState>) => {
  held.state = { ...idle, ...state };
  return render(<KapiStatus logo="/logo.png" />);
};

afterEach(() => {
  cleanup();
  probe.mockClear();
});

describe("what kapi has running", () => {
  it("is absent until something has started", () => {
    const { container } = show({});
    expect(container.innerHTML).toBe("");
    expect(probe).not.toHaveBeenCalled();
  });

  it("appears with a plugin a lab downloads without the engine", () => {
    show({ plugins: { vision: { phase: "downloading" } } as unknown as LabState["plugins"] });
    expect(screen.getByRole("button", { name: /kapi in this browser/ })).toBeTruthy();
  });

  it("says where the files are kept", () => {
    show({
      engine: { phase: "ready", storage: { kind: "memory", reason: "failed", detail: "late" } },
    });
    fireEvent.click(screen.getByRole("button", { name: "kapi in this browser: ready" }));
    expect(screen.getByRole("dialog").textContent).toMatch(/could not be opened this time/);
  });

  it("offers another try when kapi did not start", () => {
    show({ engine: { phase: "error", error: "offline" } });
    fireEvent.click(screen.getByRole("button", { name: "kapi in this browser: did not start" }));
    expect(screen.getByRole("dialog").textContent).toContain("kapi did not start: offline");
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });
});
