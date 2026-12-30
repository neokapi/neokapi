import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { useNavigate } from "@tanstack/react-router";
import { ErrorNotice, FilterBar, useSetBreadcrumb, PageContainer } from "@neokapi/ui";
import type { FilterField, FilterPreset } from "@neokapi/ui";
import { listWorkspaces } from "../api";
import { WorkspaceTable } from "../components/WorkspaceTable";
import { useUrlFilters } from "../hooks/useUrlFilters";

const WORKSPACE_FIELDS: FilterField[] = [
  {
    key: "plan",
    label: "Plan",
    hint: "filter by subscription plan",
    values: [
      { value: "free", label: "No plan" },
      { value: "team", label: "Team" },
      { value: "enterprise", label: "Enterprise" },
    ],
  },
  {
    key: "status",
    label: "Status",
    hint: "filter by billing status",
    values: [
      { value: "active", label: "Active" },
      { value: "past_due", label: "Past Due" },
      { value: "canceled", label: "Canceled" },
      { value: "trialing", label: "Trialing" },
      { value: "trial_offered", label: "Trial not started" },
    ],
  },
];

const WORKSPACE_PRESETS: FilterPreset[] = [
  { label: "Past due", filters: [{ key: "status", value: "past_due" }] },
  { label: "Trialing", filters: [{ key: "status", value: "trialing" }] },
];

export function WorkspacesRoute() {
  useSetBreadcrumb("Workspaces");
  const navigate = useNavigate();
  const { filters, search, setFilters, setSearch } = useUrlFilters(
    ["plan", "status"],
    "/workspaces",
  );

  const planFilter = filters.find((f) => f.key === "plan")?.value;
  const statusFilter = filters.find((f) => f.key === "status")?.value;

  const {
    data: workspaces,
    isLoading,
    error,
  } = useQuery({
    queryKey: ["admin", "workspaces", search, planFilter, statusFilter],
    queryFn: () =>
      listWorkspaces({
        q: search || undefined,
        plan: planFilter,
        status: statusFilter,
      }),
  });

  const handleRowClick = useCallback(
    (id: string) => {
      void navigate({ to: "/workspaces/$workspaceId", params: { workspaceId: id } });
    },
    [navigate],
  );

  return (
    <PageContainer width="wide" className="space-y-4">
      <FilterBar
        filters={filters}
        onFiltersChange={setFilters}
        search={search}
        onSearchChange={setSearch}
        fields={WORKSPACE_FIELDS}
        presets={WORKSPACE_PRESETS}
        placeholder="Search workspaces..."
      />

      {error && !workspaces ? (
        <ErrorNotice error={error} title={t("Could not load the workspaces")} variant="panel" />
      ) : (
        <WorkspaceTable
          workspaces={workspaces ?? []}
          loading={isLoading}
          onRowClick={handleRowClick}
        />
      )}
    </PageContainer>
  );
}
