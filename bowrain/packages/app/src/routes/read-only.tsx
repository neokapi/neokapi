import type { ReactNode } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  ChangesOff,
  ReadOnlyNotice,
  TrialOffer,
  hasTrialOffer,
  readOnlyPhrase,
  soldPlans,
  suggestedPlan,
  useApi,
  workspacePermissionsQueryOptions,
  type Workspace,
} from "@neokapi/ui";
import catalog from "../generated/plans.json";
import { usePlatform } from "../platform";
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
  const startsTrial = reason === "trial_offered" && owner;
  const offered = startsTrial && pathname === `/${workspace.slug}`;
  const plans = useQuery({
    ...billingPlansQueryOptions(useApi(), workspace.slug),
    enabled: startsTrial,
  });
  const web = usePlatform().kind === "web";
  if (!why || (offered && plans.isPending)) return null;
  const billing = `/${workspace.slug}/settings/billing`;
  const params = { workspace: workspace.slug };
  const openBilling = () => void navigate({ to: "/$workspace/settings/billing", params });
  // The offer has the price and the dates, so the owner goes on to the card.
  const pays = web && plans.data?.publishable_key;
  const subscribe = (plan?: string) =>
    plan !== undefined && pays
      ? void navigate({ to: "/$workspace/settings/billing/pay", params, search: { plan } })
      : openBilling();
  if (offered && plans.data && hasTrialOffer(plans.data)) {
    return (
      <TrialOffer
        plans={plans.data}
        suggested={catalog.trialPlan}
        onStart={subscribe}
        onOtherPlan={openBilling}
      />
    );
  }
  const suggested = suggestedPlan(soldPlans(plans.data), catalog.trialPlan)?.id;
  return (
    <ReadOnlyNotice
      reason={why.reason}
      owner={owner}
      onSubscribe={pathname === billing ? undefined : () => subscribe(suggested)}
    />
  );
}
