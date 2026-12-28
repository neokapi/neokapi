// A term's page: the term's card with how many blocks and places use it,
// then where it is used (one bar per surface, as long as its share of the
// uses), the uses that break it (a spelling the project discourages), the
// terms often used with it, and the blocks it is in.
import type { NeighboursAnswer, ProjectScope, RelationSubject } from "@neokapi/bowrain-client";
import { bars, shelfOf } from "@neokapi/context-explorer/explore/model.ts";
import { Pressable, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { pointName, useConceptUses } from "../../lib/explore";
import { languageLabel } from "../../lib/feed";
import { PagedShelf } from "./NodeShelves";
import { KindIcon } from "./parts";
import { PinButton } from "./PinButton";
import { QueryState } from "../List";

function SectionHeader({ title, count }: { title: string; count?: number }) {
  return (
    <View className="flex-row items-baseline gap-2 px-5">
      <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
        {title}
      </Text>
      {count !== undefined ? (
        <Text className="text-muted-foreground text-base tabular-nums">{count}</Text>
      ) : null}
    </View>
  );
}

/** "Where it's used": one bar per surface. */
function WhereUsed({
  answer,
  onOpen,
}: {
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
}) {
  const where = shelfOf(answer.shelves, "sits_at");
  if (!where) return null;
  return (
    <View className="gap-2 py-3" testID="explore-shelf-where">
      <SectionHeader title="Where it's used" count={where.total} />
      {where.items.length === 0 ? (
        <Text className="text-muted-foreground px-5 text-base">Not used anywhere yet</Text>
      ) : (
        <View className="bg-card mx-4 overflow-hidden rounded-2xl">
          {bars(where.items).map(({ item, share }, i) => (
            <Pressable
              key={item.ref.id || "default"}
              testID="explore-usage-bar"
              accessibilityRole="button"
              onPress={() => onOpen(item.ref)}
              className={`min-h-11 gap-1.5 px-4 py-3 active:opacity-70 ${
                i > 0 ? "border-border border-t" : ""
              }`}
            >
              <View className="flex-row items-center justify-between gap-2">
                <Text className="text-foreground shrink text-base" numberOfLines={1}>
                  {pointName(item.ref.id, t("Project default"))}
                </Text>
                <Text className="text-muted-foreground text-sm tabular-nums">
                  {t("{count, plural, one {{count} block} other {{count} blocks}}", {
                    count: item.weight ?? 0,
                  })}
                </Text>
              </View>
              <View className="bg-muted h-1.5 overflow-hidden rounded-full">
                <View
                  className="bg-primary h-full rounded-full"
                  style={{ width: `${Math.max(share * 100, 4)}%` }}
                />
              </View>
            </Pressable>
          ))}
        </View>
      )}
    </View>
  );
}

/** "Breaks the term": the uses that reach for a spelling the project discourages. */
function BreaksTheTerm({
  scope,
  concept,
  onOpen,
}: {
  scope: ProjectScope;
  concept: string;
  onOpen: (ref: RelationSubject) => void;
}) {
  const uses = useConceptUses(scope, concept);
  const breaks = (uses.data?.uses ?? []).filter((u) => u.discouraged);
  return (
    <View className="gap-2.5 py-3" testID="explore-shelf-breaks">
      <SectionHeader title="Breaks the term" count={uses.data ? breaks.length : undefined} />
      {!uses.data ? (
        <QueryState query={uses} shape="shelf" size="section" />
      ) : breaks.length === 0 ? (
        <Text className="text-muted-foreground px-5 text-base">
          No use reaches for a discouraged spelling
        </Text>
      ) : (
        <ScrollView
          horizontal
          showsHorizontalScrollIndicator={false}
          contentContainerClassName="gap-3 px-4"
        >
          {breaks.slice(0, 20).map((u, i) => (
            <Pressable
              key={`${u.blockId ?? i}:${u.locale ?? ""}`}
              accessibilityRole="button"
              disabled={!u.document}
              onPress={() => u.document && onOpen({ kind: "document", id: u.document })}
              style={{ width: 240 }}
              className="bg-card border-border min-h-24 gap-1.5 rounded-2xl border p-3.5 active:opacity-70"
            >
              <View className="flex-row items-center gap-1.5">
                <KindIcon kind="block" />
                <Text className="text-reject text-xs font-semibold uppercase">{u.term}</Text>
              </View>
              <Text className="text-foreground text-base" numberOfLines={3}>
                {u.text || u.term}
              </Text>
              <Text className="text-muted-foreground text-sm" numberOfLines={1}>
                {[u.locale && languageLabel(u.locale, activeLocale()), u.document?.split("/").pop()]
                  .filter(Boolean)
                  .join(" · ")}
              </Text>
            </Pressable>
          ))}
        </ScrollView>
      )}
    </View>
  );
}

export function TermPage({
  scope,
  node,
  answer,
  onOpen,
}: {
  scope: ProjectScope;
  node: string;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
}) {
  const subject = answer.subject;
  const where = shelfOf(answer.shelves, "sits_at");
  const withIt = shelfOf(answer.shelves, "used_with");
  const usedIn = shelfOf(answer.shelves, "used_in");
  const decidedBy = shelfOf(answer.shelves, "decided_by");
  const name = subject.ref.label || subject.ref.id;
  return (
    <View className="gap-1">
      <View
        testID="explore-term-card"
        className="bg-card border-border mx-4 gap-2 rounded-2xl border p-4"
      >
        <View className="flex-row items-center gap-1.5">
          <KindIcon kind="concept" />
          <Text className="text-muted-foreground text-xs uppercase">Term</Text>
        </View>
        <Text className="text-foreground text-2xl font-semibold">{name}</Text>
        <View className="flex-row gap-6">
          <View>
            <Text className="text-foreground text-xl font-semibold tabular-nums">
              {usedIn?.total ?? subject.weight ?? 0}
            </Text>
            <Text className="text-muted-foreground text-sm">
              {t("{count, plural, one {block} other {blocks}}", {
                count: usedIn?.total ?? subject.weight ?? 0,
              })}
            </Text>
          </View>
          {where ? (
            <View>
              <Text className="text-foreground text-xl font-semibold tabular-nums">
                {where.total}
              </Text>
              <Text className="text-muted-foreground text-sm">
                {t("{count, plural, one {place} other {places}}", { count: where.total })}
              </Text>
            </View>
          ) : null}
        </View>
        <PinButton scope={scope} subject={{ ...subject.ref, label: name }} />
      </View>
      <WhereUsed answer={answer} onOpen={onOpen} />
      <BreaksTheTerm scope={scope} concept={subject.ref.id} onOpen={onOpen} />
      {withIt ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="concept"
          shelf={withIt}
          onOpen={onOpen}
          empty={t("No other term shares a block with it")}
        />
      ) : null}
      {decidedBy ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="concept"
          shelf={decidedBy}
          onOpen={onOpen}
          title="Decided by"
          empty={t("No one has decided this term yet")}
        />
      ) : null}
      {usedIn ? (
        <PagedShelf scope={scope} node={node} subject="concept" shelf={usedIn} onOpen={onOpen} />
      ) : null}
    </View>
  );
}
