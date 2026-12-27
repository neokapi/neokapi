import { describe, expect, it, vi } from "vite-plus/test";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ApiProvider, type ApiAdapter, type UsageData } from "@neokapi/ui";
import { PlatformProvider, webPlatform, type PlatformAdapter } from "./platform";
import { followUsageAnswer, UsageDataCard, UsageDataPrompt } from "./usage-data";

const UNANSWERED: UsageData = { allowed: null, ask: true, server_sends: true };

interface Setting {
  usage?: UsageData;
  /** Whether this build of the app can send usage data itself. */
  available?: boolean;
  /** What the server returns when the app is about to show the question. */
  ask?: boolean;
  answer?: (allowed: boolean) => Promise<UsageData>;
}

/** Shows the question and the setting to one account, over a server with one answer. */
function show({ usage, available = true, ask = true, answer }: Setting) {
  let kept = usage;
  const ran: string[] = [];
  const analytics: PlatformAdapter["analytics"] = {
    available,
    start: (id) => ran.push(id),
    stop: () => ran.push("stopped"),
    capture: () => {},
    group: () => {},
  };
  const api = {
    getCurrentUser: vi.fn(async () => ({ id: "u-ada", usage_data: kept })),
    askUsageData: vi.fn(async () => ({ ask })),
    answerUsageData: vi.fn(
      answer ?? (async (allowed: boolean) => (kept = { allowed, ask: false, server_sends: true })),
    ),
  };
  const openExternal = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApiProvider adapter={api as unknown as ApiAdapter}>
        <PlatformProvider platform={{ ...webPlatform({ analytics }), openExternal }}>
          <UsageDataPrompt />
          <UsageDataCard />
        </PlatformProvider>
      </ApiProvider>
    </QueryClientProvider>,
  );
  return { api, ran, openExternal };
}

const question = () => screen.queryByRole("region", { name: "Help improve Bowrain?" });
const setting = () => screen.findByRole("switch", { name: "Send usage data" });

describe("the question about usage data", () => {
  it.each([
    ["No", false, "stopped"],
    ["Yes, send it", true, "u-ada"],
  ])("saves %s for the account and follows it", async (button, allowed, want) => {
    const { api, ran } = show({ usage: UNANSWERED });
    fireEvent.click(await screen.findByRole("button", { name: button }));

    await waitFor(() => expect(question()).toBeNull());
    expect(api.answerUsageData).toHaveBeenCalledWith(allowed);
    expect(new Set(ran)).toEqual(new Set([want]));
    expect((await setting()).getAttribute("aria-checked")).toBe(String(allowed));
  });

  it("tells the server once that it is shown", async () => {
    const { api } = show({ usage: UNANSWERED });
    await screen.findByRole("button", { name: "No" });
    expect(api.askUsageData).toHaveBeenCalledTimes(1);
  });

  it("closes without an answer", async () => {
    const { api, ran } = show({ usage: UNANSWERED });
    fireEvent.click(await screen.findByRole("button", { name: "Close without an answer" }));
    await waitFor(() => expect(question()).toBeNull());
    expect(api.answerUsageData).not.toHaveBeenCalled();
    expect(ran).toEqual([]);
  });

  it("goes when the server has shown it often enough", async () => {
    show({ usage: UNANSWERED, ask: false });
    await setting();
    await waitFor(() => expect(question()).toBeNull());
  });

  it("stays with a message when the answer is not saved", async () => {
    const { ran } = show({
      usage: UNANSWERED,
      answer: () => Promise.reject(new Error("no connection")),
    });
    fireEvent.click(await screen.findByRole("button", { name: "Yes, send it" }));
    await screen.findAllByText("Your answer could not be saved");
    expect(question()).not.toBeNull();
    expect(ran).toEqual([]);
  });

  it("opens the list of what is sent", async () => {
    const { openExternal } = show({ usage: UNANSWERED });
    await screen.findByRole("button", { name: "No" });
    fireEvent.click(screen.getAllByRole("link", { name: "See everything that Bowrain sends" })[0]);
    expect(openExternal).toHaveBeenCalledWith(
      "https://bowrain.cloud/docs/server/security-and-privacy#analytics",
    );
  });

  it.each([
    ["an answered account", { ...UNANSWERED, allowed: false, ask: false }],
    ["a later page of the same sign-in", { ...UNANSWERED, ask: false }],
  ])("is not shown to %s", async (_name, usage) => {
    const { api } = show({ usage });
    await setting();
    expect(question()).toBeNull();
    expect(api.askUsageData).not.toHaveBeenCalled();
  });

  it.each([
    ["an instance without a key", { ...UNANSWERED, server_sends: false }],
    ["a server that keeps no answer", undefined],
  ])("is not shown on %s, and neither is the setting", async (_name, usage) => {
    const { api } = show({ usage, available: false });
    await waitFor(() => expect(api.getCurrentUser).toHaveBeenCalled());
    await act(async () => {});
    expect(question()).toBeNull();
    expect(screen.queryByRole("switch")).toBeNull();
  });
});

describe("the setting for usage data", () => {
  it("stops at a no before the server confirms it", async () => {
    let confirm!: (usage: UsageData) => void;
    const { ran } = show({
      usage: { allowed: true, ask: false, server_sends: true },
      answer: () => new Promise((resolve) => (confirm = resolve)),
    });
    fireEvent.click(await setting());
    await waitFor(() => expect(ran).toEqual(["stopped"]));
    expect((await setting()).getAttribute("aria-checked")).toBe("false");
    await act(async () => confirm({ allowed: false, ask: false, server_sends: true }));
    expect((await setting()).getAttribute("aria-checked")).toBe("false");
  });
});

describe("followUsageAnswer", () => {
  it.each([
    ["a yes", { id: "u-ada", usage_data: { ...UNANSWERED, allowed: true } }, "u-ada"],
    ["a no", { id: "u-ada", usage_data: { ...UNANSWERED, allowed: false } }, "stopped"],
    ["no answer", { id: "u-ada", usage_data: UNANSWERED }, "stopped"],
    ["nobody signed in", null, "stopped"],
  ])("follows %s", (_name, user, want) => {
    const ran: string[] = [];
    followUsageAnswer(
      {
        available: true,
        start: (id) => ran.push(id),
        stop: () => ran.push("stopped"),
        capture: () => {},
        group: () => {},
      },
      user as Parameters<typeof followUsageAnswer>[1],
    );
    expect(ran).toEqual([want]);
  });
});
