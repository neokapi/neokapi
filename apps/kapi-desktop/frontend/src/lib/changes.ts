/**
 * The change service as Kapi Desktop reaches it: the four bindings (Read,
 * Apply, Describe, History) that take and return the change contract's JSON as
 * strings. The protocol's types and helpers are in @neokapi/editor; this file
 * is the desktop's transport for them.
 */

import type {
  ChangeResult,
  EditionHistory,
  FormatDescription,
  ReadPage,
} from "@neokapi/contract-types";
import type { ChangePort } from "@neokapi/editor";

import { api } from "../hooks/useApi";

/** Parse a binding's JSON answer, or null outside the app (Storybook, vitest). */
function parse<T>(raw: string | null): T | null {
  return raw ? (JSON.parse(raw) as T) : null;
}

/** The change service of the project a tab has open. */
export function tabChanges(tabID: string): ChangePort {
  return {
    read: async (request) => parse<ReadPage>(await api.readBlocks(tabID, JSON.stringify(request))),
    apply: async (set) => parse<ChangeResult>(await api.applyChanges(tabID, JSON.stringify(set))),
    describe: async (request) =>
      parse<FormatDescription>(await api.describeFormat(tabID, JSON.stringify(request))),
    history: async (request) =>
      parse<EditionHistory>(await api.blockHistory(tabID, JSON.stringify(request))),
  };
}
