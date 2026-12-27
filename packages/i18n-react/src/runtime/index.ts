"use client";

/**
 * @neokapi/i18n-react runtime — thin translation layer for OTA mode.
 *
 * The directive above marks this module client-only: it uses React client hooks
 * (useSyncExternalStore) and a mutable store, so under React Server Components
 * (e.g. Next.js App Router) it must run on the client. Without it, importing the
 * runtime from a Server Component fails the build. Translated components that use
 * the runtime must therefore be Client Components.
 *
 * ~2KB total. Only loaded when mode='runtime'. Inline mode needs no runtime at all.
 *
 * Features:
 *   - t(text, params?) — mark a string for translation outside JSX
 *     (plugin rewrites each call into a hash-based lookup)
 *   - setTranslations() / loadTranslations() — update dictionary, trigger re-renders
 *   - useNeokapi() — React hook for reactive translation updates
 *
 * Internal exports `__t` / `__tx` power plugin-injected call sites
 * and should not be used directly from application code.
 */

import type { ReactNode } from "react";
import {
  createElement,
  cloneElement,
  isValidElement,
  Fragment,
  useSyncExternalStore,
  useCallback,
} from "react";
import {
  hasICUSyntax,
  literal,
  paramText,
  resolveICU,
  unliteral,
  type ICUParamValue,
} from "./icu.ts";
import {
  collectMarkerTokens,
  collectTokens,
  collectValueTokens,
  pairMarkers,
  protectionMask,
  type MarkerToken,
  type MarkerTranslate,
} from "./markers.ts";
import { KEY_MARK_CLOSE, keyMarkOpen } from "./keymarks.ts";
import { setActiveLocale } from "./locale.ts";
import { validateTranslations, type AcceptOptions, type AcceptResult } from "./bundle.ts";

// ─── Translation store ───────────────────────────────────────

let currentLocale = "";
let dict: Record<string, string> = {};
let version = 0;
/**
 * Remount generation for <NeokapiProvider>. Same-locale dict merges
 * deliberately do NOT remount the subtree (chunk loads must not churn
 * mounted state); `refreshTranslations()` bumps this to force one —
 * the in-context review overlay uses it to repaint an edited string
 * in place.
 */
let generation = 0;
const listeners = new Set<() => void>();

// Deduplicates concurrent `loadTranslationChunk` calls for the same
// `(locale, url)` pair. Cleared whenever the active locale changes so
// fetches racing a locale switch can't write into the new locale's
// dict (#406).
const inflightChunks = new Map<string, Promise<void>>();

function notify() {
  version++;
  listeners.forEach((fn) => fn());
}

export interface SetTranslationsOptions {
  /**
   * Sync `<html lang="…" dir="…">` to match the new locale.
   * Defaults to `true` in a browser environment, `false` under SSR
   * (where `document` isn't defined). Pass `false` when you render
   * multiple locales on one page (e.g. a demo switcher that only
   * localises a subtree) or when your app manages these attributes
   * itself.
   */
  syncDocumentLocale?: boolean;

  /**
   * OR the incoming entries into the existing dict instead of
   * replacing it. Intended for chunk-loading (#406) where each
   * lazy route adds its own subset. Defaults to `false` — full
   * locale swaps should remain atomic.
   *
   * When `merge: true` and the locale argument differs from the
   * active locale, the call is a no-op: merging into a different
   * locale would corrupt the active dict. Switch locale first
   * (with `merge` left unset), then load chunks.
   */
  merge?: boolean;
}

/**
 * Set the active translation dictionary. Triggers re-render of all
 * components using useNeokapi(), and — by default — pushes the
 * locale onto `<html lang="…">` plus a matching `dir="ltr|rtl"`
 * attribute.
 *
 * With `{ merge: true }`, the incoming entries are OR'd into the
 * existing dict instead of replacing it — used by chunk loads where
 * each lazy route contributes its slice of the catalog. A merge into
 * a non-active locale is silently dropped to keep the dict coherent.
 */
export function setTranslations(
  locale: string,
  translations: Record<string, string>,
  options: SetTranslationsOptions = {},
) {
  const merge = options.merge === true;
  if (merge) {
    if (locale !== currentLocale) return; // raced a locale switch
    dict = { ...dict, ...translations };
    notify();
    return;
  }
  const localeChanged = locale !== currentLocale;
  currentLocale = locale;
  setActiveLocale(locale);
  dict = translations;
  if (localeChanged) {
    // Drop any in-flight chunk loads for the previous locale —
    // their resolved payloads would merge into the new locale's
    // dict otherwise.
    inflightChunks.clear();
  }
  const sync = options.syncDocumentLocale ?? typeof document !== "undefined";
  if (sync) syncDocumentLocale(locale);
  notify();
}

/**
 * Fetch a translation file from a URL and activate it. Forwards
 * `syncDocumentLocale` and `merge` to `setTranslations`.
 *
 * Pass an array for a **runtime fallback chain**, primary first:
 *
 *     loadTranslations("de-AT", [
 *       "/translations/de-AT.json",   // most specific wins
 *       "/translations/de.json",      // fills the gaps
 *     ]);
 *
 * Dictionaries merge fallback-first so the primary overrides. The
 * primary fetch failing rejects (same contract as the single-URL
 * form); a fallback that 404s or fails merely contributes nothing.
 */
export async function loadTranslations(
  locale: string,
  url: string | string[],
  options: SetTranslationsOptions = {},
): Promise<void> {
  if (!Array.isArray(url)) {
    const response = await fetch(url);
    const translations = await response.json();
    setTranslations(locale, translations, options);
    return;
  }
  const [primary, ...fallbacks] = url;
  const primaryResponse = await fetch(primary);
  const primaryDict = (await primaryResponse.json()) as Record<string, string>;
  const fallbackDicts = await Promise.all(
    fallbacks.map(async (u) => {
      try {
        const res = await fetch(u);
        if (!res.ok) return {};
        return (await res.json()) as Record<string, string>;
      } catch {
        return {};
      }
    }),
  );
  const merged: Record<string, string> = {};
  for (let i = fallbackDicts.length - 1; i >= 0; i--) Object.assign(merged, fallbackDicts[i]);
  Object.assign(merged, primaryDict);
  setTranslations(locale, merged, options);
}

/**
 * Fetch one chunk of a locale catalog and merge it into the active
 * dict. Intended for lazy-route wiring (#406):
 *
 *     const routes = [{
 *       path: '/settings',
 *       lazy: async () => {
 *         const [mod] = await Promise.all([
 *           import('./SettingsPage'),
 *           loadTranslationChunk(locale, `/translations/${locale}/SettingsPage.json`),
 *         ]);
 *         return { Component: mod.default };
 *       },
 *     }];
 *
 * Concurrent calls for the same `(locale, url)` share a single fetch
 * so three sub-routes requesting the same chunk cause one network
 * round trip. If the active locale changes while the fetch is in
 * flight, the resolved payload is dropped on arrival.
 *
 * Missing hashes fall back to the `fallback` argument at every
 * `__t`/`__tx` call site — a late-arriving chunk is never fatal.
 */
export async function loadTranslationChunk(locale: string, url: string): Promise<void> {
  const key = `${locale}|${url}`;
  const existing = inflightChunks.get(key);
  if (existing) return existing;

  const promise = (async () => {
    const response = await fetch(url);
    if (!response.ok) {
      throw new Error(
        `loadTranslationChunk: ${url} responded ${response.status} ${response.statusText}`,
      );
    }
    const translations = (await response.json()) as Record<string, string>;
    setTranslations(locale, translations, { merge: true });
  })();

  inflightChunks.set(key, promise);
  try {
    await promise;
  } finally {
    // Clear whether resolved or rejected — callers can retry on error.
    // Guard against clear-by-locale-switch: only delete if our key
    // survived and still points at this promise.
    if (inflightChunks.get(key) === promise) inflightChunks.delete(key);
  }
}

// Writing-direction defaults per primary language subtag. Covers
// the common RTL scripts — Arabic, Hebrew, Farsi, Urdu, Yiddish,
// Pashto, Sindhi, Divehi, Kurdish (Sorani), Aramaic, Samaritan.
// Add more via the second arg to `setTranslations` / `loadTranslations`
// if you need to override.
const RTL_LANGS = new Set(["ar", "dv", "fa", "he", "ku", "ps", "sd", "ur", "yi", "arc", "sam"]);

function isRTL(locale: string): boolean {
  const primary = locale.split(/[-_]/)[0].toLowerCase();
  return RTL_LANGS.has(primary);
}

/**
 * Push the locale onto `document.documentElement` — `lang` for
 * assistive tech + browser defaults (fonts, hyphenation, spelling),
 * `dir` for writing direction. Exposed so advanced callers can
 * invoke it without also swapping the dict (unusual).
 */
export function syncDocumentLocale(locale: string): void {
  // React Native and server rendering have no document; a test environment
  // can have one without an element tree. Each is a no-op.
  if (typeof document === "undefined") return;
  const html = document.documentElement;
  if (!html || typeof html.setAttribute !== "function") return;
  html.setAttribute("lang", locale);
  html.setAttribute("dir", isRTL(locale) ? "rtl" : "ltr");
}

// ─── Runtime string transform hook ───────────────────────────

/**
 * What a message carries beyond its text. `__tx` supplies it; `__t` has
 * nothing to say here because a plain string holds no inline elements.
 */
export interface StringTransformContext {
  /**
   * The translate answer for each paired element in the message. A
   * transform that rewrites letters reads this to leave a command, a
   * key or an identifier alone; `protectionMask` turns it into the
   * per-character answer.
   */
  markers?: MarkerTranslate;
}

export type StringTransform = (text: string, context?: StringTransformContext) => string;

/**
 * Optional post-lookup transform applied to every translated string
 * before parameter substitution. Set to non-null to install a
 * transform — the runtime `@neokapi/i18n-react/runtime/pseudo`
 * subpath uses this to wire on-the-fly pseudo-translation.
 *
 * Runs AFTER dict lookup + ICU resolution but BEFORE `{param}`
 * substitution, so the transform sees `{foo}` / `{=m0}` tokens
 * still in place and can choose to preserve them.
 */
let stringTransform: StringTransform | null = null;

export function setStringTransform(fn: StringTransform | null): void {
  stringTransform = fn;
  notify();
}

/**
 * Whether every rendered message carries its key marks (keymarks.ts). A host
 * previewing a component turns it on to find each message by key; nothing
 * else should.
 */
let keyMarking = false;

export function setKeyMarking(on: boolean): void {
  if (keyMarking === on) return;
  keyMarking = on;
  notify();
}

/**
 * Called with each block hash the runtime looks up, as it is rendered. The
 * render-location reporter (`@neokapi/i18n-react/locations/report`) sets one
 * to record where each string of a running app shows; nothing else should.
 */
let lookupObserver: ((hash: string) => void) | null = null;

export function setLookupObserver(fn: ((hash: string) => void) | null): void {
  lookupObserver = fn;
}

// ─── String translation ──────────────────────────────────────

/**
 * Internal hash-based lookup — the plugin rewrites every JSX text
 * node and every user `t("…")` call into `__t(hash, fallback, …)` at
 * build time. Do not call directly from application code.
 */
export function __t(
  hash: string,
  fallback: string,
  params?: Record<string, ICUParamValue>,
): string {
  if (lookupObserver) lookupObserver(hash);
  const text = lookupText(hash, fallback, params);
  return keyMarking ? keyMarkOpen(hash) + text + KEY_MARK_CLOSE : text;
}

function lookupText(
  hash: string,
  fallback: string,
  params?: Record<string, ICUParamValue>,
): string {
  let text = dict[hash] ?? fallback;

  // Resolve ICU (plural/select/number/date/time) if present
  if (hasICUSyntax(text)) {
    text = resolveICU(text, params, currentLocale);
  }

  // Post-lookup runtime transform (pseudo-translation, debug
  // markers, etc.). Runs before {param} substitution so the
  // transform can choose to preserve placeholder names.
  if (stringTransform) text = stringTransform(text);

  // Substitute {param} tokens
  if (params) {
    for (const [key, value] of Object.entries(params)) warnOnElementParam(hash, key, value);
    text = substituteParams(text, params);
  }

  return unliteral(text);
}

/**
 * Substitutes the `{name}` tokens the message itself carries, in one pass over
 * it. A value goes in with its braces held (`literal`), so neither a later
 * parameter, a node parameter's token nor an element marker can be read out of
 * a value: a name sent as "{actor}" stays that text. A token with no bound
 * value keeps its braces.
 */
function substituteParams(text: string, params: Record<string, ICUParamValue>): string {
  return text.replace(/\{([^{}]+)\}/g, (token, name: string) =>
    Object.prototype.hasOwnProperty.call(params, name)
      ? literal(paramText(params[name], currentLocale))
      : token,
  );
}

/**
 * `__t` answers with a string, so its call sites are the ones that have
 * nowhere to put a React element: an `aria-label`, a `title`, a `t()` result
 * assigned to a variable. A block in JSX children position goes to `__tx`
 * instead, which renders such a parameter as a node. Handing one to `__t` puts
 * `[object Object]` on the screen, which is why it says so in development.
 */
function warnOnElementParam(hash: string, key: string, value: unknown): void {
  if (typeof process !== "undefined" && process.env?.NODE_ENV === "production") return;
  if (!holdsElement(value)) return;
  console.warn(
    `[neokapi-i18n] parameter "${key}" of "${hash}" is or contains a React element, and this ` +
      `message resolves to a string. Move the element out of the translated text, or ` +
      `leave it in JSX so the block renders through __tx.`,
  );
}

/**
 * Whether a parameter's value carries React content rather than text. An
 * element renders as itself; an array is checked through, because a mapped
 * list of rows arrives as one. Every other value takes the text path, so a
 * string, a number, a `Date` and a `null` behave exactly as before.
 */
function holdsElement(value: unknown): boolean {
  if (isValidElement(value)) return true;
  if (Array.isArray(value)) return value.some(holdsElement);
  return false;
}

// ─── Rich JSX translation ────────────────────────────────────

/**
 * Internal hash-based JSX lookup — plugin rewrites JSX text with
 * inline elements into `__tx(hash, fallback, elements, params)`.
 * Do not call directly from application code.
 */
export function __tx(
  hash: string,
  fallback: string,
  elements: Record<string, ReactNode>,
  params?: Record<string, ICUParamValue | ReactNode>,
  markers?: MarkerTranslate,
): ReactNode {
  if (lookupObserver) lookupObserver(hash);
  const node = renderTx(hash, fallback, elements, params, markers);
  return keyMarking ? markNode(hash, node) : node;
}

/**
 * A rendered message bracketed by its key marks. A message that renders as
 * one element (which an `asChild` consumer clones) is marked inside that
 * element, so the element stays the only child; one with no children of its
 * own (an `<input>`) is left unmarked.
 */
function markNode(hash: string, node: ReactNode): ReactNode {
  const open = keyMarkOpen(hash);
  if (typeof node === "string") return open + node + KEY_MARK_CLOSE;
  if (isValidElement(node)) {
    const children = (node.props as { children?: ReactNode }).children;
    if (children === undefined) return node;
    return cloneElement(node, undefined, open, children, KEY_MARK_CLOSE);
  }
  return createElement(Fragment, null, open, node, KEY_MARK_CLOSE);
}

function renderTx(
  hash: string,
  fallback: string,
  elements: Record<string, ReactNode>,
  params?: Record<string, ICUParamValue | ReactNode>,
  markers?: MarkerTranslate,
): ReactNode {
  // A parameter's value decides how it reaches the output. Text substitutes
  // into the message and disappears into it; React content keeps its `{name}`
  // token so the walk below can emit the node. The plugin lifts every sibling
  // expression of a translated block into a parameter, and `{icon}` beside a
  // sentence is as ordinary a thing to write as `{count}`. Its value is only
  // knowable here, so the split happens here rather than at build time.
  const nodeParams: Record<string, ReactNode> = {};
  const textParams: Record<string, ICUParamValue> = {};
  let hasNodeParams = false;
  if (params) {
    for (const [key, value] of Object.entries(params)) {
      if (holdsElement(value)) {
        nodeParams[key] = value as ReactNode;
        hasNodeParams = true;
      } else {
        textParams[key] = value as ICUParamValue;
      }
    }
  }

  // Use a translation only when it's structurally compatible with this call
  // site — every element marker it carries must be bound by `elements`. A stale
  // catalog (a translation compiled against an older JSX shape) would otherwise
  // leave a raw {=mN} token in the DOM; fall back to the source text instead,
  // whose markers always match the elements the compiler emitted. This keeps
  // placeholder tokens from ever reaching the UI even when a catalog is stale.
  const translated = dict[hash];
  let text = translated !== undefined && markersBound(translated, elements) ? translated : fallback;
  if (
    translated !== undefined &&
    text !== translated &&
    typeof process !== "undefined" &&
    process.env?.NODE_ENV !== "production"
  ) {
    console.warn(
      `[neokapi-i18n] translation for "${hash}" has element markers that don't match the call site; ` +
        `using source text. Recompile the translation catalog.`,
    );
  }

  // Resolve ICU. A node parameter is withheld: an unbound name keeps its token
  // through the resolver, which is what carries `{icon}` inside a plural
  // branch down to the walk below.
  if (hasICUSyntax(text)) {
    text = resolveICU(text, params ? textParams : undefined, currentLocale);
  }

  // Post-lookup runtime transform — same hook used by __t so a
  // pseudo mode applies uniformly across plain-text and
  // element-bearing translations. Runs before placeholder
  // substitution; transforms that want to protect {=m0}-style
  // element tokens need to look for them. The marker answers ride
  // along so a transform can also leave the text INSIDE a `<code>`
  // or a `<kbd>` exactly as the author wrote it.
  if (stringTransform) text = stringTransform(text, { markers });

  // Substitute text params first (not element markers, not node params)
  text = substituteParams(text, textParams);

  // Tokens come in three shapes:
  //   `{=mN}`   — open of a paired pair (when a matching `{/=mN}`
  //               appears later in the same scope) OR a standalone
  //               token (when no matching close exists).
  //   `{/=mN}`  — close of a paired pair.
  //   `{name}`  — a parameter whose value holds React content.
  //
  // The parser scans tokens once, matches opens with closes via LIFO
  // stack semantics, then renders the text recursively — paired
  // ranges clone the wrapping element with the inner content as
  // children, standalone tokens and node parameters substitute the
  // bound node directly.
  // Node parameters ride the same walk as a third token kind, `{name}`, so an
  // element beside a sentence lands wherever the translator put its token.
  const tokens: MarkerToken[] = hasNodeParams
    ? collectTokens(text, Object.keys(nodeParams))
    : collectMarkerTokens(text);

  // For each open token, the index of its matching close (if any).
  const closeOf = pairMarkers(tokens);

  let sawElement = false;

  function render(charStart: number, charEnd: number, tokFrom: number, tokTo: number): ReactNode[] {
    const out: ReactNode[] = [];
    let cursor = charStart;
    let i = tokFrom;
    while (i <= tokTo && i < tokens.length) {
      const tok = tokens[i];
      if (tok.start >= charEnd) break;
      if (tok.start > cursor) out.push(unliteral(text.slice(cursor, tok.start)));

      if (tok.kind === "value") {
        out.push(nodeParams[tok.key]);
        sawElement = true;
        cursor = tok.end;
        i++;
        continue;
      }

      if (tok.kind === "open") {
        const closeIdx = closeOf.get(i);
        if (closeIdx !== undefined && closeIdx <= tokTo) {
          const close = tokens[closeIdx];
          const inner = render(tok.end, close.start, i + 1, closeIdx - 1);
          const bound = elements[tok.key];
          if (bound !== undefined && isValidElement(bound)) {
            out.push(cloneElement(bound, undefined, ...inner));
            sawElement = true;
          } else if (bound !== undefined) {
            out.push(bound);
            sawElement = true;
          } else {
            // Element not bound — fall back to inner content alone.
            for (const node of inner) out.push(node);
          }
          cursor = close.end;
          i = closeIdx + 1;
          continue;
        }
        const bound = elements[tok.key];
        if (bound !== undefined) {
          out.push(bound);
          sawElement = true;
        }
        // else: an unbound standalone token — drop it. Emitting the raw
        // {=mN} text would leak an internal marker into the UI. The
        // compatibility guard above means this only ever fires on the
        // source-fallback path for a genuinely malformed message.
        cursor = tok.end;
      } else {
        // Unmatched close — drop it rather than leak a raw {/=mN} token.
        cursor = tok.end;
      }
      i++;
    }
    if (cursor < charEnd) out.push(unliteral(text.slice(cursor, charEnd)));
    return out;
  }

  const parts = render(0, text.length, 0, tokens.length - 1);

  if (!sawElement) {
    // Nothing was bound, so every part came from a text slice.
    return parts.filter((part) => typeof part === "string").join("");
  }

  // A message that resolves to one element and nothing else returns
  // that element. Radix `asChild` consumers (`<TooltipTrigger asChild>`,
  // `<Slot>`) clone their single child to pass it refs and ARIA props,
  // and a Fragment accepts neither: React warns about every prop and
  // the trigger stops working. Empty strings drop out of the count;
  // a string carrying a real space stays, because that space is
  // content the message asked for.
  const substantive = parts.filter((part) => part !== "");
  if (substantive.length === 1 && isValidElement(substantive[0])) {
    return substantive[0];
  }

  // Return a React Fragment — NOT a wrapping <span>. A wrapper
  // collapses multi-child content (`<Play /> Run`) into a single
  // flex item of the enclosing inline-flex container, which breaks
  // shadcn-style buttons that rely on `items-center gap-N` between
  // direct children. Fragment is transparent to layout.
  //
  // Embedded elements get a cloned `key` for stable reconciliation
  // across re-renders; strings don't need keys because they flow as
  // individual children arguments.
  return createElement(
    Fragment,
    null,
    ...parts.map((part, i) =>
      typeof part === "string"
        ? part
        : isValidElement(part)
          ? cloneElement(part, { key: i })
          : createElement(Fragment, { key: i }, part),
    ),
  );
}

// markersBound reports whether every element marker ({=mN} / {/=mN}) in text is
// bound by elements. Used by __tx to reject a stale translation whose markers
// don't line up with the call site, so a raw token can't reach the UI.
function markersBound(text: string, elements: Record<string, ReactNode>): boolean {
  const re = /\{\/?(=[^}]+)\}/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    if (!(m[1] in elements)) return false;
  }
  return true;
}

export { collectMarkerTokens, collectTokens, collectValueTokens, pairMarkers, protectionMask };
export {
  KEY_MARK_CLOSE,
  KEY_MARK_KEY_END,
  KEY_MARK_OPEN,
  keyMarkOpen,
  readKeyMarks,
  stripKeyMarks,
  type KeyMark,
} from "./keymarks.ts";
export type { MarkerToken, MarkerTranslate };

// ─── React hook ──────────────────────────────────────────────

/**
 * React hook for reactive translations. Re-renders when translations change.
 *
 * It and NeokapiProvider read the module's `currentLocale` and `generation`,
 * which the React Compiler takes for constants. A host that compiles this
 * package (a workspace link is not under node_modules) would then memoize
 * their output on the first render and never see a switch, so both opt out.
 */
export function useNeokapi() {
  "use no memo";
  const subscribe = useCallback((callback: () => void) => {
    listeners.add(callback);
    return () => {
      listeners.delete(callback);
    };
  }, []);

  const getSnapshot = useCallback(() => version, []);

  useSyncExternalStore(subscribe, getSnapshot, getSnapshot);

  return {
    locale: currentLocale,
    setTranslations,
    loadTranslations,
    loadTranslationChunk,
  };
}

/**
 * Makes runtime translations reactive for a whole subtree.
 *
 * The plugin rewrites JSX text and `t()` calls into plain `__t`/`__tx`
 * lookups — fast, but they read the dict at render time and don't
 * subscribe, so a `loadTranslations()` that resolves *after* the
 * subtree first rendered (the common "load on mount, then switch
 * locale" case) wouldn't repaint on its own. Wrap the app (or the
 * localized subtree) in `<NeokapiProvider>` and a locale switch
 * re-renders the subtree against the new dictionary:
 *
 *     <NeokapiProvider>
 *       <App />
 *     </NeokapiProvider>
 *
 * It subscribes to the store and keys its children on the active
 * locale, so switching locale remounts the subtree (picking up the
 * new dict) while same-locale chunk merges don't churn it. To also
 * avoid a flash of the source language on first load, load the dict
 * before first paint (see the Next.js gate pattern in the docs);
 * the provider then simply makes subsequent switches reactive.
 */
export function NeokapiProvider({ children }: { children: ReactNode }): ReactNode {
  "use no memo"; // see useNeokapi
  useNeokapi(); // subscribe → re-render this provider when the store changes
  return createElement(Fragment, { key: `${currentLocale}:${generation}` }, children);
}

/**
 * Force every <NeokapiProvider> subtree to remount against the
 * current dictionary. Use after a same-locale dict merge that must
 * repaint already-mounted components (the review overlay's in-place
 * edits); ordinary chunk loads should NOT call this.
 */
export function refreshTranslations(): void {
  generation++;
  notify();
}

// ─── JS-context escape hatch ─────────────────────────────────

/**
 * Mark a standalone string for extraction + translation outside JSX.
 *
 * Usage:
 *
 *     t("English")
 *     t("English", "UI Language")                  // with context
 *     t("Hello, {name}!", { name })                // with params
 *     t("State", "US state", { stateCode: "CA" })  // context + params
 *
 * Context disambiguates identically-worded strings with different
 * meanings (gettext's msgctxt). It's hashed into the Block's
 * descriptor so the English source "State" under `"US state"`
 * and the same source under `"workflow status"` get different
 * translations.
 *
 * The neokapi-i18n plugin rewrites every `t(...)` call bound to
 * `@neokapi/i18n-react/runtime` into a hash-based lookup at build
 * time, so runtime lookups resolve through the same dict loaded
 * by `loadTranslations()`.
 *
 * Without the plugin (e.g. tests, dev-mode builds) `t` just
 * returns the source text with `{name}` substitutions applied —
 * so you can use it unconditionally.
 */
export function t(text: string, context?: string, params?: Record<string, string | number>): string;
export function t(text: string, params: Record<string, string | number>): string;
export function t(
  text: string,
  contextOrParams?: string | Record<string, string | number>,
  params?: Record<string, string | number>,
): string {
  const actualParams = typeof contextOrParams === "object" ? contextOrParams : params;
  if (!actualParams) return text;
  // Resolve ICU here too, not only in the plugin-injected `__t`. Both paths run
  // in a build the developer is looking at — Storybook and the packages that
  // test without the transform take this one — and a plural that renders as its
  // own source template in one of them is a plural nobody trusts.
  const out = hasICUSyntax(text) ? resolveICU(text, actualParams, currentLocale) : text;
  return unliteral(substituteParams(out, actualParams));
}

/** A `tx()` parameter: text, a number, or a React node such as a bold name. */
export type TxParamValue = ICUParamValue | ReactNode;

/**
 * Mark a message for translation outside JSX when a parameter is a React
 * node: a name drawn in bold, a link, an avatar inside the sentence.
 *
 *     tx("{count, plural, one {{actor} pushed # block} other {{actor} pushed # blocks}}", {
 *       actor: <Text className="font-semibold">{name}</Text>,
 *       count,
 *     })
 *
 * The translator reads the whole sentence with `{actor}` in it and may move
 * it anywhere; the node is drawn where the translation puts its token. Text
 * and number parameters, ICU plural and select included, behave as in `t()`.
 *
 * `tx` takes the arguments `t` takes and is extracted into the same catalog
 * entry: `t("x")` and `tx("x")` share a hash. The plugin rewrites a call into
 * a `__tx` lookup. A call whose parameters are all text answers with a
 * string, which is what its type says, so the same message can label a
 * control for a screen reader; one with a node parameter answers with a node.
 *
 * Without the plugin `tx` resolves the source text the same way.
 */
export function tx(
  text: string,
  context?: string,
  params?: Record<string, string | number>,
): string;
export function tx(text: string, params: Record<string, string | number>): string;
export function tx(text: string, context: string, params: Record<string, TxParamValue>): ReactNode;
export function tx(text: string, params: Record<string, TxParamValue>): ReactNode;
export function tx(
  text: string,
  contextOrParams?: string | Record<string, TxParamValue>,
  params?: Record<string, TxParamValue>,
): ReactNode {
  const actualParams = typeof contextOrParams === "object" ? contextOrParams : params;
  // No hash names a source string here, so no dictionary entry is read: the
  // source text is the message, as in `t()` without the plugin.
  return renderTx("", text, {}, actualParams);
}

// ─── Plural / Select authoring components ────────────────────

export {
  Plural,
  Select,
  Case,
  Zero,
  One,
  Two,
  Few,
  Many,
  Other,
  pluralKeyFor,
  pluralKeysFor,
} from "./plural.tsx";

// ─── Locale choice and bundle validation ─────────────────────

export { activeLocale, negotiateLocale } from "./locale.ts";
export {
  validateTranslations,
  type AcceptOptions,
  type AcceptResult,
  type LastGoodStore,
  type ValidateOptions,
  type ValidationResult,
} from "./bundle.ts";

/**
 * Validates a dictionary and activates it, or keeps the last good one.
 *
 * A payload that passes `validateTranslations` is activated and, with a
 * `store`, recorded as the last good dictionary for `locale`. One that fails
 * is not activated: the last good dictionary for the locale is, when the store
 * holds one that still passes, and otherwise the runtime keeps what it had.
 * Nothing here throws, a store that fails to read or write included, so a
 * caller can run it before the first render without a guard.
 *
 *     const result = acceptTranslations("nb", bundled.nb, { store });
 *     if (result.source !== "loaded") report(result.reason);
 */
export function acceptTranslations(
  locale: string,
  payload: unknown,
  options: AcceptOptions = {},
): AcceptResult {
  const { store, syncDocumentLocale: sync, knownKeys } = options;
  const set = { syncDocumentLocale: sync };
  const checked = validateTranslations(payload, { knownKeys });
  if (checked.ok) {
    setTranslations(locale, checked.translations, set);
    try {
      store?.write(locale, JSON.stringify(checked.translations));
    } catch {
      // The dictionary is active; only the fallback for a later start is lost.
    }
    return { source: "loaded" };
  }
  let kept: string | null = null;
  try {
    kept = store?.read(locale) ?? null;
  } catch {
    kept = null;
  }
  if (kept !== null) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(kept);
    } catch {
      parsed = undefined;
    }
    const last = validateTranslations(parsed, { knownKeys });
    if (last.ok) {
      setTranslations(locale, last.translations, set);
      return { source: "last-good", reason: checked.reason };
    }
  }
  return { source: "none", reason: checked.reason };
}

export type { PluralProps, PluralFormKey, SelectProps, CaseProps } from "./plural.tsx";
