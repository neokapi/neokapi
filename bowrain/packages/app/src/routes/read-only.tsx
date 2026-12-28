import type { ReactNode } from "react";
import { useLocation, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  ChangesOff,
  ReadOnlyNotice,
  readOnlyPhrase,
  useApi,
  workspacePermissionsQueryOptions,
  type Workspace,
} from "@neokapi/ui";

/** Why the workspace `slug` accepts no changes. Undefined while it accepts them. */
function useReadOnly(slug: string) {
  return useQuery(workspacePermissionsQueryOptions(useApi(), slug)).data?.read_only?.reason;
}

/** Turns off every button that starts a change while the workspace `slug` accepts none. */
export function ReadOnlyWorkspace({ slug, children }: { slug: string; children: ReactNode }) {
  const reason = useReadOnly(slug);
  return <ChangesOff reason={reason && readOnlyPhrase({ reason }).title}>{children}</ChangesOff>;
}

/** Why the workspace accepts no changes, above each page, until the owner subscribes. */
export function ReadOnlyStrip({ workspace }: { workspace: Workspace }) {
  const navigate = useNavigate();
  const { pathname } = useLocation();
  const reason = useReadOnly(workspace.slug);
  if (!reason) return null;
  const billing = `/${workspace.slug}/settings/billing`;
  const subscribe = () =>
    void navigate({ to: "/$workspace/settings/billing", params: { workspace: workspace.slug } });
  return (
    <ReadOnlyNotice
      reason={reason}
      owner={workspace.role === "owner"}
      onSubscribe={pathname === billing ? undefined : subscribe}
    />
  );
}
