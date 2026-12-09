// overlayHighlight — map a block's stand-off overlays onto the text a line
// reads, producing color-coded, tooltipped highlight segments for FormatPreview.
//
// Overlays anchor to the runs. Each span is located by its anchor through
// `charSpanForAnchor`, the arithmetic every surface shares
// (@neokapi/kapi-format), so a highlight sits where the engine put it. A span
// is never found by searching the text for what it covered: that marks the
// first occurrence of a repeated word, and it marks text the engine never
// meant when a producer and the renderer read the runs differently.

import { charSpanForAnchor } from "./anchor";
import type { OverlaySpan, OverlayView, Run } from "./types";

// ── Overlay type → accent ────────────────────────────────────────────────────
//
// The palette keys on the ACTUAL overlay types the engine emits
// (`labInspectAnnotated`): `term` (vocabulary), and `qa` — where a `qa` overlay
// whose `props.category` is `"voice-vocabulary"` is a voice-profile violation,
// and every other `qa` overlay is a rule-based check (double spaces, doubled
// words). So a span's accent is decided by its overlay type AND its span props,
// not the type alone: term = violet (vocabulary), voice-vocabulary = pink (a
// voice check), other qa = amber. Other model overlay types
// (entity/segmentation/alignment) keep stable accents in case a future
// annotator emits them.

export interface OverlayStyle {
  /** Tailwind classes applied to the highlight <mark>. */
  className: string;
  /** A short human label for the overlay type (tooltip header). */
  label: string;
}

// Voice-vocabulary violations ride on the `qa` overlay type and are
// distinguished by this span-prop category. The value is what the producers
// emit — the wasm annotator (kapi/cmd/kapi-wasm-cli/lab_annotate.go) and the
// desktop inspector (apps/kapi-desktop/backend/inspect.go).
const VOICE_CATEGORY = "voice-vocabulary";

// The mark of a span fact. A `<mark>` is filled yellow by the browser, so the
// fill and ink are reset explicitly.
const SPAN_FACT_CLASS = "bg-transparent text-current decoration-muted-foreground";

// Effective-accent keys. The renderer never sees these directly — they are the
// resolved identity (type + category) that `overlayStyle` maps to an accent.
const OVERLAY_STYLES: Record<string, OverlayStyle> = {
  // Terminology / vocabulary matches from the terms store.
  term: { className: "bg-violet-500/20 text-violet-700 dark:text-violet-300", label: "Vocabulary" },
  terms: {
    className: "bg-violet-500/20 text-violet-700 dark:text-violet-300",
    label: "Vocabulary",
  },
  // Voice-vocabulary violations (a `qa` overlay with category=voice-vocabulary).
  [VOICE_CATEGORY]: {
    className: "bg-pink-500/20 text-pink-700 dark:text-pink-300",
    label: "Voice",
  },
  // Rule-based and LLM-judged findings (double spaces, doubled words, …).
  qa: { className: "bg-amber-500/25 text-amber-700 dark:text-amber-300", label: "Check" },
  // Other model overlay types (not currently produced, but kept stable).
  entity: { className: "bg-sky-500/20 text-sky-700 dark:text-sky-300", label: "Entity" },
  entities: { className: "bg-sky-500/20 text-sky-700 dark:text-sky-300", label: "Entity" },
  // Sensitive spans removed before translation. The className is unused — the
  // renderer paints a marker censor bar for redaction (see FormatPreview) — but a
  // style entry keeps the label/tooltip path consistent.
  redaction: { className: "", label: "Redacted" },
  segmentation: {
    className: "bg-slate-400/20 text-slate-700 dark:text-slate-300",
    label: "Segment",
  },
  alignment: { className: "bg-teal-500/20 text-teal-700 dark:text-teal-300", label: "Alignment" },
  // Span facts: what words are (written in another language, a quotation,
  // code), recorded by the reader. They judge nothing, so they take no fill
  // and keep the text's own ink: the muted underline every overlay carries
  // marks the words and leaves the colours to the overlays that judge.
  language: { className: SPAN_FACT_CLASS, label: "Language" },
  role: { className: SPAN_FACT_CLASS, label: "Role" },
};

const DEFAULT_STYLE: OverlayStyle = {
  className: "bg-emerald-500/20 text-emerald-700 dark:text-emerald-300",
  label: "Annotation",
};

/**
 * The effective accent key for an overlay span. Voice-vocabulary violations
 * ride on the `qa` overlay type, so a `qa` span carrying
 * `props.category="voice-vocabulary"` resolves to the voice accent; everything
 * else resolves on its overlay type.
 */
function effectiveKey(type: string, span?: OverlaySpan): string {
  if (type === "qa" && span?.props?.category === VOICE_CATEGORY) {
    return VOICE_CATEGORY;
  }
  return type;
}

/**
 * Resolve the accent + label for an overlay span. Pass the span so a
 * voice-vocabulary violation (a `qa` overlay with category=voice-vocabulary)
 * gets the voice accent rather than the generic check accent. Unknown keys fall
 * back to emerald.
 */
export function overlayStyle(type: string, span?: OverlaySpan): OverlayStyle {
  const key = effectiveKey(type, span);
  return OVERLAY_STYLES[key] ?? { ...DEFAULT_STYLE, label: titleCase(key) };
}

function titleCase(s: string): string {
  return s
    .replace(/[-_]/g, " ")
    .replace(/\b\w/g, (c) => c.toUpperCase())
    .trim();
}

// ── Span resolution ──────────────────────────────────────────────────────────

/** A located highlight: a [start,end) char range over the rendered text. */
export interface ResolvedSpan {
  start: number;
  end: number;
  type: string;
  style: OverlayStyle;
  span: OverlaySpan;
  /** A one-line tooltip describing the overlay (type + props/text). */
  tooltip: string;
  /**
   * How a host's highlight stands among the others on the document: "focus"
   * for the one the reader came to see, "dim" for its neighbours. Unset for an
   * overlay from the tree.
   */
  emphasis?: "focus" | "dim";
  /**
   * The id of the inline code a zero-width span marks: a run anchor on a
   * placeholder or paired code has no text of its own, so the mark goes on the
   * chip drawn for it.
   */
  code?: string;
}

// The props worth surfacing in the tooltip, per overlay identity — chosen so a
// reader sees the actionable fact, not the raw prop bag. Terms show their target
// translation (+ domain); voice-vocabulary violations show the suggested
// replacement (or the human message); other check findings show their message. Anything not
// listed falls back to a compact key:value join.
const TOOLTIP_PROPS: Record<string, string[]> = {
  term: ["target", "domain"],
  terms: ["target", "domain"],
  [VOICE_CATEGORY]: ["replacement", "message"],
  qa: ["message"],
};

// The role values a reader records (model.SpanRole), as a reader of the page
// names them.
const SPAN_ROLE_NAMES: Record<string, string> = {
  quotation: "Quotation",
  legal: "Legal passage",
  product_name: "Product name",
  citation: "Citation",
  code: "Code",
};

/** The name of a language tag, with the tag: "Latin (la)", or the tag alone. */
function languageName(tag: string): string {
  try {
    const name = new Intl.DisplayNames(undefined, { type: "language" }).of(tag);
    return name && name !== tag ? `${name} (${tag})` : tag;
  } catch {
    return tag;
  }
}

/**
 * The tooltip of a span fact: the language or the role, by name. The source
 * range a translation's carried span records is the engine's bookkeeping and
 * stays out of it.
 */
function spanFactTooltip(type: string, span: OverlaySpan): string | null {
  const props = span.props ?? {};
  if (type === "language" && props.lang) return `Language · ${languageName(props.lang)}`;
  if (type === "role" && props.role)
    return `Role · ${SPAN_ROLE_NAMES[props.role] ?? titleCase(props.role)}`;
  return null;
}

/** Build the tooltip line for an overlay span (type + the useful prop). */
function tooltipFor(type: string, span: OverlaySpan): string {
  const fact = spanFactTooltip(type, span);
  if (fact) return fact;
  const key = effectiveKey(type, span);
  const parts: string[] = [overlayStyle(type, span).label];
  const props = span.props;
  if (props) {
    const wanted = TOOLTIP_PROPS[key];
    const picked = wanted
      ? wanted.filter((k) => props[k] && props[k] !== "").map((k) => `${k}: ${props[k]}`)
      : Object.entries(props)
          .filter(([, v]) => v !== "")
          .map(([k, v]) => `${k}: ${v}`);
    if (picked.length > 0) parts.push(picked.join(" · "));
    else if (span.text) parts.push(`“${span.text}”`);
  } else if (span.text) {
    parts.push(`“${span.text}”`);
  }
  return parts.join(" · ");
}

/**
 * Resolve every overlay span for the active side into char ranges over the
 * text of `runs` (the side's reading, `runsText`, which indexes as
 * `runsPlainText` does), sorted by start. A span whose anchor addresses
 * nothing in those runs is dropped. Overlapping spans are kept; the renderer
 * flattens them (innermost-wins) below.
 *
 * @param overlays  the block's overlays (already filtered or not)
 * @param side      the active side: "source" or a target locale key
 * @param runs      the runs of that side, which the anchors address
 * @param filter    optional set of overlay types to include (undefined = all)
 */
export function resolveOverlaySpans(
  overlays: OverlayView[] | undefined,
  side: string,
  runs: Run[] | undefined,
  filter?: Set<string>,
): ResolvedSpan[] {
  if (!overlays || !runs || runs.length === 0) return [];
  const out: ResolvedSpan[] = [];
  for (const ov of overlays) {
    if (ov.side !== side) continue;
    // "tm" is a line-level marker (content-memory leverage), not a span highlight — the
    // renderer reads it off the line directly and styles the whole line.
    if (ov.type === "tm") continue;
    if (filter && !filter.has(ov.type)) continue;
    for (const span of ov.spans) {
      if (span.ignorable) continue;
      const at = charSpanForAnchor(runs, span.range);
      if (!at) continue;
      const code = span.range.kind === "run" ? span.range.runId : undefined;
      if (at.end <= at.start && !code) continue;
      out.push({
        start: at.start,
        end: at.end,
        type: ov.type,
        // Style/tooltip key on the span too, so a voice-vocabulary qa span gets
        // the voice accent rather than the generic check accent.
        style: overlayStyle(ov.type, span),
        span,
        tooltip: tooltipFor(ov.type, span),
        ...(code ? { code } : {}),
      });
    }
  }
  out.sort((a, b) => a.start - b.start || b.end - a.end);
  return out;
}

// ── Segment flattening ───────────────────────────────────────────────────────

/** A flat, non-overlapping run of text either plain or carrying one overlay. */
export interface TextSegment {
  text: string;
  /** The covering overlay (innermost wins on overlap), or undefined when plain. */
  overlay?: ResolvedSpan;
}

/**
 * Flatten `text` + resolved spans into a non-overlapping sequence of segments.
 * On overlap the shorter (innermost) span wins so a term inside an entity still
 * shows. This keeps rendering a simple map over segments.
 */
export function segmentText(text: string, spans: ResolvedSpan[]): TextSegment[] {
  if (spans.length === 0) return text ? [{ text }] : [];
  // For each char position, pick the smallest covering span (innermost wins).
  const owner: (ResolvedSpan | undefined)[] = Array.from({ length: text.length });
  for (const s of spans) {
    const width = s.end - s.start;
    for (let i = s.start; i < s.end && i < text.length; i++) {
      const cur = owner[i];
      if (!cur || s.end - s.start <= cur.end - cur.start) {
        // smaller-or-equal width wins (later equal-width span also wins, fine)
        if (!cur || width <= cur.end - cur.start) owner[i] = s;
      }
    }
  }
  const segs: TextSegment[] = [];
  let i = 0;
  while (i < text.length) {
    const cur = owner[i];
    let j = i + 1;
    while (j < text.length && owner[j] === cur) j++;
    segs.push(cur ? { text: text.slice(i, j), overlay: cur } : { text: text.slice(i, j) });
    i = j;
  }
  return segs;
}

/** The distinct overlay types present, for a legend/filter UI. */
export function overlayTypes(overlays: OverlayView[] | undefined): string[] {
  if (!overlays) return [];
  const seen = new Set<string>();
  const order: string[] = [];
  for (const ov of overlays) {
    if (!seen.has(ov.type)) {
      seen.add(ov.type);
      order.push(ov.type);
    }
  }
  return order;
}
