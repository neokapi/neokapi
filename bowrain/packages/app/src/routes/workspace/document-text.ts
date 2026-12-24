// What a member may do with the texts of a document, and how their changes
// reach the stream.

import { useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { contentChangeSet, useApi, useCallerPermissions, type ProposedChanges } from "@neokapi/ui";
import { canSuggest, type DocumentTextPort } from "@neokapi/project-screens";
import { invalidateProjectQueries } from "../../queries";
import { proposalOf } from "./document-fixes";
import type { ScreensScope } from "./project-screens-port";

/** The texts of a document of a project stream, for `useDocumentText`. */
export function useDocumentTextPort(scope: ScreensScope, languages?: number): DocumentTextPort {
  const api = useApi();
  const queries = useQueryClient();
  const { ws, projectId, stream } = scope;
  const { data: held, can } = useCallerPermissions(projectId);
  return useMemo<DocumentTextPort>(() => {
    // Also a refusal can mean that the text on screen is an old one.
    const readAgain = () => invalidateProjectQueries(queries, ws, projectId);
    return {
      languages,
      rights: (at) => {
        if (!held) return {};
        if (at.ref.edition) {
          return {
            ...(can("translate", at.locale) && { edit: "write" }),
            // Taking back an approval is a reviewer's decision.
            reject: can(at.text.waiting ? "translate" : "review", at.locale),
            approve: can("review", at.locale),
          };
        }
        // Nobody could approve a suggestion for a text that is edited elsewhere.
        if (at.document.owner) return {};
        if (can("edit_source")) return { edit: "write" };
        return can("review") && canSuggest(at) ? { edit: "suggest" } : {};
      },
      apply: (set) =>
        api.applyChanges(ws, projectId, contentChangeSet(set.ops, set), stream).finally(readAgain),
      suggest: async (set) => {
        const proposed: ProposedChanges = await api
          .proposeChanges(ws, projectId, contentChangeSet(set.ops, set), stream)
          .finally(readAgain);
        return proposalOf(proposed);
      },
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `can` reads `held`.
  }, [api, queries, ws, projectId, stream, held, languages]);
}
