// @vitest-environment jsdom
import React from "react";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import GateOverlay from "./GateOverlay";
import type { RunGate } from "./useRunGate";
import type { StorageInfo } from "@neokapi/kapi-playground/runtime";

vi.mock("./RunGate", () => ({ default: () => <button>Run experiment</button> }));
let storage: StorageInfo | undefined;
vi.mock("@neokapi/kapi-playground/plugins", () => ({
  usePluginManager: () => ({ state: { engine: { phase: "ready", storage } } }),
}));
afterEach(cleanup);
const gate: RunGate = {
  armed: false,
  ready: false,
  status: "idle",
  bootProgress: null,
  error: null,
  requires: [],
  run: () => {},
};

function Example({
  ready = false,
  extra = false,
}: {
  ready?: boolean;
  extra?: boolean;
}): React.ReactElement {
  return (
    <div>
      <div data-testid="preview">
        <button>Covered action</button>
      </div>
      <div data-testid="already-inert" inert>
        <button>Disabled content</button>
      </div>
      {extra && <button data-testid="late">Late action</button>}
      <GateOverlay gate={{ ...gate, ready }} />
    </div>
  );
}

describe("GateOverlay", () => {
  it("makes covered controls inert and restores their previous state on ready", () => {
    const { rerender } = render(<Example />);
    expect(screen.getByTestId("preview").hasAttribute("inert")).toBe(true);
    expect(screen.getByRole("button", { name: "Run experiment" }).closest("[inert]")).toBeNull();
    rerender(<Example ready />);
    expect(screen.getByTestId("preview").hasAttribute("inert")).toBe(false);
    expect(screen.getByTestId("already-inert").hasAttribute("inert")).toBe(true);
  });

  it("also protects content added during loading", async () => {
    const { rerender } = render(<Example />);
    rerender(<Example extra />);
    await waitFor(() => expect(screen.getByTestId("late").hasAttribute("inert")).toBe(true));
  });

  it("says under the lab that the workspace did not open this time", () => {
    storage = { kind: "memory", reason: "failed", detail: "the browser did not answer" };
    const { rerender } = render(<Example />);
    expect(screen.queryByRole("status")).toBeNull();
    rerender(<Example ready />);
    expect(screen.getByRole("status").textContent).toMatch(/could not be opened this time/);
    storage = { kind: "opfs", name: "kapi" };
    rerender(<Example ready />);
    expect(screen.queryByRole("status")).toBeNull();
  });
});
