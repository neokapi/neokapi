// What a member can do about the fixes in a document: write them, or propose
// them to somebody who may edit the text.

import { useCallback, useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { ChangeError, PassageMark, ReplaceTextOp } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import {
  contentChangeSet,
  readOutcome,
  useApi,
  useCallerPermissions,
  type ApiAdapter,
  type ChangeResult,
  type ContentChangeSet,
  type ProposedChanges,
} from "@neokapi/ui";
import { parseEditionKey } from "@neokapi/kapi-format";
import type { FixAll } from "@neokapi/project-screens";
import type { FixOutcome, PassageFixes } from "@neokapi/ui-primitives/passage";
import { ownRequest } from "../../own-requests";
import { invalidateProjectQueries } from "../../queries";
import type { ScreensScope } from "./project-screens-port";

type How = "write" | "propose";

/** Why a change was refused, as the person who sent it reads it. */
function reasonOf(error: ChangeError | undefined): string {
  if (!error) return t("The change was rejected.");
  if (error.code === "stale") return t("Somebody changed this block. You now see it as it is.");
  return error.message;
}

/** What became of the fixes a change set wrote. */
export function outcomeOf(result: ChangeResult): FixOutcome {
  const outcome = readOutcome(result);
  switch (outcome.status) {
    case "applied":
      return {
        status: "written",
        outdated: new Set(
          result.ops.flatMap((op) =>
            (op.invalidates ?? []).map((i) => `${op.at?.block} ${i.edition}`),
          ),
        ).size,
      };
    case "stale":
      return { status: "refused", reason: reasonOf(outcome.op.error) };
    case "gate_failed": {
      const found = outcome.findings.map((f) => f.message).join(" ");
      return {
        status: "refused",
        reason: t("The new words would break another rule. {findings}", { findings: found }),
      };
    }
    case "refused":
      return { status: "refused", reason: reasonOf(outcome.error) };
  }
}

/** What became of the changes that were proposed. */
export function proposalOf({ proposals, refused }: ProposedChanges): FixOutcome {
  if (proposals.length === 0) return { status: "refused", reason: reasonOf(refused[0]?.error) };
  return { status: "proposed", ...(refused.length > 0 && { left: refused.length }) };
}

/** Sends fixes to a stream, and says what became of them. */
export function sendFixes(
  api: Pick<ApiAdapter, "applyChanges" | "proposeChanges">,
  { ws, projectId, stream }: ScreensScope,
) {
  return async (
    how: How,
    fixes: ReplaceTextOp[],
    why: string,
    requestId?: string,
  ): Promise<FixOutcome> => {
    const set: ContentChangeSet = contentChangeSet(fixes, { note: why });
    return how === "write"
      ? outcomeOf(await api.applyChanges(ws, projectId, set, stream, requestId))
      : proposalOf(await api.proposeChanges(ws, projectId, set, stream, requestId));
  };
}

export interface DocumentFixes {
  fixes?: PassageFixes;
  fixAll?: FixAll;
}

/**
 * What the member can do about the fixes in a document of a project stream:
 * those its marks carry, and all of them at once. Nothing until the server has
 * said what the member may do.
 */
export function useDocumentFixes(scope: ScreensScope): DocumentFixes {
  const api = useApi();
  const queries = useQueryClient();
  const { ws, projectId, stream } = scope;
  const { data: held, can } = useCallerPermissions(projectId);
  const known = held !== undefined;
  const original: How | undefined = can("edit_source")
    ? "write"
    : can("review")
      ? "propose"
      : undefined;

  const send = useCallback(
    (how: How, fixes: ReplaceTextOp[], why: string) =>
      ownRequest(
        (id) => sendFixes(api, { ws, projectId, stream })(how, fixes, why, id),
        () => invalidateProjectQueries(queries, ws, projectId),
      ),
    [api, queries, ws, projectId, stream],
  );

  return useMemo<DocumentFixes>(() => {
    if (!known) return {};
    const how = ({ ref }: PassageMark): How | undefined =>
      ref.edition
        ? can("translate", parseEditionKey(ref.edition).locale)
          ? "write"
          : undefined
        : original;
    return {
      fixes: {
        how,
        send: (marks) =>
          send(
            how(marks[0]!) ?? "propose",
            marks.flatMap((m) => (m.fix ? [m.fix] : [])),
            [...new Set(marks.map((m) => m.title))].join("; "),
          ),
      },
      ...(original && {
        fixAll: {
          how: original,
          send: (fixes) => send(original, fixes, t("Every fix in the document")),
        },
      }),
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `can` reads `held`.
  }, [held, original, send]);
}
