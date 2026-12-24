import { test, expect } from "../fixtures/test";

test.describe("Notification Preferences", () => {
  let wsSlug: string;

  test.beforeAll(async ({ api }) => {
    const ws = await api.getOrCreateWorkspace(
      "E2E Notifications",
      `e2e-notif-${Date.now().toString(36)}`,
    );
    wsSlug = ws.slug;
  });

  test("turn the emails of one category off, and nothing else", async ({ api }) => {
    const before = await api.getNotificationPreferences(wsSlug);
    const task = before.preferences.find((p) => p.category === "task");
    expect(task?.channels.email).toBe(true);

    const after = await api.updateNotificationPreferences(wsSlug, {
      preferences: [{ category: "task", channels: { email: false } }],
    });
    expect(after.preferences).toEqual(
      before.preferences.map((p) =>
        p.category === "task" ? { ...p, channels: { ...p.channels, email: false } } : p,
      ),
    );
    expect(await api.getNotificationPreferences(wsSlug)).toEqual(after);
  });
});
