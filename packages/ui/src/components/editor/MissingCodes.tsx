import { t } from "@neokapi/i18n-react/runtime";
import { useMemo } from "react";
import type { SpanInfo } from "../../types/span";
import { getDefaultRegistry } from "../../vocabularies";
import { TagChipComponent } from "./TagChipComponent";
import { buildPairs, isReference, namedChipLabel } from "./tagSemantics";

/**
 * The codes of `wanted` that a text does not hold yet. Its codes are told by
 * their ids, and by their type where the text numbers them in its own way. A
 * character reference is text, which a person writes as they like.
 */
export function missingSpans(wanted: readonly SpanInfo[], held: readonly SpanInfo[]): SpanInfo[] {
  const left = [...held];
  const without = (spans: readonly SpanInfo[], same: (held: SpanInfo, span: SpanInfo) => boolean) =>
    spans.filter((span) => {
      const i = left.findIndex(
        (h) => h.type === span.type && h.span_type === span.span_type && same(h, span),
      );
      if (i >= 0) left.splice(i, 1);
      return i < 0;
    });
  const ids = new Set(wanted.map((s) => s.id));
  const codes = wanted.filter((s) => !isReference(s));
  return without(
    without(codes, (h, s) => h.id === s.id),
    (h) => !ids.has(h.id),
  );
}

/** Codes to place together: one, or the two halves of a pair. */
export type PlacedCodes = readonly [SpanInfo] | readonly [SpanInfo, SpanInfo];

/** The missing codes as a person places them: a pair at once where both halves are missing. */
function together(missing: SpanInfo[]): PlacedCodes[] {
  const pairs = buildPairs(missing);
  const of = (i: number) => pairs.get(i)?.pairIndex;
  return missing.flatMap((span, i): PlacedCodes[] => {
    const other = missing.findIndex((_, j) => j !== i && of(j) === of(i));
    if (other < 0) return [[span]];
    return other > i ? [[span, missing[other]!]] : [];
  });
}

const nameOf = (span: SpanInfo) =>
  span.span_type === "placeholder"
    ? namedChipLabel(span)
    : getDefaultRegistry().lookupOrFallback(span.type).label;

/**
 * The codes of the original that the text being written does not hold yet, each
 * a button that puts it where the person is in the text. Nothing once every
 * code is there.
 */
export function MissingCodes({
  wanted,
  held,
  onPlace,
}: {
  wanted: readonly SpanInfo[];
  held: readonly SpanInfo[];
  onPlace: (codes: PlacedCodes) => void;
}) {
  const missing = useMemo(() => together(missingSpans(wanted, held)), [wanted, held]);
  if (missing.length === 0) return null;
  return (
    <div
      role="group"
      aria-label={t("Codes that are missing")}
      data-slot="missing-codes"
      className="mt-1 flex flex-wrap items-center gap-1"
    >
      <span aria-hidden className="mr-1 text-xs text-muted-foreground">
        {t("Missing")}
      </span>
      {missing.map((codes, i) => (
        <button
          key={i}
          type="button"
          aria-label={t("Insert {code}", { code: nameOf(codes[0]) })}
          className="inline-flex min-h-6 cursor-pointer items-center rounded px-0.5 outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring [&_*]:cursor-pointer"
          // The text keeps its cursor and what is selected in it.
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => onPlace(codes)}
        >
          {codes.map((span) => (
            <TagChipComponent key={span.span_type} spanInfo={span} showConstraints />
          ))}
        </button>
      ))}
    </div>
  );
}
