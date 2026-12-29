import { History } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { directionAttrs } from "../../lib/text-direction";
import { Badge } from "../ui/badge";
import { Button } from "../ui/button";
import { LayerCard } from "./LayerCard";
import type { ReviewHistory } from "@neokapi/contract-types";

/**
 * What was approved before: for this text, and for the same words elsewhere.
 *
 * Both halves carry their text. The prior version is
 * marked when its context no longer matches the one the decision was recorded
 * under, which is exactly when a translate prompt withholds it. That mark stays
 * neutral: it describes the context this unit sits in, and the findings
 * belong to the Checks card. A surface with a write offers the match's wording
 * as the target through `onUseMatch`.
 *
 * With no prior version and no match the card is left out, unless the store
 * has not read the project's context yet: then nothing could be looked up.
 */
export interface HistoryCardProps {
  history?: ReviewHistory;
  sourceLocale?: string;
  locale?: string;
  /** Take the match's wording as the target. Offered only where the surface has a write. */
  onUseMatch?: () => void;
  /** The match has been taken already. */
  matchApplied?: boolean;
  defaultOpen?: boolean;
  testId?: string;
  className?: string;
}

export function HistoryCard({
  history,
  sourceLocale,
  locale,
  onUseMatch,
  matchApplied,
  defaultOpen,
  testId,
  className,
}: HistoryCardProps) {
  const prior = history?.prior;
  const match = history?.match;
  if (!prior && !match && !history?.unread) return null;

  // The verdict, in the order a reviewer weighs it: what this unit said before,
  // then what was approved for the same words.
  const summary = prior
    ? prior.governed
      ? t("This block, under the current context")
      : t("This block, under a context that has moved")
    : match
      ? t("The same words")
      : t("This project's context files have not been read into its store yet.");

  return (
    <LayerCard
      title={t("Approved before")}
      icon={<History size={12} className="mt-0.5 shrink-0 text-muted-foreground" aria-hidden />}
      summary={summary}
      dataSlot="review-history"
      testId={testId}
      toggleLabel={t("What was approved before")}
      defaultOpen={defaultOpen}
      className={className}
    >
      <div className="space-y-2">
        {prior && (
          <div className="space-y-1" data-slot="review-history-prior">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-muted-foreground">{t("Previous version")}</span>
              {prior.governed ? (
                <Badge variant="outline" className="text-[11px] text-muted-foreground">
                  {t("context unchanged")}
                </Badge>
              ) : (
                <Badge
                  variant="outline"
                  className="text-[11px] text-muted-foreground"
                  title={t(
                    "The governing context has moved since this was approved, so the translate prompt would not have contained it.",
                  )}
                >
                  {t("context has moved")}
                </Badge>
              )}
            </div>
            <div className="rounded-md border bg-muted/30 px-2 py-1">
              <span
                className="block whitespace-pre-wrap text-muted-foreground"
                translate="no"
                {...directionAttrs(sourceLocale)}
              >
                {prior.source}
              </span>
              <span
                className="block whitespace-pre-wrap"
                translate="no"
                {...directionAttrs(locale)}
              >
                {prior.target}
              </span>
            </div>
          </div>
        )}

        {match && (
          <div className="space-y-1" data-slot="review-history-match" data-testid="memory-match">
            {/* On its own, the summary above names it already. */}
            {prior && <span className="block text-muted-foreground">{t("The same words")}</span>}
            <div className="rounded-md border bg-muted/30 px-2 py-1">
              {match.source && (
                <span
                  className="block whitespace-pre-wrap text-muted-foreground"
                  translate="no"
                  data-testid="memory-match-source"
                  {...directionAttrs(sourceLocale)}
                >
                  {match.source}
                </span>
              )}
              <span
                className="block whitespace-pre-wrap"
                translate="no"
                data-testid="memory-match-target"
                {...directionAttrs(locale)}
              >
                {match.target}
              </span>
            </div>
            {onUseMatch && (
              <Button
                size="sm"
                variant="outline"
                className="mt-1 h-6 px-2 text-[11px]"
                onClick={onUseMatch}
                disabled={matchApplied}
                data-slot="review-memory-use"
                data-testid="memory-match-use"
              >
                {matchApplied ? t("Used") : t("Use this wording")}
              </Button>
            )}
          </div>
        )}

        {!prior && !match && (
          <p className="text-muted-foreground" data-slot="review-history-unread">
            {t(
              "This project's context files have not been read into its store yet, so nothing can be matched. `kapi store import` reads them.",
            )}
          </p>
        )}
      </div>
    </LayerCard>
  );
}
