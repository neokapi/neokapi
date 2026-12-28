import type { ReactNode } from "react";

import plans from "../../../landing/src/generated/plans.json";

/** Text for the time before payment opens (SitePaymentOpen in bowrain/billing). */
export function BeforePayment({ children }: { children: ReactNode }) {
  return plans.paymentOpen ? null : <>{children}</>;
}
