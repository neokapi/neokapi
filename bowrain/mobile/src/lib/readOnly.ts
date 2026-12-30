// Whether a workspace accepts changes. The server sends the workspaces that
// accept none with the inbox (GET /auth/me/review), and rejects a decision or a
// session in one of them.
import type { ReadOnlyWorkspace, ReviewHome } from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import { useQuery } from "@tanstack/react-query";

import { useAuth } from "./auth";
import type { UndoPlan } from "./decisions";
import { inboxQuery } from "./home";

/** Why a workspace is read-only. A server can leave the reason out. */
export type ReadOnly = Partial<Pick<ReadOnlyWorkspace, "reason">>;

const readOnlyIn = (ws: string) => (inbox: ReviewHome | null) =>
  inbox?.readOnly?.find((w) => w.workspace === ws) ?? null;

/**
 * The read-only state of a workspace, or undefined while it accepts changes. It
 * reads the inbox the tabs asked for and makes no request.
 */
export function useReadOnly(ws: string): ReadOnly | undefined {
  const { client } = useAuth();
  const inbox = useQuery({
    ...inboxQuery(client),
    enabled: false,
    select: readOnlyIn(ws),
  });
  return inbox.data ?? undefined;
}

/** The short sentence: that the workspace is read-only, and why. */
export function readOnlyText({ reason }: ReadOnly): string {
  switch (reason) {
    case undefined:
      return t("This workspace is read-only.");
    case "trial_offered":
      return t("Read-only: the trial has not started.");
    case "trial_ended":
      return t("Read-only: the trial has ended.");
    case "no_subscription":
      return t("Read-only: the workspace has no plan.");
    case "too_many_editors":
      return t("Read-only: the workspace has too many editors.");
    default:
      return t("Read-only: the plan has ended.");
  }
}

/** Whether Undo is offered: taking back a decision the server has is a change too. */
export function canUndoIn(readOnly: ReadOnly | undefined, plan: UndoPlan): boolean {
  return plan !== null && !(readOnly && plan.kind === "withdraw");
}
