// The cards of the Home screens: a workspace, a project, a project's context
// waiting for review, and one of its languages. Each card says what waits for
// the person and opens the next screen in one tap.
import type { Project, ReviewInboxLanguage, Workspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { memo } from "react";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { languageLabel } from "../../lib/feed";
import { suggestionsLabel } from "../../lib/labels";
import { waitingTotal, type ProjectWaiting, type Waiting } from "../../lib/home";
import { useLargeText } from "../../lib/textScale";
import { LoadingLine, LoadingPill, NO_WORDS } from "../Skeleton";
import { Monogram } from "./Monogram";
import { CountPill, FixedLinesText, LocaleBadge, UnknownPill } from "./parts";
import { ReviewMix } from "./ReviewMix";

const CARD_SHAPE = "mx-4 mb-3 flex-row items-center gap-3 rounded-3xl border p-4 active:opacity-80";
const CARD = `bg-card border-border ${CARD_SHAPE}`;
/** The card whose detail is open beside the list. */
const OPEN_CARD = `bg-primary/10 border-primary ${CARD_SHAPE}`;

/** What waits, in a line: "12 translations · 3 suggestions · 1 source approval". */
export function waitingSummary(w: Waiting | undefined, unknown = false): string {
  if (unknown) return t("Not loaded");
  const parts: string[] = [];
  if (w?.translations)
    parts.push(
      t("{count, plural, one {{count, number} translation} other {{count, number} translations}}", {
        count: w.translations,
      }),
    );
  if (w?.context) parts.push(suggestionsLabel(w.context));
  if (w?.sources)
    parts.push(
      t(
        "{count, plural, one {{count, number} source approval} other {{count, number} source approvals}}",
        { count: w.sources },
      ),
    );
  return parts.length ? parts.join(" · ") : t("Nothing waiting for you");
}

/** The line with each of its parts whole, so it wraps between two of them. */
function wrapsBetweenParts(line: string): string {
  return line
    .split(" · ")
    .map((part) => part.replaceAll(" ", "\u00a0"))
    .join("\u00a0· ");
}

/** The translations waiting in a project: "12 translations in 2 languages". */
export function languagesWaiting(w: ProjectWaiting): string {
  const translations = t(
    "{count, plural, one {{count, number} translation} other {{count, number} translations}}",
    { count: w.translations },
  );
  return t(
    "{count, plural, one {{translations} in 1 language} other {{translations} in {count, number} languages}}",
    { translations, count: w.languages },
  );
}

function Chevron() {
  const muted = useCSSVariable("--color-muted-foreground");
  return <Ionicons name="chevron-forward" size={18} color={String(muted)} />;
}

export const WorkspaceCard = memo(function WorkspaceCard({
  workspace,
  waiting,
  unknown = false,
  open = false,
  onPress,
}: {
  workspace: Workspace;
  waiting?: Waiting;
  /** What waits could not be loaded: the card says so rather than showing none. */
  unknown?: boolean;
  /** Its projects are open beside the list. */
  open?: boolean;
  onPress: (w: Workspace) => void;
}) {
  const summary = waitingSummary(waiting, unknown);
  const count = waitingTotal(waiting);
  return (
    <Pressable
      testID={`workspace-${workspace.slug}`}
      accessibilityRole="button"
      accessibilityLabel={`${workspace.name}, ${summary}`}
      accessibilityState={{ selected: open }}
      onPress={() => onPress(workspace)}
      className={open ? OPEN_CARD : CARD}
    >
      <Monogram name={workspace.name} seed={workspace.id} size={48} />
      <View className="flex-1 gap-0.5">
        <Text className="text-foreground text-[17px] font-semibold" numberOfLines={2}>
          {workspace.name}
        </Text>
        <Text className="text-muted-foreground text-sm" numberOfLines={3}>
          {wrapsBetweenParts(summary)}
        </Text>
      </View>
      {unknown ? <UnknownPill /> : <CountPill count={count} />}
      <Chevron />
    </Pressable>
  );
});

// The badges a project card shows before it folds the rest into "+N".
const MAX_BADGES = 6;

export const ProjectCard = memo(function ProjectCard({
  project,
  waiting,
  unknown = false,
  onPress,
}: {
  project: Project;
  waiting?: ProjectWaiting;
  /** What waits could not be loaded: the card says so rather than showing none. */
  unknown?: boolean;
  onPress: (p: Project) => void;
}) {
  const prism = useCSSVariable("--color-prism-5");
  // The languages with work waiting come first, so the badges that are lit
  // are the ones a reader sees.
  const targets = [...project.target_languages].sort(
    (a, b) => Number(waiting?.byLocale.has(b) ?? false) - Number(waiting?.byLocale.has(a) ?? false),
  );
  const shown = targets.slice(0, MAX_BADGES);
  const hidden = targets.length - shown.length;
  const source = project.default_source_language
    ? languageLabel(project.default_source_language, activeLocale())
    : undefined;
  const meta = [
    source ? t("From {language}", { language: source }) : undefined,
    t("{count, plural, one {{count, number} language} other {{count, number} languages}}", {
      count: project.target_languages.length,
    }),
  ]
    .filter(Boolean)
    .join(" · ");
  const summary = waitingSummary(waiting, unknown);
  return (
    <Pressable
      testID={`project-${project.id}`}
      accessibilityRole="button"
      accessibilityLabel={`${project.name}, ${meta}, ${summary}`}
      onPress={() => onPress(project)}
      className={`${CARD} items-start`}
    >
      <Monogram name={project.name} seed={project.id} size={48} />
      <View className="flex-1 gap-2">
        <View className="gap-0.5">
          <Text className="text-foreground text-[17px] font-semibold" numberOfLines={2}>
            {project.name}
          </Text>
          <Text className="text-muted-foreground text-sm" numberOfLines={1}>
            {meta}
          </Text>
        </View>
        {shown.length > 0 ? (
          <View className="flex-row flex-wrap items-center gap-1.5">
            {shown.map((l) => (
              <LocaleBadge
                key={l}
                locale={l}
                size="sm"
                unknown={unknown}
                active={waiting?.byLocale.has(l) ?? false}
              />
            ))}
            {hidden > 0 ? (
              <Text className="text-muted-foreground text-xs font-medium">
                {t("{count, plural, one {+1} other {+{count, number}}}", { count: hidden })}
              </Text>
            ) : null}
          </View>
        ) : null}
        {/* Two lines, whatever waits, so the card keeps its height when the counts arrive. */}
        <View className="gap-0.5">
          {waiting?.translations ? (
            <Text className="text-primary text-sm font-semibold" numberOfLines={1}>
              {languagesWaiting(waiting)}
            </Text>
          ) : (
            <Text className="text-muted-foreground text-sm" numberOfLines={1}>
              {unknown ? t("Not loaded") : t("Nothing waiting for you")}
            </Text>
          )}
          {waiting?.context ? (
            <View className="flex-row items-center gap-1.5">
              <Ionicons name="sparkles" size={14} color={String(prism)} />
              <Text className="text-foreground text-sm font-medium" numberOfLines={1}>
                {suggestionsLabel(waiting.context)}
              </Text>
            </View>
          ) : (
            // An empty line in the same type, so it is as tall at every text size.
            <Text accessibilityElementsHidden className="text-sm">
              {"\u00a0"}
            </Text>
          )}
        </View>
      </View>
      <View className="h-12 justify-center">
        <Chevron />
      </View>
    </Pressable>
  );
});

// CARD with its parts stacked: the row for the largest text sizes.
const CARD_STACKED =
  "bg-card border-border mx-4 mb-3 gap-3 rounded-3xl border p-4 active:opacity-80";

/** A project's context waiting for review: voice rules, terms and notes. */
export function ContextEntryCard({
  count,
  title,
  detail,
  loading = false,
  detailLines = 2,
  trailing,
  icon: iconName = "sparkles",
  hint,
  onPress,
  testID = "project-context",
}: {
  count: number;
  /** The title in place of the count, for a row that is always present. */
  title?: string;
  detail?: string;
  /** The detail is on its way: a grey bar is in its place. */
  loading?: boolean;
  /** The lines the detail may take; one keeps the card's height fixed. */
  detailLines?: number;
  /** Shown before the chevron, such as the count of what waits. */
  trailing?: React.ReactNode;
  /** The icon in the tile, sparkles for context. */
  icon?: React.ComponentProps<typeof Ionicons>["name"];
  /** What a tap does, when it leaves the app. */
  hint?: string;
  onPress: () => void;
  testID?: string;
}) {
  const heading = title ?? suggestionsLabel(count);
  // At the largest text sizes the row cannot hold the title beside the icon
  // and the count, so the title and the detail take a line of their own
  // under them, at full width and wrapping, rather than cutting a word. The
  // detail then keeps a fixed number of lines, so the row's height is the
  // same while it loads and once it shows what waits.
  const { large, lines } = useLargeText();
  const icon = (
    <View
      accessibilityElementsHidden
      importantForAccessibility="no-hide-descendants"
      className="from-prism-4 to-prism-5 h-11 w-11 items-center justify-center rounded-xl bg-linear-to-br"
    >
      <Ionicons name={iconName} size={22} color="#ffffff" />
    </View>
  );
  const line = (words: string) =>
    large ? (
      <FixedLinesText
        lines={lines}
        size="sm"
        className="text-muted-foreground text-sm tabular-nums"
      >
        {words}
      </FixedLinesText>
    ) : (
      <Text className="text-muted-foreground text-sm tabular-nums" numberOfLines={detailLines}>
        {words}
      </Text>
    );
  const text = (
    <View className={large ? "gap-0.5" : "flex-1 gap-0.5"}>
      <Text
        className="text-foreground text-[17px] font-semibold"
        numberOfLines={large ? undefined : detailLines}
      >
        {heading}
      </Text>
      {loading ? <LoadingLine>{line(NO_WORDS)}</LoadingLine> : null}
      {!loading && detail !== undefined ? line(detail) : null}
    </View>
  );
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={[heading, loading ? t("Loading") : detail].filter(Boolean).join(", ")}
      accessibilityState={{ busy: loading }}
      accessibilityHint={hint}
      onPress={onPress}
      className={large ? CARD_STACKED : CARD}
    >
      {large ? (
        <>
          <View className="flex-row items-center gap-4">
            {icon}
            <View className="flex-1" />
            {trailing}
            <Chevron />
          </View>
          {text}
        </>
      ) : (
        <>
          {icon}
          {text}
          {trailing}
          <Chevron />
        </>
      )}
    </Pressable>
  );
}

export const LanguageCard = memo(function LanguageCard({
  locale,
  waiting,
  loading,
  unknown = false,
  where,
  open = false,
  testID,
  onPress,
}: {
  locale: string;
  /** The inbox's entry for the language; undefined when nothing waits. */
  waiting?: ReviewInboxLanguage;
  /** The inbox is still loading. */
  loading?: boolean;
  /** The inbox could not be loaded: the card says so rather than showing none. */
  unknown?: boolean;
  /** The project (and workspace) the language belongs to, where the list spans several. */
  where?: string;
  /** What it opens is on view beside the list. */
  open?: boolean;
  testID?: string;
  onPress: (locale: string) => void;
}) {
  const name = languageLabel(locale, activeLocale());
  const count = waiting?.waiting ?? 0;
  const status = loading
    ? t("Loading")
    : unknown
      ? t("Not loaded")
      : count > 0
        ? t(
            "{count, plural, one {{count, number} translation} other {{count, number} translations}}",
            { count },
          )
        : t("Nothing waiting for you");
  // At the largest text sizes the name, the bar and the status take the
  // card's full width under the badge and the count, and wrap. The line under
  // the bar keeps two lines there, the most the review mix's legend takes,
  // so the card's height is the same before and after the counts arrive.
  const { large } = useLargeText();
  const badge = <LocaleBadge locale={locale} active={count > 0} />;
  const statusLine = (words: string) =>
    large ? (
      <FixedLinesText lines={2} size="xs" className="text-muted-foreground text-xs">
        {words}
      </FixedLinesText>
    ) : (
      <Text className="text-muted-foreground text-xs">{words}</Text>
    );
  const pill = loading ? <LoadingPill /> : unknown ? <UnknownPill /> : <CountPill count={count} />;
  const text = (
    <View className={large ? "gap-1.5" : "flex-1 gap-1.5"}>
      <Text
        className="text-foreground text-[17px] font-semibold"
        numberOfLines={large ? undefined : 2}
      >
        {name}
      </Text>
      {where ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={large ? undefined : 1}>
          {where}
        </Text>
      ) : null}
      {waiting && count > 0 ? (
        <ReviewMix
          testID={`language-${locale}-mix`}
          mix={waiting}
          legendLines={large ? 2 : undefined}
        />
      ) : (
        // The same shape as the review mix, an empty bar over one line, so
        // the card keeps its height when the counts arrive.
        <View className="gap-1.5">
          <View className="bg-muted h-2 rounded-full" />
          {loading ? <LoadingLine>{statusLine(NO_WORDS)}</LoadingLine> : statusLine(status)}
        </View>
      )}
    </View>
  );
  return (
    <Pressable
      testID={testID ?? `language-${locale}`}
      accessibilityRole="button"
      accessibilityLabel={[name, where, status].filter(Boolean).join(", ")}
      accessibilityState={{ busy: loading, selected: open }}
      onPress={() => onPress(locale)}
      className={`${large ? CARD_STACKED : CARD} ${open ? "border-primary" : ""}`}
    >
      {large ? (
        <>
          <View className="flex-row items-center gap-4">
            {badge}
            <View className="flex-1" />
            {pill}
            <Chevron />
          </View>
          {text}
        </>
      ) : (
        <>
          {badge}
          {text}
          {pill}
          <Chevron />
        </>
      )}
    </Pressable>
  );
});
