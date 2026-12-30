/**
 * parseAppError — one place that turns any thrown/returned error value into a
 * human-readable summary, while preserving the raw structured payload for an
 * optional "Details" disclosure.
 *
 * Known shapes handled:
 * - `ApiError` thrown by the REST adapter (structured code/status/reference/details)
 * - REST envelope from bowrain-server:
 *   `{ error: string, message?: string, reference?: string, details?: string, code?: string, ...detail fields }`
 * - Client-side envelope: `{ message: string, kind?: string, cause?: unknown }`
 * - `Error` instances, including the historical RestApiAdapter pattern
 *   `Error("<httpStatus>: <raw body>")` where the body may itself be JSON
 * - Plain strings (one JSON parse attempt for nested envelopes)
 * - A desktop call the server refused: an `Error` whose `cause` is
 *   `{status, body}`, the server's status and response as the web receives
 *   them, so a refusal reads the same on both
 * - A request that never reached the server: `NetworkError` on the web, an
 *   `Error` whose `cause` is `{network: true}` on the desktop
 */

import { t } from "@neokapi/i18n-react/runtime";
import { uiLocaleTag } from "@neokapi/ui-primitives";
import type { BothChanged } from "@neokapi/contract-types";
import { ApiError } from "./ApiError";
import { asBothChanged, changedFieldName } from "./bothChanged";
import { NetworkError } from "./NetworkError";

export interface AppError {
  /** Short human-readable one-liner. */
  title: string;
  /** Secondary human detail (server `details` field, cause, original message). */
  detail?: string;
  /** Recovery hint mapped from known codes / HTTP statuses. */
  hint?: string;
  /** The structured raw payload, when the error carried one. */
  raw?: unknown;
  /** Machine-readable code (`code` field), when present. */
  code?: string;
  /** HTTP status, when it could be derived. */
  status?: number;
  /**
   * Per-request correlation ID (server `reference` field / `X-Request-ID`
   * header). The one ID a user can quote so support can drill down to the
   * exact server logs and Sentry issue. Shown by ErrorNotice.
   */
  reference?: string;
}

// Every phrase below is built when an error is parsed, never when the module
// loads: `t()` reads the dictionary that is active at the call, and a module
// evaluated before the dictionary arrives would keep English for good.

/** The title when nothing readable can be extracted. */
const genericTitle = () => t("Something went wrong");

/** A request that never reached the server. */
const unreachable = (): Phrase => ({
  title: t("The server could not be reached"),
  hint: t("Check your connection, then try again."),
});
const MAX_TITLE_LENGTH = 160;

interface Phrase {
  title: string;
  hint?: string;
  /** The phrase says all the server's message does, so the message is no detail. */
  complete?: boolean;
}

/** Friendly phrasing for machine `code` values used by API envelopes. */
const CODE_PHRASES: Record<string, () => Phrase> = {
  unauthorized: () => ({
    title: t("You need to sign in"),
    hint: t("Your session may have expired. Sign in and try again."),
  }),
  forbidden: () => ({
    title: t("You don't have permission to do that"),
    hint: t("Ask a workspace admin to grant you access."),
  }),
  not_found: () => ({
    title: t("That item could not be found"),
    hint: t("It may have been moved or deleted. Try refreshing the page."),
  }),
  conflict: () => ({
    title: t("That change conflicts with the current state"),
    hint: t("Refresh to pick up the latest changes, then try again."),
  }),
  rate_limited: () => ({
    title: t("Too many requests"),
    hint: t("Wait a moment before trying again."),
  }),
  invalid: () => ({
    title: t("The request was not valid"),
    hint: t("Check the values you entered and try again."),
  }),
};

/** Whether `key` is the table's own entry, not one it inherits ("constructor"). */
function hasOwn(table: object, key: string): boolean {
  return Object.prototype.hasOwnProperty.call(table, key);
}

/** The phrase for a machine `code`, when there is one. */
function codePhrase(code: string): Phrase | undefined {
  return hasOwn(CODE_PHRASES, code) ? CODE_PHRASES[code]() : undefined;
}

/**
 * Friendly copy for the stable envelope codes the server puts in the `error`
 * field, or in `code` beside a sentence. This is the central code → copy map:
 * each entry can read the envelope's structured detail fields (current, limit,
 * minimum_plan, …) to parametrize the sentence. Codes without an entry fall
 * back to the server's own `message` sentence.
 */
const ENVELOPE_CODE_PHRASES: Record<string, (obj: Record<string, unknown>) => Phrase> = {
  editor_seats_reached: (obj) => ({
    title: editorSeatsTitle(obj),
    hint: t(
      "The owner can add a seat on the Billing page. A role that does not change the voice or the terms, such as Member or Developer, takes no seat.",
    ),
  }),
  editor_seats_planned: (obj) => ({
    title: plannedSeatsTitle(obj),
    hint: t(
      "The owner can select Undo change on the Billing page. A role that does not change the voice or the terms, such as Member or Developer, takes no seat.",
    ),
  }),
  upgrade_required: (obj) => ({
    title: t("This feature is not included in the workspace's current plan"),
    hint:
      typeof obj.minimum_plan === "string" && obj.minimum_plan !== ""
        ? t("Upgrade to the {plan} plan to enable it.", { plan: obj.minimum_plan })
        : t("Upgrade the workspace's plan to enable it."),
  }),
  push_in_progress: pushInProgress,
  workspace_read_only: readOnlyPhrase,
  credits_exhausted: creditsPhrase,
  insufficient_credits: creditsPhrase,
  elevation_required: () => ({
    title: t("This action needs a recent security check"),
    hint: t("Verify with your passkey or password to continue."),
  }),
  wrong_email_code: () => ({
    title: t("That is not the code from the email"),
    hint: t("Enter it again."),
    complete: true,
  }),
  email_change_ended: () => ({
    title: t("The code is no longer valid"),
    hint: t("Start again to get a new one."),
    complete: true,
  }),
  email_link_ended: () => ({
    title: t("The link is no longer valid"),
    hint: t("Change your address again to get a new one."),
    complete: true,
  }),
  too_many_email_codes: () => ({
    title: t("There were too many tries"),
    hint: t("Try again later."),
    complete: true,
  }),
  email_not_changed: () => ({
    title: t("The sign-in service did not take the new address"),
    hint: t("Go on signing in with your old address."),
    complete: true,
  }),
  account_console_required: () => ({
    title: t("Passkeys for this account are managed by your identity provider"),
    hint: t("Open the account console to manage them."),
  }),
};

/** A write refused because a push held the content for longer than a request waits. */
function pushInProgress(): Phrase {
  return {
    title: t("A push is being applied to this project"),
    hint: t("Try again in a moment."),
  };
}

/** A save refused for what somebody else changed meanwhile: it names each field. */
function bothChangedError(both: BothChanged, err: ApiError): AppError {
  return {
    title: t("Someone else changed this after you opened it"),
    detail: both.fields.map(changedFieldName).join(" · "),
    hint: t("Open it again to see their version."),
    code: both.code,
    status: err.status,
    reference: err.referenceId,
  };
}

/** Why a workspace accepts no changes, and what its owner can do. */
export function readOnlyPhrase(obj: Record<string, unknown>): Phrase {
  switch (obj.reason) {
    case "trial_offered":
      return {
        title: t("The trial of this workspace has not started"),
        hint: t(
          "The owner can start it under Settings, Billing. You can still read and export everything.",
        ),
      };
    case "trial_ended":
      return {
        title: t("The trial of this workspace has ended"),
        hint: t(
          "The owner can subscribe under Settings, Billing. You can still read and export everything.",
        ),
      };
    case "subscription_ended":
      return {
        title: t("The subscription of this workspace has ended"),
        hint: t(
          "The owner can subscribe again under Settings, Billing. You can still read and export everything.",
        ),
      };
    case "payment_failed":
      return {
        title: t("The last payment for this workspace failed"),
        hint: t(
          "The owner can pay the open invoice under Settings, Billing. You can still read and export everything.",
        ),
      };
    case "too_many_editors":
      return {
        title: tooManyEditors(obj.editors, obj.seats),
        hint: t(
          "The owner can add seats under Settings, Billing, or remove editors under Settings, People. You can still read and export everything.",
        ),
      };
    default:
      return {
        title: t("This workspace has no subscription"),
        hint: t(
          "The owner can subscribe under Settings, Billing. You can still read and export everything.",
        ),
      };
  }
}

function tooManyEditors(editors: unknown, seats: unknown): string {
  if (typeof editors !== "number" || typeof seats !== "number") {
    return t("This workspace has more editors than paid seats");
  }
  return t(
    "{seats, plural, one {This workspace has {editors} editors and pays for # seat} other {This workspace has {editors} editors and pays for # seats}}",
    { editors, seats },
  );
}

function creditsPhrase(obj: Record<string, unknown>): Phrase {
  return {
    title: t("This workspace has no AI credits left"),
    hint: creditsHint(
      typeof obj.resets_at === "string" ? formatResetDay(obj.resets_at) : undefined,
      obj.can_buy === true,
    ),
  };
}

/** When the next credits come, and that the owner can buy more where the server sells them. */
function creditsHint(day: string | undefined, canBuy: boolean): string | undefined {
  if (day && canBuy) {
    return t("The next credits come on {day}. The owner can get more on the Billing page.", {
      day,
    });
  }
  if (day) return t("The next credits come on {day}.", { day });
  return canBuy ? t("The owner can get more on the Billing page.") : undefined;
}

/** The plan's limit and the workspace's count, when the envelope carries them. */
function limitCounts(obj: Record<string, unknown>): { limit: number; current: number } | undefined {
  const limit = typeof obj.limit === "number" ? obj.limit : undefined;
  if (limit === undefined) return undefined;
  return { limit, current: typeof obj.current === "number" ? obj.current : limit };
}

function editorSeatsTitle(obj: Record<string, unknown>): string {
  const counts = limitCounts({ limit: obj.paid, current: obj.current });
  if (!counts) return t("This workspace has no free editor seat");
  return t(
    "{limit, plural, one {This workspace pays for # editor seat, and this change needs {current}} other {This workspace pays for # editor seats, and this change needs {current}}}",
    counts,
  );
}

function plannedSeatsTitle(obj: Record<string, unknown>): string {
  const counts = limitCounts({ limit: obj.planned, current: obj.current });
  if (!counts) return t("This workspace has no free editor seat");
  return t(
    "{limit, plural, one {A change to # editor seat is planned, and this change needs {current}} other {A change to # editor seats is planned, and this change needs {current}}}",
    counts,
  );
}

/** The weekday of an instant, in the UI language. */
function formatResetDay(iso: string): string | undefined {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return undefined;
  return d.toLocaleDateString(uiLocaleTag(), { day: "numeric", month: "long" });
}

function envelopePhrase(code: string, obj: Record<string, unknown>): Phrase | undefined {
  return hasOwn(ENVELOPE_CODE_PHRASES, code) ? ENVELOPE_CODE_PHRASES[code](obj) : undefined;
}

/**
 * Friendly phrasing for HTTP statuses. It stands in for a response that
 * carries no explanation of its own: an empty, HTML or plain-text body, or an
 * envelope with nothing readable in it. A response that explains itself
 * renders that explanation, and a remedy is added only when a recognised code
 * or message maps to one (CODE_PHRASES, MESSAGE_PHRASES). The status alone
 * says nothing about the cause: a 403 for separation of duties refuses the
 * reviewer for who they are, and no grant fixes it.
 */
const STATUS_PHRASES: Record<number, () => Phrase> = {
  400: CODE_PHRASES.invalid,
  401: CODE_PHRASES.unauthorized,
  403: CODE_PHRASES.forbidden,
  404: CODE_PHRASES.not_found,
  409: CODE_PHRASES.conflict,
  413: () => ({
    title: t("That upload is too large"),
    hint: t("Try a smaller file."),
  }),
  422: CODE_PHRASES.invalid,
  429: CODE_PHRASES.rate_limited,
  500: () => ({
    title: t("The server hit an unexpected error"),
    hint: t("Try again in a moment. If it keeps happening, contact support."),
  }),
  502: () => ({
    title: t("The server is temporarily unreachable"),
    hint: t("Try again in a moment."),
  }),
  503: () => ({
    title: t("The server is temporarily unavailable"),
    hint: t("Try again in a moment."),
  }),
  504: () => ({
    title: t("The server took too long to respond"),
    hint: t("Try again in a moment."),
  }),
};

/**
 * The refusals the server writes when the caller lacks a grant: `deny()` in
 * `bowrain/server/middleware_auth.go`, the review permission checks, and the
 * changes route's policy (a change set a grant would admit). These are the one
 * 403 family a workspace admin can fix, so they alone earn the "ask an admin"
 * remedy; every other 403 states its own reason. An entry ending in a space is
 * a prefix: the server appends what was refused (a locale, an action). A
 * contract test holds each entry against the Go source.
 */
export const PERMISSION_REFUSALS: readonly string[] = [
  "drafting a published text again takes ",
  "drafting a restricted text again takes the review permission for ",
  "insufficient permissions",
  "insufficient project permissions",
  "insufficient workspace permissions",
  "re-drafting an approved translation takes the review permission for ",
  "taking back a rejection takes the review permission for ",
  "taking back an approval takes the review permission for ",
  "you may not ",
  "no access to language: ",
  "no review permission for ",
];

function isPermissionRefusal(message: string): boolean {
  return PERMISSION_REFUSALS.some((refusal) =>
    refusal.endsWith(" ") ? message.startsWith(refusal) : message === refusal,
  );
}

/** Whether a refusal goes on to say what was refused, such as a language. */
function namesWhatWasRefused(message: string): boolean {
  return !PERMISSION_REFUSALS.includes(message);
}

/**
 * Friendly phrasing for well-known server message strings (the bowrain server
 * returns lowercase message text in the `error` field rather than codes).
 * Matched case-insensitively; prefix matches where noted.
 */
const MESSAGE_PHRASES: Array<{ match: (msg: string) => boolean; phrase: () => Phrase }> = [
  {
    // The whole message is the refusal, so the phrase says all of it.
    match: (m) => isPermissionRefusal(m) && !namesWhatWasRefused(m),
    phrase: () => ({ ...CODE_PHRASES.forbidden(), complete: true }),
  },
  {
    match: (m) => m.startsWith("rate limit exceeded"),
    phrase: CODE_PHRASES.rate_limited,
  },
  {
    match: (m) =>
      m === "invalid or expired token" ||
      m === "invalid or expired refresh token" ||
      m === "token has expired" ||
      m === "not authenticated" ||
      m === "missing authorization",
    phrase: CODE_PHRASES.unauthorized,
  },
  {
    match: (m) => m.startsWith("not a member of"),
    phrase: () => ({
      title: t("You're not a member of this workspace"),
      hint: t("Ask a workspace admin to invite you."),
    }),
  },
  {
    match: isPermissionRefusal,
    phrase: CODE_PHRASES.forbidden,
  },
  {
    match: (m) => m === "not found",
    phrase: CODE_PHRASES.not_found,
  },
  {
    match: (m) => m === "slug is already in use" || m === "slug is reserved from a recent rename",
    phrase: () => ({
      title: t("That handle is already taken"),
      hint: t("Choose a different handle."),
    }),
  },
  {
    match: (m) => m === "that email is already in use",
    phrase: () => ({
      title: t("That email address is already in use"),
      hint: t("Sign in with that address, or use a different one."),
      complete: true,
    }),
  },
];

/** One-shot JSON parse attempt for strings that look like JSON. */
function tryParseJson(text: string): unknown {
  const t = text.trim();
  if (!t.startsWith("{") && !t.startsWith("[")) return undefined;
  try {
    return JSON.parse(t) as unknown;
  } catch {
    return undefined;
  }
}

function sentenceCase(text: string): string {
  const t = text.trim();
  if (!t) return t;
  return t.charAt(0).toUpperCase() + t.slice(1);
}

function truncate(text: string): string {
  if (text.length <= MAX_TITLE_LENGTH) return text;
  return `${text.slice(0, MAX_TITLE_LENGTH - 1).trimEnd()}…`;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function statusPhrase(status: number | undefined): Phrase | undefined {
  if (status === undefined) return undefined;
  if (STATUS_PHRASES[status]) return STATUS_PHRASES[status]();
  if (status >= 500) return STATUS_PHRASES[500]();
  return undefined;
}

function messagePhrase(message: string): Phrase | undefined {
  const m = message.trim().toLowerCase();
  for (const entry of MESSAGE_PHRASES) {
    if (entry.match(m)) return entry.phrase();
  }
  return undefined;
}

/** Parse the `{error, message?, reference?, details?, code?, …}` REST envelope. */
function fromRestEnvelope(obj: Record<string, unknown>, status?: number, depth = 0): AppError {
  const message = String(obj.error);
  const code = typeof obj.code === "string" ? obj.code : undefined;
  const details = typeof obj.details === "string" ? obj.details : undefined;
  // The additive server envelope fields: a human sentence in `message` and the
  // correlation ID in `reference` (tolerate the `reference_id` spelling).
  const serverMessage =
    typeof obj.message === "string" && obj.message.trim() !== "" && obj.message !== message
      ? obj.message
      : undefined;
  const reference =
    typeof obj.reference === "string" && obj.reference !== ""
      ? obj.reference
      : typeof obj.reference_id === "string" && obj.reference_id !== ""
        ? obj.reference_id
        : undefined;
  // Nested envelopes get exactly one parse attempt overall.
  if (depth === 0) {
    const nested = tryParseJson(message);
    if (
      isRecord(nested) &&
      (typeof nested.error === "string" || typeof nested.message === "string")
    ) {
      const inner = fromObject(nested, status, depth + 1);
      return { ...inner, raw: obj, code: inner.code ?? code };
    }
  }
  const envPhrase = envelopePhrase(message, obj) ?? (code ? envelopePhrase(code, obj) : undefined);
  const phrase = envPhrase ?? (code ? codePhrase(code) : undefined) ?? messagePhrase(message);
  // Without local copy, the server's own sentence beats sentence-casing a code.
  const readable = truncate(sentenceCase(serverMessage ?? message));
  if (phrase) {
    return {
      title: phrase.title,
      // Keep the original server message visible when we replaced it, except
      // for copy that already says all of it: an envelope code's, and a
      // refusal that names nothing more.
      detail:
        details ??
        (envPhrase || phrase.complete || phrase.title === readable ? undefined : readable),
      hint: phrase.hint,
      raw: obj,
      code,
      status,
      reference,
    };
  }
  // The server's own sentence, unrecognised: it is the explanation, and a
  // per-status remedy would presume a cause the server did not name.
  return {
    title: readable,
    detail: details,
    raw: obj,
    code,
    status,
    reference,
  };
}

/** Parse the `{message, kind?, cause?}` client envelope. */
function fromClientEnvelope(obj: Record<string, unknown>, status?: number, depth = 0): AppError {
  const message = String(obj.message);
  // Nested envelopes get exactly one parse attempt overall.
  if (depth === 0) {
    const nested = tryParseJson(message);
    if (
      isRecord(nested) &&
      (typeof nested.error === "string" || typeof nested.message === "string")
    ) {
      const inner = fromObject(nested, status, depth + 1);
      return { ...inner, raw: obj };
    }
  }
  const kind = typeof obj.kind === "string" ? obj.kind : undefined;
  const cause = obj.cause;
  const causeText =
    cause instanceof Error ? cause.message : typeof cause === "string" ? cause : undefined;
  const phrase = messagePhrase(message);
  return {
    title: phrase ? phrase.title : truncate(sentenceCase(message)),
    detail:
      causeText ??
      (phrase && !phrase.complete && kind === undefined ? truncate(sentenceCase(message)) : kind),
    hint: phrase?.hint,
    raw: obj,
    status,
  };
}

function fromObject(obj: Record<string, unknown>, status?: number, depth = 0): AppError {
  if (typeof obj.error === "string" && obj.error.trim() !== "") {
    return fromRestEnvelope(obj, status, depth);
  }
  if (typeof obj.message === "string" && obj.message.trim() !== "") {
    return fromClientEnvelope(obj, status, depth);
  }
  const phrase = statusPhrase(status);
  return {
    title: phrase?.title ?? genericTitle(),
    hint: phrase?.hint,
    raw: obj,
    status,
  };
}

/** Parse a message string, handling the `"<status>: <body>"` adapter pattern. */
function fromString(text: string, fallbackTitle: string): AppError {
  const trimmed = text.trim();
  if (trimmed === "") return { title: fallbackTitle };

  // RestApiAdapter throws `Error("<status>: <raw body>")`.
  const statusMatch = /^(\d{3}):\s*([\s\S]*)$/.exec(trimmed);
  const status = statusMatch ? Number(statusMatch[1]) : undefined;
  const body = statusMatch ? statusMatch[2].trim() : trimmed;

  // Nested JSON bodies get exactly one parse attempt.
  const parsed = tryParseJson(body);
  if (isRecord(parsed)) return fromObject(parsed, status, 1);
  if (Array.isArray(parsed)) {
    const phrase = statusPhrase(status);
    return {
      title: phrase?.title ?? fallbackTitle,
      hint: phrase?.hint,
      raw: parsed,
      status,
    };
  }

  const phrase = statusPhrase(status);
  if (status !== undefined) {
    // HTML or empty bodies (proxies, gateways) are noise — keep the phrasing only.
    const isNoise = body === "" || body.startsWith("<");
    if (phrase) {
      return {
        title: phrase.title,
        detail: isNoise ? undefined : truncate(sentenceCase(body)),
        hint: phrase.hint,
        status,
      };
    }
    return {
      title: isNoise ? fallbackTitle : truncate(sentenceCase(body)),
      status,
    };
  }

  const msgPhrase = messagePhrase(body);
  if (msgPhrase) {
    const readable = truncate(sentenceCase(body));
    return {
      title: msgPhrase.title,
      detail: msgPhrase.complete || msgPhrase.title === readable ? undefined : readable,
      hint: msgPhrase.hint,
    };
  }
  return { title: truncate(sentenceCase(body)) };
}

/**
 * A change set refused because a push held the stream for longer than the
 * request waited (a change result whose refusal carries the code `busy`).
 * Nothing was written, so the person sends the same change again. A change set
 * that landed in part keeps the server's sentence, which says what did not.
 */
function busyRefusal(input: unknown): AppError | undefined {
  if (!(input instanceof Error)) return undefined;
  const { error, result } = input as Error & { error?: unknown; result?: unknown };
  if (!isRecord(error) || error.code !== "busy") return undefined;
  if (!isRecord(result) || result.status !== "refused") return undefined;
  return { ...pushInProgress(), raw: result, code: "busy", status: 503 };
}

/**
 * Turn any error value into a human-readable `{title, detail?, hint?, raw?}`.
 *
 * @param input anything that was thrown, rejected, or returned as an error
 * @param fallbackTitle title to use when nothing readable can be extracted
 */
export function parseAppError(input: unknown, fallbackTitle: string = genericTitle()): AppError {
  if (input === null || input === undefined) return { title: fallbackTitle };

  // The REST adapter's typed error: rebuild the presentation from the parsed
  // envelope body (one code path with raw-object envelopes), then fill status
  // and reference from the structured fields — the header-derived reference is
  // available even when the body carried none.
  if (input instanceof ApiError) {
    const both = asBothChanged(input);
    if (both) return bothChangedError(both, input);
    const base = isRecord(input.body)
      ? fromObject(input.body, input.status, 0)
      : fromString(`${input.status}: ${input.bodyText}`, fallbackTitle);
    if (base.status === undefined) base.status = input.status;
    if (base.reference === undefined && input.referenceId !== undefined) {
      base.reference = input.referenceId;
    }
    return base;
  }

  if (input instanceof NetworkError) return unreachable();

  const busy = busyRefusal(input);
  if (busy) return busy;

  const cause = input instanceof Error ? (input as { cause?: unknown }).cause : undefined;
  if (isRecord(cause)) {
    const wire = cause;
    if (wire.network === true) return unreachable();
    // A desktop call carries the server's status and response as its cause:
    // read them as the web's ApiError is read.
    if (typeof wire.status === "number") {
      const status = wire.status;
      const base = isRecord(wire.body)
        ? fromObject(wire.body, status, 0)
        : fromString(`${status}: ${typeof wire.body === "string" ? wire.body : ""}`, fallbackTitle);
      if (base.status === undefined) base.status = status;
      return base;
    }
  }

  if (input instanceof Error) {
    const result = fromString(input.message, fallbackTitle);
    // Pick up structured fields some call sites attach to Error instances.
    const carrier = input as Error & {
      status?: unknown;
      code?: unknown;
      cause?: unknown;
      reference?: unknown;
    };
    if (result.reference === undefined && typeof carrier.reference === "string") {
      result.reference = carrier.reference;
    }
    if (result.status === undefined && typeof carrier.status === "number") {
      result.status = carrier.status;
      // The status phrase stands in only when the message itself said nothing.
      const phrase = statusPhrase(carrier.status);
      if (phrase && result.title === fallbackTitle) {
        result.title = phrase.title;
        result.hint = phrase.hint;
      }
    }
    if (result.code === undefined && typeof carrier.code === "string") {
      result.code = carrier.code;
      const phrase = codePhrase(carrier.code);
      if (phrase) {
        if (result.title === fallbackTitle) result.title = phrase.title;
        if (!result.hint) result.hint = phrase.hint;
      }
    }
    if (!result.detail && carrier.cause instanceof Error) {
      result.detail = truncate(sentenceCase(carrier.cause.message));
    }
    return result;
  }

  if (typeof input === "string") return fromString(input, fallbackTitle);

  if (isRecord(input)) return fromObject(input);

  if (Array.isArray(input)) return { title: fallbackTitle, raw: input };

  return { title: fallbackTitle };
}

/** True when the parsed error carries a structured payload worth a "Details" view. */
export function hasStructuredRaw(parsed: AppError): boolean {
  return typeof parsed.raw === "object" && parsed.raw !== null;
}
