import { useQuery } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import { useNavigate } from "@tanstack/react-router";
import { ErrorNotice, FilterBar, useSetBreadcrumb, PageContainer } from "@neokapi/ui";
import type { FilterField } from "@neokapi/ui";
import { getUpsells } from "../api";
import { UpsellTable } from "../components/UpsellTable";
import { useUrlFilters } from "../hooks/useUrlFilters";
import type { UpsellOpportunity } from "../types";

const UPSELL_FIELDS: FilterField[] = [
  {
    key: "plan",
    label: "Current Plan",
    hint: "filter by current plan",
    values: [
      { value: "free", label: "No plan" },
      { value: "team", label: "Team" },
    ],
  },
  {
    key: "signal",
    label: "Signal",
    hint: "filter by upsell signal type",
    values: [
      { value: "credit_exhaustion", label: "Credit Exhaustion" },
      { value: "seat_pressure", label: "Seat Pressure" },
      { value: "feature_gate_hits", label: "Feature Gate Hits" },
      { value: "high_usage", label: "High Usage" },
      { value: "dormant_paid", label: "Dormant Paid" },
    ],
  },
];

function matchesFilters(
  upsell: UpsellOpportunity,
  planFilter: string | undefined,
  signalFilter: string | undefined,
  search: string,
): boolean {
  if (planFilter && upsell.current_plan !== planFilter) return false;
  if (signalFilter && upsell.signal !== signalFilter) return false;
  if (search) {
    const q = search.toLowerCase();
    if (
      !upsell.workspace_name.toLowerCase().includes(q) &&
      !upsell.detail.toLowerCase().includes(q)
    )
      return false;
  }
  return true;
}

export function UpsellsRoute() {
  useSetBreadcrumb("Upsell Opportunities");
  const navigate = useNavigate();
  const { filters, search, setFilters, setSearch } = useUrlFilters(["plan", "signal"], "/upsells");

  const planFilter = filters.find((f) => f.key === "plan")?.value;
  const signalFilter = filters.find((f) => f.key === "signal")?.value;

  const {
    data: upsells,
    isLoading,
    error,
  } = useQuery({
    queryKey: ["admin", "upsells"],
    queryFn: () => getUpsells(),
  });

  const filtered = (upsells ?? []).filter((u) =>
    matchesFilters(u, planFilter, signalFilter, search),
  );

  return (
    <PageContainer width="wide" className="space-y-4">
      <p className="text-sm text-muted-foreground">
        Workspaces that are likely candidates for an upgrade, ranked by priority.
      </p>

      <FilterBar
        filters={filters}
        onFiltersChange={setFilters}
        search={search}
        onSearchChange={setSearch}
        fields={UPSELL_FIELDS}
        placeholder="Search upsells..."
      />

      {error && !upsells ? (
        <ErrorNotice error={error} title={t("Could not load the upsells")} variant="panel" />
      ) : (
        <UpsellTable
          upsells={filtered}
          loading={isLoading}
          onRowClick={(id) =>
            void navigate({ to: "/workspaces/$workspaceId", params: { workspaceId: id } })
          }
        />
      )}
    </PageContainer>
  );
}
