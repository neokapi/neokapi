import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { ErrorNotice, useSetBreadcrumb, PageContainer } from "@neokapi/ui";
import { getMetrics } from "../api";
import { MetricsCards } from "../components/MetricsCards";

export function DashboardRoute() {
  useSetBreadcrumb("Dashboard");

  const {
    data: metrics,
    isLoading,
    error,
  } = useQuery({
    queryKey: ["admin", "metrics"],
    queryFn: () => getMetrics(),
  });

  return (
    <PageContainer width="wide" className="space-y-6">
      {error && !metrics ? (
        <ErrorNotice error={error} title={t("Could not load the figures")} variant="panel" />
      ) : (
        <MetricsCards metrics={metrics ?? null} loading={isLoading} />
      )}
    </PageContainer>
  );
}
