import type { Bought } from "@neokapi/ui";

/** The address of the payment page: `?plan` for a plan, and nothing for a credit pack. */
export interface PaySearch {
  plan?: string;
}

/**
 * The page compares the plan with the ones that the server sells, and leads to Billing for
 * any other. A value that is no text is none of them, and it is no credit pack either.
 */
export function paySearch({ plan }: Record<string, unknown>): PaySearch {
  if (plan === undefined) return {};
  return { plan: typeof plan === "string" ? plan : "" };
}

const BOUGHT = ["trial", "plan", "credit_pack"] as const satisfies readonly Bought[];

/** What the owner has paid for, on the way back to Billing. */
export function searchBought(value: unknown): Bought | undefined {
  return BOUGHT.find((bought) => bought === value);
}
