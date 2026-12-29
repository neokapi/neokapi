// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StripeSandboxDialog } from "./StripeSandboxDialog";

let container: HTMLDivElement;
let root: Root;
const onOpenChange = vi.fn();
const fetched = vi.fn();

beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  container = document.body.appendChild(document.createElement("div"));
  root = createRoot(container);
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

async function show(sandbox: boolean, status: number, answer: object) {
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => {
    fetched(url, init?.method, init?.body);
    return Promise.resolve(new Response(JSON.stringify(answer), { status }));
  });
  await act(async () => {
    root.render(
      <QueryClientProvider client={new QueryClient()}>
        <StripeSandboxDialog
          open
          onOpenChange={onOpenChange}
          workspaceId="ws_1"
          sandbox={sandbox}
        />
      </QueryClientProvider>,
    );
  });
}

const dialog = () => document.querySelector<HTMLElement>("[role='dialog']")!;

async function press(label: string) {
  const button = [...dialog().querySelectorAll("button")].find((b) => b.textContent === label);
  await act(async () => button!.click());
}

describe("the Stripe sandbox of a workspace", () => {
  it.each([
    { sandbox: false, button: "Test payment" },
    { sandbox: true, button: "End payment test" },
  ])("changes the account of the workspace: $button", async ({ sandbox, button }) => {
    await show(sandbox, 200, { sandbox: !sandbox });
    expect(fetched).not.toHaveBeenCalled();
    await press(button);
    await vi.waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(fetched.mock.calls).toEqual([
      ["/api/admin/workspaces/ws_1/stripe-sandbox", "PUT", JSON.stringify({ sandbox: !sandbox })],
    ]);
  });

  it("shows why a workspace cannot test payment, and stays open", async () => {
    await show(false, 409, { error: "Create a new workspace for the test" });
    await press("Test payment");
    await vi.waitFor(() =>
      expect(dialog().textContent).toContain("Create a new workspace for the test"),
    );
    expect(onOpenChange).not.toHaveBeenCalled();
  });
});
