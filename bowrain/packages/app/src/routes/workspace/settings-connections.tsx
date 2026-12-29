import { useNavigate, useRouteContext } from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import {
  ApiTokenManager,
  Card,
  ConnectAssistant,
  ConnectorsPanel,
  SettingsSection,
  WorkspaceModelSettings,
  useApi,
  serverOrigin,
} from "@neokapi/ui";
import { Plug } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";
import type { WorkspaceRouteContext } from "..";
import { projectQueryOptions } from "../../queries";
import { usePlatform } from "../../platform";
import { useProjectScope } from "../project-scope";
import { AIProviders } from "./ai-providers";
import { ProjectChoices } from "./choose-project";
import { FilesNotTranslated } from "./first-import";
import {
  SettingsLink,
  SettingsPage,
  WorkspaceSettingsButton,
  useSettingsTitle,
  useSettingsTrail,
} from "./settings-page";

/** What the workspace connects to: AI providers, API tokens and assistants. */
export function WorkspaceConnectionsRoute() {
  const navigate = useNavigate();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;

  return (
    <SettingsPage page={t("Connections")}>
      <WorkspaceModelSettings workspace={activeWorkspace} />
      <AIProviders />
      <ApiTokenManager workspace={activeWorkspace} />
      <Card className="gap-0 px-4 py-1">
        <SettingsLink
          label={t("Coding assistants")}
          action={t("Connect an assistant")}
          onOpen={() =>
            void navigate({
              to: "/$workspace/settings/connections/assistant",
              params: { workspace: activeWorkspace.slug },
            })
          }
        />
      </Card>
      {/* A connector is bound to a project, so each project lists its own. */}
      <SettingsSection title={t("Connectors by project")} icon={<Plug size={14} />}>
        <ProjectChoices />
      </SettingsSection>
    </SettingsPage>
  );
}

/** The systems the picked project fetches from. */
export function ProjectConnectionsRoute() {
  const api = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { projectId, stream } = useProjectScope();
  const { data: project } = useSuspenseQuery(
    projectQueryOptions(api, activeWorkspace.slug, projectId!, stream),
  );
  const title = useSettingsTitle(t("Connections"), project.name);
  return (
    <ConnectorsPanel
      title={title}
      actions={<WorkspaceSettingsButton />}
      workspaceSlug={activeWorkspace.slug}
      projectId={project.id}
      firstImport={(of) => (
        <FilesNotTranslated ws={activeWorkspace.slug} role={activeWorkspace.role} {...of} />
      )}
    />
  );
}

/** How to connect a coding assistant to this server. */
export function AssistantGuideRoute() {
  const navigate = useNavigate();
  const platform = usePlatform();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const page = t("Connect an assistant");
  useSettingsTrail(page);
  return (
    <SettingsPage page={page}>
      <ConnectAssistant
        serverUrl={serverOrigin()}
        openExternal={(url) => platform.openExternal(url)}
        onCreateToken={() =>
          void navigate({
            to: "/$workspace/settings/connections",
            params: { workspace: activeWorkspace.slug },
          })
        }
      />
    </SettingsPage>
  );
}
