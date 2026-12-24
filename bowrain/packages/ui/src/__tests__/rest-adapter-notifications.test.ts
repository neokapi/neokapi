import { describe, it, expect, vi, afterEach } from "vite-plus/test";
import { RestApiAdapter } from "../api/rest-adapter";

/** Pins the notification calls to the methods and paths the server registers. */
describe("notifications", () => {
  afterEach(() => vi.unstubAllGlobals());

  const cases: Array<[string, string, (api: RestApiAdapter) => Promise<unknown>]> = [
    ["GET", "/api/v1/acme/notifications", (api) => api.listNotifications("acme")],
    ["POST", "/api/v1/acme/notifications/n1/read", (api) => api.markNotificationRead("acme", "n1")],
    ["POST", "/api/v1/acme/notifications/read-all", (api) => api.markAllNotificationsRead("acme")],
    ["DELETE", "/api/v1/acme/notifications/n1", (api) => api.deleteNotification("acme", "n1")],
  ];

  for (const [method, path, call] of cases) {
    it(`sends ${method} ${path}`, async () => {
      const fetchMock = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({}));
      vi.stubGlobal("fetch", fetchMock);
      await call(new RestApiAdapter("http://server"));
      const [url, init] = fetchMock.mock.calls[0];
      expect(new URL(url).pathname).toBe(path);
      expect(init?.method ?? "GET").toBe(method);
    });
  }
});
