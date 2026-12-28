import { useNavigate, useRouteContext, useRouter } from "@tanstack/react-router";
import { useQueryClient, useSuspenseQuery } from "@tanstack/react-query";
import {
  Card,
  GovernanceSettings,
  InviteManager,
  PageContainer,
  ProjectMemberManager,
  RoleTemplateManager,
  WorkspaceMembers,
  useApi,
  type Workspace,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { WorkspaceRouteContext } from "..";
import { projectQueryOptions, workspacesQueryOptions } from "../../queries";
import { useProjectScope } from "../project-scope";
import { SettingsLink, SettingsPage, useSettingsTitle, useSettingsTrail } from "./settings-page";

function useWorkspaceRoute() {
  return useRouteContext({ strict: false }) as WorkspaceRouteContext;
}

/** Opens the Billing page. Only the owner can buy a seat, so nobody else has it. */
function useOpenBilling(): (() => void) | undefined {
  const navigate = useNavigate();
  const { activeWorkspace } = useWorkspaceRoute();
  if (activeWorkspace.role !== "owner") return undefined;
  const params = { workspace: activeWorkspace.slug };
  return () => void navigate({ to: "/$workspace/settings/billing", params });
}

/** The people of the workspace, and what they may do. */
export function WorkspacePeopleRoute() {
  const navigate = useNavigate();
  const router = useRouter();
  const queryClient = useQueryClient();
  const api = useApi();
  const { activeWorkspace, sendsEmail } = useWorkspaceRoute();
  const params = { workspace: activeWorkspace.slug };
  const manages = activeWorkspace.role === "owner" || activeWorkspace.role === "admin";
  const openBilling = useOpenBilling();

  // The route reads the reader's role from the list of workspaces.
  const changeRole = async (role: Workspace["role"]) => {
    queryClient.setQueryData(workspacesQueryOptions(api).queryKey, (all) =>
      all?.map((w) => (w.id === activeWorkspace.id ? { ...w, role } : w)),
    );
    await router.invalidate();
  };

  return (
    <SettingsPage page={t("People")}>
      <WorkspaceMembers
        workspace={activeWorkspace}
        onHandedOver={(role) => void changeRole(role)}
      />
      <InviteManager
        workspace={activeWorkspace}
        sendsEmail={sendsEmail}
        onOpenBilling={openBilling}
      />
      <Card className="gap-0 divide-y divide-border/50 px-4 py-1">
        {manages && (
          <SettingsLink
            label={t("Roles")}
            action={t("Edit roles")}
            onOpen={() => void navigate({ to: "/$workspace/settings/people/roles", params })}
          />
        )}
        <SettingsLink
          label={t("Governance")}
          action={t("Edit governance")}
          onOpen={() => void navigate({ to: "/$workspace/settings/people/governance", params })}
        />
        <SettingsLink
          label={t("Audit log")}
          action={t("Read the audit log")}
          onOpen={() => void navigate({ to: "/$workspace/settings/people/audit-log", params })}
        />
      </Card>
    </SettingsPage>
  );
}

/** The people on the picked project, and the role each holds on it. */
export function ProjectPeopleRoute() {
  const api = useApi();
  const { activeWorkspace } = useWorkspaceRoute();
  const { projectId, stream } = useProjectScope();
  const openBilling = useOpenBilling();
  const { data: project } = useSuspenseQuery(
    projectQueryOptions(api, activeWorkspace.slug, projectId!, stream),
  );

  return (
    <SettingsPage page={t("People")} projectName={project.name}>
      <ProjectMemberManager
        workspace={activeWorkspace}
        projectId={project.id}
        projectLanguages={project.target_languages}
        onOpenBilling={openBilling}
      />
    </SettingsPage>
  );
}

export function RolesRoute() {
  const { activeWorkspace } = useWorkspaceRoute();
  const title = useSettingsTitle(t("Roles"));
  useSettingsTrail(t("Roles"));
  return (
    <PageContainer width="standard">
      <RoleTemplateManager title={title} workspace={activeWorkspace} />
    </PageContainer>
  );
}

export function GovernanceRoute() {
  const title = useSettingsTitle(t("Governance"));
  useSettingsTrail(t("Governance"));
  return <GovernanceSettings title={title} />;
}
