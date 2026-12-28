// How far the workspace's terms reach each language, beside the list while no
// term is chosen. It reads a server aggregate over every term rather than the
// page of the list.
import { t } from "@neokapi/i18n-react/runtime";
import { ListDetailEmpty, LocaleLabel, SectionHeading, DetailShape } from "@neokapi/ui-primitives";
import { useConceptLocaleCoverage } from "../../hooks/useConceptsApi";

/** How many languages it lists. */
const LANGUAGES = 12;

/** Each language's share of the terms, most complete first. */
export function TermLanguages() {
  const { data, isLoading } = useConceptLocaleCoverage();
  const languages = (data?.locales ?? []).slice(0, LANGUAGES);
  if (isLoading) return <DetailShape actions={0} />;
  if (languages.length === 0) {
    return (
      <ListDetailEmpty
        title={t("Choose a term to see it here")}
        description={t("Its form in every language, what it replaces, and where it came from.")}
      />
    );
  }
  return (
    <section data-slot="term-languages" className="mx-auto w-full max-w-md space-y-3 p-6">
      <SectionHeading>{t("Languages")}</SectionHeading>
      <ul className="space-y-3 text-sm">
        {languages.map(({ locale, present, total, pct }) => (
          <li key={locale} className="space-y-1.5">
            <span className="flex items-baseline justify-between gap-3">
              <LocaleLabel locale={locale} className="truncate" />
              <span className="shrink-0 text-xs text-muted-foreground tabular-nums">
                {t("{present, number} of {total, number}", { present, total })}
              </span>
            </span>
            <span aria-hidden className="block h-1.5 overflow-hidden rounded-full bg-muted">
              <span className="block h-full rounded-full bg-primary" style={{ width: `${pct}%` }} />
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
