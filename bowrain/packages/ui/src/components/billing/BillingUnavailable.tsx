import { t } from "@neokapi/i18n-react/runtime";
import { EmptyState } from "@neokapi/ui-primitives";
import { ErrorNotice } from "../../errors/ErrorNotice";

export interface BillingUnavailableProps {
  /** Why the billing could not be read. Absent on a server without billing. */
  error?: unknown;
  onRetry?: () => void;
}

/** The Billing page without a plan to show. */
export function BillingUnavailable({ error, onRetry }: BillingUnavailableProps) {
  if (error === undefined || error === null) {
    return <EmptyState title={t("This server has no billing")} />;
  }
  return <ErrorNotice error={error} title={t("The billing could not be read")} onRetry={onRetry} />;
}
