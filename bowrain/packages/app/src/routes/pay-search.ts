import type { Bought } from "@neokapi/ui";
import { searchPlan, type IntendedPlan } from "./intended-plan";

/** The address of the payment page: `?plan` for a plan, and nothing for a credit pack. */
export interface PaySearch {
  plan?: IntendedPlan;
}

export function paySearch(search: Record<string, unknown>): PaySearch {
  return { plan: searchPlan(search.plan) };
}

const BOUGHT = ["trial", "plan", "credit_pack"] as const satisfies readonly Bought[];

/** What the owner has paid for, on the way back to Billing. */
export function searchBought(value: unknown): Bought | undefined {
  return BOUGHT.find((bought) => bought === value);
}
