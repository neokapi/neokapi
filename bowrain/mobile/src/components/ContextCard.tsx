// One context item as a card in the context deck. Chips show its kind,
// language and status. The body shows the rule, term, proposed translation,
// voice rule or note itself. Below it come how many blocks a proposed term
// reaches, where it applies, who wrote it, and the bulk operation that
// brought it in. Dealt in a
// session, it also shows its reach as a bar against the widest term in the
// session, the channels it appears in and the target terms proposed for it.
// The server decides every field; the card only lays them out.
import type { ContextCard as Card, ContextTranslation } from "@neokapi/bowrain-client";
import { shown } from "@neokapi/kapi-format";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useState } from "react";
import { Pressable, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import {
  dropRefusedReason,
  keepRefusedReason,
  keepRefusedShown,
  reachShare,
  removedOnWeb,
} from "../lib/contextDeck";
import { originLine } from "../lib/contextOrigin";
import { proposedByNames } from "../lib/feed";
import {
  contextFlagLabel,
  contextKindLabel,
  contextStatusLabel,
  contextWhereLabels,
  dropRefusedText,
  keepRefusedText,
  keptBeforeText,
  patternListLabel,
  reachLabel,
  termStatusLabel,
  personName,
} from "../lib/labels";
import { useLargeText } from "../lib/textScale";
import { localeName } from "../lib/localeName";
import { avoidedWords, type WordForms } from "../lib/wordForms";

import { Avatar } from "./feed/Avatar";
import { RegexText } from "./RegexText";
import { CARD_SHADOW } from "./ReviewCard";
import { RuleExamples } from "./RuleExamples";
import { WordFormsLine } from "./WordFormsLine";

// What keeping the card approves: who proposed the waiting change, and each
// governed rule it adds, changes or removes. The server refuses the keep when
// the change differs from this list.
function Approval({
  approval,
  alone,
}: {
  approval: NonNullable<Card["approval"]>;
  alone: boolean;
}) {
  const proposed = proposedByNames(approval.proposed_by, activeLocale());
  return (
    <View testID="context-approval" className="gap-1">
      <Label>{t("Keeping this approves")}</Label>
      {alone ? (
        <Text testID="context-approves-alone" className="text-muted-foreground text-sm">
          {t("You wrote this and nobody else here can approve it, so you approve it yourself.")}
        </Text>
      ) : null}
      {proposed ? (
        <Text testID="context-proposed" className="text-muted-foreground text-sm">
          {proposed}
        </Text>
      ) : null}
      {approval.changes.map((c, i) => {
        const name = [c.text || c.id, c.locale].filter(Boolean).join(" · ");
        return (
          <Text key={i} className="text-foreground text-sm">
            {!c.before
              ? t("Adds {name}", { name })
              : !c.after
                ? t("Removes {name}", { name })
                : t("Changes {name}", { name })}
          </Text>
        );
      })}
    </View>
  );
}

function Chip({ label, accent, testID }: { label: string; accent?: boolean; testID?: string }) {
  return (
    <View testID={testID} className={`rounded-full px-3 py-1 ${accent ? "bg-chip" : "bg-muted"}`}>
      <Text
        className={`text-xs font-semibold ${accent ? "text-chip-foreground" : "text-muted-foreground"}`}
      >
        {label}
      </Text>
    </View>
  );
}

function Label({ children }: { children: string }) {
  return (
    <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
      {children}
    </Text>
  );
}

/** The project a card belongs to, which a voice rule's examples are read from. */
export interface CardScope {
  ws: string;
  project: string;
}

/**
 * A voice rule: what it is for in words first, then the words in it and
 * where it matches the project's text. The regex itself waits behind a toggle.
 */
function PatternBody({ card, scope }: { card: Card; scope?: CardScope }) {
  const [showPattern, setShowPattern] = useState(false);
  const muted = useCSSVariable("--color-muted-foreground");
  const pattern = card.pattern!;
  const words = pattern.words ?? [];
  const description = pattern.description?.trim();
  const [max, per] = (pattern.rate ?? "").split("/");
  return (
    <View className="gap-4">
      <View className="gap-1">
        <Label>{patternListLabel(pattern.list)}</Label>
        {description ? (
          <Text
            testID="context-pattern-description"
            className="text-foreground text-xl font-semibold"
          >
            {description}
          </Text>
        ) : words.length > 0 ? null : (
          <RegexText testID="context-pattern" source={pattern.regex} />
        )}
      </View>
      {words.length > 0 ? (
        <View className="gap-2">
          <Label>{t("Words in this rule")}</Label>
          <View testID="context-pattern-words" className="flex-row flex-wrap gap-2">
            {words.map((w) => (
              <View key={w} className="bg-muted rounded-lg px-2.5 py-1">
                <Text className="text-foreground text-base">{w}</Text>
              </View>
            ))}
          </View>
        </View>
      ) : null}
      {pattern.rate ? (
        <Text className="text-muted-foreground text-sm">
          {t("At most {max} per {per} words", { max, per })}
        </Text>
      ) : null}
      {scope ? <RuleExamples card={card} ws={scope.ws} project={scope.project} /> : null}
      {description || words.length > 0 ? (
        <View className="gap-2">
          <Pressable
            testID="context-pattern-toggle"
            accessibilityRole="button"
            accessibilityState={{ expanded: showPattern }}
            onPress={() => setShowPattern((v) => !v)}
            hitSlop={8}
            className="flex-row items-center gap-1 self-start active:opacity-70"
          >
            <Text className="text-primary text-sm font-medium">
              {showPattern ? t("Hide the pattern") : t("Show the pattern")}
            </Text>
            <Ionicons
              name={showPattern ? "chevron-up" : "chevron-down"}
              size={14}
              color={String(muted)}
            />
          </Pressable>
          {showPattern ? <RegexText testID="context-pattern" source={pattern.regex} /> : null}
        </View>
      ) : null}
    </View>
  );
}

/** The item itself, in the shape its kind takes. */
export function ContextBody({
  card,
  scope,
  wordForms,
}: {
  card: Card;
  scope?: CardScope;
  /** The other forms of a term rule's words, which a keep takes as they are shown. */
  wordForms?: WordForms;
}) {
  if (card.term) {
    const avoid = avoidedWords(card.term);
    return (
      <View className="gap-3">
        {card.term.replacement ? (
          <View className="gap-1">
            <Label>{t("Use")}</Label>
            <Text testID="context-use" className="text-foreground text-2xl font-semibold">
              {card.term.replacement}
            </Text>
          </View>
        ) : null}
        {avoid.length > 0 ? (
          <View className="gap-1">
            <Label>{card.term.replacement ? t("Instead of") : t("Avoid")}</Label>
            <Text testID="context-avoid" className="text-foreground text-lg">
              {avoid.join(", ")}
            </Text>
          </View>
        ) : null}
        {wordForms ? <WordFormsLine forms={wordForms} /> : null}
        {card.text ? <Text className="text-muted-foreground text-sm">{card.text}</Text> : null}
      </View>
    );
  }
  if (card.translation) {
    return (
      <View className="gap-3">
        <View className="gap-1">
          <Label>{t("Source term")}</Label>
          <Text testID="context-translation-source" className="text-foreground text-lg">
            {shown(card.translation.term)}
          </Text>
        </View>
        <View className="gap-1">
          <Label>{t("Proposed term")}</Label>
          <Text
            testID="context-translation-proposed"
            className="text-foreground text-2xl font-semibold"
          >
            {shown(card.translation.proposed)}
          </Text>
        </View>
        {card.translation.forms?.length ? (
          <View className="gap-1">
            <Label>{t("Forms", "of a term")}</Label>
            <Text
              testID="context-translation-forms"
              translate="no"
              className="text-foreground text-lg"
            >
              {card.translation.forms.map(shown).join(", ")}
            </Text>
          </View>
        ) : null}
        {card.translation.suggested?.length ? (
          <View className="gap-1" testID="context-suggested">
            <Label>{t("Suggested")}</Label>
            {card.translation.suggested.map((s, i) => (
              <View key={i} className="flex-row flex-wrap items-baseline gap-x-3">
                <Text translate="no" className="text-foreground text-lg">
                  {[s.text, ...(s.forms ?? [])].map(shown).join(", ")}
                </Text>
                <Text className="text-muted-foreground text-sm">
                  {s.mine
                    ? t("You", "the reader, who suggested a term")
                    : s.by || t("Unnamed member", "a person whose account has no name")}
                </Text>
              </View>
            ))}
          </View>
        ) : null}
        {card.text ? (
          <Text className="text-muted-foreground text-sm">{shown(card.text)}</Text>
        ) : null}
      </View>
    );
  }
  if (card.terms) {
    return (
      <View className="gap-2">
        {card.terms.map((term, i) => (
          <View
            key={`${term.locale}:${term.text}:${i}`}
            className="flex-row items-baseline gap-3"
            testID="context-term"
          >
            <Text className="text-muted-foreground w-10 font-mono text-xs uppercase">
              {term.locale}
            </Text>
            <Text
              className={`text-foreground flex-1 ${i === 0 ? "text-2xl font-semibold" : "text-lg"}`}
            >
              {term.text}
            </Text>
            {term.status ? (
              <Text className="text-muted-foreground text-xs">{termStatusLabel(term.status)}</Text>
            ) : null}
          </View>
        ))}
        {card.text ? <Text className="text-muted-foreground text-sm">{card.text}</Text> : null}
      </View>
    );
  }
  if (card.pattern) return <PatternBody card={card} scope={scope} />;
  return (
    <Text testID="context-note" className="text-foreground text-xl">
      {card.text}
    </Text>
  );
}

/**
 * How many blocks use a candidate term, and in which collections, as the scan
 * that proposed it counted them.
 */
function Reach({ card }: { card: Card }) {
  const reach = card.reach;
  return (
    <View className="gap-1" testID="context-reach">
      <Label>{reach ? reachLabel(reach.blocks) : t("Not counted yet")}</Label>
      {(reach?.collections ?? []).map((c) => {
        const unnamed = t("Files outside a collection");
        return (
          <Text key={c.name} className="text-foreground text-sm" testID="context-reach-collection">
            {t("{name}: {count, number}", { name: c.name || unnamed, count: c.blocks })}
          </Text>
        );
      })}
    </View>
  );
}

/**
 * A session card's reach: how many blocks use the term, as a bar against the
 * widest term in the session, with the channels it appears in underneath.
 */
function SessionReach({
  card,
  widest,
  channels,
}: {
  card: Card;
  widest: number;
  channels: readonly string[];
}) {
  const blocks = card.reach?.blocks;
  const share = reachShare(blocks, widest);
  return (
    <View className="gap-2" testID="context-session-reach">
      <Label>{blocks !== undefined ? reachLabel(blocks) : t("Not counted yet")}</Label>
      {blocks ? (
        <View className="bg-muted h-2 overflow-hidden rounded-full" importantForAccessibility="no">
          <View
            testID="context-reach-bar"
            className="bg-primary h-2 rounded-full"
            style={{ width: `${Math.round(share * 100)}%` }}
          />
        </View>
      ) : null}
      {channels.length > 0 ? (
        <View testID="context-channels" className="flex-row flex-wrap gap-2">
          {channels.map((ch) => (
            <Chip key={ch} label={ch} />
          ))}
        </View>
      ) : null}
    </View>
  );
}

/** The target terms proposed for a concept, one line per language the reviewer may review. */
function Proposals({ proposals }: { proposals: readonly ContextTranslation[] }) {
  return (
    <View className="gap-1" testID="context-proposals">
      <Label>{t("Proposed translations")}</Label>
      {proposals.map((p) => (
        <View
          key={p.locale}
          testID="context-proposal"
          className="flex-row items-baseline justify-between gap-3"
        >
          <Text className="text-muted-foreground text-sm">
            {localeName(p.locale, activeLocale()) ?? p.locale.toUpperCase()}
          </Text>
          <Text className="text-foreground flex-1 text-right text-lg font-semibold">
            {p.proposed}
          </Text>
          <Text className="text-muted-foreground text-xs">Proposed</Text>
        </View>
      ))}
    </View>
  );
}

/** Where the item came from, when a bulk operation brought it in. Tapping it opens the origin sheet. */
function OriginLine({ card, onOpen }: { card: Card; onOpen?: () => void }) {
  const muted = useCSSVariable("--color-muted-foreground");
  if (!card.origin) return null;
  const line = originLine(card.origin);
  return (
    <Pressable
      testID="context-origin"
      accessibilityRole="button"
      accessibilityLabel={`${t("Where this came from")}: ${line}`}
      disabled={!onOpen}
      onPress={onOpen}
      hitSlop={6}
      className="bg-muted flex-row items-center gap-2 rounded-xl px-3 py-2 active:opacity-70"
    >
      <Ionicons name="git-branch-outline" size={14} color={String(muted)} />
      <Text className="text-foreground min-w-0 flex-1 text-sm" numberOfLines={1}>
        {line}
      </Text>
      {onOpen ? <Ionicons name="chevron-forward" size={14} color={String(muted)} /> : null}
    </Pressable>
  );
}

export function ContextCard({
  card,
  scope,
  textsBeside = false,
  wordForms,
  onOpenOrigin,
  session,
}: {
  card: Card;
  wordForms?: WordForms;
  /** The card's project. Given, a voice rule shows where it matches the project's text. */
  scope?: CardScope;
  /** The texts the card is about are beside it, with their number (review/CardTexts.tsx). */
  textsBeside?: boolean;
  onOpenOrigin?: () => void;
  /**
   * The card as a session deals it: the widest reach in the session, which
   * the reach bar is drawn against, the channels the term appears in, the
   * target terms proposed for it, and whether it is new since the last
   * session.
   */
  session?: {
    widest: number;
    channels: readonly string[];
    proposals: readonly ContextTranslation[];
    isNew: boolean;
  };
}) {
  const where = contextWhereLabels(card.where);
  const date = (iso: string) => new Date(iso).toLocaleDateString(activeLocale());
  const author = card.author;
  // As in git, the member an agent worked for is the author and the agent a
  // co-author. A tool is not a co-author: it ran for the member.
  const ranFor = author.kind === "tool" && !author.host && !!author.on_behalf_of;
  const coAuthored = author.agent_authored && !!author.on_behalf_of && !ranFor;
  const name =
    personName(coAuthored || ranFor ? author.on_behalf_of : author.name) || t("Unknown author");
  const agentName = author.name || t("Agent");
  const refused = keepRefusedShown(card) ? keepRefusedReason(card) : undefined;
  const before = keptBeforeText(card.lapsed);
  const noDrop = dropRefusedReason(card);
  const byline = [
    ranFor
      ? t("Run by {tool} for {member}", {
          tool: author.name ?? "",
          member: author.on_behalf_of ?? "",
        })
      : coAuthored
        ? t("Co-authored by {name}", { name: agentName })
        : author.agent_authored
          ? t("Agent")
          : null,
    author.session ? t("Session {session}", { session: author.session.slice(0, 8) }) : null,
    author.host ? t("In {host}", { host: author.host }) : null,
    card.at ? date(card.at) : null,
  ].filter((x): x is string => !!x);

  // In large text the kind and the author would leave no room for the item
  // between them, so they scroll with it.
  const { large } = useLargeText();
  const chips = (
    <View className="flex-row flex-wrap items-center gap-2">
      <Chip
        label={card.proposed ? t("Proposed term") : contextKindLabel(card.kind)}
        accent
        testID="context-kind"
      />
      {session?.isNew ? <Chip label="New since the last session" testID="context-new" /> : null}
      {card.language ? <Chip label={card.language.toUpperCase()} /> : null}
      {card.status && card.status !== "established" ? (
        <Chip label={contextStatusLabel(card.status)} testID="context-status" />
      ) : null}
      {(card.flags ?? []).map((f) => (
        <Chip key={f} label={contextFlagLabel(f)} />
      ))}
    </View>
  );
  // Why Keep takes no press: above the author and outside the part that scrolls,
  // so the reader sees it beside the dimmed button.
  const noKeep = refused ? (
    <View testID="context-keep-refused" className="bg-warning rounded-xl px-3 py-2">
      <Text className="text-warning-foreground text-sm">{keepRefusedText(refused)}</Text>
    </View>
  ) : null;
  const writer = (
    <View testID="context-author" className="flex-row items-center gap-3">
      <Avatar
        actor={{
          id: name,
          kind: ranFor ? "person" : author.agent_authored && !coAuthored ? "agent" : author.kind,
          name,
        }}
        name={name}
        size={28}
      />
      <View className="min-w-0 flex-1">
        <Text className="text-foreground text-sm font-medium" numberOfLines={1}>
          {name}
        </Text>
        {byline.length > 0 ? (
          <Text className="text-muted-foreground text-xs" numberOfLines={1}>
            {byline.join(" · ")}
          </Text>
        ) : null}
      </View>
    </View>
  );

  return (
    <View
      testID="context-card"
      className="bg-card border-border flex-1 rounded-[28px] border"
      style={{ boxShadow: CARD_SHADOW }}
    >
      {large ? null : <View className="px-5 pt-5">{chips}</View>}

      <ScrollView contentContainerClassName="gap-5 p-5">
        {large ? chips : null}
        {large ? noKeep : null}
        <ContextBody card={card} scope={textsBeside ? undefined : scope} wordForms={wordForms} />

        {session && session.proposals.length > 0 ? (
          <Proposals proposals={session.proposals} />
        ) : null}

        {textsBeside && !card.reach ? null : session &&
          (card.reach || card.proposed || card.translation) ? (
          <SessionReach card={card} widest={session.widest} channels={session.channels} />
        ) : card.proposed || card.translation ? (
          <Reach card={card} />
        ) : null}

        <View className="gap-1">
          <Label>{t("Applies in")}</Label>
          <Text testID="context-where" className="text-foreground text-sm">
            {where.join(" · ")}
          </Text>
        </View>

        <OriginLine card={card} onOpen={onOpenOrigin} />

        {card.approval?.changes?.length ? (
          <Approval approval={card.approval} alone={card.basis === "solo_owner"} />
        ) : null}

        {card.self_review ? (
          <View testID="context-self-review" className="bg-muted rounded-xl px-3 py-2">
            <Text className="text-foreground text-sm">
              {t("Self-reviewed by {name}", { name: card.self_review.by })}
            </Text>
          </View>
        ) : null}
        {card.review ? (
          <View className="bg-muted rounded-xl px-3 py-2">
            <Text className="text-foreground text-sm">
              {t("Changed since {name} reviewed it", { name: card.review.by.name || name })}
            </Text>
          </View>
        ) : null}
        {before ? (
          <View testID="context-kept-before" className="bg-muted rounded-xl px-3 py-2">
            <Text className="text-foreground text-sm">{before}</Text>
          </View>
        ) : null}
        {noDrop || removedOnWeb(card) ? (
          <View testID="context-in-force" className="bg-muted rounded-xl px-3 py-2">
            <Text className="text-foreground text-sm">
              {noDrop
                ? dropRefusedText(noDrop)
                : t("This rule is already in force. You can remove it in Bowrain on the web.")}
            </Text>
          </View>
        ) : null}
        {large ? writer : null}
      </ScrollView>

      {large ? null : (
        <View testID="context-foot" className="border-border gap-3 border-t px-5 py-3">
          {noKeep}
          {writer}
        </View>
      )}
    </View>
  );
}
