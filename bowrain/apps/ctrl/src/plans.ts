import { planName as nameOf } from "@neokapi/ui";
import catalog from "./generated/plans.json";

// The plans come from plans.json, which `go generate ./billing` writes from
// billing/plans.go, so a new plan is in each list of this app without a change here.

/** The plans that a workspace can have, from the lowest. */
export const PLANS = catalog.plans.map(({ id, name }) => ({ value: id, label: name }));

/** The value of a workspace without a plan. */
export const NO_PLAN = "free";

/** The name of a plan, also of none and of one that the catalog does not have any more. */
export const planName = (id: string): string =>
  PLANS.find((p) => p.value === id)?.label ?? nameOf(id);
