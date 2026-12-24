// What a member may do with the texts of a document, and how their changes
// reach the stream.

import { useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { contentChangeSet, useApi, useCallerPermissions, type ProposedChanges } from "@neokapi/ui";
import { parseEditionKey } from "@neokapi/kapi-format";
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
        // A restricted or published text takes neither an edit nor a draft from
        // most people. Deciding on its translation stays a reviewer's.
        const { access } = at.text;
        const changes = !access || access.yours === true;
        if (at.ref.edition) {
          const { tone, channel } = parseEditionKey(at.ref.edition);
          return {
            ...(changes && can("translate", at.locale) && { edit: "write" }),
            // The stream drafts and decides the translation into a language, and
            // not its wording for one tone or channel.
            ...(!tone &&
              !channel && {
                draft: changes && can("translate", at.locale),
                decide: can("review", at.locale),
              }),
          };
        }
        // Nobody could approve a suggestion for a text that is edited elsewhere.
        if (at.document.owner) return {};
        if (changes && can("edit_source")) return { edit: "write" };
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
      draft: ({ unit, ref, locale = "" }) =>
        api.redraft(ws, projectId, { block: unit.id ?? "", document: ref.doc, locale }, stream),
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `can` reads `held`.
  }, [api, queries, ws, projectId, stream, held, languages]);
}
