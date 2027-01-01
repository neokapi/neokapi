import { Lock } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import { Button } from "@neokapi/ui-primitives";
import { readOnlyPhrase } from "../errors/parseAppError";
import type { WorkspaceReadOnly } from "../types/api";

export interface ReadOnlyNoticeProps extends Omit<WorkspaceReadOnly, "message"> {
  /** Whether the reader owns the workspace. Another member reads what the owner can do. */
  owner?: boolean;
  /** Opens the Billing page for the owner. Absent on that page. */
  onSubscribe?: () => void;
}

/** The strip above every page of a workspace that accepts no changes. */
export function ReadOnlyNotice({ reason, owner = false, onSubscribe }: ReadOnlyNoticeProps) {
  const { title, hint } = readOnlyPhrase({ reason });
  return (
    <section
      aria-label={t("Read-only workspace")}
      data-testid="read-only-notice"
      className="flex shrink-0 flex-wrap items-center gap-x-6 gap-y-2 border-y bg-muted px-4 py-2 text-sm"
    >
      <p className="flex min-w-0 flex-1 basis-64 items-start gap-2">
        <Lock aria-hidden className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
        <span>
          <span className="font-medium">{title}.</span>{" "}
          <span className="text-muted-foreground">
            {owner ? t("You can still read and export everything.") : hint}
          </span>
        </span>
      </p>
      {owner && onSubscribe && (
        <Button size="sm" onClick={onSubscribe}>
          {subscribeText(reason)}
        </Button>
      )}
    </section>
  );
}

function subscribeText(reason: WorkspaceReadOnly["reason"]): string {
  switch (reason) {
    case "payment_failed":
      return t("Open Billing");
    case "trial_offered":
      return t("Start your trial");
    default:
      return t("Subscribe");
  }
}
