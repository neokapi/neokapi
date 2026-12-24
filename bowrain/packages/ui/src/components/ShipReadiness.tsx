import { t } from "@neokapi/i18n-react/runtime";
import { Card, CardContent, CardHeader, CardTitle, LocaleLabel } from "@neokapi/ui-primitives";
import type { LocaleTranslationStats } from "../types/api";
import { ComplianceRateChip } from "./ComplianceRateChip";
import { ShipStateBadge, termsNotGoverned } from "./ShipStateBadge";

export interface ShipReadinessProps {
  /** One row for each language, from the dashboard's own counts. */
  localeStats: LocaleTranslationStats[];
  /** Opens the documents of the project in a language. */
  onOpenLanguage: (locale: string) => void;
}

/** Whether each language of a project can ship, with what holds it back. */
export function ShipReadiness({ localeStats, onOpenLanguage }: ShipReadinessProps) {
  return (
    <Card data-testid="ship-readiness" className="gap-3">
      <CardHeader className="pb-0">
        <CardTitle className="text-sm">Ship readiness</CardTitle>
      </CardHeader>
      <CardContent>
        <ul className="space-y-1.5">
          {localeStats.map((l) => (
            <li key={l.locale} className="flex items-center justify-between gap-2 text-sm">
              <span className="flex min-w-0 items-center gap-2">
                <button
                  type="button"
                  onClick={() => onOpenLanguage(l.locale)}
                  className="rounded-sm hover:underline focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
                >
                  <LocaleLabel locale={l.locale} displayName={l.display_name} hideCode />
                </button>
                <span className="text-muted-foreground text-xs tabular-nums">
                  {t("{translated, number} of {total, number}", "how much of a language is there", {
                    translated: l.translated_blocks,
                    total: l.total_blocks,
                  })}
                </span>
              </span>
              <span className="flex shrink-0 items-center gap-1.5">
                {l.compliance_basis &&
                  (l.compliance_rate !== undefined ||
                    (l.not_checked_blocks ?? 0) > 0 ||
                    (l.not_governed_blocks ?? 0) > 0) && (
                    <ComplianceRateChip
                      rate={l.compliance_rate}
                      basis={l.compliance_basis}
                      compliantBlocks={l.compliant_blocks}
                      translatedBlocks={l.translated_blocks}
                      notCheckedBlocks={l.not_checked_blocks}
                      checkPendingBlocks={l.check_pending_blocks}
                      notGovernedBlocks={l.not_governed_blocks}
                    />
                  )}
                {l.ship_state && (
                  <ShipStateBadge
                    state={l.ship_state}
                    approvedBlocks={l.approved_blocks}
                    totalBlocks={l.total_blocks}
                    failingChecks={l.failing_checks}
                    staleAwaitingDraft={l.stale_awaiting_draft_blocks}
                    staleAwaitingReview={l.stale_awaiting_review_blocks}
                    rejectedAwaitingDraft={l.rejected_awaiting_draft_blocks}
                    rejectedAwaitingPerson={l.rejected_awaiting_person_blocks}
                    termsNotCheckedBlocks={l.terms_not_checked_blocks}
                    checkPendingBlocks={l.check_pending_blocks}
                    termsNotGoverned={termsNotGoverned(l)}
                  />
                )}
              </span>
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  );
}
