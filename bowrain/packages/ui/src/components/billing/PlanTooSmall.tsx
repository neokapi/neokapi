import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";
import { parseAppError } from "../../errors/parseAppError";

/** Whether the server rejected a plan because the workspace has too many members for it. */
export function isPlanTooSmall(error: unknown): boolean {
  return parseAppError(error).code === "member_limit";
}

export interface PlanTooSmallProps {
  /** The response for which isPlanTooSmall is true. */
  error: unknown;
  /** Opens the page where the owner removes members. */
  onOpenPeople: () => void;
  /** Opens the list of the plans. Absent where the list is beside this. */
  onOtherPlan?: () => void;
}

/** A plan is for fewer people than the workspace has, and what the owner can do. */
export function PlanTooSmall({ error, onOpenPeople, onOtherPlan }: PlanTooSmallProps) {
  return (
    <div className="space-y-3" data-testid="plan-too-small">
      <ErrorNotice error={error} />
      <div className="flex flex-wrap gap-3">
        {onOtherPlan && (
          <Button variant="outline" size="sm" onClick={onOtherPlan}>
            {t("Choose another plan")}
          </Button>
        )}
        <Button variant="outline" size="sm" onClick={onOpenPeople}>
          {t("Open People")}
        </Button>
      </div>
    </div>
  );
}
