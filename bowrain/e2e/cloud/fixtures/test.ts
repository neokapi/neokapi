/**
 * Playwright test fixture that provides:
 * - Virtual WebAuthn authenticator (via CDP)
 * - Fresh user registration through Keycloak (email + passkey)
 * - Authenticated BowrainAPI client
 * - Cleanup of test user after tests
 *
 * Environment variables:
 *   BOWRAIN_URL             — Server URL (default: http://localhost:8080)
 *   KEYCLOAK_URL            — Keycloak URL (default: derived from BOWRAIN_URL)
 *   KEYCLOAK_ADMIN_PASSWORD — Keycloak admin password (required)
 *   E2E_USER_EMAIL          — Override test user email (default: auto-generated)
 */

import {
  test as base,
  expect,
  type Browser,
  type BrowserContext,
  type CDPSession,
  type Page,
} from "@playwright/test";
import { KeycloakAdmin } from "../helpers/keycloak-admin";
import { BowrainAPI, waitForReady, type ReadinessInfo } from "../helpers/api-client";

// ── Configuration ──────────────────────────────────────────────────────

const BOWRAIN_URL = process.env.BOWRAIN_URL || "http://localhost:8080";

/**
 * Derive the Keycloak admin API URL.
 * On Azure, the admin API is only accessible via the Container App's internal FQDN
 * (KC_HOSTNAME_ADMIN), not the public Front Door URL. Set KEYCLOAK_ADMIN_URL to override.
 */
function defaultKeycloakAdminUrl(): string {
  if (process.env.KEYCLOAK_ADMIN_URL) return process.env.KEYCLOAK_ADMIN_URL;
  if (process.env.KEYCLOAK_URL) return process.env.KEYCLOAK_URL;
  const url = new URL(BOWRAIN_URL);
  if (url.hostname === "localhost") {
    return `http://localhost:8180`;
  }
  // Cloud: use the internal Container App FQDN if available, otherwise public URL.
  return `https://auth.${url.hostname.replace(/^www\./, "")}`;
}

const KEYCLOAK_ADMIN_URL = defaultKeycloakAdminUrl();
const KEYCLOAK_ADMIN_PASSWORD = process.env.KEYCLOAK_ADMIN_PASSWORD || "admin";

function testUserEmail(): string {
  return process.env.E2E_USER_EMAIL || newUserEmail();
}

function newUserEmail(): string {
  const id = Math.random().toString(36).slice(2, 8);
  return `e2e-${id}@test.bowrain.cloud`;
}

// ── Fixtures ───────────────────────────────────────────────────────────

export interface AuthContext {
  email: string;
  name: string;
  /** Session cookie value extracted after OIDC login. */
  sessionToken: string;
}

export interface WorkerFixtures {
  auth: AuthContext;
}

export interface TestFixtures {
  kcAdmin: KeycloakAdmin;
  readiness: ReadinessInfo;
  api: BowrainAPI;
  authenticatedPage: Page;
  /** Registers one more person. They have no workspace yet. */
  newPerson: () => Promise<AuthContext>;
  /** The API with the session of a person. */
  apiFor: (person: AuthContext) => BowrainAPI;
  /** Opens a page with the session cookie of a person. */
  pageFor: (person: AuthContext) => Promise<Page>;
}

export const test = base.extend<TestFixtures, WorkerFixtures>({
  // eslint-disable-next-line no-empty-pattern
  kcAdmin: async ({}, use) => {
    await use(keycloakAdmin());
  },

  // eslint-disable-next-line no-empty-pattern
  readiness: async ({}, use) => {
    const info = await waitForReady(BOWRAIN_URL);
    await use(info);
  },

  auth: [
    async ({ browser }, use) => {
      const kcAdmin = keycloakAdmin();
      const auth = await registerPerson(browser, kcAdmin, testUserEmail());
      await use(auth);
      await kcAdmin.deleteUserByEmail(auth.email);
    },
    { scope: "worker" },
  ],

  newPerson: async ({ browser, kcAdmin }, use) => {
    const emails: string[] = [];
    await use(async () => {
      const email = newUserEmail();
      emails.push(email);
      return registerPerson(browser, kcAdmin, email);
    });
    for (const email of emails) await kcAdmin.deleteUserByEmail(email);
  },

  pageFor: async ({ browser }, use) => {
    const contexts: BrowserContext[] = [];
    await use(async (person) => {
      const context = await signedInContext(browser, person);
      contexts.push(context);
      return context.newPage();
    });
    for (const context of contexts) await context.close();
  },

  // eslint-disable-next-line no-empty-pattern
  apiFor: async ({}, use) => {
    await use((person) => new BowrainAPI(BOWRAIN_URL, person.sessionToken));
  },

  api: async ({ apiFor, auth }, use) => {
    await use(apiFor(auth));
  },

  authenticatedPage: async ({ pageFor, auth }, use) => {
    await use(await pageFor(auth));
  },
});

export { expect };

// ── People ─────────────────────────────────────────────────────────────

function keycloakAdmin(): KeycloakAdmin {
  return new KeycloakAdmin({
    baseUrl: KEYCLOAK_ADMIN_URL,
    adminPassword: KEYCLOAK_ADMIN_PASSWORD,
  });
}

/** Registers a person in Keycloak with a passkey, and signs them in to Bowrain. */
async function registerPerson(
  browser: Browser,
  kcAdmin: KeycloakAdmin,
  email: string,
): Promise<AuthContext> {
  // Clean up any leftover user from a previous run.
  await kcAdmin.deleteUserByEmail(email);

  // Create a fresh browser context with a virtual WebAuthn authenticator.
  const context = await browser.newContext({
    baseURL: BOWRAIN_URL,
    viewport: { width: 1280, height: 800 },
  });
  const page = await context.newPage();
  const cdp = await context.newCDPSession(page);
  await enableVirtualAuthenticator(cdp);

  // ── Step 1: Navigate to app → SSO → Keycloak ──────────────

  await page.goto("/");
  await expect(page.getByRole("button", { name: /sign in/i })).toBeVisible({
    timeout: 15_000,
  });
  await page.getByRole("button", { name: /sign in/i }).click();

  // Now on Keycloak login page. Click "Register".
  await expect(page.getByRole("link", { name: /register/i })).toBeVisible({
    timeout: 15_000,
  });
  await page.getByRole("link", { name: /register/i }).click();

  // ── Step 2: Fill registration form ─────────────────────────

  await expect(page.locator("#email")).toBeVisible({ timeout: 10_000 });
  await page.locator("#email").fill(email);

  // Handle first/last name fields if present.
  if (
    await page
      .locator("#firstName")
      .isVisible()
      .catch(() => false)
  ) {
    await page.locator("#firstName").fill("E2E");
  }
  if (
    await page
      .locator("#lastName")
      .isVisible()
      .catch(() => false)
  ) {
    await page.locator("#lastName").fill("Test User");
  }

  await page.getByRole("button", { name: /register/i }).click();

  // ── Step 3: Handle email verification ──────────────────────
  // Keycloak requires email verification. We use the admin API
  // to mark it verified, keeping the passkey enrollment action.

  // Wait a moment for Keycloak to create the user.
  await page.waitForTimeout(1_000);

  const user = await kcAdmin.findUser(email);
  if (user) {
    await kcAdmin.verifyEmail(user.id);
  }

  // Check if we landed on the verify-email page.
  const onVerifyPage = await page
    .getByText(/verify.*email|check.*inbox/i)
    .isVisible({ timeout: 5_000 })
    .catch(() => false);

  if (onVerifyPage) {
    // Re-initiate the OIDC flow — Keycloak will pick up the existing
    // session and proceed to the next required action (passkey enrollment).
    await page.goto(`${BOWRAIN_URL}/api/v1/auth/login`);
  }

  // ── Step 4: Passkey enrollment ─────────────────────────────
  // Keycloak shows the WebAuthn register page. The useScript hook
  // auto-triggers navigator.credentials.create() which the virtual
  // authenticator handles. If there's a "Register" button, click it.

  // Wait for either:
  // a) The passkey registration page
  // b) Direct redirect to the app (if passkey enrollment was skipped)
  //
  // The realm's required action is webauthn-register-passwordless, which
  // renders webauthn-register.ftl, so the branded page is served and its
  // button carries #authenticateWebAuthnButton. The submit-button match
  // covers a theme that falls back to keycloakify's stock page.
  const passkeyButton = page
    .locator("#authenticateWebAuthnButton")
    .or(page.getByRole("button", { name: /^register$/i }));
  const inApp = page
    .locator("[data-testid='nav-home']")
    .or(page.getByText(/workspace|create.*workspace/i));

  await expect(passkeyButton.or(inApp)).toBeVisible({ timeout: 20_000 });

  if (await passkeyButton.isVisible().catch(() => false)) {
    // The useScript hook should auto-trigger the WebAuthn ceremony.
    // If it hasn't fired yet, click the button to trigger it.
    await passkeyButton.click().catch(() => {
      // Already triggered by useScript — that's fine.
    });

    // Wait for Keycloak to process the registration and redirect to the
    // app, or to answer with its passkey error page. The error page names
    // the cause (a script that threw, a rejected attestation), so the
    // fixture fails with that text at once. Waiting out the redirect
    // instead cost 30s per test, and across the suite that outran the CI
    // step's timeout before Playwright printed any error at all.
    const passkeyError = page.getByRole("heading", { name: /passkey error/i });
    // Promise.any settles on the first to succeed and hands the loser a
    // handler, so its later timeout is not an unhandled rejection.
    await Promise.any([
      page.waitForURL((url) => !url.href.includes("/realms/"), { timeout: 30_000 }),
      passkeyError.waitFor({ timeout: 30_000 }),
    ]);
    if (await passkeyError.isVisible().catch(() => false)) {
      const body = (await page.locator("body").innerText()).replace(/\s+/g, " ").trim();
      throw new Error(`Keycloak rejected the passkey registration: ${body}`);
    }
  }

  // ── Step 5: Extract session token ──────────────────────────

  // Wait for the app to fully load (ensures the callback was processed).
  await page.waitForLoadState("networkidle");

  // The session cookie has path=/api/ — get all cookies for the domain.
  const allCookies = await context.cookies();
  const sessionCookie = allCookies.find((c) => c.name === "bowrain_session");
  if (!sessionCookie) {
    throw new Error(
      `No bowrain_session cookie after login.\n` +
        `URL: ${page.url()}\n` +
        `Cookies: ${allCookies.map((c) => `${c.name}(${c.path})`).join(", ")}`,
    );
  }

  await context.close();
  return { email, name: "E2E Test User", sessionToken: sessionCookie.value };
}

/** A browser that holds nothing but the session cookie of a person. */
async function signedInContext(browser: Browser, person: AuthContext): Promise<BrowserContext> {
  const context = await browser.newContext({
    baseURL: BOWRAIN_URL,
    viewport: { width: 1280, height: 800 },
  });
  const url = new URL(BOWRAIN_URL);
  await context.addCookies([
    {
      name: "bowrain_session",
      value: person.sessionToken,
      domain: url.hostname,
      path: "/api/",
      httpOnly: true,
      sameSite: "Lax",
      secure: url.protocol === "https:",
    },
  ]);
  return context;
}

// ── Virtual WebAuthn Authenticator ─────────────────────────────────────

async function enableVirtualAuthenticator(cdp: CDPSession): Promise<string> {
  await cdp.send("WebAuthn.enable" as any, { enableUI: false });

  const result = await cdp.send("WebAuthn.addVirtualAuthenticator" as any, {
    options: {
      protocol: "ctap2",
      transport: "internal",
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  });

  return (result as any).authenticatorId;
}
