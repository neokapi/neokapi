import { describe, it, expect, vi, beforeEach } from "vite-plus/test";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { ApiProvider, type ApiAdapter, type NotificationInfo } from "@neokapi/ui";
import { PlatformProvider, webPlatform } from "../platform";
import { useNotifications } from "./useNotifications";

const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => navigate }));

const note = (link_url?: string): NotificationInfo => ({
  id: "n1",
  user_id: "u1",
  type: "task.assigned",
  title: "Review the French translations",
  body: "",
  link_url,
  read: false,
  created_at: "2026-12-24T03:00:00Z",
});

function setup(list: NotificationInfo[]) {
  const openExternal = vi.fn();
  const api = {
    listNotifications: vi.fn(async () => ({ notifications: list, unread_count: list.length })),
    markNotificationRead: vi.fn(async () => {}),
    markAllNotificationsRead: vi.fn(async () => {}),
    deleteNotification: vi.fn(async () => {}),
  };
  const client = new QueryClient();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <PlatformProvider platform={{ ...webPlatform(), openExternal }}>
        <ApiProvider adapter={api as unknown as ApiAdapter}>{children}</ApiProvider>
      </PlatformProvider>
    </QueryClientProvider>
  );
  const { result } = renderHook(() => useNotifications("acme"), { wrapper });
  return { api, openExternal, result };
}

describe("useNotifications", () => {
  beforeEach(() => navigate.mockClear());

  it("reads the list and the unread count", async () => {
    const { result } = setup([note()]);
    await waitFor(() => expect(result.current.unreadCount).toBe(1));
    expect(result.current.notifications).toHaveLength(1);
  });

  it("opens a page of the app through the router, with its search", () => {
    const { result, openExternal } = setup([]);
    result.current.onNotificationClick(note("/acme/p/p1/s/main/review?proposals=true"));
    expect(navigate).toHaveBeenCalledWith({ href: "/acme/p/p1/s/main/review?proposals=true" });
    expect(openExternal).not.toHaveBeenCalled();
  });

  it("opens another site outside the app", () => {
    const { result, openExternal } = setup([]);
    result.current.onNotificationClick(note("https://github.com/acme/web/pull/7"));
    expect(openExternal).toHaveBeenCalledWith("https://github.com/acme/web/pull/7");
    expect(navigate).not.toHaveBeenCalled();
  });

  it("goes nowhere for a notification with no address", () => {
    const { result, openExternal } = setup([]);
    result.current.onNotificationClick(note());
    expect(navigate).not.toHaveBeenCalled();
    expect(openExternal).not.toHaveBeenCalled();
  });

  it("reads the list again after a change", async () => {
    const { api, result } = setup([note()]);
    await waitFor(() => expect(result.current.unreadCount).toBe(1));
    act(() => result.current.onMarkNotificationRead("n1"));
    await waitFor(() => expect(api.listNotifications).toHaveBeenCalledTimes(2));
    act(() => result.current.onMarkAllNotificationsRead());
    await waitFor(() => expect(api.listNotifications).toHaveBeenCalledTimes(3));
    act(() => result.current.onDeleteNotification("n1"));
    await waitFor(() => expect(api.listNotifications).toHaveBeenCalledTimes(4));
    expect(api.markNotificationRead).toHaveBeenCalledWith("acme", "n1");
    expect(api.deleteNotification).toHaveBeenCalledWith("acme", "n1");
  });
});
