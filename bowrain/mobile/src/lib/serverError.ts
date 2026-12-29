// What the app shows for an error of the server. Every screen that shows one takes
// its text from here.
//
// App Store Review Guidelines 3.1.1(a): outside the US storefront, an app has no
// call to action for a purchase outside the app. Some sentences of the server tell
// the owner how to subscribe, pay or add a seat. For each of these codes the app has
// a sentence of its own, which has the fact and no way to buy.
import { ApiError } from "@neokapi/bowrain-client";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { entryOf } from "./labels";
import type { ReadOnly } from "./readOnly";

const noMoreEditors = () =>
  t("No more people can change the voice and the terms in this workspace.");

/** A day as the reader's language writes it, "28 February". */
function dayOf(iso: string): string | undefined {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return undefined;
  return at.toLocaleDateString(activeLocale(), { day: "numeric", month: "long" });
}

/** The codes of purchaseCodes.json, which a test of the server's `apierror` keeps complete. */
const OWN: Record<string, (body: { resets_at?: unknown }) => string> = {
  workspace_read_only: () =>
    t("This workspace is read-only. You can read everything, but you can't change it."),
  credits_exhausted: ({ resets_at }) => {
    const day = typeof resets_at === "string" ? dayOf(resets_at) : undefined;
    return day
      ? t("This workspace has no AI credits left. The next ones come on {day}.", { day })
      : t("This workspace has no AI credits left.");
  },
  upgrade_required: () => t("This workspace does not include this feature."),
  editor_seats_reached: noMoreEditors,
  editor_seats_planned: noMoreEditors,
};

/** The app's own sentence for an error, where the server's one leads to a purchase. */
export function ownErrorText(error: unknown): string | undefined {
  const body = ((error instanceof ApiError ? error.body : error) ?? {}) as {
    code?: unknown;
    error?: unknown;
    resets_at?: unknown;
  };
  for (const value of [body.code, body.error]) {
    const own = typeof value === "string" ? entryOf(OWN, value) : undefined;
    if (own) return own(body);
  }
  return undefined;
}

/** The read-only state of a workspace, from a change the server rejected because of it. */
export function readOnlyOf(error: unknown): ReadOnly | undefined {
  const { code, reason } = ((error instanceof ApiError && error.body) || {}) as ReadOnly & {
    code?: unknown;
  };
  return code === "workspace_read_only" ? { reason } : undefined;
}

/** The text of an error: of a request that failed, or of a change that was rejected. */
export function errorText(error: unknown): string | undefined {
  const own = ownErrorText(error);
  if (own) return own;
  const { message } = ((error instanceof ApiError && error.body) || {}) as { message?: unknown };
  if (typeof message === "string" && message !== "") return message;
  return (error as { message?: string } | null | undefined)?.message;
}
