import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";
import type { WorkspacePlanNotice } from "../../types/api";
import { timeLeft } from "./format";

export interface PlanNoticeProps {
  notice: WorkspacePlanNotice;
  /** Opens the Billing page. */
  onOpen: () => void;
}

/**
 * What the owner of a workspace has to know about its plan, in the top bar of every page:
 * how long the trial lasts, or that a payment failed. It opens Billing.
 */
export function PlanNotice({ notice, onOpen }: PlanNoticeProps) {
  const ends = notice.trial_ends_at;
  if (!notice.payment_failed && !ends) return null;
  return (
    <Button
      variant="outline"
      size="sm"
      onClick={onOpen}
      data-testid="plan-notice"
      className={notice.payment_failed ? "border-destructive text-destructive" : undefined}
    >
      {notice.payment_failed ? (
        t("Payment failed")
      ) : (
        <>
          <span className="max-sm:sr-only">{t("Trial")}</span>
          <span className="tabular-nums">{ends && timeLeft(ends)}</span>
        </>
      )}
    </Button>
  );
}
