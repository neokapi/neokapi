/**
 * Plan passthrough from the landing page. A visitor who clicks "Start free
 * trial" on a paid tier arrives at the app root with `?plan=<id>`, and the app
 * pre-selects that plan on the billing page after signup. There is no seat count
 * in it: the server bills the custodians the workspace has.
 *
 * The plan must survive the OIDC round-trip: a brand-new visitor hits the app
 * unauthenticated, bounces to the identity provider, and returns to `/` with the
 * query string gone. We stash it in a short-lived cookie before the redirect —
 * the same mechanism `JoinPage` uses to return the user to `/join/:code` after
 * OIDC — and restore it once they land back: an already-onboarded user is caught
 * by the index route; a brand-new one by the welcome/onboarding step.
 *
 * The plan is only a HINT. The server re-validates it on checkout
 * (`HandleCreateCheckout` → `billing.SelfServePlans`) and resolves the price, so
 * the client trusts nothing here beyond "is this one of the self-serve ids".
 */

// The self-serve plans a landing CTA may pre-select. Mirrors
// billing.SelfServePlans (Pro, Team) — the server is authoritative and rejects
// anything else, so this is only a client-side allowlist that ignores junk.
export const SELF_SERVE_PLANS = ["pro", "team"] as const;

export type IntendedPlan = (typeof SELF_SERVE_PLANS)[number];

export function isIntendedPlan(value: unknown): value is IntendedPlan {
  return typeof value === "string" && (SELF_SERVE_PLANS as readonly string[]).includes(value);
}

/** validateSearch coercer: keep a valid self-serve plan id, drop anything else. */
export function searchPlan(value: unknown): IntendedPlan | undefined {
  return isIntendedPlan(value) ? value : undefined;
}

export interface IntendedPlanSelection {
  plan: IntendedPlan;
}

const COOKIE = "bowrain_intended_plan";

/**
 * Stash the intended plan before an auth redirect so it survives OIDC +
 * onboarding. Short-lived (1h) and SameSite=Lax so it rides the top-level GET
 * back from the identity provider but expires quickly if the user never returns.
 */
export function stashIntendedPlan(sel: IntendedPlanSelection): void {
  document.cookie = `${COOKIE}=${encodeURIComponent(`plan=${sel.plan}`)}; path=/; max-age=3600; SameSite=Lax`;
}

/** Read + validate the stashed intended plan, or null if none/invalid. */
export function readIntendedPlan(): IntendedPlanSelection | null {
  const raw = document.cookie
    .split("; ")
    .find((c) => c.startsWith(`${COOKIE}=`))
    ?.slice(COOKIE.length + 1);
  if (!raw) return null;
  const params = new URLSearchParams(decodeURIComponent(raw));
  const plan = params.get("plan");
  if (!isIntendedPlan(plan)) return null;
  return { plan };
}

/** Clear the stash once consumed (or when routing to billing). */
export function clearIntendedPlan(): void {
  document.cookie = `${COOKIE}=; path=/; max-age=0; SameSite=Lax`;
}
