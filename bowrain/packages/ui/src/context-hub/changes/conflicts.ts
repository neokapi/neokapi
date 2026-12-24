// The operations a merge was refused over, because the concept moved on after
// they were authored. The server lists them in the 409's `conflicts` field.
import { ApiError } from "../../errors/ApiError";
import type { OpConflict } from "../../types/brand-graph";

/** The conflicts a refused merge names; empty for any other error. */
export function mergeConflicts(error: unknown): OpConflict[] {
  const conflicts = error instanceof ApiError ? error.details?.conflicts : undefined;
  return Array.isArray(conflicts) ? (conflicts as OpConflict[]) : [];
}
