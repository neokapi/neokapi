import { test, expect } from "@playwright/test";
import { injectMockBackend } from "./mock-backend";

/**
 * Tests for the connection indicator in the TopBar and the
 * connection-state-changed event handling in App.tsx.
 *
 * When the server cannot be reached the TopBar says the app is offline,
 * beside a Retry button that asks the backend to reconnect now.
 */

/** Push a connection state through the mocked Wails event + binding pair. */
async function setConnectionState(page: any, state: string) {
  await page.evaluate(
    ({ state }: { state: string }) => {
      const ids = (window as any).__wailsIDs;
      const mock = (window as any).__wailsMock;

      // Counted, so a test can wait for the app to have read the new state
      // instead of waiting for time to pass.
      mock[ids.GetConnectionState] = () => {
        (window as any).__connectionStateReads = ((window as any).__connectionStateReads ?? 0) + 1;
        return {
          state,
          server_url: "http://mock-server",
          user_name: "Test User",
          workspace: "personal",
        };
      };

      const listeners = (window as any).__wailsEventListeners?.["connection-state-changed"];
      if (listeners) {
        for (const fn of listeners) {
          fn({ data: { state } });
        }
      }
    },
    { state },
  );
}

/**
 * Helper: inject mock backend and start in connected server mode
 * (skipping the ServerConnect screen).
 */
async function setupConnected(page: any) {
  await injectMockBackend(page);
  await page.addInitScript(() => {
    (window as any).__skipConnection = "server";
  });
  await page.goto("/");
  await page
    .getByTestId("empty-projects")
    .or(page.getByTestId("nav-translate"))
    .first()
    .waitFor({ state: "visible", timeout: 10000 });
}

test("should show Offline status when connection-state-changed event fires", async ({ page }) => {
  await setupConnected(page);

  await setConnectionState(page, "offline");
  await expect(page.getByTestId("connection-offline")).toBeVisible({ timeout: 5000 });

  await setConnectionState(page, "connected");
  await expect(page.getByTestId("connection-offline")).toBeHidden({ timeout: 5000 });
});

test("offers Retry while offline and calls the backend", async ({ page }) => {
  await setupConnected(page);
  await page.evaluate(() => {
    const ids = (window as any).__wailsIDs;
    const mock = (window as any).__wailsMock;
    (window as any).__retryCalls = 0;
    mock[ids.RetryConnection] = () => {
      (window as any).__retryCalls += 1;
      return { state: "offline", server_url: "http://mock-server", workspace: "personal" };
    };
  });

  await setConnectionState(page, "offline");
  await expect(page.getByTestId("connection-offline")).toBeVisible({ timeout: 5000 });

  await page.getByTestId("connection-retry").click();
  await expect
    .poll(async () => page.evaluate(() => (window as any).__retryCalls))
    .toBeGreaterThan(0);
});

test("reports an attempt in flight while reconnecting", async ({ page }) => {
  await setupConnected(page);

  await setConnectionState(page, "offline");
  await expect(page.getByTestId("connection-offline")).toBeVisible({ timeout: 5000 });

  const reads = await page.evaluate(() => (window as any).__connectionStateReads ?? 0);
  await setConnectionState(page, "reconnecting");
  // The app reads the state again on the event; once it has, the indicator
  // shows what that read decided, and the app stays mounted.
  await expect
    .poll(async () => page.evaluate(() => (window as any).__connectionStateReads ?? 0))
    .toBeGreaterThan(reads);
  await expect(page.getByTestId("connection-reconnecting")).toBeVisible();
  // The attempt takes the place of Retry.
  await expect(page.getByTestId("connection-retry")).toBeHidden();
});
