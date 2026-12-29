// One suggestion as a short card on the Review tab, with what a person needs to
// decide it: its kind and language, the rule or the term itself, its words,
// the other forms a keep adds, where it applies and what a keep changes, and how
// many texts have the words.
// Drop, Edit and Keep are at its foot, and the whole card fits between the
// header and the tab bar of the smallest phone. A tap on the card opens it in
// full (context.tsx), and the line with the number of texts opens the first of
// them. The server deals the card, offers its actions and measures what a keep
// changes; the card lays them out.
import type { ContextCard, ImpactAnswer, ProjectScope, WordingEdit } from "@neokapi/bowrain-client";
import { shown } from "@neokapi/kapi-format";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQuery } from "@tanstack/react-query";
import * as WebBrowser from "expo-web-browser";
import { useRef, useState, type ComponentRef } from "react";
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { useAboveKeyboard } from "../../lib/aboveKeyboard";
import { useAuth } from "../../lib/auth";
import {
  contextCopyKind,
  inForce,
  keepRefusedReason,
  keepRefusedShown,
  proposedWording,
  dropRefusedReason,
  removedOnWeb,
} from "../../lib/contextDeck";
import { openText } from "../../lib/documents";
import {
  contextCopy,
  contextKindLabel,
  contextStatusLabel,
  contextWhereLabels,
  dropRefusedText,
  keepRefusedText,
  keptBeforeText,
  matchesText,
  patternListLabel,
  reachLabel,
  usesText,
} from "../../lib/labels";
import { voiceUrl } from "../../lib/reviewNav";
import { useLargeText } from "../../lib/textScale";
import { useRuleExamples, useUses, wordsOf } from "../../lib/uses";
import {
  avoidedWords,
  formText,
  useWordForms,
  type FormAnswer,
  type WordForms,
} from "../../lib/wordForms";
import { WordingFields } from "../WordingFields";
import { useReadState } from "../../lib/readState";
import { OnlineOnly } from "../OnlineOnly";
import { Skeleton } from "../Skeleton";

function Chip({ label, accent, testID }: { label: string; accent?: boolean; testID?: string }) {
  return (
    <View testID={testID} className={`rounded-full px-3 py-1 ${accent ? "bg-chip" : "bg-muted"}`}>
      <Text
        numberOfLines={1}
        className={`text-xs font-semibold ${accent ? "text-chip-foreground" : "text-muted-foreground"}`}
      >
        {label}
      </Text>
    </View>
  );
}

/** The query key of a term rule change's impact. */
export function impactKey(scope: ProjectScope, card: ContextCard) {
  return ["context-impact", scope.workspace, scope.project, card.item.id, card.revision] as const;
}

/**
 * Whether the server can measure what keeping the card would change: a
 * suggested term rule that replaces one word with another, which the impact
 * route measures.
 */
export function measuresImpact(card: ContextCard): boolean {
  return (
    card.kind === "term_rule" &&
    card.status === "suggested" &&
    !!card.term?.replacement &&
    !!card.term.term
  );
}

/** The most lines of a rule or a note. */
const TEXT_LINES = 4;

/** The most lines of a term, and of a rule or a note above a notice, which takes the room of two. */
const TERM_LINES = 2;

/**
 * The most lines of a text. At a large text size a line has room for few words
 * and the list scrolls to the buttons, so the text gets more lines.
 */
function useLines(lines: number): number {
  return useLargeText().large ? lines * 3 : lines;
}

/** The rule or the term. */
function Headline({
  children,
  testID,
  lines,
}: {
  children: string;
  testID: string;
  lines: number;
}) {
  return (
    <Text
      testID={testID}
      numberOfLines={useLines(lines)}
      className="text-foreground text-lg font-semibold"
    >
      {children}
    </Text>
  );
}

/** One line below the headline, cut where the card ends. */
function Line({
  children,
  testID,
  lines = 1,
}: {
  children: React.ReactNode;
  testID?: string;
  lines?: 1 | 2;
}) {
  return (
    <Text testID={testID} numberOfLines={useLines(lines)} className="text-muted-foreground text-sm">
      {children}
    </Text>
  );
}

const listed = (words: readonly string[]) => words.map(shown).join(", ");

/**
 * The item itself, in the shape its kind takes. While the person edits its
 * wording, the fields have the lines left out here.
 */
function ShortBody({
  card,
  editing,
  lines,
  wordForms,
}: {
  card: ContextCard;
  editing: boolean;
  lines: number;
  wordForms?: WordForms;
}) {
  const { term, translation, terms, pattern } = card;
  const noteLines = useLines(lines);
  // A translation with its forms and the members' suggestions has more lines above its note.
  // So has a term rule with the other forms of its words.
  const crowded = !!(translation?.forms?.length || translation?.suggested?.length || wordForms);
  const text = card.text ? <Line lines={crowded ? 1 : 2}>{shown(card.text)}</Line> : null;
  if (term) {
    const [, ...forms] = avoidedWords(term);
    // Never cut: a keep adds the forms, so the person has to have read them all.
    const also = wordForms ? (
      <Text testID="change-word-forms" className="text-muted-foreground text-sm">
        {t("Also: {words}", { words: wordForms.left.map(formText).join(", ") })}
      </Text>
    ) : null;
    return term.replacement ? (
      <>
        {editing ? null : (
          <Headline testID="context-use" lines={TERM_LINES}>
            {t("Use “{term}”", { term: shown(term.replacement) })}
          </Headline>
        )}
        {term.term ? (
          <Line testID="context-avoid">
            {t("Instead of: {words}", { words: listed([term.term, ...forms]) })}
          </Line>
        ) : null}
        {also}
        {text}
      </>
    ) : (
      <>
        <Headline testID="context-avoid" lines={TERM_LINES}>
          {t("Avoid “{term}”", { term: shown(term.term) })}
        </Headline>
        {forms.length > 0 ? <Line>{t("Forms: {words}", { words: listed(forms) })}</Line> : null}
        {also}
        {text}
      </>
    );
  }
  if (translation) {
    const { forms = [], suggested = [] } = translation;
    const others = suggested
      .map((s) => {
        const by = s.mine
          ? t("You", "the reader, who suggested a term")
          : s.by || t("Unnamed member", "a person whose account has no name");
        return `${listed([s.text, ...(s.forms ?? [])])} (${by})`;
      })
      .join("; ");
    return (
      <>
        {editing ? null : (
          <Headline testID="context-translation-proposed" lines={TERM_LINES}>
            {shown(translation.proposed)}
          </Headline>
        )}
        <Line testID="context-translation-source">
          {t("Source term: {term}", { term: shown(translation.term) })}
        </Line>
        {forms.length > 0 && !editing ? (
          <Line testID="context-translation-forms">
            {t("Forms: {words}", { words: listed(forms) })}
          </Line>
        ) : null}
        {others && !editing ? (
          <Line testID="context-suggested">{t("Suggested: {words}", { words: others })}</Line>
        ) : null}
        {text}
      </>
    );
  }
  if (terms?.length) {
    const [first, ...others] = terms;
    return (
      <>
        <Headline testID="context-term" lines={TERM_LINES}>
          {shown(first.text)}
        </Headline>
        {others.length > 0 ? (
          <Line testID="context-terms">
            {others.map((o) => `${o.locale.toUpperCase()}: ${shown(o.text)}`).join(" · ")}
          </Line>
        ) : null}
        {text}
      </>
    );
  }
  if (pattern) {
    const words = pattern.words ?? [];
    const description = pattern.description?.trim();
    const [max, per] = (pattern.rate ?? "").split("/");
    return (
      <>
        <Headline
          testID={description ? "context-pattern-description" : "context-pattern"}
          lines={lines}
        >
          {description || listed(words) || pattern.regex}
        </Headline>
        {description && words.length > 0 ? (
          <Line testID="context-pattern-words">
            {t("Words in this rule: {words}", { words: listed(words) })}
          </Line>
        ) : null}
        {pattern.rate ? <Line>{t("At most {max} per {per} words", { max, per })}</Line> : null}
      </>
    );
  }
  return (
    <Text testID="context-note" numberOfLines={noteLines} className="text-foreground text-lg">
      {shown(card.text ?? "")}
    </Text>
  );
}

/** What a keep changes in the project, as the server measured it: the end of the line above. */
function Impact({ card, scope, near }: { card: ContextCard; scope: ProjectScope; near: boolean }) {
  const { client } = useAuth();
  const measured = measuresImpact(card);
  const impact = useQuery<ImpactAnswer>({
    queryKey: impactKey(scope, card),
    enabled: measured && near,
    staleTime: 5 * 60_000,
    queryFn: ({ signal }) =>
      client.with({ signal }).impactOfTermRule(scope, {
        term: card.term!.term,
        replacement: card.term!.replacement!,
        locale: card.language,
      }),
  });
  const read = useReadState(impact);
  const approves = card.approval?.changes.length ?? 0;
  let changes: string | undefined;
  let stale = false;
  if (measured) {
    const totals = impact.data?.evaluated ? impact.data.totals : undefined;
    if (totals) {
      stale = totals.would_stale > 0;
      changes = t(
        "{count, plural, one {{count, number} approval goes back for review} other {{count, number} approvals go back for review}}",
        { count: totals.would_stale },
      );
    } else if (read !== "loading") changes = t("Impact not measured");
  } else if (approves > 1) {
    changes = t(
      "{count, plural, one {Approves 1 change} other {Approves {count, number} changes}}",
      {
        count: approves,
      },
    );
  } else if (inForce(card)) changes = t("Already in force");
  else if (!card.reach) changes = t("Changes no block by itself");
  if (!changes) return null;
  return (
    <>
      {" · "}
      <Text
        testID={stale ? "change-impact-stale" : "change-impact"}
        className={stale ? "text-corrective font-semibold" : undefined}
      >
        {changes}
      </Text>
    </>
  );
}

/** The line with how many texts have the words, which loads in place. A tap follows its link. */
function UsesLine({
  text,
  link,
  onPress,
}: {
  /** Absent while the project is searched. */
  text?: string;
  link?: string;
  onPress?: () => void;
}) {
  const primary = useCSSVariable("--color-primary");
  const shape =
    "border-border min-h-11 flex-row flex-wrap content-center items-center gap-x-3 border-t py-1";
  if (text === undefined) {
    return (
      <View className="border-border min-h-11 justify-center border-t">
        <Skeleton shape="line" inset={false} />
      </View>
    );
  }
  const count = <Text className="text-foreground grow text-sm tabular-nums">{text}</Text>;
  if (!link || !onPress) {
    return (
      <View testID="change-uses" className={shape}>
        {count}
      </View>
    );
  }
  return (
    <Pressable
      testID="change-uses"
      accessibilityRole="button"
      onPress={onPress}
      className={`${shape} active:opacity-70`}
    >
      {count}
      <View className="min-w-0 shrink flex-row items-center gap-1">
        <Text className="text-primary shrink text-sm font-semibold">{link}</Text>
        <Ionicons name="chevron-forward" size={14} color={String(primary)} />
      </View>
    </Pressable>
  );
}

interface UsesProps {
  card: ContextCard;
  scope: ProjectScope;
  /** The card is on the screen or beside it, so its texts are searched for. */
  near: boolean;
}

/** The texts that have the words of a term or a term rule. `linked` opens the first of them. */
function WordUses({ card, scope, near, linked }: UsesProps & { linked: boolean }) {
  const uses = useUses(scope, card, { on: near });
  const read = useReadState(uses);
  const first = linked ? uses.data?.places[0] : undefined;
  if (uses.data) {
    return (
      <UsesLine
        text={usesText(uses.data, card.term !== undefined)}
        link={first ? t("Read it in the text") : undefined}
        onPress={first && (() => openText(scope, { item: first.doc, blockId: first.block ?? "" }))}
      />
    );
  }
  // The scan that proposed a term counted its texts.
  if (card.reach) return <UsesLine text={reachLabel(card.reach.blocks)} />;
  return <UsesLine text={read === "loading" ? undefined : t("Not counted yet")} />;
}

/** The excerpts a voice rule matches, which the whole card lists. */
function RuleMatches({ card, scope, near, onOpen }: UsesProps & { onOpen?: () => void }) {
  const found = useRuleExamples(scope, card, near);
  const read = useReadState(found);
  if (found.data) {
    return (
      <UsesLine
        text={matchesText(found.data)}
        link={onOpen && found.data.examples.length > 0 ? t("See where") : undefined}
        onPress={onOpen}
      />
    );
  }
  return <UsesLine text={read === "loading" ? undefined : t("Not counted yet")} />;
}

/** The shadow of a card in the pager, which ends inside PAGER_ROOM. */
const PAGER_SHADOW = "0px 4px 12px rgba(15, 23, 42, 0.08), 0px 1px 3px rgba(15, 23, 42, 0.06)";

/** The room the pager leaves around a card: it cuts what is drawn past it. */
export const PAGER_ROOM = { side: 16, top: 8, bottom: 16 };

export function ContextChangeCard({
  card,
  scope,
  width,
  busy,
  readOnly = false,
  near = true,
  beside,
  onKeep,
  onDrop,
  onOpen,
}: {
  card: ContextCard;
  scope: ProjectScope;
  width: number;
  /** A decision about the card is on its way. */
  busy?: boolean;
  /** The workspace accepts no changes: the buttons are shown and take no press. */
  readOnly?: boolean;
  /** The card is on the screen or beside it. Only then is the project searched for its words. */
  near?: boolean;
  /**
   * In a list beside a detail, which has the texts of the marked card. A tap on
   * a card that is not marked marks it.
   */
  beside?: { marked: boolean; onMark: () => void };
  /**
   * Keep the card, with the reviewer's own wording when they edited it, or with
   * the other forms of its words that the card showed.
   */
  onKeep: (edit?: WordingEdit, forms?: FormAnswer) => void;
  onDrop: () => void;
  /** Opens the whole card, with its author, its pattern and its excerpts. */
  onOpen: () => void;
}) {
  const { session } = useAuth();
  const muted = useCSSVariable("--color-muted-foreground");
  const { large } = useLargeText();
  const noticeLines = useLines(2);
  // Two or three buttons in a row have no room for their words in large text.
  const row = large ? "gap-2" : "flex-row gap-2";
  const button = `min-h-11 items-center justify-center rounded-xl active:opacity-70 ${large ? "" : "flex-1"}`;
  const [editing, setEditing] = useState<WordingEdit | null>(null);
  const form = useRef<ComponentRef<typeof View>>(null);
  const aboveKeyboard = useAboveKeyboard(form, editing !== null);
  // The forms belong to the word the card proposes, and not to another one.
  const wordForms = useWordForms(card, scope.workspace, scope.project, near && editing === null);
  const wording = proposedWording(card);
  const copy = contextCopy(contextCopyKind(card), card.suggests);
  const canKeep = card.actions.includes("keep");
  const canEdit = card.actions.includes("edit");
  const canDrop = card.actions.includes("reject");
  const onWeb = session && removedOnWeb(card) ? card.item.profile : undefined;
  const refused = keepRefusedShown(card) ? keepRefusedReason(card) : undefined;
  const before = keptBeforeText(card.lapsed);
  // One notice has room above the tab bar. The whole card has both reasons.
  const noDrop = refused ? undefined : dropRefusedReason(card);
  const opens = !beside || beside.marked;
  const cannotSave = busy || readOnly || editing?.text.trim() === "";

  return (
    <View
      testID="change-card"
      // The mark is a wider line, which takes its room from the padding.
      style={{ width, padding: beside?.marked ? 15 : 16, boxShadow: PAGER_SHADOW }}
      className={`bg-card gap-3 rounded-[24px] ${beside?.marked ? "border-primary border-2" : "border-border border"}`}
    >
      <Pressable
        testID="change-open"
        accessibilityRole="button"
        accessibilityHint={
          opens ? t("Opens the whole card.") : t("Shows its blocks beside the list.")
        }
        accessibilityState={beside && { selected: beside.marked }}
        disabled={editing !== null}
        onPress={opens ? onOpen : beside?.onMark}
        className="gap-3 active:opacity-70"
      >
        <View className="flex-row items-center gap-2">
          <View className="min-w-0 flex-1 flex-row flex-wrap gap-2">
            <Chip
              label={card.proposed ? t("Proposed term") : contextKindLabel(card.kind)}
              accent
              testID="change-kind"
            />
            {card.pattern ? <Chip label={patternListLabel(card.pattern.list)} /> : null}
            {card.status === "contested" ? (
              <Chip label={contextStatusLabel(card.status)} testID="change-status" />
            ) : null}
            {card.language ? <Chip label={card.language.toUpperCase()} /> : null}
          </View>
          {editing === null ? (
            // Its room stays, so a card has the same lines with the mark and without.
            <View className={opens ? "" : "opacity-0"}>
              <Ionicons name="chevron-forward" size={16} color={String(muted)} />
            </View>
          ) : null}
        </View>
        <View className="gap-1">
          <ShortBody
            card={card}
            editing={editing !== null}
            lines={refused || before || noDrop ? TERM_LINES : TEXT_LINES}
            wordForms={wordForms}
          />
          {editing === null ? (
            <Line testID="change-where" lines={2}>
              {contextWhereLabels(card.where).join(" · ")}
              <Impact card={card} scope={scope} near={near} />
            </Line>
          ) : null}
        </View>
      </Pressable>

      {editing !== null ? null : card.pattern ? (
        <RuleMatches card={card} scope={scope} near={near} onOpen={beside ? undefined : onOpen} />
      ) : wordsOf(card).length > 0 ? (
        <WordUses card={card} scope={scope} near={near} linked={!beside} />
      ) : null}

      {before ? (
        <View testID="change-kept-before" className="bg-muted rounded-xl px-3 py-1">
          <Text numberOfLines={noticeLines} className="text-foreground text-sm">
            {before}
          </Text>
        </View>
      ) : null}
      {refused ? (
        <View testID="change-keep-refused" className="bg-warning rounded-xl px-3 py-1">
          <Text numberOfLines={noticeLines} className="text-warning-foreground text-sm">
            {keepRefusedText(refused, canDrop)}
          </Text>
        </View>
      ) : null}
      {noDrop ? (
        <View testID="change-drop-refused" className="bg-muted rounded-xl px-3 py-1">
          <Text numberOfLines={noticeLines} className="text-foreground text-sm">
            {dropRefusedText(noDrop)}
          </Text>
        </View>
      ) : null}

      {editing !== null ? (
        <View ref={form} collapsable={false} onLayout={aboveKeyboard} className="gap-2">
          <Text className="text-muted-foreground text-xs font-semibold">Your wording</Text>
          <WordingFields
            testID="change-edit-field"
            wording={wording}
            withForms={!!card.translation}
            edit={editing}
            onEdit={setEditing}
          />
          <OnlineOnly>
            <View className={row}>
              <Pressable
                testID="change-edit-cancel"
                accessibilityRole="button"
                onPress={() => setEditing(null)}
                className={`bg-muted ${button}`}
              >
                <Text className="text-foreground text-sm font-semibold">Cancel</Text>
              </Pressable>
              <Pressable
                testID="change-edit-save"
                accessibilityRole="button"
                disabled={cannotSave}
                onPress={() => onKeep(editing)}
                className={`bg-approve ${button} ${cannotSave ? "opacity-50" : ""}`}
              >
                <Text className="text-approve-foreground text-sm font-semibold">
                  {card.suggests ? copy.keep : t("Keep your wording")}
                </Text>
              </Pressable>
            </View>
          </OnlineOnly>
        </View>
      ) : (
        <OnlineOnly>
          <View className={`${row} ${readOnly ? "opacity-35" : ""}`}>
            {canDrop ? (
              <Pressable
                testID="change-drop"
                accessibilityRole="button"
                accessibilityHint={copy.retire}
                disabled={busy || readOnly}
                onPress={onDrop}
                className={`border-reject border ${button}`}
              >
                <Text className="text-reject text-sm font-semibold">Drop</Text>
              </Pressable>
            ) : null}
            {session && onWeb ? (
              <Pressable
                testID="change-remove-web"
                accessibilityRole="link"
                accessibilityHint="Opens the voice profile in your browser."
                disabled={readOnly}
                onPress={() =>
                  void WebBrowser.openBrowserAsync(
                    voiceUrl(session.serverUrl, scope.workspace, onWeb),
                  )
                }
                className={`bg-muted px-2 ${button}`}
              >
                <Text className="text-foreground text-center text-sm font-semibold">
                  Remove on the web
                </Text>
              </Pressable>
            ) : null}
            {canEdit ? (
              <Pressable
                testID="change-edit"
                accessibilityRole="button"
                accessibilityHint="Change the wording before you keep it."
                disabled={busy || readOnly}
                onPress={() => {
                  beside?.onMark();
                  setEditing({ text: wording.proposed });
                }}
                className={`bg-muted ${button}`}
              >
                <Text className="text-foreground text-sm font-semibold">Edit</Text>
              </Pressable>
            ) : null}
            {canKeep ? (
              <Pressable
                testID="change-keep"
                accessibilityRole="button"
                accessibilityHint={copy.keep}
                disabled={busy || readOnly}
                onPress={() => onKeep(undefined, wordForms?.answer)}
                className={`bg-approve ${button}`}
              >
                <Text className="text-approve-foreground text-sm font-semibold">
                  {card.suggests ? copy.keep : t("Keep")}
                </Text>
              </Pressable>
            ) : null}
          </View>
        </OnlineOnly>
      )}
    </View>
  );
}
