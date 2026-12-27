// Shared PostHog surface initializer for the Bowrain SPAs (web, ctrl).
//
// Every event in the shared PostHog project must carry two taxonomy
// super-properties — `surface` (which app) and `environment` — so metrics can
// be split by app and by prod/preview/dev. Registering them lived in each app's
// own init, and drifted: the ctrl copy dropped `environment`
// entirely. This helper owns the key-gating and the mandatory register() so no
// app re-remembers them.
//
// Typed against a structural PostHog subset rather than importing posthog-js, so
// @neokapi/ui takes on no analytics dependency; each app passes its own client
// and keeps its own init-once guard.

import { changeTexts, pagePatterns, pagesOnly } from "./address";

/** The subset of the posthog-js client this initializer drives. */
interface PostHogClient {
  init(key: string, config: Record<string, unknown>): void;
  register(properties: Record<string, unknown>): void;
}

export interface PostHogSurfaceOptions {
  /** Taxonomy: which app the event came from ("web-app", "ctrl", …). */
  surface: string;
  /** Taxonomy: deployment environment, typically `import.meta.env.MODE`. */
  environment: string;
  /** Public project key. Empty/undefined → no-op, so keyless builds stay silent. */
  key: string | undefined;
  /** Ingestion host; defaults to the PostHog EU endpoint. */
  host?: string;
  /**
   * The pattern of the page at a path (`/$workspace/content`). With it, events
   * hold the pattern in place of an address, so none holds the name of a
   * workspace, an id or a branch.
   */
  pagePattern?: (path: string) => string;
  /** Extra posthog.init config merged over `{ api_host }` (autocapture, session_recording, …). */
  init?: Record<string, unknown>;
}

/**
 * Initialize a PostHog surface with `{ surface, environment }` registered as
 * super-properties. Key-gated: returns false without initializing when no key
 * is configured. The caller owns the init-once guard.
 *
 * The key is the only gate this helper applies, and it is not the only gate a
 * surface needs. This call is what writes the year-long `ph_*` identifier — on
 * the registrable domain, shared with the landing and documentation sites,
 * which publish it as cookieless. So a surface behind a login calls it only for
 * an account that said yes to usage data, and a public one passes
 * `persistence: "memory"` (#1940).
 */
export function initPostHogSurface(client: PostHogClient, opts: PostHogSurfaceOptions): boolean {
  if (!opts.key) return false;
  client.init(opts.key, {
    api_host: opts.host ?? "https://eu.i.posthog.com",
    ...opts.init,
    ...pagesOnlyConfig(opts.init?.session_recording, opts.pagePattern),
  });
  client.register({ surface: opts.surface, environment: opts.environment });
  return true;
}

/** What a recording says of a request, beside its path: how it went, and when. */
const TOLD_OF_A_REQUEST = [
  "entryType",
  "initiatorType",
  "method",
  "status",
  "isInitial",
  "timeOrigin",
  "timestamp",
  "startTime",
  "endTime",
  "duration",
];

const names = (prefix: string, list: string) => list.split(" ").map((name) => prefix + name);

/**
 * The attributes that a page is drawn from. Their values are words of the code
 * or measures, and never words of a document or a name. An attribute that is
 * missing here is left out of a recording, which then looks plainer and says
 * nothing more.
 */
const DRAWN = new Set([
  ...names(
    "",
    "class style role type dir hidden disabled checked selected open multiple contenteditable " +
      "colspan rowspan span rows cols size width height start reversed",
  ),
  ...names("aria-", "expanded selected checked pressed current disabled invalid hidden"),
  ...names(
    "data-",
    "sensitive slot state side size variant orientation align align-trigger position spacing " +
      "inset active checked selected highlighted disabled pressed open closed empty placeholder " +
      "collapsible sidebar icon chips kind tone emphasis level role lane both pane page theme " +
      "inline-code passage-place passage-side not-typeset stays writing editing characters " +
      "scroll-box",
  ),
  // The parts of a drawing.
  ...names(
    "",
    "xmlns viewBox preserveAspectRatio d x y x1 x2 y1 y2 cx cy r rx ry dx dy points transform fill " +
      "fill-opacity fill-rule clip-rule stroke stroke-width stroke-opacity stroke-linecap " +
      "stroke-linejoin stroke-dasharray stroke-dashoffset opacity text-anchor dominant-baseline " +
      "offset stop-color stop-opacity",
  ),
  // What the library writes itself: where a part is, and how far it is scrolled.
  ...names(
    "rr_",
    "width height left top position transform display scrollLeft scrollTop maskedSelect mediaState",
  ),
]);

/** A picture in a style, by its address. The address is quoted where it holds a bracket. */
const PICTURE = /url\((?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^)]*)\)/g;

/** The words that a page shows from an attribute, which keep their length. */
const SHOWN = new Set(["placeholder", "alt", "label", "value"]);

/**
 * What a recording holds of an attribute. The library masks the text of a part
 * marked `data-sensitive` and leaves its attributes as they are. Any of them
 * can hold the same words: a label, the address of a picture, the name of a
 * file, an id. So of a marked part only what draws it stays.
 */
function attributeInRecording(name: string, value: string, element?: Element): string {
  // A document's own page, whole, in a frame that the library cannot look into.
  if (name === "srcdoc") return "";
  const drawn = DRAWN.has(name);
  if (drawn && !value.includes("url(")) return value;
  if (element?.closest("[data-sensitive]")) {
    if (drawn) return value.replace(PICTURE, "none");
    return SHOWN.has(name) ? value.replace(/\S/g, "*") : "";
  }
  return name === "href" && element?.tagName === "A" ? pagesOnly(value) : value;
}

/** The properties of an event that hold no address of a page, or its pattern already. */
const NO_ADDRESS = ["$snapshot_data", "$lib_custom_api_host", "path_pattern", "route"];

/**
 * Cuts every address the library sends to its page (`pagesOnly`), and to the
 * pattern of the page where the surface has patterns: in an event
 * and in the properties of a person it sets, and in a session's recording. An
 * event leaves out the title of the page, which names a file or a project. The
 * page itself is recorded as it is, except for the addresses of its links and
 * the attributes of a part marked `data-sensitive`.
 */
function pagesOnlyConfig(
  recording: unknown,
  pagePattern?: (path: string) => string,
): Record<string, unknown> {
  const page = (text: string) =>
    pagePattern
      ? pagePatterns(pagesOnly(text), window.location.origin, pagePattern)
      : pagesOnly(text);
  return {
    before_send: (event: unknown) =>
      changeTexts(event, (text, name) => (name === "title" ? undefined : page(text)), NO_ADDRESS),
    // The request for a person's feature flags holds the first address and the
    // referrer, and never passes before_send. No Bowrain app reads a flag.
    advanced_disable_feature_flags: true,
    session_recording: {
      ...(recording as Record<string, unknown> | undefined),
      // `false` here wins over a setting of the analytics project.
      recordHeaders: false,
      recordBody: false,
      // The library asks this for the address of a page as well. It takes the
      // place of the library's own scrubbing of bodies, so what a request holds
      // is left out unless it is named above.
      maskCapturedNetworkRequestFn: (request: { name: string } & Record<string, unknown>) => ({
        name: pagesOnly(request.name),
        ...Object.fromEntries(
          TOLD_OF_A_REQUEST.filter((what) => what in request).map((what) => [what, request[what]]),
        ),
      }),
      maskAttributeFn: attributeInRecording,
    },
  };
}
