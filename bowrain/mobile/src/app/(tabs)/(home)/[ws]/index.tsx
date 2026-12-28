// The projects in a workspace, under the workspace's name as a large title.
// Each card shows the project's languages as badges, lit where translations
// wait for the person, and its context waiting for review. The projects with
// work waiting come first, in the server's order otherwise.
import type { Project, Workspace } from "@neokapi/bowrain-client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Redirect, router, Stack, useFocusEffect, useLocalSearchParams } from "expo-router";
import { useCallback, useMemo } from "react";
import { FlatList, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { QueryState } from "../../../../components/List";
import { ProjectCard } from "../../../../components/home/HomeCards";
import { CountsNotice, EmptyState } from "../../../../components/home/parts";
import { Skeleton } from "../../../../components/Skeleton";
import { useAuth } from "../../../../lib/auth";
import {
  anyWaiting,
  projectKey,
  summarize,
  useInboxCounts,
  useReviewHome,
} from "../../../../lib/home";
import { usePullRefresh } from "../../../../lib/pullRefresh";
import { useHeldLayout } from "../../../../lib/heldLayout";
import { useReadState } from "../../../../lib/readState";
import { routeValue } from "../../../../lib/routeParams";
import { readable } from "../../../../lib/wide";

// The screen waits for a workspace: a parameter that is a route group's name
// is no workspace, and leads back to the list.
export default function Projects() {
  const ws = routeValue(useLocalSearchParams<{ ws: string }>().ws);
  if (ws === undefined) return <Redirect href="/workspaces" />;
  return <ProjectList ws={ws} />;
}

function ProjectList({ ws }: { ws: string }) {
  const { client } = useAuth();
  const qc = useQueryClient();
  const projects = useQuery({
    queryKey: ["projects", ws],
    queryFn: ({ signal }) => client.with({ signal }).projects(ws),
  });
  const inbox = useReviewHome();
  const { refetch: refetchInbox } = inbox;
  const wsName = qc.getQueryData<Workspace[]>(["workspaces"])?.find((w) => w.slug === ws)?.name;

  useFocusEffect(
    useCallback(() => {
      void refetchInbox();
    }, [refetchInbox]),
  );

  const summary = useMemo(() => summarize(inbox.data), [inbox.data]);
  const sorted = useMemo(() => {
    const list = projects.data ?? [];
    const waits = (p: Project) => {
      const w = summary.byProject.get(projectKey(ws, p.id));
      return anyWaiting(w) ? 1 : 0;
    };
    // Array.prototype.sort is stable, so the server's order holds within each part.
    return [...list].sort((a, b) => waits(b) - waits(a));
  }, [projects.data, summary, ws]);

  // The projects with work waiting come first, and the inbox says which those
  // are and how tall each card is. The list waits for the inbox's first
  // answer, so no card moves when it arrives after the projects. A failed
  // attempt counts as an answer, and so does having no connection.
  const read = useReadState(projects);
  const { counts, settled, notice } = useInboxCounts(inbox);
  const settling = read === "loading" || !settled;

  // The order shown first holds while the screen is on view: an inbox that
  // answers after a failed attempt fills the cards in place and re-sorts them
  // on the next visit or pull.
  const layout = useHeldLayout(
    !settling && read === "ready",
    sorted.map((p) => p.id),
    false,
  );
  const byId = useMemo(() => new Map(sorted.map((p) => [p.id, p])), [sorted]);
  const shown = layout.order.flatMap((id) => byId.get(id) ?? []);
  const pull = usePullRefresh(() =>
    Promise.all([projects.refetch(), refetchInbox()]).finally(layout.release),
  );

  const open = useCallback(
    (p: Project) => router.push({ pathname: "/[ws]/[project]", params: { ws, project: p.id } }),
    [ws],
  );
  const unknown = counts === "unknown";
  const renderItem = useCallback(
    ({ item }: { item: Project }) => (
      <ProjectCard
        project={item}
        waiting={summary.byProject.get(projectKey(ws, item.id))}
        unknown={unknown}
        onPress={open}
      />
    ),
    [summary, ws, open, unknown],
  );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: wsName ?? t("Projects"), headerLargeTitle: true }} />
      <FlatList
        testID="project-list"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`pt-2 pb-8 ${readable}`}
        data={settling ? [] : shown}
        keyExtractor={(p) => p.id}
        renderItem={renderItem}
        refreshing={pull.refreshing}
        onRefresh={pull.onRefresh}
        ListEmptyComponent={
          settling ? (
            <Skeleton shape="cards" />
          ) : read === "ready" ? (
            <EmptyState icon="folder-open-outline" title="This workspace has no projects." />
          ) : (
            <QueryState query={projects} shape="cards" />
          )
        }
        ListFooterComponent={
          !settling && shown.length > 0 && notice ? (
            <CountsNotice kind={notice} onRetry={() => void refetchInbox()} />
          ) : undefined
        }
      />
    </View>
  );
}
