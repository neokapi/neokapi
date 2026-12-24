import type { ContextTermSuggestion } from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import { Button, directionAttrs } from "@neokapi/ui-primitives";
import { shown, unnamedMember } from "@neokapi/project-screens";

/** What members suggest for a proposed term: the term, its forms and who. */
export function TermSuggestions({
  suggested,
  locale,
  onUse,
}: {
  suggested: readonly ContextTermSuggestion[];
  locale: string;
  /** Takes a suggested wording over, for a reader who may keep one. */
  onUse?: (suggestion: ContextTermSuggestion) => void;
}) {
  return (
    <ul data-slot="term-suggestions" className="flex flex-col gap-1.5">
      {suggested.map((s, i) => (
        <li key={i} className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
          <span translate="no" {...directionAttrs(locale)}>
            {[s.text, ...(s.forms ?? [])].map(shown).join(", ")}
          </span>
          <span className="text-muted-foreground" translate={s.mine || !s.by ? undefined : "no"}>
            {s.mine ? t("You", "the reader, who suggested a term") : shown(s.by) || unnamedMember()}
          </span>
          {onUse && !s.mine && (
            <Button
              variant="outline"
              size="xs"
              aria-label={t("Use “{term}”", { term: s.text })}
              onClick={() => onUse(s)}
            >
              {t("Use", "take a suggested term over")}
            </Button>
          )}
        </li>
      ))}
    </ul>
  );
}
