// Where the languages stand, at the side of Home: a row for each, leading to
// Content → Languages, which holds the counts, the plan and the run.

import { t } from "@neokapi/i18n-react/runtime";
import { Badge, ErrorNotice, LocaleLabel, SectionHeading } from "@neokapi/ui-primitives";
import { NEEDS_YOU_COVER } from "@neokapi/project-screens";
import type { ConvergenceReport, LocaleCoverage } from "../types/api";

/** One language over all of the project's collections. */
export interface LanguageShare {
  locale: string;
  /** Texts in every collection that is translated into it. */
  total: number;
  /** Shares of `total`, from 0 to 100. */
  translated: number;
  approved: number;
  /** A collection of it does not ship. */
  heldBack: boolean;
}

/** The report's rows are one per collection and language; Home shows a language once. */
export function languageShares(rows: readonly LocaleCoverage[]): LanguageShare[] {
  const byLocale = new Map<string, LocaleCoverage[]>();
  for (const row of rows) byLocale.set(row.locale, [...(byLocale.get(row.locale) ?? []), row]);
  return [...byLocale].map(([locale, of]) => {
    const total = of.reduce((n, r) => n + r.total, 0);
    const share = (state: string) =>
      total > 0
        ? // Rounded down, so nothing reads as finished before it is.
          Math.floor(of.reduce((n, r) => n + r.total * (r.pct?.[state] ?? 0), 0) / total)
        : 0;
    return {
      locale,
      total,
      translated: share("translated"),
      approved: share("established"),
      heldBack: of.some((r) => !r.shippable),
    };
  });
}

export interface HomeLanguagesProps {
  /** Null while it is read. */
  report: ConvergenceReport | null;
  /** Why where the languages stand could not be worked out. */
  error?: unknown;
  onOpen: () => void;
}

export function HomeLanguages({ report, error, onOpen }: HomeLanguagesProps) {
  if (error) {
    return <ErrorNotice error={error} title={t("The languages could not be read")} />;
  }
  const languages = languageShares(report?.locales ?? []);
  if (languages.length === 0) return null;
  return (
    <section data-slot="home-languages" className="space-y-2">
      <SectionHeading>{t("Languages")}</SectionHeading>
      <ul className="divide-y divide-border/60 overflow-hidden rounded-xl border bg-card text-sm">
        {languages.map(({ locale, translated, approved, heldBack }) => (
          <li
            key={locale}
            data-slot="home-language"
            data-locale={locale}
            className="relative space-y-1.5 px-4 py-3"
          >
            <span className="flex items-center justify-between gap-2">
              <button
                type="button"
                onClick={onOpen}
                className={`min-w-0 truncate text-left font-medium ${NEEDS_YOU_COVER}`}
              >
                <LocaleLabel locale={locale} hideCode />
              </button>
              {heldBack && (
                <Badge variant="warning" className="text-[11px] font-normal">
                  {t("Not shipping yet")}
                </Badge>
              )}
            </span>
            <span
              aria-hidden
              className="relative block h-1.5 overflow-hidden rounded-full bg-muted"
            >
              <span
                className="absolute inset-y-0 left-0 bg-primary/35"
                style={{ width: `${translated}%` }}
              />
              <span
                className="absolute inset-y-0 left-0 bg-primary"
                style={{ width: `${approved}%` }}
              />
            </span>
            <span className="block text-xs text-muted-foreground tabular-nums">
              {t("{translated}% translated · {approved}% approved", { translated, approved })}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
