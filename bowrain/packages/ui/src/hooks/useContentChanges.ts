import { useCallback, useMemo } from "react";
import type { ChangeOp, ChangeSet } from "@neokapi/contract-types";
import {
  ChangeRefusedError,
  contentChangeSet,
  readOutcome,
  useChangeSender,
  type ChangePort,
  type ChangeResult,
  type ChangeSender,
} from "@neokapi/editor";
import { useEditorApi } from "./useEditorApi";

/**
 * Sends a person's changes to a project's active stream as change sets.
 * `sender` is the shared change loop: a change whose translation moved, or
 * whose wording a check refused, is held for the inline prompts
 * (`ChangePrompts`), where the person applies it to the translation as it
 * stands, keeps that translation, or saves over the findings. `apply` sends
 * operations that name no revision (notes, entity marks).
 */
export function useContentChanges(projectId: string): {
  sender: ChangeSender;
  apply: (ops: ChangeOp[]) => Promise<ChangeResult>;
} {
  const { applyChanges } = useEditorApi();

  const port = useMemo<Pick<ChangePort, "apply">>(
    () => ({
      apply: (set: ChangeSet) =>
        applyChanges(projectId, contentChangeSet(set.ops, { note: set.note, gate: set.gate })),
    }),
    [applyChanges, projectId],
  );
  const sender = useChangeSender(port);

  /** Any refusal throws `ChangeRefusedError`. */
  const apply = useCallback(
    async (ops: ChangeOp[]): Promise<ChangeResult> => {
      const result = await applyChanges(projectId, contentChangeSet(ops));
      const outcome = readOutcome(result);
      switch (outcome.status) {
        case "applied":
          return result;
        case "stale":
          throw new ChangeRefusedError(result, {
            code: "stale",
            message: outcome.op.error?.message ?? "the content changed",
          });
        default:
          throw new ChangeRefusedError(result, outcome.error);
      }
    },
    [applyChanges, projectId],
  );

  return { sender, apply };
}
