// AI pre-review: a model scores the translations that wait and notes what it
// finds. It decides nothing.

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Loader2 } from "lucide-react";
import {
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  localeLabel,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../../hooks/useApi";
import { qk } from "../../lib/queryKeys";
import type { PreReviewResult, PreReviewScope } from "../../types/api";
import { useError } from "../ErrorBanner";

export type RunPreReview = (
  locale: string,
  scope: PreReviewScope,
) => Promise<PreReviewResult | null>;

export interface PreReviewDialogProps {
  tabID: string;
  /** The language to score, or every one. */
  locale?: string;
  collection?: string;
  /** How many translations it reads. */
  count: number;
  onClose: () => void;
  /** The scores are stored. */
  onDone: () => void;
  /** Stands in for the backend in stories and tests. */
  run?: RunPreReview;
}

export function PreReviewDialog({
  tabID,
  locale = "",
  collection,
  count,
  onClose,
  onDone,
  run,
}: PreReviewDialogProps) {
  const { showError } = useError();
  const [running, setRunning] = useState(false);
  const [result, setResult] = useState<PreReviewResult | null>(null);
  const model = useQuery({ queryKey: qk.defaultModel(), queryFn: () => api.getDefaultModel() });
  const start = async () => {
    setRunning(true);
    try {
      const scope: PreReviewScope = { collection };
      setResult(await (run ? run(locale, scope) : api.runAIPreReview(tabID, locale, scope)));
      onDone();
    } catch (err) {
      showError(t("AI pre-review failed"), err);
    } finally {
      setRunning(false);
    }
  };
  return (
    <Dialog open onOpenChange={(open) => !open && !running && onClose()}>
      <DialogContent
        className="w-[26rem] max-w-[90vw] sm:max-w-[26rem]"
        showCloseButton={false}
        data-slot="review-prereview-modal"
      >
        <DialogHeader>
          <DialogTitle>{t("AI pre-review")}</DialogTitle>
        </DialogHeader>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs">
          <dt className="text-muted-foreground">{t("Reviewer model")}</dt>
          <dd translate="no">
            {model.data?.model || model.data?.provider || t("project default")}
          </dd>
          <dt className="text-muted-foreground">{t("Scope")}</dt>
          <dd>
            {[
              locale ? localeLabel(locale) : t("all languages"),
              collection,
              t("{count, plural, one {# translation} other {# translations}}", { count }),
            ]
              .filter(Boolean)
              .join(" · ")}
          </dd>
        </dl>
        <p className="text-xs text-muted-foreground" data-slot="review-prereview-policy">
          {t("The model stores a score and findings on each block; every decision stays yours.")}
        </p>
        {result && (
          <p className="text-sm" role="status" data-slot="review-prereview-result">
            {t("{count, plural, one {# block scored} other {# blocks scored}}", {
              count: result.reviewed,
            })}
            {!!result.skipped && (
              <span className="text-muted-foreground">
                {" "}
                {t("({count} skipped)", { count: result.skipped })}
              </span>
            )}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={running}>
            {result ? t("Close") : t("Cancel")}
          </Button>
          {!result && (
            <Button
              size="sm"
              onClick={() => void start()}
              disabled={running || count === 0}
              data-slot="review-prereview-run"
            >
              {running && <Loader2 className="animate-spin" />}
              {running ? t("Reviewing…") : t("Run pre-review")}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
