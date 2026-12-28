// What waits for the person, everywhere: the next step of the review plan, one
// tap from opening, then the workspaces they belong to, each with what waits
// in it.
import type { Workspace } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import * as Haptics from "expo-haptics";
import { router, useFocusEffect } from "expo-router";
import { useCallback, useMemo, useState, type ReactElement, type ReactNode } from "react";
import { FlatList, View } from "react-native";

import { ReadNotice } from "../List";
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

/**
 * The place of the next step while the app does not know it, and of the next
 * step that comes into it. It is as high as the card, so the workspaces below
 * stay where they are.
 */
function NextStepPlace({ children }: { children: ReactNode }) {
  return (
    <View testID="home-next-place" className="min-h-64">
      {children}
    </View>
  );
}

/** What waits could not be loaded, in the place of the next step. */
function NextStepFailed({ onRetry }: { onRetry: () => void }) {
  return (
    <View className="bg-card border-border mx-4 min-h-64 justify-center rounded-3xl border">
      <CountsNotice onRetry={onRetry} />
    </View>
  );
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
  const unknown = counts === "unknown" || counts === "loading";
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

  // What waits is not known: it is on its way, or it could not be loaded.
  const awaiting = inbox.data === undefined && (counts === "loading" || notice === "failed");
  const caughtUp = !!inbox.data && !anyWaiting(summary.total);

  // The next step is above the workspaces, and the counts are on every
  // workspace card. The cards wait for the first answer of the inbox, so
  // nothing arrives above them and pushes them down. A failed attempt counts
  // as an answer, and so does having no connection to ask over: the place of
  // the next step is then grey until the inbox is loaded.
  const read = useReadState(workspaces);

  // Without the place of a next step at the first paint (there was no
  // connection), one that comes later waits for the next visit or pull.
  const layout = useHeldLayout(
    settled && read === "ready",
    [],
    awaiting || caughtUp || next !== null,
  );
  const settling = read === "loading" || (!settled && !layout.shown);
  const hasWorkspaces = !settling && (workspaces.data?.length ?? 0) > 0;
  const pull = usePullRefresh(() =>
    Promise.all([workspaces.refetch(), refetchInbox()]).finally(layout.release),
  );

  // Whether the place of the next step was on view before the next step.
  const [late, setLate] = useState(false);
  if (awaiting && layout.shown && !late) setLate(true);
  if (!awaiting && !layout.shown && late) setLate(false);

  // A server without the inbox route (data null) shows the workspaces alone.
  // Without the workspaces there is nothing below the place of the next step to
  // keep in position, and one failure stands for both.
  const keepsPlace = awaiting && read === "ready";
  let hero = null;
  if (keepsPlace) {
    hero = inbox.isFetching ? (
      <Skeleton shape="next-step" />
    ) : (
      <NextStepFailed onRetry={() => void refetchInbox()} />
    );
  } else if (next) {
    hero = (
      <NextUpCard
        next={next}
        showWorkspace={showWorkspace}
        onOpen={() => openNext(next)}
        // The row for the other decks makes the card higher than its place.
        onMore={late ? undefined : () => router.navigate("/review")}
      />
    );
  } else if (caughtUp) {
    hero = <CaughtUpCard />;
  }
  if (keepsPlace || late) hero = <NextStepPlace>{hero}</NextStepPlace>;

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
            <ReadNotice
              state={read}
              shape="home"
              error={workspaces.error}
              onRetry={() => {
                void workspaces.refetch();
                void refetchInbox();
              }}
            />
          )
        }
        ListFooterComponent={
          !settling && hasWorkspaces && notice && !(awaiting && layout.above) ? (
            <CountsNotice kind={notice} onRetry={() => void refetchInbox()} />
          ) : undefined
        }
      />
    </View>
  );
}
