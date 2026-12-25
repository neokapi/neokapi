// How the translations stand, beside the feed of Home: a row for each language
// of the picked project, or for each project of the workspace.
import type { ReactElement, ReactNode } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { LocaleLabel } from "@neokapi/ui-primitives";
import { ShipStateBadge, termsNotGoverned } from "../components/ShipStateBadge";
import type { LocaleTranslationStats } from "../types/api";

export interface StandingLinkProps {
  className?: string;
  children: ReactNode;
}

const LIST = "divide-y divide-border/60 overflow-hidden rounded-xl border bg-card text-sm";
const ROW = "relative space-y-1.5 px-4 py-3";
/** The row's own link, which covers it. */
const COVER =
  "truncate font-medium outline-none after:absolute after:inset-0 hover:after:bg-foreground/5 focus-visible:after:ring-2 focus-visible:after:ring-ring focus-visible:after:ring-inset";

interface Share {
  approved: number;
  translated: number;
  total: number;
}

/** How much of the text is approved, and how much more is translated. */
function StandingBar({ approved, translated, total }: Share) {
  const width = (n: number) => ({ width: `${total > 0 ? Math.min(100, (n / total) * 100) : 0}%` });
  return (
    <span aria-hidden className="relative block h-1.5 overflow-hidden rounded-full bg-muted">
      <span className="absolute inset-y-0 left-0 bg-primary/35" style={width(translated)} />
      <span className="absolute inset-y-0 left-0 bg-primary" style={width(approved)} />
    </span>
  );
}

export interface LanguageStandingProps {
  languages: LocaleTranslationStats[];
  /** Draws a link to the documents in a language, or to those with a text that fails a check. */
  link: (to: { locale: string; failing?: boolean }, props: StandingLinkProps) => ReactElement;
  /** Stands under the languages: how the drafting goes. */
  children?: ReactNode;
}

/** Each language of a project: whether it can ship, and how much is approved. */
export function LanguageStanding({ languages, link, children }: LanguageStandingProps) {
  return (
    <ul className={LIST} data-slot="language-standing">
      {languages.map((l) => {
        const approved = l.approved_blocks ?? 0;
        const failing = l.failing_checks ?? 0;
        return (
          <li key={l.locale} className={ROW}>
            <span className="flex items-center justify-between gap-2">
              {link(
                { locale: l.locale },
                {
                  className: COVER,
                  children: <LocaleLabel locale={l.locale} displayName={l.display_name} hideCode />,
                },
              )}
              {l.ship_state && (
                <span className="relative z-1">
                  <ShipStateBadge
                    state={l.ship_state}
                    approvedBlocks={approved}
                    totalBlocks={l.total_blocks}
                    failingChecks={failing}
                    staleAwaitingDraft={l.stale_awaiting_draft_blocks}
                    staleAwaitingReview={l.stale_awaiting_review_blocks}
                    rejectedAwaitingDraft={l.rejected_awaiting_draft_blocks}
                    rejectedAwaitingPerson={l.rejected_awaiting_person_blocks}
                    termsNotCheckedBlocks={l.terms_not_checked_blocks}
                    checkPendingBlocks={l.check_pending_blocks}
                    termsNotGoverned={termsNotGoverned(l)}
                  />
                </span>
              )}
            </span>
            <StandingBar
              approved={approved}
              translated={l.translated_blocks}
              total={l.total_blocks}
            />
            <span className="block text-xs text-muted-foreground tabular-nums">
              {t("{approved, number} of {total, number} approved", {
                approved,
                total: l.total_blocks,
              })}
              {failing > 0 && (
                <>
                  {" · "}
                  {link(
                    { locale: l.locale, failing: true },
                    {
                      className:
                        "relative z-1 rounded-sm underline-offset-2 outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring",
                      children: t("{count, plural, one {# fails a check} other {# fail a check}}", {
                        count: failing,
                      }),
                    },
                  )}
                </>
              )}
            </span>
          </li>
        );
      })}
      {children && (
        <li className="flex min-h-12 items-center justify-between gap-3 px-4 py-2">{children}</li>
      )}
    </ul>
  );
}

export interface ProjectStandingProps {
  name: string;
  /** How many languages it is translated into. */
  languages: number;
  /** How its translations stand. Absent while they are counted. */
  stats?: LocaleTranslationStats[];
  /** Draws the link that opens the project. */
  link: (props: StandingLinkProps) => ReactElement;
}

/** One project of the workspace: how much of it is translated and approved. */
export function ProjectStanding({ name, languages, stats = [], link }: ProjectStandingProps) {
  const share = stats.reduce<Share>(
    (sum, l) => ({
      approved: sum.approved + (l.approved_blocks ?? 0),
      translated: sum.translated + l.translated_blocks,
      total: sum.total + l.total_blocks,
    }),
    { approved: 0, translated: 0, total: 0 },
  );
  return (
    <li className={ROW} data-slot="project-standing">
      <span className="flex items-baseline justify-between gap-2">
        {link({ className: COVER, children: <span translate="no">{name}</span> })}
        <span className="shrink-0 text-xs text-muted-foreground">
          {t("{count, plural, =0 {Source only} one {# language} other {# languages}}", {
            count: languages,
          })}
        </span>
      </span>
      {languages > 0 && <StandingBar {...share} />}
    </li>
  );
}

/** The projects of a workspace, a row each. */
export function ProjectStandings({ children }: { children: ReactNode }) {
  return <ul className={LIST}>{children}</ul>;
}
