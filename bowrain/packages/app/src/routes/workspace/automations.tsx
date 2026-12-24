import { useState } from "react";
import { useRouteContext } from "@tanstack/react-router";
import { useSuspenseQuery } from "@tanstack/react-query";
import { AutomationsPage, AutomationRunsPage, PlaceTabs, useApi } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { WorkspaceRouteContext } from "..";
import { projectQueryOptions } from "../../queries";
import { useProjectScope } from "../project-scope";
import { ProjectFlowsEditor } from "../../flows";
import { usePlatform } from "../../platform";
import { SettingsPage } from "./settings-page";

// Named apart from the tabs of the places: Home has a tab "runs" too.
type Tab = "automation-runs" | "automation-rules" | "automation-flows";

/**
 * Superset flow + automation surface for a project. Composes:
 *  - Runs: automation run history (AD-013 run visibility)
 *  - Rules: trigger + conditions + actions; a run_flow action picks a flow
 *  - Flows: the shared linear step editor over the server-side,
 *    connector-agnostic flow definitions that rules reference.
 */
export function AutomationsRoute() {
  const api = useApi();
  const { projectId, stream } = useProjectScope();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const { data: project } = useSuspenseQuery(
    projectQueryOptions(api, activeWorkspace.slug, projectId!, stream),
  );
  const platform = usePlatform();
  const [tab, setTab] = useState<Tab>("automation-runs");

  return (
    <SettingsPage page={t("Automations")} projectName={project.name} projectOnly width="wide">
      <PlaceTabs
        className="px-0"
        label={t("Automations")}
        tabs={[
          { id: "automation-runs", label: t("Runs") },
          { id: "automation-rules", label: t("Rules") },
          { id: "automation-flows", label: t("Flows") },
        ]}
        active={tab}
        onSelect={(id) => setTab(id as Tab)}
      />
      {/* The run stream is a cookie-authenticated same-origin EventSource, which
          only the web app can open; the desktop app polls the run instead. */}
      {tab === "automation-runs" && (
        <AutomationRunsPage projectId={project.id} live={platform.kind === "web"} />
      )}
      {tab === "automation-rules" && (
        <AutomationsPage workspaceSlug={activeWorkspace.slug} projectId={project.id} />
      )}
      {tab === "automation-flows" && (
        <ProjectFlowsEditor workspaceSlug={activeWorkspace.slug} projectId={project.id} />
      )}
    </SettingsPage>
  );
}
