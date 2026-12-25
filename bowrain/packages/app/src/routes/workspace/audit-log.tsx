import { useCallback, useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  auditActorName,
  AuditLogView,
  PageContainer,
  useApi,
  useWorkspace,
  useWorkspaceMembers,
} from "@neokapi/ui";
import type { AuditEntry, AuditQuery, AuditChainVerification, FilterToken } from "@neokapi/ui";
import { t } from "@neokapi/i18n-react/runtime";
import { passagePage } from "../../passage-link";
import { projectsQueryOptions } from "../../queries";
import { useSettingsTitle, useSettingsTrail } from "./settings-page";

export function AuditLogRoute() {
  const { activeWorkspace } = useWorkspace();
  const adapter = useApi();
  const ws = activeWorkspace?.slug ?? "";
  const { data: members } = useWorkspaceMembers();
  const nameOf = useMemo(() => auditActorName(members), [members]);

  const [filters, setFilters] = useState<FilterToken[]>([]);
  const [search, setSearch] = useState("");
  const [allEntries, setAllEntries] = useState<AuditEntry[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [offset, setOffset] = useState(0);
  const LIMIT = 50;

  const title = useSettingsTitle(t("Audit log"));
  useSettingsTrail(t("Audit log"));

  const { data: projects } = useQuery({
    ...projectsQueryOptions(adapter, ws),
    enabled: !!ws,
  });

  // Build API query from filter tokens
  const apiQuery: AuditQuery = {
    project: filters.find((f) => f.key === "project")?.value,
    type: filters.find((f) => f.key === "type")?.value,
    actor: filters.find((f) => f.key === "actor")?.value,
    search: search || undefined,
    limit: LIMIT,
    offset,
  };

  const { data, isFetching } = useQuery({
    queryKey: ["auditlog", ws, apiQuery],
    queryFn: () => adapter.listWorkspaceAuditLog(ws, apiQuery),
    enabled: !!ws,
    staleTime: 10_000,
  });

  useEffect(() => {
    if (data) {
      if (offset === 0) {
        setAllEntries(data);
      } else {
        setAllEntries((prev) => [...prev, ...data]);
      }
      setHasMore(data.length === LIMIT);
    }
  }, [data, offset]);

  // Reset offset when filters change
  const handleFiltersChange = useCallback((newFilters: FilterToken[]) => {
    setFilters(newFilters);
    setOffset(0);
  }, []);

  const handleSearchChange = useCallback((newSearch: string) => {
    setSearch(newSearch);
    setOffset(0);
  }, []);

  const handleLoadMore = useCallback(() => {
    setOffset((o) => o + LIMIT);
  }, []);

  const [verification, setVerification] = useState<AuditChainVerification | null>(null);
  const [verifying, setVerifying] = useState(false);
  const [verifyError, setVerifyError] = useState<string | null>(null);
  const handleVerify = useCallback(async () => {
    if (!ws) return;
    setVerifying(true);
    setVerifyError(null);
    try {
      setVerification(await adapter.verifyWorkspaceAuditChain(ws));
    } catch (err) {
      setVerification(null);
      setVerifyError(err instanceof Error ? err.message : "Could not verify the audit chain.");
    } finally {
      setVerifying(false);
    }
  }, [adapter, ws]);

  return (
    <PageContainer width="wide">
      <AuditLogView
        title={title}
        entries={allEntries}
        nameOf={nameOf}
        projects={projects}
        link={({ stream, ...at }, projectId, props) => (
          <Link {...passagePage({ ws, projectId, stream }, at)} {...props} />
        )}
        loading={isFetching}
        hasMore={hasMore}
        onLoadMore={handleLoadMore}
        onFiltersChange={handleFiltersChange}
        onSearchChange={handleSearchChange}
        activeFilters={filters}
        activeSearch={search}
        verification={verification}
        onVerify={handleVerify}
        verifying={verifying}
        verifyError={verifyError}
      />
    </PageContainer>
  );
}
