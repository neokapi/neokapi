// A block's page: the block's card, then its shelves. The card shows the
// source and one translation, chosen with the language chips, drawn from
// their runs (Markdown as the document reads, when the server marks the block
// so), or as plain text where the server cut it at its cap, and each edition's
// length against the limit it is held to, with the server's judgement: over
// a hard limit in red, past the surface's guidance only in amber. The shelves
// are the terms in it, the blocks like it (by place and kind, by wording, or
// by shared terms), what was decided on it, its previous versions, and what
// sits next to it in its file.
import type {
  BlockLimit,
  ContentText,
  NeighboursAnswer,
  ProjectScope,
  RelationSubject,
  SimilarMode,
} from "@neokapi/bowrain-client";
import { shelfOf } from "@neokapi/context-explorer/explore/model.ts";
import { useState, type ReactNode } from "react";
import { ActivityIndicator, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useSimilar } from "../../lib/explore";
import { MarkdownText } from "../MarkdownText";
import { RunText } from "../RunText";
import { languageLabel } from "../../lib/feed";
import { PagedShelf } from "./NodeShelves";
import { Chip, Shelf } from "./parts";

const MODES: SimilarMode[] = ["point", "wording", "terms"];

function modeLabel(mode: SimilarMode): string {
  if (mode === "point") return t("Same place and kind");
  if (mode === "wording") return t("Similar wording");
  return t("Same terms");
}

/** "More like this": one shelf, three ways a block can be like another. */
export function MoreLikeThis({
  scope,
  block,
  onOpen,
  initialMode = "point",
}: {
  scope: ProjectScope;
  block: string;
  onOpen: (ref: RelationSubject) => void;
  initialMode?: SimilarMode;
}) {
  const [mode, setMode] = useState<SimilarMode>(initialMode);
  const similar = useSimilar(scope, block, mode);
  const shelf = similar.data?.shelf ?? {
    relation: "similar",
    kind: "block" as const,
    total: 0,
    items: [],
  };
  return (
    <Shelf
      testID="explore-shelf-similar"
      shelf={shelf}
      title="More like this"
      onOpen={onOpen}
      empty={t("No block is like this one")}
      controls={MODES.map((m) => (
        <Chip
          key={m}
          testID={`explore-mode-${m}`}
          label={modeLabel(m)}
          selected={m === mode}
          onPress={() => setMode(m)}
        />
      ))}
    >
      {similar.isPending ? (
        <View className="h-24 justify-center">
          <ActivityIndicator />
        </View>
      ) : similar.isError ? (
        <Text className="text-muted-foreground px-5 text-base">
          Could not load this. Check your connection.
        </Text>
      ) : undefined}
    </Shelf>
  );
}

function Labelled({
  label,
  children,
  testID,
}: {
  label: string;
  children: ReactNode;
  testID?: string;
}) {
  return (
    <View className="gap-1" testID={testID}>
      <Text className="text-muted-foreground text-xs uppercase">{label}</Text>
      {children}
    </View>
  );
}

/**
 * One edition's text, and a line saying where the server cut it. With runs
 * the text draws formatted: placeholders as chips, a paired code's content
 * marked, a plural with its forms, and Markdown as the document reads.
 */
function EditionText({
  text,
  cap,
  markup,
  testID,
}: {
  text: ContentText;
  cap: number;
  markup?: string;
  testID?: string;
}) {
  const runs = text.runs;
  return (
    <>
      {runs?.length && markup === "markdown" ? (
        <MarkdownText runs={runs} testID={testID} />
      ) : runs?.length ? (
        <RunText runs={runs} size="lg" testID={testID} />
      ) : (
        <Text testID={testID} className="text-foreground text-lg">
          {text.text}
        </Text>
      )}
      {text.truncated ? (
        <Text testID={`${testID}-cut`} className="text-muted-foreground text-sm">
          {t("{count, plural, one {Cut at {count} character} other {Cut at {count} characters}}", {
            count: cap,
          })}
        </Text>
      ) : null}
    </>
  );
}

/** The limit an edition is held to, its length, and the server's judgement. */
export function LimitLine({ limit, testID }: { limit: BlockLimit; testID?: string }) {
  const max = limit.limit.max_chars;
  const guide = limit.limit.guide?.max_chars;
  const of = max ?? guide;
  const text =
    of !== undefined
      ? t("{count} of {limit} characters", { count: limit.chars, limit: of })
      : t("{count, plural, one {{count} character} other {{count} characters}}", {
          count: limit.chars,
        });
  const tone = limit.over
    ? "text-reject"
    : limit.over_guidance
      ? "text-warning-foreground"
      : "text-muted-foreground";
  const verdict = limit.over
    ? t("{count, plural, one {{count} over} other {{count} over}}", {
        count: max !== undefined ? limit.chars - max : 0,
      })
    : limit.over_guidance
      ? t("Past guidance")
      : null;
  return (
    <View testID={testID} className="flex-row flex-wrap items-center gap-x-2">
      <Text className={`text-sm tabular-nums ${tone}`}>{text}</Text>
      {verdict ? (
        <View className={`rounded-full px-2 py-0.5 ${limit.over ? "bg-removed" : "bg-warning"}`}>
          <Text className={`text-xs font-semibold ${tone}`}>{verdict}</Text>
        </View>
      ) : null}
    </View>
  );
}

/** The edition key's language: `fr;tone=formal` reads as French. */
function languageOf(locale: string | undefined): string {
  return (locale ?? "").split(";")[0];
}

/** The block's card: source, one translation, and their lengths against the limit. */
function BlockCard({ answer, actions }: { answer: NeighboursAnswer; actions?: ReactNode }) {
  const subject = answer.subject;
  const content = answer.content;
  const targets = content?.targets ?? [];
  const limits = answer.limits ?? [];
  const [picked, setPicked] = useState<string | undefined>(undefined);
  const target = targets.find((x) => x.locale === picked) ?? targets[0];
  const sourceLimit = limits.find((l) => !l.locale || l.locale === content?.source.locale);
  const targetLimit = target ? limits.find((l) => l.locale === target.locale) : undefined;
  const facts = [subject.kind, subject.document].filter(Boolean).join(" · ");
  const label = (locale: string | undefined) => {
    const lang = languageOf(locale);
    const name = languageLabel(lang, activeLocale());
    return locale && locale !== lang ? `${name} (${locale.slice(lang.length + 1)})` : name;
  };
  return (
    <View
      testID="explore-block-card"
      className="bg-card border-border mx-4 gap-3 rounded-2xl border p-4"
    >
      {facts ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={2}>
          {facts}
        </Text>
      ) : null}
      <Labelled label="Source">
        {content ? (
          <EditionText
            text={content.source}
            cap={content.cap}
            markup={content.markup}
            testID="explore-block-source"
          />
        ) : (
          <Text className="text-foreground text-lg">{subject.text}</Text>
        )}
        {sourceLimit ? <LimitLine limit={sourceLimit} testID="explore-source-limit" /> : null}
      </Labelled>
      {targets.length > 1 ? (
        <View className="flex-row flex-wrap gap-2">
          {targets.map((x) => {
            const over = limits.find((l) => l.locale === x.locale)?.over;
            return (
              <Chip
                key={x.locale}
                testID={`explore-locale-${x.locale}`}
                label={label(x.locale)}
                selected={x.locale === target?.locale}
                onPress={() => setPicked(x.locale)}
                icon={over ? <View className="bg-reject size-2 rounded-full" /> : undefined}
              />
            );
          })}
        </View>
      ) : null}
      {target ? (
        <Labelled label={label(target.locale)}>
          {target.text ? (
            <EditionText
              text={target}
              cap={content?.cap ?? 0}
              markup={content?.markup}
              testID="explore-block-target"
            />
          ) : content?.source.text ? (
            // An empty original asks for no translation.
            <Text className="text-muted-foreground text-base">Not translated yet</Text>
          ) : null}
          {targetLimit ? <LimitLine limit={targetLimit} testID="explore-block-limit" /> : null}
        </Labelled>
      ) : null}
      {actions}
    </View>
  );
}

export function BlockPage({
  scope,
  node,
  answer,
  onOpen,
  actions,
}: {
  scope: ProjectScope;
  node: string;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
  /** Buttons under the card: Pin, and "Why this?". */
  actions?: ReactNode;
}) {
  const terms = shelfOf(answer.shelves, "uses_term");
  const decided = shelfOf(answer.shelves, "blessed_by");
  const versions = shelfOf(answer.shelves, "previous_versions");
  const nextTo = shelfOf(answer.shelves, "same_document");
  return (
    <View className="gap-1">
      <BlockCard answer={answer} actions={actions} />
      {terms ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="block"
          shelf={terms}
          onOpen={onOpen}
          empty={
            terms.empty === "no_terms"
              ? t("No terms in this workspace yet")
              : t("No terms in this block")
          }
        />
      ) : null}
      <MoreLikeThis scope={scope} block={answer.subject.ref.id} onOpen={onOpen} />
      {decided ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="block"
          shelf={decided}
          onOpen={onOpen}
          empty={t("Nothing decided on this block yet")}
        />
      ) : null}
      {versions ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="block"
          shelf={versions}
          onOpen={onOpen}
          empty={t("No previous version")}
        />
      ) : null}
      {nextTo ? (
        <PagedShelf scope={scope} node={node} subject="block" shelf={nextTo} onOpen={onOpen} />
      ) : null}
    </View>
  );
}
