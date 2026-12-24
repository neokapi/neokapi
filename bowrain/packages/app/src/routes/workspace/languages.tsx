// Content, Languages: whether each language of the picked project can ship,
// and where its translations are delivered to.

import { useEffect } from "react";
import { useNavigate, useRouteContext } from "@tanstack/react-router";
import { useQuery, useSuspenseQuery } from "@tanstack/react-query";
import {
  DeliveryPanel,
  PageContainer,
  PageHeader,
  ShipReadiness,
  TablePageSkeleton,
  fetchConnectorStatuses,
  useApi,
  type DeliveryConnectorStatus,
} from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { projectQueryOptions, translationDashboardQueryOptions } from "../../queries";
import type { WorkspaceRouteContext } from "..";
import { inProject, useProjectScope } from "../project-scope";

export function LanguagesRoute() {
  const navigate = useNavigate();
  const { projectId = "", stream } = useProjectScope();
  const adapter = useApi();
  const { activeWorkspace } = useRouteContext({ strict: false }) as WorkspaceRouteContext;
  const ws = activeWorkspace.slug;
  const { data: project } = useSuspenseQuery(projectQueryOptions(adapter, ws, projectId, stream));
  const { data: stats } = useQuery(
    translationDashboardQueryOptions(adapter, ws, projectId, stream),
  );

  const { data: connectors } = useQuery({
    queryKey: ["connectors", ws],
    queryFn: () => adapter.listConnectors(ws),
    staleTime: 15_000,
  });
  // One read for every connector. It does not ask the connected services
  // anything, as this page reads it again and again.
  const connectorIds = (connectors ?? []).map((c) => c.id);
  const { data: connectorStatuses } = useQuery({
    queryKey: ["connector-status", ws, "batch", connectorIds.join(",")],
    queryFn: () => fetchConnectorStatuses(adapter, ws, connectorIds),
    enabled: connectorIds.length > 0,
    staleTime: 30_000,
    retry: false,
  });

  useEffect(() => {
    document.title = `${t("Languages")} · ${project.name} · ${activeWorkspace.name} · Bowrain`;
  }, [project.name, activeWorkspace.name]);

  if (!stats) return <TablePageSkeleton />;

  const params = { workspace: ws };
  const picked = inProject(projectId, stream);
  const deliveryConnectors: DeliveryConnectorStatus[] | undefined = connectors?.map((c) => {
    const status = connectorStatuses?.[c.id];
    const errors = status?.errors ?? [];
    return {
      id: c.id,
      name: c.name || c.id,
      lastSync: status?.lastSync,
      // The last of the errors is the connector's stored sync failure, which
      // the next sync that succeeds clears.
      lastError: errors[errors.length - 1],
      lastDelivery: status?.lastDelivery,
    };
  });

  return (
    <PageContainer width="wide">
      <PageHeader className="mb-4" title={t("Languages")} />
      <div className="grid gap-4 lg:grid-cols-2">
        <ShipReadiness
          localeStats={stats.locale_stats}
          onOpenLanguage={(locale) =>
            void navigate({ to: "/$workspace/content", params, search: { ...picked, locale } })
          }
        />
        <DeliveryPanel
          localeStats={stats.locale_stats}
          connectors={deliveryConnectors}
          onOpenConnectors={() =>
            void navigate({ to: "/$workspace/settings/connections", params, search: picked })
          }
          onOpenReview={() => void navigate({ to: "/$workspace/review", params, search: picked })}
        />
      </div>
    </PageContainer>
  );
}
