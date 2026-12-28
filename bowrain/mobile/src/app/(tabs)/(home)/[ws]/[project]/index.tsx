// A project's page, under its name as a large title: the project's mark and
// facts, its review plan, the suggestions waiting, one line that leads to its
// languages in the Content tab, and then who worked on it lately. The
// suggestions come before the languages because a translation is checked
// against the context they change. What waits comes
// from the review inbox the Review tab reads, so a project shows the numbers
// the Review tab shows.
import type { Project } from "@neokapi/bowrain-client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Redirect, router, Stack, useLocalSearchParams } from "expo-router";
import { useEffect } from "react";
import { Pressable, RefreshControl, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { ActivityStrip } from "../../../../../components/home/ActivityStrip";
import { ContextEntryCard, languagesWaiting } from "../../../../../components/home/HomeCards";
import { Monogram } from "../../../../../components/home/Monogram";
import { RetryButton } from "../../../../../components/RetryButton";
import {
  CountPill,
  CountsNotice,
  FixedLinesText,
  UnknownPill,
} from "../../../../../components/home/parts";
import { LoadingLine, LoadingPill, NO_WORDS, Pulse } from "../../../../../components/Skeleton";
import { useAuth } from "../../../../../lib/auth";
import { entriesOf, languageLabel, useFeed } from "../../../../../lib/feed";
import { projectKey, summarize, useInboxCounts, useReviewHome } from "../../../../../lib/home";
import { useOnline } from "../../../../../lib/online";
import { openLanguages } from "../../../../../lib/parts";
import { setRecentProject, useRecentProject } from "../../../../../lib/recentProject";
import { useLargeText } from "../../../../../lib/textScale";
import { reviewPlanKey } from "../../../../../lib/plan";
import { usePullRefresh } from "../../../../../lib/pullRefresh";
import { useReadState } from "../../../../../lib/readState";
import { routeValue } from "../../../../../lib/routeParams";
import { readable } from "../../../../../lib/wide";

/** The title of each plan level, for the project's plan card. */
const planStepTitle = {
  coordinates: () => t("Where context applies"),
  context: () => t("Context"),
  exceptions: () => t("Exceptions"),
  interfaces: () => t("Interfaces in context"),
  policy: () => t("Approved by the checks"),
} as const;

function ProjectHeader({ project }: { project: Project }) {
  const facts = [
    project.default_source_language
      ? t("From {language}", {
          language: languageLabel(project.default_source_language, activeLocale()),
        })
      : undefined,
    t("{count, plural, one {1 language} other {{count, number} languages}}", {
      count: project.target_languages.length,
    }),
    project.block_count
      ? t("{count, plural, one {1 block} other {{count, number} blocks}}", {
          count: project.block_count,
        })
      : undefined,
  ].filter(Boolean);
  const { large, lines } = useLargeText();
  // At the largest text sizes the facts go under the mark at full width, in
  // a fixed number of lines that the placeholder reserves too.
  return (
    <View testID="project-header" className={large ? HEADER_STACKED : HEADER}>
      <Monogram name={project.name} seed={project.id} size={56} />
      {large ? (
        <FixedLinesText
          testID="project-header-facts"
          lines={lines}
          size="sm"
          className="text-muted-foreground text-sm"
        >
          {facts.join(" · ")}
        </FixedLinesText>
      ) : (
        <Text className="text-muted-foreground flex-1 text-sm">{facts.join(" · ")}</Text>
      )}
    </View>
  );
}

const HEADER = "flex-row items-center gap-4 px-5 pt-2 pb-4";
const HEADER_STACKED = "gap-3 px-5 pt-2 pb-4";

/**
 * The header's place while the project's details load: the same row, with
 * the mark's size, and at the largest text sizes the lines the facts take.
 */
function ProjectHeaderPlaceholder() {
  const { large, lines } = useLargeText();
  return (
    <View
      testID="project-header-loading"
      className={large ? HEADER_STACKED : HEADER}
      importantForAccessibility="no-hide-descendants"
    >
      <Pulse>
        <View className="bg-border h-14 w-14 rounded-2xl" />
      </Pulse>
      {large ? (
        <FixedLinesText
          testID="project-header-facts"
          lines={lines}
          size="sm"
          className="text-muted-foreground text-sm"
        />
      ) : (
        <View className="flex-1">
          <Pulse>
            <View className="bg-border h-3 rounded-full" />
          </Pulse>
        </View>
      )}
    </View>
  );
}

// The screen waits for a workspace and a project: a parameter that is a route
// group's name is neither, and leads back to the workspace list.
export default function ProjectHome() {
  const params = useLocalSearchParams<{ ws: string; project: string }>();
  const ws = routeValue(params.ws);
  const project = routeValue(params.project);
  if (ws === undefined || project === undefined) return <Redirect href="/workspaces" />;
  return <ProjectPage ws={ws} project={project} />;
}

function ProjectPage({ ws, project }: { ws: string; project: string }) {
  const { client } = useAuth();
  const qc = useQueryClient();

  const projects = useQuery({
    queryKey: ["projects", ws],
    queryFn: ({ signal }) => client.with({ signal }).projects(ws),
    initialData: () => qc.getQueryData<Project[]>(["projects", ws]),
  });
  const info = projects.data?.find((p) => p.id === project);
  // Activity, Content and Context show the project the person last opened.
  const projectName = info?.name;
  const recent = useRecentProject();
  const keptName = recent?.ws === ws && recent.project === project ? recent.name : undefined;
  useEffect(() => setRecentProject({ ws, project, name: projectName }), [ws, project, projectName]);

  // What waits, from the inbox the Review tab reads.
  const inbox = useReviewHome();
  const waiting = summarize(inbox.data).byProject.get(projectKey(ws, project));
  const { counts, settled, notice } = useInboxCounts(inbox);
  const contextWaiting = waiting?.contextEntry?.waiting ?? 0;
  const byKind = waiting?.contextEntry?.by_kind ?? {};
  const contextDetail = t("{voice} voice · {terms} terms · {rules} rules · {notes} notes", {
    voice: byKind.voice_rule ?? 0,
    terms: byKind.concept ?? 0,
    rules: byKind.term_rule ?? 0,
    notes: byKind.note ?? 0,
  });

  // The review plan leads: what to decide next, from the coordinates down.
  const plan = useQuery({
    queryKey: reviewPlanKey(ws, project),
    queryFn: ({ signal }) => client.with({ signal }).reviewPlan({ workspace: ws, project }),
  });
  // Each t() call stands alone: the i18n transform reads a call's own text,
  // so a call nested in another's arguments is never extracted.
  const nextStep = plan.data?.next ? planStepTitle[plan.data.next]() : undefined;
  const planDetail = plan.data
    ? nextStep !== undefined
      ? t("Next: {step}", { step: nextStep })
      : t("Nothing waits for you")
    : undefined;

  const feed = useFeed(ws, project);
  const entries = entriesOf(feed.data);

  const pull = usePullRefresh(() => Promise.all([feed.refetch(), inbox.refetch(), plan.refetch()]));

  // Each section fills in place as its query answers, and holds its size while
  // it loads: the context and the languages are one line each, with the count
  // in a pill. The activity strip shows only when there is activity, so it
  // comes last, once everything above it has its final size.
  const online = useOnline();
  const planRead = useReadState(plan);
  const projectsRead = useReadState(projects);
  const feedRead = useReadState(feed);
  const extrasReady = projectsRead !== "loading" && settled && feedRead !== "loading";
  const missing = online ? t("Not loaded") : t("Not on this device");
  const planText =
    planDetail ??
    (planRead === "away"
      ? missing
      : planRead === "failed" && !plan.isFetching
        ? t("Could not load this. Check your connection.")
        : undefined);
  const countsLoading = counts === "loading";
  const contextText =
    counts === "unknown"
      ? missing
      : contextWaiting > 0
        ? contextDetail
        : t("Nothing waiting for you");
  const languagesText =
    counts === "unknown"
      ? missing
      : waiting?.translations
        ? languagesWaiting(waiting)
        : t("Nothing waiting for you");
  const pill = (count: number) =>
    countsLoading ? (
      <LoadingPill />
    ) : counts === "unknown" ? (
      <UnknownPill />
    ) : (
      <CountPill count={count} />
    );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{ title: info?.name ?? keptName ?? t("Project"), headerLargeTitle: true }}
      />
      <ScrollView
        testID="project-page"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`pb-8 ${readable}`}
        refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
      >
        {info ? (
          <ProjectHeader project={info} />
        ) : projectsRead === "loading" ? (
          <ProjectHeaderPlaceholder />
        ) : (
          <View className="h-3" />
        )}
        <Pressable
          testID="project-plan"
          accessibilityRole="button"
          accessibilityLabel={
            planText === undefined ? [t("Review plan"), t("Loading")].join(", ") : undefined
          }
          accessibilityState={{ busy: planRead === "loading" }}
          onPress={() => router.push({ pathname: "/[ws]/[project]/plan", params: { ws, project } })}
          className="border-primary/40 bg-primary/10 mx-4 mb-3 rounded-3xl border p-4 active:opacity-80"
        >
          <Text className="text-foreground text-[17px] font-semibold">Review plan</Text>
          {/* A failed plan offers a retry on the same line, so the card keeps its height. */}
          <View className="flex-row items-center gap-3">
            <View className="flex-1">
              {planText === undefined ? (
                <LoadingLine bar="bg-primary/20">
                  <Text className="text-sm">{NO_WORDS}</Text>
                </LoadingLine>
              ) : (
                <Text className="text-muted-foreground text-sm" numberOfLines={1}>
                  {planText}
                </Text>
              )}
            </View>
            {planRead === "failed" && !plan.isFetching ? (
              <RetryButton testID="plan-retry" onPress={() => void plan.refetch()} />
            ) : null}
          </View>
        </Pressable>
        <ContextEntryCard
          count={contextWaiting}
          title={t("Suggestions")}
          detail={contextText}
          loading={countsLoading}
          detailLines={1}
          trailing={pill(contextWaiting)}
          onPress={() =>
            router.push({ pathname: "/[ws]/[project]/context", params: { ws, project } })
          }
        />
        <ContextEntryCard
          testID="project-languages"
          icon="language"
          count={waiting?.translations ?? 0}
          title={t("Languages")}
          detail={languagesText}
          loading={countsLoading}
          detailLines={1}
          trailing={pill(waiting?.translations ?? 0)}
          onPress={openLanguages}
        />
        {extrasReady ? (
          <View className="pt-3">
            {notice ? <CountsNotice kind={notice} onRetry={() => void inbox.refetch()} /> : null}
            <ActivityStrip
              entries={entries}
              onPress={() =>
                router.push({ pathname: "/[ws]/[project]/activity", params: { ws, project } })
              }
            />
          </View>
        ) : null}
      </ScrollView>
    </View>
  );
}
