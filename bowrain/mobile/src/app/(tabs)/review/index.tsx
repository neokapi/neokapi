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
//
// In a wide window this is the list beside its detail (_layout.tsx), and the
// screen in the detail has the texts of the suggestion touched last, or the
// collections of the first language.
import type {
  ContextInboxEntry,
  ReviewInboxLanguage,
  SourceInboxEntry,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { router, Stack, useFocusEffect, useIsFocused } from "expo-router";
import * as WebBrowser from "expo-web-browser";
import { useCallback, useEffect, useState } from "react";
import { FlatList, Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ContextEntryCard, LanguageCard } from "../../../components/home/HomeCards";
import { EmptyState } from "../../../components/home/parts";
import { PlanCard } from "../../../components/home/PlanCard";
import { QueryState, ReadNotice } from "../../../components/List";
import { useListPane, useOpenDetail, useOpenParam, useWide } from "../../../components/Pane";
import { PartSwitch } from "../../../components/PartSwitch";
import { CardTexts } from "../../../components/review/CardTexts";
import { ProjectChanges } from "../../../components/review/ContextChanges";
import { LanguageCollections } from "../../../components/review/LanguageCollections";
import { ReadOnlyLines } from "../../../components/ReadOnly";
import { PaneTitle } from "../../../components/SplitLayout";
import { UnreadableDecisions, UnsavedDecisions } from "../../../components/DecisionStorage";
import { FormsList, useScrollBy } from "../../../lib/aboveKeyboard";
import { useAuth } from "../../../lib/auth";
import { suggestionsIn, useReviewHome } from "../../../lib/home";
import { contextCardId } from "../../../lib/contextDeck";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { languageLabel } from "../../../lib/feed";
import { followedChipLabel } from "../../../lib/languages";
import { usePart } from "../../../lib/parts";
import { setRecentProject } from "../../../lib/recentProject";
import { openSetup, openStep, sourceApprovalsUrl } from "../../../lib/reviewNav";
import { useReadState } from "../../../lib/readState";
import { useSuggestionChoice } from "../../../lib/suggestionChoice";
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

type Inbox = ReturnType<typeof useReviewHome>;

const projectOf = (e: { workspace: string; project: string }) => `${e.workspace}/${e.project}`;

/** What waits in each part. */
function countsOf(data: Inbox["data"]): Record<ReviewPart, number> {
  const sum = <T,>(all: readonly T[] | undefined, of: (one: T) => number) =>
    (all ?? []).reduce((n, one) => n + of(one), 0);
  return {
    suggestions: sum(data?.context, (c) => c.waiting),
    // A cache written before the inbox carried sources has none.
    translations: sum(data?.languages, (l) => l.waiting) + sum(data?.sources, (s) => s.proposals),
  };
}

export default function Review() {
  const inbox = useReviewHome();
  const counts = countsOf(inbox.data);
  // The part the tab opens on is taken when the person first sees what waits,
  // and held: deciding the last suggestion leaves them where they are.
  const focused = useIsFocused();
  const [opens, setOpens] = useState<ReviewPart>();
  if (opens === undefined && focused && inbox.data) {
    setOpens(counts.suggestions === 0 && counts.translations > 0 ? "translations" : "suggestions");
  }
  const [part, setPart] = usePart(PARTS, opens ?? "suggestions", { closes: true });
  const list = useListPane() !== undefined;
  if (useWide() && !list) return <ReviewBeside inbox={inbox} part={part} />;
  return <ReviewInbox inbox={inbox} counts={counts} part={part} setPart={setPart} />;
}

/** The detail before a page is opened in it: what the list beside it has marked. */
function ReviewBeside({ inbox, part }: { inbox: Inbox; part: ReviewPart }) {
  const { chosen } = useSuggestionChoice();
  const read = useReadState(inbox);
  const language = inbox.data?.languages[0];
  if (part === "translations" && language) {
    const { workspace, project, locale } = language;
    return (
      <LanguageCollections
        key={`${projectOf(language)}/${locale}`}
        ws={workspace}
        project={project}
        locale={locale}
      />
    );
  }
  const suggestions = part === "suggestions" && !!inbox.data?.context.length;
  return (
    <View testID="review-beside" collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{ title: suggestions ? t("In your content") : "", headerRight: undefined }}
      />
      {suggestions && chosen?.card ? (
        <CardTexts key={contextCardId(chosen.card)} scope={chosen.scope} card={chosen.card} />
      ) : (suggestions && !chosen) || read === "loading" ? (
        <ReadNotice state="loading" shape="document" size="screen" />
      ) : null}
    </View>
  );
}

function ReviewInbox({
  inbox,
  counts,
  part,
  setPart,
}: {
  inbox: Inbox;
  counts: Record<ReviewPart, number>;
  part: ReviewPart;
  setPart: (part: ReviewPart) => void;
}) {
  const { session } = useAuth();
  const list = useListPane() !== undefined;
  const openDetail = useOpenDetail();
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
  const listed = [...languages, ...context, ...sources, ...projects].map((one) => one.workspace);
  const showWorkspace = new Set(listed).size > 1;
  const readOnly = inbox.data?.readOnly ?? [];
  const nameReadOnly = new Set([...listed, ...readOnly.map((w) => w.workspace)]).size > 1;
  // The project whose card has its texts beside the list: the one touched last.
  const [touched, setTouched] = useState<string>();
  const onTouched = useCallback((e: ContextInboxEntry) => setTouched(projectOf(e)), []);
  const { choose } = useSuggestionChoice();
  const marked = list ? (context.find((c) => projectOf(c) === touched) ?? context[0]) : undefined;
  const markedKey = marked && projectOf(marked);
  useEffect(() => {
    if (list && !markedKey) choose(undefined);
  }, [list, markedKey, choose]);
  // The language whose collections are beside the list, the first until one is opened.
  const openProject = useOpenParam("project");
  const openWs = useOpenParam("ws");
  const openLocale = useOpenParam("locale");
  const isOpen = useCallback(
    (l: ReviewInboxLanguage) =>
      list &&
      (openLocale
        ? l.workspace === openWs && l.project === openProject && l.locale === openLocale
        : l === languages[0]),
    [list, languages, openWs, openProject, openLocale],
  );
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
  const openLanguage = useCallback(
    (item: ReviewInboxLanguage) =>
      openDetail(() => {
        setRecentProject({ ws: item.workspace, project: item.project, name: item.project_name });
        router.push({
          pathname: "/review/[ws]/[project]/[locale]",
          params: { ws: item.workspace, project: item.project, locale: item.locale },
        });
      }, isOpen(item)),
    [openDetail, isOpen],
  );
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
        open={isOpen(item)}
        onPress={() => openLanguage(item)}
      />
    ),
    [showWorkspace, openLanguage, isOpen],
  );
  const renderChanges = useCallback(
    ({ item }: { item: ContextInboxEntry }) => (
      <ProjectChanges
        entry={item}
        where={whereOf(item, showWorkspace)}
        onDecided={onDecided}
        marked={list ? projectOf(item) === markedKey : undefined}
        onTouched={list ? onTouched : undefined}
      />
    ),
    [showWorkspace, onDecided, onTouched, list, markedKey],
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

  const chip = inbox.data ? <FollowChip label={chipLabel} onPress={openSettings} /> : null;
  // A list beside its detail has no header bar.
  const title = list ? (
    <View className="gap-3 pb-4">
      <PaneTitle>{t("Review")}</PaneTitle>
      {chip ? <View className="flex-row px-4">{chip}</View> : null}
    </View>
  ) : null;
  const content = `${list ? "" : "pt-2"} pb-8 ${readable}`;

  // The suggestions lead; each project's plan follows them, for the steps a
  // single decision does not settle.
  const contextHeader = (
    <View testID="inbox-context">
      {title}
      <UnreadableDecisions />
      <UnsavedDecisions />
      <ReadOnlyLines workspaces={readOnly} named={nameReadOnly} />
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
      {title}
      <UnreadableDecisions />
      <UnsavedDecisions />
      <ReadOnlyLines workspaces={readOnly} named={nameReadOnly} />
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
      {list ? null : (
        <Stack.Screen
          options={{ title: t("Review"), headerRight: chip ? () => chip : undefined }}
        />
      )}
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
            contentContainerClassName={content}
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
          contentContainerClassName={content}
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
