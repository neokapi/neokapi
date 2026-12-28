// What waits for the person, across projects, in two parts.
//
// Suggestions: the changes to a rule, a term or the voice waiting in each
// project, as cards decided in place (components/review/ContextChanges.tsx),
// then each followed project's plan. Such a change reaches every block it
// governs, so this is where a decision does the most, and the tab opens here
// while one waits.
//
// Translations: the projects whose source has approvals a push sent for
// review, then every language the person follows, across projects and
// workspaces, where translations are waiting, most waiting first. A language
// opens its collections, and a collection its deck of cards. Source approvals
// are decided on the web, so their row opens the project's review there.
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
import { router, Stack, useFocusEffect, useIsFocused } from "expo-router";
import * as WebBrowser from "expo-web-browser";
import { useCallback, useState } from "react";
import { FlatList, Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ContextEntryCard, LanguageCard } from "../../../components/home/HomeCards";
import { EmptyState } from "../../../components/home/parts";
import { PlanCard } from "../../../components/home/PlanCard";
import { QueryState } from "../../../components/List";
import { PartSwitch } from "../../../components/PartSwitch";
import { ProjectChanges } from "../../../components/review/ContextChanges";
import { UnreadableDecisions, UnsavedDecisions } from "../../../components/DecisionStorage";
import { FormsList, useScrollBy } from "../../../lib/aboveKeyboard";
import { useAuth } from "../../../lib/auth";
import { suggestionsIn, useReviewHome } from "../../../lib/home";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { languageLabel } from "../../../lib/feed";
import { followedChipLabel } from "../../../lib/languages";
import { usePart } from "../../../lib/parts";
import { setRecentProject } from "../../../lib/recentProject";
import { openSetup, openStep, sourceApprovalsUrl } from "../../../lib/reviewNav";
import { useReadState } from "../../../lib/readState";
import { readable } from "../../../lib/wide";

const PARTS = ["suggestions", "translations"] as const;
type ReviewPart = (typeof PARTS)[number];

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
      {/* The header has one height at every text size, so its text grows only so far. */}
      <Text
        numberOfLines={1}
        maxFontSizeMultiplier={1.4}
        className="text-chip-foreground max-w-40 text-sm font-semibold"
      >
        {label}
      </Text>
      <Ionicons name="chevron-down" size={14} color={String(chip)} />
    </Pressable>
  );
}

export default function ReviewInbox() {
  const inbox = useReviewHome();
  const { session } = useAuth();
  const { refetch } = inbox;
  const pull = usePullRefresh(refetch);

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
  const counts: Record<ReviewPart, number> = {
    suggestions: context.reduce((n, c) => n + c.waiting, 0),
    translations:
      languages.reduce((n, l) => n + l.waiting, 0) + sources.reduce((n, s) => n + s.proposals, 0),
  };
  // The part the tab opens on is taken when the person first sees what waits,
  // and held: deciding the last suggestion leaves them where they are.
  const focused = useIsFocused();
  const [opens, setOpens] = useState<ReviewPart>();
  if (opens === undefined && focused && inbox.data) {
    setOpens(counts.suggestions === 0 && counts.translations > 0 ? "translations" : "suggestions");
  }
  const [part, setPart] = usePart(PARTS, opens ?? "suggestions");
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
  const forms = useScrollBy<ContextInboxEntry>();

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

  const read = useReadState(inbox);
  let empty = null;
  if (read === "ready" && inbox.data === null) {
    empty = (
      <EmptyState
        icon="server"
        title="This server does not list review across projects"
        body={t("Open a project from Home to see its languages.")}
      />
    );
  } else if (read === "ready" && part === "suggestions" && context.length === 0) {
    empty = (
      <EmptyState
        icon="checkmark-done"
        title="No suggestions waiting"
        body={t(
          "Suggested changes to rules, terms and the voice appear here. Translations waiting for review are under Translations.",
        )}
      />
    );
  } else if (read === "ready" && part === "translations" && sources.length === 0) {
    empty = (
      <EmptyState
        icon="checkmark-done"
        title="No translations waiting"
        body={t("Nothing in the languages you follow waits for your review.")}
      />
    );
  }

  const switcher = inbox.data ? (
    <View className="pb-4">
      <PartSwitch
        testID="review-part"
        parts={[
          {
            key: "suggestions",
            label: t("Suggestions"),
            count: counts.suggestions,
            spoken: t(
              "{count, plural, one {Suggestions, 1 waiting} other {Suggestions, {count, number} waiting}}",
              { count: counts.suggestions },
            ),
          },
          {
            key: "translations",
            label: t("Translations"),
            count: counts.translations,
            spoken: t(
              "{count, plural, one {Translations, 1 waiting} other {Translations, {count, number} waiting}}",
              { count: counts.translations },
            ),
          },
        ]}
        value={part}
        onChange={setPart}
      />
    </View>
  ) : null;

  // The suggestions lead; each project's plan follows them, for the steps a
  // single decision does not settle.
  const contextHeader = (
    <View testID="inbox-context">
      <UnreadableDecisions />
      <UnsavedDecisions />
      {switcher}
    </View>
  );
  const contextFooter = (
    <View testID="inbox-plans" className="pt-2">
      {projects.map((p) => (
        <PlanCard
          key={`${p.workspace}/${p.project}`}
          project={p}
          suggestions={suggestionsIn(inbox.data, p)}
          showWorkspace={showWorkspace}
          onStep={openStep}
          onSetup={(proj) => openSetup(proj)}
        />
      ))}
    </View>
  );
  const contentHeader = (
    <View testID="inbox-content">
      <UnreadableDecisions />
      <UnsavedDecisions />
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
      {part === "suggestions" ? (
        <FormsList value={forms.scrollBy}>
          <FlatList
            key="context"
            ref={forms.list}
            onScroll={forms.onScroll}
            scrollEventThrottle={32}
            testID="changes-list"
            keyboardShouldPersistTaps="handled"
            automaticallyAdjustKeyboardInsets
            contentInsetAdjustmentBehavior="automatic"
            data={context}
            keyExtractor={(c) => `${c.workspace}/${c.project}`}
            contentContainerClassName={`pt-2 pb-8 ${readable}`}
            renderItem={renderChanges}
            ListHeaderComponent={contextHeader}
            ListFooterComponent={contextFooter}
            refreshing={pull.refreshing}
            onRefresh={pull.onRefresh}
            ListEmptyComponent={empty ?? <QueryState query={inbox} shape="review-card" />}
          />
        </FormsList>
      ) : (
        <FlatList
          key="content"
          testID="inbox-list"
          contentInsetAdjustmentBehavior="automatic"
          data={languages}
          keyExtractor={(l) => `${l.workspace}/${l.project}/${l.locale}`}
          contentContainerClassName={`pt-2 pb-8 ${readable}`}
          renderItem={renderLanguage}
          ListHeaderComponent={contentHeader}
          refreshing={pull.refreshing}
          onRefresh={pull.onRefresh}
          ListEmptyComponent={empty ?? <QueryState query={inbox} shape="cards" />}
        />
      )}
    </View>
  );
}
