import type { Bought } from "@neokapi/ui";

/** The address of the payment page: `?seats` for a plan, and nothing for a credit pack. */
export interface PaySearch {
  seats?: number;
}

export function paySearch(search: Record<string, unknown>): PaySearch {
  const seats = Number(search.seats);
  return { seats: Number.isInteger(seats) && seats > 0 ? seats : undefined };
}

const BOUGHT = ["trial", "plan", "credit_pack"] as const satisfies readonly Bought[];

/** What the owner has paid for, on the way back to Billing. */
export function searchBought(value: unknown): Bought | undefined {
  return BOUGHT.find((bought) => bought === value);
}
