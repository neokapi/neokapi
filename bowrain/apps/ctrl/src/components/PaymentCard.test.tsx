// @vitest-environment jsdom
import { existsSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { PaymentState } from "../api";
import { PaymentCard } from "./PaymentCard";

const closed: PaymentState = { open: false, trials: 12, trial_days: 14, test_mode: false };

let container: HTMLDivElement;
let root: Root;
let requests: { method: string; body?: string }[];

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.body.appendChild(document.createElement("div"));
  root = createRoot(container);
  requests = [];
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

/** Shows the card with a server that answers with these states, one for each request. */
async function show(...answers: (PaymentState | { status: number; error: string })[]) {
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    expect(url).toBe("/api/admin/payment");
    requests.push({ method: init?.method ?? "GET", body: init?.body as string | undefined });
    const answer = answers.shift()!;
    const status = "status" in answer ? answer.status : 200;
    return Promise.resolve(new Response(JSON.stringify(answer), { status }));
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    root.render(
      <QueryClientProvider client={client}>
        <PaymentCard />
      </QueryClientProvider>,
    );
  });
  await vi.waitFor(() => expect(container.querySelector("button")).not.toBeNull());
}

const dialog = () => document.querySelector<HTMLElement>("[role='dialog']");

async function press(within: HTMLElement, label: string) {
  const button = [...within.querySelectorAll("button")].find((b) => b.textContent === label);
  await act(async () => button!.click());
}

describe("the payment switch", () => {
  it("shows how many workspaces get their days before it opens payment", async () => {
    const open = { ...closed, open: true, opened_at: "2027-01-04T09:00:00Z" };
    await show(closed, open);
    expect(container.textContent).toContain("Closed");

    await press(container, "Open payment");
    expect(requests).toHaveLength(1);
    expect(dialog()?.textContent).toMatch(/Workspaces without a subscription\s*12/);
    expect(dialog()?.textContent).toMatch(/Days that each one gets\s*14/);

    await press(dialog()!, "Open payment");
    await vi.waitFor(() => expect(dialog()).toBeNull());
    expect(requests[1]).toEqual({ method: "PUT", body: '{"open":true}' });
    expect(container.textContent).toContain("Close payment");
  });

  it("links to a checklist that is in this repository", async () => {
    await show(closed);
    const href = container.querySelector("a")?.getAttribute("href") ?? "";
    const path = href.split("/neokapi/neokapi/blob/main/")[1];
    expect(path).toMatch(/\.md$/);
    expect(existsSync(join(import.meta.dirname, "../../../../..", path))).toBe(true);
  });

  it("changes nothing when the person cancels", async () => {
    await show({ ...closed, open: true });
    await press(container, "Close payment");
    await press(dialog()!, "Cancel");
    expect(dialog()).toBeNull();
    expect(requests).toHaveLength(1);
  });

  it("shows what is missing on a server that cannot sell", async () => {
    await show({ ...closed, not_ready: "the server has no Stripe key" });
    expect(container.textContent).toContain("Not ready: the server has no Stripe key.");
    expect(container.querySelector("button")?.disabled).toBe(true);
  });

  it("shows the reason of a rejected change", async () => {
    await show({ ...closed, test_mode: true }, { status: 409, error: "the price is not active" });
    await press(container, "Open payment");
    expect(dialog()?.textContent).toContain("No payment is real");
    await press(dialog()!, "Open payment");
    await vi.waitFor(() => expect(dialog()?.textContent).toContain("the price is not active"));
  });
});
