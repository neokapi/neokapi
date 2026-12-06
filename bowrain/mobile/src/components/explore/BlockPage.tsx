// A block's page: the block's card, then its shelves. The card shows the
// source and one translation, chosen with the language chips, and the length
// limit in force at the block with the translation's length beside it. The
// shelves are the terms in it, the blocks like it (by place and kind, by
// wording, or by shared terms), what was decided on it, and what sits next to
// it in its file.
import {
  sourceRunsOf,
  targetRunsOf,
  type NeighboursAnswer,
  type ProjectScope,
  type RelationSubject,
  type SimilarMode,
} from "@neokapi/bowrain-client";
import { shelfOf } from "@neokapi/context-explorer/explore/model.ts";
import { useState, type ReactNode } from "react";
import { ActivityIndicator, Text, View } from "react-native";
import { useTranslation } from "react-i18next";

import { useBlock, useExplain, useSimilar } from "../../lib/explore";
import { languageLabel } from "../../lib/feed";
import { RunText } from "../RunText";
import { PagedShelf } from "./NodeShelves";
import { Chip, Shelf } from "./parts";

const MODES: SimilarMode[] = ["point", "wording", "terms"];

/** "More like this": one shelf, three ways a block can be like another. */
function MoreLikeThis({
  scope,
  block,
  onOpen,
}: {
  scope: ProjectScope;
  block: string;
  onOpen: (ref: RelationSubject) => void;
}) {
  const { t } = useTranslation();
  const [mode, setMode] = useState<SimilarMode>("point");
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
      title={t("explore.moreLikeThis")}
      onOpen={onOpen}
      empty={t("explore.noneAlike")}
      controls={MODES.map((m) => (
        <Chip
          key={m}
          testID={`explore-mode-${m}`}
          label={t(`explore.mode.${m}`)}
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
        <Text className="text-muted-foreground px-5 text-base">{t("common.loadFailed")}</Text>
      ) : undefined}
    </Shelf>
  );
}

/** The limit in force at the block, from how governance resolved there. */
function useLimit(scope: ProjectScope, block: string): number | undefined {
  const explain = useExplain(scope, block);
  const aspect = explain.data?.aspects.find((a) => a.aspect === "constraints");
  return aspect?.status === "resolved" ? aspect.constraint?.max_chars : undefined;
}

function Labelled({ label, children }: { label: string; children: ReactNode }) {
  return (
    <View className="gap-1">
      <Text className="text-muted-foreground text-xs uppercase">{label}</Text>
      {children}
    </View>
  );
}

/** The block's card: source, one translation, and the length against the limit. */
function BlockCard({
  scope,
  answer,
  actions,
}: {
  scope: ProjectScope;
  answer: NeighboursAnswer;
  actions?: ReactNode;
}) {
  const { t, i18n } = useTranslation();
  const subject = answer.subject;
  const block = useBlock(scope, subject.document, subject.ref.label);
  const limit = useLimit(scope, subject.ref.id);
  const locales = Object.keys(block.data?.targets ?? {}).sort();
  const [picked, setPicked] = useState<string | undefined>(undefined);
  const locale = picked && locales.includes(picked) ? picked : locales[0];
  const target = block.data && locale ? targetRunsOf(block.data, locale) : [];
  const targetText = locale ? (block.data?.targets?.[locale]?.text ?? "") : "";
  const length = Array.from(targetText).length;
  const facts = [subject.kind, subject.document].filter(Boolean).join(" · ");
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
      <Labelled label={t("explore.source")}>
        {block.data ? (
          <RunText runs={sourceRunsOf(block.data)} size="lg" />
        ) : (
          <Text className="text-foreground text-lg">{subject.text}</Text>
        )}
      </Labelled>
      {locales.length > 1 ? (
        <View className="flex-row flex-wrap gap-2">
          {locales.map((l) => (
            <Chip
              key={l}
              testID={`explore-locale-${l}`}
              label={languageLabel(l, i18n.language)}
              selected={l === locale}
              onPress={() => setPicked(l)}
            />
          ))}
        </View>
      ) : null}
      {locale ? (
        <Labelled label={languageLabel(locale, i18n.language)}>
          {target.length > 0 ? (
            <RunText runs={target} size="lg" testID="explore-block-target" />
          ) : (
            <Text className="text-muted-foreground text-base">{t("explore.noTranslation")}</Text>
          )}
        </Labelled>
      ) : null}
      {limit !== undefined ? (
        <Text testID="explore-block-limit" className="text-muted-foreground text-sm tabular-nums">
          {locale && targetText
            ? t("explore.lengthOfLimit", { count: length, limit })
            : t("explore.limit", { count: limit })}
        </Text>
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
  /** Buttons under the card, such as "Why this?". */
  actions?: ReactNode;
}) {
  const { t } = useTranslation();
  const terms = shelfOf(answer.shelves, "uses_term");
  const decided = shelfOf(answer.shelves, "blessed_by");
  const nextTo = shelfOf(answer.shelves, "same_document");
  return (
    <View className="gap-1">
      <BlockCard scope={scope} answer={answer} actions={actions} />
      {terms ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="block"
          shelf={terms}
          onOpen={onOpen}
          empty={t("explore.noTermsInBlock")}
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
          empty={t("explore.nothingDecided")}
        />
      ) : null}
      {nextTo ? (
        <PagedShelf scope={scope} node={node} subject="block" shelf={nextTo} onOpen={onOpen} />
      ) : null}
    </View>
  );
}
