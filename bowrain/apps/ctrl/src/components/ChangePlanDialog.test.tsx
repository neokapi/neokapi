// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import catalog from "../generated/plans.json";
import { ChangePlanDialog } from "./ChangePlanDialog";

let container: HTMLDivElement;
let root: Root;

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.body.appendChild(document.createElement("div"));
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

/** Opens the dialog for a workspace on a plan, and returns the bodies that it sends. */
async function open(currentPlan: string) {
  const sent: unknown[] = [];
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    sent.push({ url, method: init?.method, body: JSON.parse(String(init?.body)) });
    return Promise.resolve(new Response("{}", { status: 200 }));
  });
  await act(async () => {
    root.render(
      <QueryClientProvider client={new QueryClient()}>
        <ChangePlanDialog
          open
          onOpenChange={() => {}}
          workspaceId="ws_acme"
          currentPlan={currentPlan}
        />
      </QueryClientProvider>,
    );
  });
  return sent;
}

const choices = () => [...document.querySelectorAll<HTMLButtonElement>("button[aria-pressed]")];

describe("the dialog that sets the plan of a workspace", () => {
  it("has each plan of the generated catalog, and none", async () => {
    await open("team");
    expect(choices().map((b) => b.textContent)).toEqual([
      "No plan",
      ...catalog.plans.map((p) => p.name),
    ]);
    expect(choices().filter((b) => b.ariaPressed === "true")).toHaveLength(1);
    expect(document.body.textContent).toContain("Current plan: Team.");
  });

  it("sends the id of the chosen plan", async () => {
    const sent = await open("team");
    await act(async () => choices()[1].click());
    const change = [...document.querySelectorAll("button")].find(
      (b) => b.textContent === "Change Plan",
    );
    await act(async () => change?.click());
    expect(sent).toEqual([
      expect.objectContaining({ body: expect.objectContaining({ plan: catalog.plans[0].id }) }),
    ]);
  });
});
