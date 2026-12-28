import type {
  PassageCounts,
  PassageMark,
  PassageOnly,
  PassageStanding,
  PassageText,
} from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import * as React from "react";
import { cn } from "../../lib/utils";
import { CountToggle } from "../ui/count-toggle";
import { FindField } from "../ui/find-field";

/** Whether a translation stands so, as the answer the reader sees says it, with what is marked on the text. */
export function standsSo(
  edition: PassageText | undefined,
  standing: PassageStanding,
  marks: readonly PassageMark[],
): boolean {
  switch (standing) {
    case "untranslated":
      return !edition || edition.runs.length === 0 || edition.status === "untranslated";
    case "waiting":
      return edition?.waiting ?? false;
    case "rejected":
      return edition?.rejected ?? false;
    case "failing":
      // A term the translation misses is marked on the words that ask for it.
      return marks.some((m) => m.fails && (m.ref.edition || m.state === "missed"));
  }
}

/** `only` without what narrows nothing, and nothing when that is all of it. */
export function narrowing(only: PassageOnly): PassageOnly | undefined {
  const text = only.text?.trim();
  if (!text && !only.standing) return undefined;
  return { ...(text && { text }), ...(only.standing && { standing: only.standing }) };
}

export interface StandingTogglesProps {
  /** How many texts stand so, and nothing while that is not known. */
  counts: PassageCounts | undefined;
  /** How the texts shown stand. Every text, where there is none. */
  standing: PassageStanding | undefined;
  onStanding: (standing: PassageStanding | undefined) => void;
}

/** Filters of the texts of a translation, by where each stands. */
export function StandingToggles({
  counts,
  standing,
  onStanding,
}: StandingTogglesProps): React.ReactElement {
  const toggle = (of: PassageStanding, label: string) => {
    const count = counts?.[of];
    const pressed = standing === of;
    return (
      <CountToggle
        pressed={pressed}
        count={count}
        disabled={!pressed && !count}
        // A narrow page has no room for what would show nothing.
        className="shrink-0 max-sm:disabled:hidden"
        data-slot={`document-only-${of}`}
        onPress={() => onStanding(pressed ? undefined : of)}
      >
        {label}
      </CountToggle>
    );
  };
  return (
    <div
      role="group"
      aria-label={t("Show")}
      className="-m-1 flex min-w-0 items-center gap-1.5 overflow-x-auto p-1 [scrollbar-width:none]"
    >
      <CountToggle
        pressed={!standing}
        count={counts?.all}
        className="shrink-0"
        data-slot="document-only-all"
        onPress={() => standing && onStanding(undefined)}
      >
        {t("All", "every text of a document")}
      </CountToggle>
      {toggle("untranslated", t("Not translated"))}
      {toggle("waiting", t("Waiting for approval"))}
      {(!!counts?.rejected || standing === "rejected") && toggle("rejected", t("Rejected"))}
      {(!!counts?.failing || standing === "failing") && toggle("failing", t("Fails a check"))}
    </div>
  );
}

interface NarrowProps {
  /** How the texts that say the words stand, and nothing while that is not known. */
  counts: PassageCounts | undefined;
  /** Whether the page shows a translation. How a text stands is asked of one. */
  translation: boolean;
  only: PassageOnly | undefined;
  onOnly: (only: PassageOnly | undefined) => void;
  /** Leads from the field to the text it found. */
  onDown: () => void;
  className?: string;
}

/** What a document can be narrowed to: the words in its texts, and how each stands. */
export function Narrow({
  counts,
  translation,
  only,
  onOnly,
  onDown,
  className,
}: NarrowProps): React.ReactElement {
  return (
    <div className={cn("flex min-w-0 items-center gap-2", className)}>
      <FindField
        label={t("Find in the document")}
        text={only?.text ?? ""}
        onText={(text) => onOnly(narrowing({ ...only, text }))}
        onDown={onDown}
        className="shrink-0 max-sm:w-32"
      />
      {translation ? (
        <StandingToggles
          counts={counts}
          standing={only?.standing}
          onStanding={(standing) => onOnly(narrowing({ ...only, standing }))}
        />
      ) : (
        only?.text &&
        counts && (
          <span role="status" className="text-xs whitespace-nowrap text-muted-foreground">
            {t("{count, plural, one {# block} other {# blocks}}", { count: counts.all })}
          </span>
        )
      )}
    </div>
  );
}

/** What a narrowed document says when it kept no text. */
export function nothingFound({ text, standing }: PassageOnly): string {
  if (text) return t("Nothing found");
  switch (standing) {
    case "waiting":
      return t("No block waits for approval.");
    case "rejected":
      return t("No block is rejected.");
    case "failing":
      return t("No block fails a check.");
    default:
      return t("Every block is translated.");
  }
}
