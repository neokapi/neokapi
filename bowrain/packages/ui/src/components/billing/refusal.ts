import { BILLING_REFUSALS } from "@neokapi/bowrain-client";
import { ApiError } from "../../errors/ApiError";

/** Whether the server rejected a request for this reason. */
export function isRefusal(error: unknown, reason: keyof typeof BILLING_REFUSALS): boolean {
  return error instanceof ApiError && error.code === BILLING_REFUSALS[reason];
}
