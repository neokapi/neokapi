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
  return useQuery(workspacePermissionsQueryOptions(useApi(), slug)).data?.read_only;
}

/** Turns off every button that starts a change while the workspace `slug` accepts none. */
export function ReadOnlyWorkspace({ slug, children }: { slug: string; children: ReactNode }) {
  const why = useReadOnly(slug);
  return <ChangesOff reason={why && readOnlyPhrase({ ...why }).title}>{children}</ChangesOff>;
}

/**
 * Why the workspace accepts no changes, above each page, until it accepts them again. On
 * Home, the owner of a new workspace has the offer of its trial in place of it.
 */
export function ReadOnlyStrip({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const why = useReadOnly(workspace.slug);
  const reason = why?.reason;
  const owner = workspace.role === "owner";
  const offered = reason === "trial_offered" && owner && pathname === `/${workspace.slug}`;
  const plans = useQuery({
    ...billingPlansQueryOptions(useApi(), workspace.slug),
    enabled: offered,
  });
  if (!why || (offered && plans.isPending)) return null;
  const billing = `/${workspace.slug}/settings/billing`;
  const people = `/${workspace.slug}/settings/people`;
  const params = { workspace: workspace.slug };
  const subscribe = () => void navigate({ to: "/$workspace/settings/billing", params });
  const openPeople = () => void navigate({ to: "/$workspace/settings/people", params });
  if (offered && plans.data && hasTrialOffer(plans.data)) {
    return <TrialOffer plans={plans.data} onStart={subscribe} />;
  }
  return (
    <ReadOnlyNotice
      reason={why.reason}
      editors={why.editors}
      seats={why.seats}
      owner={owner}
      onSubscribe={pathname === billing ? undefined : subscribe}
      onOpenPeople={pathname === people ? undefined : openPeople}
    />
  );
}
