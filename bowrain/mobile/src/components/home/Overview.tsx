// What waits for the person, everywhere: the next step of the review plan, one
// tap from opening, then the workspaces they belong to, each with what waits
// in it.
import type { Workspace } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import * as Haptics from "expo-haptics";
import { router, useFocusEffect } from "expo-router";
import { useCallback, useMemo, type ReactElement } from "react";
import { FlatList, View } from "react-native";

import { QueryState } from "../List";
import { useOpenDetail, useOpenParam } from "../Pane";
import { Skeleton } from "../Skeleton";
import { WorkspaceCard } from "./HomeCards";
import { CaughtUpCard, NextUpCard } from "./NextUpCard";
import { CountsNotice, EmptyState, SectionHeader } from "./parts";
import { UnreadableDecisions, UnsavedDecisions } from "../DecisionStorage";
import { useAuth } from "../../lib/auth";
import {
  anyWaiting,
  homeStep,
  summarize,
  useInboxCounts,
  useReviewHome,
  type HomeStep,
} from "../../lib/home";
import { usePullRefresh } from "../../lib/pullRefresh";
import { useReadState } from "../../lib/readState";
import { useHeldLayout } from "../../lib/heldLayout";
import { useRecentProject } from "../../lib/recentProject";
import { openContext, openDeck, openSetup, openStep } from "../../lib/reviewNav";

function openNext(next: HomeStep) {
  void Haptics.selectionAsync().catch(() => undefined);
  const p = next.project;
  switch (next.kind) {
    case "setup":
      openSetup(p, p.plan?.next ?? undefined);
      return;
    case "deck":
      openDeck(next.entry);
      return;
    case "step":
      if (next.step.level === "context") {
        openContext({ workspace: p.workspace, project: p.project, project_name: p.projectName });
      } else {
        openStep(p, next.step.level);
      }
      return;
    case "waiting":
      return;
  }
}

function openWorkspace(w: Workspace) {
  // The groups are named because a workspace may be called what a tab is: the
  // bare path of a workspace called "content" is the Content tab's.
  router.push({ pathname: "/(tabs)/(home)/[ws]", params: { ws: w.slug } });
}

export function Overview({ header }: { header?: ReactElement }) {
  const { client } = useAuth();
  const openDetail = useOpenDetail();
  const openWs = useOpenParam("ws");
  const workspaces = useQuery({
    queryKey: ["workspaces"],
    queryFn: ({ signal }) => client.with({ signal }).workspaces(),
  });
  const inbox = useReviewHome();
  const recent = useRecentProject();
  const { refetch: refetchInbox } = inbox;

  // Back from a deck, the counts have moved.
  useFocusEffect(
    useCallback(() => {
      void refetchInbox();
    }, [refetchInbox]),
  );

  const summary = useMemo(() => summarize(inbox.data), [inbox.data]);
  const next = useMemo(() => homeStep(inbox.data, recent), [inbox.data, recent]);
  const showWorkspace = (workspaces.data?.length ?? 0) > 1;

  const { counts, settled, notice } = useInboxCounts(inbox);
  const unknown = counts === "unknown";
  const renderItem = useCallback(
    ({ item }: { item: Workspace }) => (
      <WorkspaceCard
        workspace={item}
        waiting={summary.byWorkspace.get(item.slug)}
        unknown={unknown}
        open={item.slug === openWs}
        onPress={(w) => openDetail(() => openWorkspace(w))}
      />
    ),
    [summary, unknown, openWs, openDetail],
  );

  // A server without the inbox route (data null) shows the workspaces alone.
  let hero = null;
  if (next) {
    hero = (
      <NextUpCard
        next={next}
        showWorkspace={showWorkspace}
        onOpen={() => openNext(next)}
        onMore={() => router.navigate("/review")}
      />
    );
  } else if (inbox.data && !anyWaiting(summary.total)) {
    hero = <CaughtUpCard />;
  }

  // The next step sits above the workspaces, and its height depends on what
  // the inbox says, as do the counts on every workspace card. The cards wait
  // for the inbox's first answer, so the next step never arrives above them
  // and pushes them down. A failed attempt counts as an answer, and so does
  // having no connection to ask over.
  const read = useReadState(workspaces);
  const settling = read === "loading" || !settled;
  const hasWorkspaces = !settling && (workspaces.data?.length ?? 0) > 0;

  // When the first paint had no next step (the inbox failed), one that a
  // later attempt brings waits for the next visit or pull rather than
  // arriving above the workspaces.
  const layout = useHeldLayout(!settling && read === "ready", [], hero !== null);
  const pull = usePullRefresh(() =>
    Promise.all([workspaces.refetch(), refetchInbox()]).finally(layout.release),
  );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <FlatList
        testID="workspace-list"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName="pb-8"
        data={settling ? [] : (workspaces.data ?? [])}
        keyExtractor={(w) => w.id}
        renderItem={renderItem}
        refreshing={pull.refreshing}
        onRefresh={pull.onRefresh}
        ListHeaderComponent={
          <View>
            {header}
            <UnreadableDecisions />
            <UnsavedDecisions />
            {settling || !layout.above ? null : hero}
            {hasWorkspaces ? <SectionHeader title="Your workspaces" /> : null}
          </View>
        }
        ListEmptyComponent={
          settling ? (
            <Skeleton shape="home" />
          ) : read === "ready" ? (
            <EmptyState icon="business-outline" title="You are not a member of any workspace." />
          ) : (
            <QueryState query={workspaces} shape="home" />
          )
        }
        ListFooterComponent={
          !settling && hasWorkspaces && notice ? (
            <CountsNotice kind={notice} onRetry={() => void refetchInbox()} />
          ) : undefined
        }
      />
    </View>
  );
}
