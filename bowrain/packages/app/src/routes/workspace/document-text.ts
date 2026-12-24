// What a member may do with the texts of a document, and how their changes
// reach the stream.

import { useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { contentChangeSet, useApi, useCallerPermissions } from "@neokapi/ui";
import { parseEditionKey } from "@neokapi/kapi-format";
import { canSuggest, type DocumentTextPort } from "@neokapi/project-screens";
import { ownRequest } from "../../own-requests";
import { invalidateProjectQueries } from "../../queries";
import { proposalOf } from "./document-fixes";
import { followJob, JobFailed, useFollowing } from "./follow-job";
import { passageReader } from "./passages";
import type { ScreensScope } from "./project-screens-port";

/** The texts of a document of a project stream, for `useDocumentText`. */
export function useDocumentTextPort(scope: ScreensScope, languages?: number): DocumentTextPort {
  const api = useApi();
  const queries = useQueryClient();
  const { ws, projectId, stream } = scope;
  const { data: held, can } = useCallerPermissions(projectId);
  const following = useFollowing();
  return useMemo<DocumentTextPort>(() => {
    const read = passageReader(api, { ws, projectId, stream });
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
        ownRequest(
          (id) => api.applyChanges(ws, projectId, contentChangeSet(set.ops, set), stream, id),
          readAgain,
        ),
      suggest: async (set) =>
        proposalOf(
          await ownRequest(
            (id) => api.proposeChanges(ws, projectId, contentChangeSet(set.ops, set), stream, id),
            readAgain,
          ),
        ),
      draft: async ({ unit, ref, locale = "" }) => {
        const text = { block: unit.id ?? "", document: ref.doc, locale };
        const { job_id } = await api.redraft(ws, projectId, text, stream);
        const written = await followJob(api, ws, job_id, following()).catch((error: unknown) => {
          if (error instanceof JobFailed) throw error;
          // The job runs on where its state could not be read.
          return false;
        });
        if (!written) return undefined;
        const { units } = await read({ ref, marks: [] });
        readAgain();
        return units.find((u) => u.ref.block === ref.block)?.edition;
      },
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `can` reads `held`.
  }, [api, queries, ws, projectId, stream, held, languages, following]);
}
