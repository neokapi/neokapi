// Whether an answer of the server closes some content to this person.
import { ApiError } from "@neokapi/bowrain-client";

/**
 * Whether the server answered that the content is gone or closed to this
 * person. Any other failure is about the request, not about the content the
 * phone holds.
 */
export function isRefused(error: unknown): boolean {
  return error instanceof ApiError && [403, 404, 410].includes(error.status);
}
