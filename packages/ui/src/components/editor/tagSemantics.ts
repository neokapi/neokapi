import type { CSSProperties } from "react";
import { codeKind, humanCodeName, pageTexts, referenceWord } from "@neokapi/kapi-format";
import type { SpanInfo } from "../../types/span";
import { getDefaultRegistry, readableLabel, type ColorScheme } from "../../vocabularies";
import { isDeletable, isCloneable } from "./tagConstraints";
import { t } from "@neokapi/i18n-react/runtime";

// Re-export ColorScheme as TagColorScheme for backward compatibility.
export type TagColorScheme = ColorScheme;

/** Semantic category string from the vocabulary (e.g., "formatting", "linking", "structure"). */
export type SemanticCategory = string;

/** Extract tag name from raw markup data like "<b>", "</a>", "<br/>" */
export function tagNameFromData(data: string): string {
  const match = data.match(/<\/?(\w+)/);
  return match ? match[1] : "?";
}

/** Resolve a span to its vocabulary category. */
export function semanticCategory(span: SpanInfo): SemanticCategory {
  return getDefaultRegistry().lookupOrFallback(span.type).category;
}

/** Get the color scheme for a span based on its vocabulary type. */
export function tagColors(span: SpanInfo): TagColorScheme {
  return getDefaultRegistry().chipColor(span);
}

/**
 * How the chip of a code is painted. The code's colour is the fill and the
 * border. The words take the ink of the document, or of the app where there is
 * no document around them, because the fill lets the ground show through and a
 * code's own colour is too pale to read on it.
 */
export function chipStyle(
  span: SpanInfo,
): Pick<CSSProperties, "backgroundColor" | "borderColor" | "color"> {
  const { bg, border } = tagColors(span);
  return { backgroundColor: bg, borderColor: border, color: "var(--doc-fg, var(--foreground))" };
}

/**
 * The characters a code stands for when it is a character reference (`&mdash;`).
 * Text a person reads draws them as text, and the editor holds them in a chip,
 * so that an edit keeps the reference as the file wrote it.
 */
export function referenceCharacters(span: SpanInfo): string | undefined {
  return span.span_type === "placeholder" ? referenceWord(span.data) : undefined;
}

/**
 * Whether a code is a character reference, by its data or, where the native form
 * of a code is left out, by its type. A text may leave one out, as it may any
 * other character.
 */
export function isReference(span: SpanInfo): boolean {
  return span.type === "code:entity" || referenceCharacters(span) !== undefined;
}

/** A chip's label, with a space drawn so that the chip is not empty. */
const inChip = (label: string) => (label.trim() === "" ? "\u2423" : label);

/**
 * The word for a code a word processor keeps: a part of a field, a bookmark, an
 * end of a commented range, an equation, a character of a symbol font. The part
 * of a field that holds its result is named by it. Undefined for any other code.
 */
function officeCodeWord(span: SpanInfo): string | undefined {
  switch (codeKind(span.type, span.sub_type)) {
    case "field": {
      const own = pageTexts([])({ type: span.type, subType: span.sub_type, data: span.data });
      return own?.trim() || t("Field");
    }
    case "bookmark":
      return t("Bookmark");
    case "comment":
      return t("Comment");
    case "equation":
      return t("Equation");
    case "symbol":
      return t("Symbol");
    default:
      return undefined;
  }
}

/** Rich chip label from vocabulary: "B>" for bold opening, "/I" for italic closing, "br" for break. */
export function semanticLabel(span: SpanInfo): string {
  const characters = referenceCharacters(span);
  if (characters !== undefined) return inChip(characters);
  const word = officeCodeWord(span);
  if (word !== undefined) return word;
  // Use display_text from the backend when it reads as words.
  if (span.display_text && readableLabel(span.display_text)) {
    return inChip(span.display_text);
  }
  // Entity placeholders show their value (stored in data): a name or a
  // number, which is content, never markup.
  if (
    span.span_type === "placeholder" &&
    getDefaultRegistry().isEntityType(span.type) &&
    span.data &&
    readableLabel(span.data)
  ) {
    return span.data;
  }
  return getDefaultRegistry().chipLabel(span);
}

/**
 * The label a reading surface prints on a chip.
 *
 * A placeholder names the specific thing it stands for — a variable's own name,
 * an entity's character — so it keeps {@link semanticLabel}. A paired code that
 * survives as a chip (a link, an unknown pair; formatting pairs render as their
 * real element and never reach here) reads as the vocabulary's symmetric
 * `[TAG]` / `[/TAG]` form, so an opening never shows as `[A]` beside a closing
 * `/a`, nor a `[CODE]` beside a `/code`.
 */
export function chipDisplayLabel(span: SpanInfo): string {
  if (span.span_type === "placeholder") return semanticLabel(span);
  return getDefaultRegistry().displayLabel(span);
}

/**
 * True when the vocabulary reads this span as a newline (`struct:break` and
 * anything else whose text equivalent is "\n").
 *
 * A reading surface asks this because a break carries no literal text: shown as
 * a chip beside the words it separates, two lines run together into one, which
 * is how a review pane came to show "Première ligneDeuxième ligne". The answer
 * comes from the vocabulary's own `equiv`, so a format whose reader names its
 * break something else is covered the moment the vocabulary says what it reads
 * as.
 */
export function isLineBreakCode(span: SpanInfo): boolean {
  return getDefaultRegistry().textEquiv(span) === "\n";
}

/** Tooltip with the semantic name and role, e.g. "Bold open". A code's raw data is never shown. */
export function semanticTooltip(span: SpanInfo): string {
  if (isReference(span)) return t("Special character");
  const registry = getDefaultRegistry();
  const info = registry.lookupOrFallback(span.type);
  const spanTypeLabel =
    span.span_type === "opening" ? "open" : span.span_type === "closing" ? "close" : "placeholder";
  return `${info.label} ${spanTypeLabel}`;
}

// --- Pair Analysis ---

export interface SpanPairInfo {
  /** 0-based index of the span in the spans array */
  spanIndex: number;
  /** 1-based pair number (shared between opening and closing) */
  pairIndex: number;
}

/**
 * Stack-based sequential matching of opening/closing pairs.
 * Uses span.id for pairing when available; falls back to type-based stacks.
 */
export function buildPairs(spans: SpanInfo[]): Map<number, SpanPairInfo> {
  const result = new Map<number, SpanPairInfo>();
  // Stack per type: key = span type, value = array of span indices
  const stacks = new Map<string, number[]>();
  let nextPair = 1;

  for (let i = 0; i < spans.length; i++) {
    const span = spans[i];
    const typeName = span.type;

    if (span.span_type === "opening") {
      const pairIndex = nextPair++;
      result.set(i, { spanIndex: i, pairIndex });
      const stack = stacks.get(typeName) || [];
      stack.push(i);
      stacks.set(typeName, stack);
    } else if (span.span_type === "closing") {
      const stack = stacks.get(typeName);
      if (stack && stack.length > 0) {
        const openIdx = stack.pop()!;
        const openPair = result.get(openIdx)!;
        result.set(i, { spanIndex: i, pairIndex: openPair.pairIndex });
      } else {
        // Unmatched closing — give it its own pair
        result.set(i, { spanIndex: i, pairIndex: nextPair++ });
      }
    } else {
      // Placeholder — standalone pair
      result.set(i, { spanIndex: i, pairIndex: nextPair++ });
    }
  }

  return result;
}

// --- Validation ---

export interface TagValidationResult {
  valid: boolean;
  errors: TagValidationIssue[];
  warnings: TagValidationIssue[];
}

export interface TagValidationIssue {
  type: "missing_tag" | "extra_tag" | "unpaired" | "deleted_non_deletable" | "cloned_non_cloneable";
  message: string;
}

/** Count tags by fingerprint (type + span_type). Uses | separator since type may contain ':'. */
function tagFingerprints(spans: SpanInfo[]): Map<string, number> {
  const counts = new Map<string, number>();
  for (const span of spans) {
    const key = `${span.type}|${span.span_type}`;
    counts.set(key, (counts.get(key) || 0) + 1);
  }
  return counts;
}

/** Validate target spans against source spans. */
export function validateTags(
  sourceSpans: SpanInfo[],
  targetSpans: SpanInfo[],
): TagValidationResult {
  const errors: TagValidationIssue[] = [];
  const warnings: TagValidationIssue[] = [];
  const registry = getDefaultRegistry();

  const sourceCounts = tagFingerprints(sourceSpans);
  const targetCounts = tagFingerprints(targetSpans);

  // Build a map from fingerprint → first matching source SpanInfo (for constraint checks).
  const sourceSpanByKey = new Map<string, SpanInfo>();
  for (const s of sourceSpans) {
    const k = `${s.type}|${s.span_type}`;
    if (!sourceSpanByKey.has(k)) sourceSpanByKey.set(k, s);
  }

  // Check for missing tags
  for (const [key, sourceCount] of sourceCounts) {
    const targetCount = targetCounts.get(key) || 0;
    if (targetCount < sourceCount && !isReference(sourceSpanByKey.get(key)!)) {
      const sepIdx = key.lastIndexOf("|");
      const tagType = key.slice(0, sepIdx);
      const spanType = key.slice(sepIdx + 1);
      const info = registry.lookup(tagType);
      const label = info?.label ?? tagType;
      const missing = sourceCount - targetCount;
      const representative = sourceSpanByKey.get(key);
      if (representative && !isDeletable(representative)) {
        errors.push({
          type: "deleted_non_deletable",
          message: t(
            '{count, plural, one {Missing # non-deletable {spanType} "{label}" tag} other {Missing # non-deletable {spanType} "{label}" tags}}',
            { count: missing, spanType, label },
          ),
        });
      } else {
        errors.push({
          type: "missing_tag",
          message: t(
            '{count, plural, one {Missing # {spanType} "{label}" tag} other {Missing # {spanType} "{label}" tags}}',
            { count: missing, spanType, label },
          ),
        });
      }
    }
  }

  // Check for extra tags
  for (const [key, targetCount] of targetCounts) {
    const sourceCount = sourceCounts.get(key) || 0;
    if (targetCount > sourceCount) {
      const sepIdx = key.lastIndexOf("|");
      const tagType = key.slice(0, sepIdx);
      const spanType = key.slice(sepIdx + 1);
      const info = registry.lookup(tagType);
      const label = info?.label ?? tagType;
      const extra = targetCount - sourceCount;
      const representative = sourceSpanByKey.get(key);
      if (representative && !isCloneable(representative)) {
        errors.push({
          type: "cloned_non_cloneable",
          message: t(
            '{count, plural, one {Duplicated # non-cloneable {spanType} "{label}" tag} other {Duplicated # non-cloneable {spanType} "{label}" tags}}',
            { count: extra, spanType, label },
          ),
        });
      } else {
        warnings.push({
          type: "extra_tag",
          message: t(
            '{count, plural, one {Extra # {spanType} "{label}" tag} other {Extra # {spanType} "{label}" tags}}',
            { count: extra, spanType, label },
          ),
        });
      }
    }
  }

  // Check for unpaired tags in target
  const targetStacks = new Map<string, number>();
  for (const span of targetSpans) {
    const typeName = span.type;
    if (span.span_type === "opening") {
      targetStacks.set(typeName, (targetStacks.get(typeName) || 0) + 1);
    } else if (span.span_type === "closing") {
      const count = targetStacks.get(typeName) || 0;
      if (count > 0) {
        targetStacks.set(typeName, count - 1);
      } else {
        const info = registry.lookup(typeName);
        const label = info?.label ?? typeName;
        errors.push({
          type: "unpaired",
          message: t('Closing "{label}" without matching opening tag', { label }),
        });
      }
    }
  }
  for (const [typeName, count] of targetStacks) {
    if (count > 0) {
      const info = registry.lookup(typeName);
      const label = info?.label ?? typeName;
      errors.push({
        type: "unpaired",
        message: t(
          '{count, plural, one {# opening "{label}" tag without matching closing tag} other {# opening "{label}" tags without matching closing tag}}',
          { count, label },
        ),
      });
    }
  }

  return {
    valid: errors.length === 0,
    errors,
    warnings,
  };
}

// --- Preview HTML ---

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

/**
 * Convert coded text + spans into safe preview HTML.
 * Uses vocabulary registry for HTML tag rendering.
 */
export function codedTextToHtml(codedText: string, spans: SpanInfo[]): string {
  const registry = getDefaultRegistry();
  let html = "";
  let spanIdx = 0;

  for (const ch of codedText) {
    const code = ch.charCodeAt(0);
    if (code >= 0xe001 && code <= 0xe003) {
      if (spanIdx < spans.length) {
        const span = spans[spanIdx];
        spanIdx++;

        if (span.span_type === "placeholder") {
          const info = registry.lookupOrFallback(span.type);
          // The text equivalent, with the vocabulary's template expanded from
          // the span — a break's newline, a variable's own name.
          const equiv = referenceCharacters(span) ?? registry.textEquiv(span);
          if (equiv) {
            html += escapeHtml(equiv);
          } else {
            html += `<span style="opacity:0.5">[${escapeHtml(info.label)}]</span>`;
          }
        } else {
          const tag = registry.htmlTag(span);
          if (tag) {
            html += tag;
          }
          // For types where HTML tag is null/undefined, skip (text flows through).
        }
      }
    } else {
      html += escapeHtml(ch);
    }
  }

  return html;
}

/**
 * A code by its own name, where the format gave it one a person can read, else
 * by the chip's usual label. Several variables in one sentence are then told
 * apart, where the vocabulary calls each of them "var".
 */
export function namedChipLabel(span: SpanInfo): string {
  const named =
    span.span_type === "placeholder" && semanticCategory(span) === "code"
      ? humanCodeName(span.display_text, span.equiv_text, span.data)
      : undefined;
  return named ?? chipDisplayLabel(span);
}
