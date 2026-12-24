// The feed stays current while its screen is open: it follows the workspace's
// event stream in the foreground and is read again when an entry is filed.
import { QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook } from "@testing-library/react-native";
import type { ReactNode } from "react";
import { AppState } from "react-native";
import type { AppStateStatus } from "react-native";

import { feedKey } from "../lib/feed";
import { useFeedEvents } from "../lib/feedEvents";
import { createTestQueryClient } from "./testProviders";

type Handlers = { onOpen: () => void; onEvent: (event: object) => void };
const mockStreams: { path: string; on: Handlers; closed: boolean }[] = [];
const mockAuth = {
  session: { accessToken: "t" } as object | null,
  client: {
    follow: (path: string, on: Handlers) => {
      const stream = { path, on, closed: false };
      mockStreams.push(stream);
      return () => {
        stream.closed = true;
      };
    },
  },
};
jest.mock("../lib/auth", () => ({ useAuth: () => mockAuth }));
jest.mock("expo/fetch", () => ({ fetch: jest.fn() }));

describe("useFeedEvents", () => {
  let appState: (status: AppStateStatus) => void;
  beforeEach(() => {
    jest.useFakeTimers();
    mockStreams.length = 0;
    mockAuth.session = { accessToken: "t" };
    jest.spyOn(AppState, "addEventListener").mockImplementation((_type, listener) => {
      appState = listener as (status: AppStateStatus) => void;
      return { remove: jest.fn() };
    });
  });
  afterEach(() => {
    jest.useRealTimers();
    jest.restoreAllMocks();
  });

  async function open() {
    const qc = createTestQueryClient();
    const read = jest.spyOn(qc, "invalidateQueries");
    const hook = await renderHook(() => useFeedEvents("acme", "p1"), {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    });
    return { hook, read };
  }

  it("reads the feed again after a change the feed is filed from", async () => {
    const { read } = await open();
    expect(mockStreams.map((s) => s.path)).toEqual(["/acme/events?project=p1"]);
    const { on } = mockStreams[0];
    const change = (type: string) =>
      on.onEvent({ event: "change", data: JSON.stringify({ type }), id: "" });

    await act(async () => {
      change("editor.block.updated");
      jest.runAllTimers();
    });
    expect(read).not.toHaveBeenCalled();

    await act(async () => {
      change("recipe.changed");
      change("recipe.changed");
      jest.runAllTimers();
    });
    expect(read).toHaveBeenCalledTimes(1);
    expect(read).toHaveBeenCalledWith({ queryKey: feedKey("acme", "p1") });
  });

  it("follows the stream in the foreground only, and while somebody is signed in", async () => {
    const { hook } = await open();
    await act(async () => appState("background"));
    expect(mockStreams[0].closed).toBe(true);
    await act(async () => appState("active"));
    await act(async () => appState("active"));
    expect(mockStreams).toHaveLength(2);

    mockAuth.session = null;
    await hook.rerender({});
    expect(mockStreams[1].closed).toBe(true);
    expect(mockStreams).toHaveLength(2);
  });
});
