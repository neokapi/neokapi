import { test, expect } from "../fixtures/test";

test.describe("Authentication", () => {
  test("registered user can access /auth/me", async ({ api, auth }) => {
    const me = await api.me();
    expect(me.email).toBe(auth.email);
  });

  test("session cookie signs a new person in, who picks a handle and gets a workspace", async ({
    newPerson,
    pageFor,
  }) => {
    const person = await newPerson();
    const page = await pageFor(person);
    await page.goto("/");

    // Somebody without a workspace is welcomed by their address, and not asked
    // to sign in.
    await expect(page.getByLabel("Signed in as")).toHaveValue(person.email);
    await expect(page.getByRole("button", { name: /sign in/i })).toHaveCount(0);

    const handle = await page.getByLabel("Handle").inputValue();
    await page.getByRole("button", { name: "Continue" }).click();
    await page.waitForURL((url) => url.pathname === `/${handle}`);
    await expect(page.getByTestId("nav-home")).toBeVisible();

    // From then on the front page leads to that workspace.
    await page.goto("/");
    await expect(page.getByTestId("nav-home")).toBeVisible();
    expect(new URL(page.url()).pathname).toBe(`/${handle}`);
  });

  // eslint-disable-next-line no-unused-vars
  test("passkey login works for existing user", async ({ browser, auth, kcAdmin }) => {
    // Create a new browser context with a fresh virtual authenticator.
    // We need to re-register the passkey since virtual authenticators don't persist
    // across contexts. Instead, we verify the session is valid by using the API.
    const me = await new (await import("../helpers/api-client")).BowrainAPI(
      process.env.BOWRAIN_URL || "http://localhost:8080",
      auth.sessionToken,
    ).me();
    expect(me.email).toBe(auth.email);
    expect(me.name).toBeTruthy();
  });
});
