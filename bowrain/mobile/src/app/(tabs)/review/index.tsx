// The review inbox, on two paths a segmented control keeps apart.
//
// Context changes, the first path and the default: the context changes
// waiting for the person in each project, as cards decided in place
// (components/review/ContextChanges.tsx), then each followed project's plan.
// A change to a rule, a term or the voice reaches every block it governs, so
// this is where a decision does the most.
//
// Content: the projects whose source has approvals a push sent for review,
// then every language the person follows, across projects and workspaces,
// where translations are waiting, most waiting first. A language opens its
// collections, and a collection its deck of cards. Source approvals are
// decided on the web, so their row opens the project's review there.
//
// The server lists both, counts them as each deck counts them and orders them
// (GET /auth/me/review); the app shows the lists as they come. The header
// chip names the languages followed and opens their settings.
import type {
  ContextInboxEntry,
  ReviewInboxLanguage,
  SourceInboxEntry,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { router, Stack, useFocusEffect } from "expo-router";
import * as WebBrowser from "expo-web-browser";
import { useCallback, useState } from "react";
import { FlatList, Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ContextEntryCard, LanguageCard } from "../../../components/home/HomeCards";
import { EmptyState, SkeletonCards } from "../../../components/home/parts";
import { PlanCard } from "../../../components/home/PlanCard";
import { QueryState } from "../../../components/List";
import { ProjectChanges } from "../../../components/review/ContextChanges";
import { useAuth } from "../../../lib/auth";
import { formatCount } from "../../../lib/format";
import { useReviewHome } from "../../../lib/home";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { languageLabel } from "../../../lib/feed";
import { followedChipLabel } from "../../../lib/languages";
import { setRecentProject } from "../../../lib/recentProject";
import { openSetup, openStep, sourceApprovalsUrl } from "../../../lib/reviewNav";

/** The two paths through review. */
export type ReviewPath = "context" | "content";

/** Where an inbox entry sits: its project, and its workspace when the list spans several. */
function whereOf(
  e: { project_name: string; workspace_name: string },
  showWorkspace: boolean,
): string {
  return showWorkspace ? `${e.project_name} · ${e.workspace_name}` : e.project_name;
}

/** The header chip: the languages the person follows, opening their settings. */
export function FollowChip({ label, onPress }: { label: string; onPress: () => void }) {
  const chip = useCSSVariable("--color-chip-foreground");
  return (
    <Pressable
      testID="follow-chip"
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityHint="Opens the languages you review"
      onPress={onPress}
      className="bg-chip flex-row items-center gap-1 rounded-full px-3 py-1 active:opacity-70"
    >
      <Text numberOfLines={1} className="text-chip-foreground max-w-40 text-sm font-semibold">
        {label}
      </Text>
      <Ionicons name="chevron-down" size={14} color={String(chip)} />
    </Pressable>
  );
}

/** The segmented control between the two paths, each with what waits on it. */
export function PathSwitch({
  value,
  onChange,
  counts,
}: {
  value: ReviewPath;
  onChange: (p: ReviewPath) => void;
  counts: Record<ReviewPath, number>;
}) {
  const paths: ReviewPath[] = ["context", "content"];
  return (
    <View
      accessibilityRole="tablist"
      className="bg-muted mx-4 mb-4 flex-row rounded-xl p-1"
      testID="review-paths"
    >
      {paths.map((p) => {
        const on = value === p;
        return (
          <Pressable
            key={p}
            testID={`review-path-${p}`}
            accessibilityRole="tab"
            accessibilityState={{ selected: on }}
            accessibilityLabel={
              p === "context"
                ? t(
                    "{count, plural, one {Context changes, 1 waiting} other {Context changes, {count, number} waiting}}",
                    { count: counts[p] },
                  )
                : t(
                    "{count, plural, one {Content, 1 waiting} other {Content, {count, number} waiting}}",
                    { count: counts[p] },
                  )
            }
            onPress={() => onChange(p)}
            className={`min-h-10 flex-1 flex-row items-center justify-center gap-1.5 rounded-lg px-2 ${on ? "bg-card" : ""}`}
          >
            <Text
              numberOfLines={1}
              className={`text-sm ${on ? "text-foreground font-semibold" : "text-muted-foreground"}`}
            >
              {p === "context" ? t("Context changes") : t("Content")}
            </Text>
            {counts[p] > 0 ? (
              <View className={`rounded-full px-1.5 ${on ? "bg-primary/10" : "bg-card"}`}>
                <Text
                  className={`text-[11px] font-semibold tabular-nums ${on ? "text-primary" : "text-muted-foreground"}`}
                >
                  {formatCount(counts[p], activeLocale())}
                </Text>
              </View>
            ) : null}
          </Pressable>
        );
      })}
    </View>
  );
}

export default function ReviewInbox() {
  const inbox = useReviewHome();
  const { session } = useAuth();
  const { refetch } = inbox;
  const pull = usePullRefresh(refetch);
  const [path, setPath] = useState<ReviewPath>("context");

  // Back from a deck, the counts have moved.
  useFocusEffect(
    useCallback(() => {
      void refetch();
    }, [refetch]),
  );

  const languages = inbox.data?.languages ?? [];
  const context = inbox.data?.context ?? [];
  // A cache written before the inbox carried sources has none.
  const sources = (inbox.data?.sources ?? []).filter((s) => s.proposals > 0);
  const projects = inbox.data?.projects ?? [];
  const showWorkspace =
    new Set([
      ...languages.map((l) => l.workspace),
      ...context.map((c) => c.workspace),
      ...sources.map((s) => s.workspace),
      ...projects.map((p) => p.workspace),
    ]).size > 1;
  const counts: Record<ReviewPath, number> = {
    context: context.reduce((n, c) => n + c.waiting, 0),
    content:
      languages.reduce((n, l) => n + l.waiting, 0) + sources.reduce((n, s) => n + s.proposals, 0),
  };
  const chipLabel = followedChipLabel(
    projects.map((p) => p.followed),
    (code) => languageLabel(code, activeLocale()),
  );
  const openSettings = () => {
    const only = projects.length === 1 ? projects[0] : undefined;
    if (only) {
      router.push({
        pathname: "/[ws]/[project]/languages",
        params: { ws: only.workspace, project: only.project },
      });
    } else {
      router.push("/review-languages");
    }
  };
  const openLanguage = useCallback((item: ReviewInboxLanguage) => {
    setRecentProject({ ws: item.workspace, project: item.project, name: item.project_name });
    router.push({
      pathname: "/review/[ws]/[project]/[locale]",
      params: { ws: item.workspace, project: item.project, locale: item.locale },
    });
  }, []);
  const openSourceApprovals = (s: SourceInboxEntry) => {
    if (session) void WebBrowser.openBrowserAsync(sourceApprovalsUrl(session.serverUrl, s));
  };
  const onDecided = useCallback(() => void refetch(), [refetch]);

  const renderLanguage = useCallback(
    ({ item }: { item: ReviewInboxLanguage }) => (
      <LanguageCard
        testID={`inbox-${item.project}-${item.locale}`}
        locale={item.locale}
        waiting={item}
        where={whereOf(item, showWorkspace)}
        onPress={() => openLanguage(item)}
      />
    ),
    [showWorkspace, openLanguage],
  );
  const renderChanges = useCallback(
    ({ item }: { item: ContextInboxEntry }) => (
      <ProjectChanges entry={item} where={whereOf(item, showWorkspace)} onDecided={onDecided} />
    ),
    [showWorkspace, onDecided],
  );

  let empty = null;
  if (inbox.isPending) {
    empty = <SkeletonCards />;
  } else if (inbox.isSuccess && inbox.data === null) {
    empty = (
      <EmptyState
        icon="server"
        title="This server does not list review across projects"
        body={t("Open a project from Home to see its languages.")}
      />
    );
  } else if (inbox.isSuccess && path === "context" && context.length === 0) {
    empty = (
      <EmptyState
        icon="checkmark-done"
        title="No context changes waiting"
        body={t(
          "Proposed rules, terms and voice changes appear here. Translations waiting for review are under Content.",
        )}
      />
    );
  } else if (inbox.isSuccess && path === "content" && sources.length === 0) {
    empty = (
      <EmptyState
        icon="checkmark-done"
        title="No translations waiting"
        body={t("Nothing in the languages you follow waits for your review.")}
      />
    );
  }

  const switcher = inbox.data ? (
    <PathSwitch value={path} onChange={setPath} counts={counts} />
  ) : null;

  // The changes lead; each project's plan follows them, for the steps a
  // single change does not settle.
  const contextHeader = <View testID="inbox-context">{switcher}</View>;
  const contextFooter = (
    <View testID="inbox-plans" className="pt-2">
      {projects.map((p) => (
        <PlanCard
          key={`${p.workspace}/${p.project}`}
          project={p}
          showWorkspace={showWorkspace}
          onStep={openStep}
          onSetup={(proj) => openSetup(proj)}
        />
      ))}
    </View>
  );
  const contentHeader = (
    <View testID="inbox-content">
      {switcher}
      {sources.map((s) => (
        <ContextEntryCard
          key={`source/${s.workspace}/${s.project}`}
          testID={`inbox-source-${s.project}`}
          icon="checkmark-circle"
          count={s.proposals}
          title={t(
            "{count, plural, one {Source: 1 approval to decide} other {Source: {count, number} approvals to decide}}",
            { count: s.proposals },
          )}
          detail={[
            whereOf(s, showWorkspace),
            t("A push sent these for review. Decide them in Bowrain on the web."),
          ].join("\n")}
          hint="Opens the source approvals in your browser."
          onPress={() => openSourceApprovals(s)}
        />
      ))}
    </View>
  );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{
          headerRight: inbox.data
            ? () => <FollowChip label={chipLabel} onPress={openSettings} />
            : undefined,
        }}
      />
      {path === "context" ? (
        <FlatList
          key="context"
          testID="changes-list"
          keyboardShouldPersistTaps="handled"
          automaticallyAdjustKeyboardInsets
          contentInsetAdjustmentBehavior="automatic"
          data={context}
          keyExtractor={(c) => `${c.workspace}/${c.project}`}
          contentContainerClassName="pt-2 pb-8"
          renderItem={renderChanges}
          ListHeaderComponent={contextHeader}
          ListFooterComponent={contextFooter}
          refreshing={pull.refreshing}
          onRefresh={pull.onRefresh}
          ListEmptyComponent={empty ?? <QueryState query={inbox} />}
        />
      ) : (
        <FlatList
          key="content"
          testID="inbox-list"
          contentInsetAdjustmentBehavior="automatic"
          data={languages}
          keyExtractor={(l) => `${l.workspace}/${l.project}/${l.locale}`}
          contentContainerClassName="pt-2 pb-8"
          renderItem={renderLanguage}
          ListHeaderComponent={contentHeader}
          refreshing={pull.refreshing}
          onRefresh={pull.onRefresh}
          ListEmptyComponent={empty ?? <QueryState query={inbox} />}
        />
      )}
    </View>
  );
}
