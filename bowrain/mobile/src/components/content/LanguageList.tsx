// The languages the person may review in one project, each with the
// translations waiting and how the deck groups them. A language opens its deck
// in one tap. The server says which languages the review permission covers;
// the app lists those and no others. What waits comes from the review inbox
// the Review tab reads, so both show the same numbers.
import type { Project } from "@neokapi/bowrain-client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { router } from "expo-router";
import { useCallback, type ReactElement } from "react";
import { FlatList } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../../lib/auth";
import { projectKey, summarize, useInboxCounts, useReviewHome } from "../../lib/home";
import { usePullRefresh } from "../../lib/pullRefresh";
import type { RecentProject } from "../../lib/recentProject";
import { LanguageCard } from "../home/HomeCards";
import { CountsNotice, EmptyState } from "../home/parts";
import { QueryState } from "../List";
import { Skeleton } from "../Skeleton";
import { combineReads, useReadState } from "../../lib/readState";

export function LanguageList({
  recent,
  header,
}: {
  recent: RecentProject;
  /** Drawn above the languages, inside what scrolls. */
  header?: ReactElement;
}) {
  const { ws, project } = recent;
  const { client } = useAuth();
  const qc = useQueryClient();
  const projects = useQuery({
    queryKey: ["projects", ws],
    queryFn: ({ signal }) => client.with({ signal }).projects(ws),
    initialData: () => qc.getQueryData<Project[]>(["projects", ws]),
  });
  const perms = useQuery({
    queryKey: ["permissions", ws, project],
    queryFn: ({ signal }) => client.with({ signal }).permissions(ws, project),
  });
  const info = projects.data?.find((p) => p.id === project);
  const mayReview = perms.data?.permissions.includes("review") ?? false;
  const scoped = perms.data?.languages ?? [];
  const languages = mayReview
    ? (info?.target_languages ?? []).filter((l) => scoped.length === 0 || scoped.includes(l))
    : [];

  const inbox = useReviewHome();
  const waiting = summarize(inbox.data).byProject.get(projectKey(ws, project));
  const { counts, notice } = useInboxCounts(inbox);

  const open = useCallback(
    (locale: string) =>
      router.push({ pathname: "/[ws]/[project]/[locale]", params: { ws, project, locale } }),
    [ws, project],
  );
  const renderItem = useCallback(
    ({ item }: { item: string }) => (
      <LanguageCard
        locale={item}
        waiting={waiting?.byLocale.get(item)}
        loading={counts === "loading"}
        unknown={counts === "unknown"}
        onPress={open}
      />
    ),
    [waiting, counts, open],
  );
  const pull = usePullRefresh(() =>
    Promise.all([projects.refetch(), perms.refetch(), inbox.refetch()]),
  );

  // The permissions decide which languages are listed, so the rows wait for
  // them and never vanish under a finger once shown; their counts then fill in
  // place.
  const permsRead = useReadState(perms);
  const projectsRead = useReadState(projects);
  const settled = permsRead !== "loading" && (info !== undefined || projectsRead !== "loading");
  // A project missing from the list of projects on the phone has no languages
  // to show either.
  const read = info ? permsRead : combineReads(permsRead, projectsRead);
  const listed = settled ? languages : [];
  return (
    <FlatList
      testID="language-list"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName="pb-8"
      data={listed}
      keyExtractor={(l) => l}
      renderItem={renderItem}
      refreshing={pull.refreshing}
      onRefresh={pull.onRefresh}
      ListHeaderComponent={header}
      ListEmptyComponent={
        !settled ? (
          <Skeleton shape="cards" />
        ) : read === "ready" ? (
          <EmptyState
            icon={mayReview ? "language-outline" : "lock-closed-outline"}
            title={
              mayReview
                ? t("This project has no target languages.")
                : t("You do not have review permission in this project.")
            }
          />
        ) : (
          <QueryState query={permsRead === "ready" ? projects : perms} shape="cards" />
        )
      }
      ListFooterComponent={
        listed.length > 0 && notice ? (
          <CountsNotice kind={notice} onRetry={() => void inbox.refetch()} />
        ) : undefined
      }
    />
  );
}
