import type { ReactNode } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  ChangesOff,
  ReadOnlyNotice,
  TrialOffer,
  hasTrialOffer,
  readOnlyPhrase,
  useApi,
  workspacePermissionsQueryOptions,
  type Workspace,
} from "@neokapi/ui";
import { billingPlansQueryOptions } from "../queries";

/** Why the workspace `slug` accepts no changes. Undefined while it accepts them. */
function useReadOnly(slug: string) {
  return useQuery(workspacePermissionsQueryOptions(useApi(), slug)).data?.read_only?.reason;
}

/** Turns off every button that starts a change while the workspace `slug` accepts none. */
export function ReadOnlyWorkspace({ slug, children }: { slug: string; children: ReactNode }) {
  const reason = useReadOnly(slug);
  return <ChangesOff reason={reason && readOnlyPhrase({ reason }).title}>{children}</ChangesOff>;
}

/**
 * Why the workspace accepts no changes, above each page, until the owner subscribes. On
 * Home, the owner of a new workspace has the offer of its trial in place of it.
 */
export function ReadOnlyStrip({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const reason = useReadOnly(workspace.slug);
  const owner = workspace.role === "owner";
  const offered = reason === "trial_offered" && owner && pathname === `/${workspace.slug}`;
  const plans = useQuery({
    ...billingPlansQueryOptions(useApi(), workspace.slug),
    enabled: offered,
  });
  if (!reason || (offered && plans.isPending)) return null;
  const billing = `/${workspace.slug}/settings/billing`;
  const subscribe = () =>
    void navigate({ to: "/$workspace/settings/billing", params: { workspace: workspace.slug } });
  if (offered && plans.data && hasTrialOffer(plans.data)) {
    return <TrialOffer plans={plans.data} onStart={subscribe} />;
  }
  return (
    <ReadOnlyNotice
      reason={reason}
      owner={owner}
      onSubscribe={pathname === billing ? undefined : subscribe}
    />
  );
}
