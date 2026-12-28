// A voice profile's page: its card with how many blocks and places it
// governs, then the places it governs, its rules (each marked as failing a
// check or only reporting), the files whose last check found something, and
// the revisions and open suggestions recorded against it. Rules, revisions
// and suggestions are listed and never stepped to; places and files open.
import type {
  NavItem,
  NeighboursAnswer,
  ProjectScope,
  RelationSubject,
  Shelf as ShelfData,
} from "@neokapi/bowrain-client";
import { shelfOf } from "@neokapi/context-explorer/explore/model.ts";
import type { ReactElement } from "react";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useShelfPages } from "../../lib/explore";
import { ageLabel } from "../../lib/feed";
import { PagedShelf } from "./NodeShelves";
import { KindIcon } from "./parts";
import { PinButton } from "./PinButton";
import { useOnline } from "../../lib/online";
import { MoreRows } from "../List";
import { MoreSpinner } from "../Spinner";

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

/** A rule of the voice: what it names, its value, and whether a match fails a check. */
function RuleRow({ item, first }: { item: NavItem; first: boolean }) {
  const fails = item.status === "fails";
  return (
    <View
      testID="explore-voice-rule"
      accessible
      className={`gap-1 px-4 py-3 ${first ? "" : "border-border border-t"}`}
    >
      <View className="flex-row items-center gap-2">
        <Text className="text-foreground flex-1 text-base" numberOfLines={2}>
          {item.ref.label || item.ref.id}
        </Text>
        <Text
          className={`text-xs font-semibold uppercase ${fails ? "text-reject" : "text-muted-foreground"}`}
        >
          {fails ? t("Fails") : t("Reports")}
        </Text>
      </View>
      {item.text ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={2}>
          {item.text}
        </Text>
      ) : null}
    </View>
  );
}

/** A revision or a suggestion: what it changes, who recorded it and when. */
function OperationRow({ item, first }: { item: NavItem; first: boolean }) {
  const meta = [
    item.actor,
    item.at ? ageLabel(item.at, activeLocale()) : undefined,
    item.document?.split("/").pop(),
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <View
      testID="explore-voice-operation"
      accessible
      className={`gap-1 px-4 py-3 ${first ? "" : "border-border border-t"}`}
    >
      <Text className="text-foreground text-base" numberOfLines={2}>
        {item.ref.label || item.ref.id}
      </Text>
      {item.text && item.text !== item.ref.label ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={3}>
          {item.text}
        </Text>
      ) : null}
      {meta ? (
        <Text className="text-muted-foreground text-sm" numberOfLines={1}>
          {meta}
        </Text>
      ) : null}
    </View>
  );
}

/**
 * A shelf of items that are listed and never opened, as rows in a card, with
 * a button that reads the next page from the server.
 */
function ListedShelf({
  scope,
  node,
  shelf,
  title,
  empty,
  row: Row,
}: {
  scope: ProjectScope;
  node: string;
  shelf: ShelfData;
  title: string;
  empty: string;
  row: (p: { item: NavItem; first: boolean }) => ReactElement;
}) {
  const first = (shelf.offset ?? 0) + shelf.items.length;
  const pages = useShelfPages(scope, node, shelf.relation, first, shelf.total);
  const items = [...shelf.items, ...(pages.data?.pages ?? []).flatMap((p) => p.items)];
  const hasMore = items.length < shelf.total && !shelf.floor;
  const online = useOnline();
  return (
    <View className="gap-2.5 py-3" testID={`explore-shelf-${shelf.relation}`}>
      <SectionHeader title={title} count={shelf.total} />
      {items.length === 0 ? (
        <Text className="text-muted-foreground px-5 text-base">{empty}</Text>
      ) : (
        <View className="bg-card mx-4 overflow-hidden rounded-2xl">
          {items.map((item, i) => (
            <Row key={`${item.ref.id}:${i}`} item={item} first={i === 0} />
          ))}
        </View>
      )}
      {hasMore ? (
        pages.isFetching ? (
          <MoreSpinner />
        ) : !online ? (
          <MoreRows query={pages} />
        ) : (
          <Pressable
            testID={`explore-more-${shelf.relation}`}
            accessibilityRole="button"
            onPress={() => {
              if (pages.data) void pages.fetchNextPage();
              else void pages.refetch();
            }}
            className="min-h-11 justify-center self-start px-5 active:opacity-70"
          >
            <Text className="text-primary text-base font-semibold">
              {t("{count, plural, one {Show {count} more} other {Show {count} more}}", {
                count: shelf.total - items.length,
              })}
            </Text>
          </Pressable>
        )
      ) : null}
    </View>
  );
}

/** The files a check found something in: each file, how many, and whether one fails. */
function FindingRow({
  item,
  first,
  onOpen,
}: {
  item: NavItem;
  first: boolean;
  onOpen: (ref: RelationSubject) => void;
}) {
  const fails = item.status === "fails";
  return (
    <Pressable
      testID="explore-voice-finding"
      accessibilityRole="button"
      onPress={() => onOpen(item.ref)}
      className={`min-h-11 flex-row items-center gap-2 px-4 py-3 active:opacity-70 ${
        first ? "" : "border-border border-t"
      }`}
    >
      <KindIcon kind="document" />
      <Text className="text-foreground flex-1 text-base" numberOfLines={1}>
        {item.ref.id.split("/").pop() ?? item.ref.id}
      </Text>
      <Text className={`text-sm tabular-nums ${fails ? "text-reject" : "text-muted-foreground"}`}>
        {t("{count, plural, one {{count} finding} other {{count} findings}}", {
          count: item.weight ?? 0,
        })}
      </Text>
    </Pressable>
  );
}

export function VoicePage({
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
  const governs = shelfOf(answer.shelves, "governs");
  const rules = shelfOf(answer.shelves, "rules");
  const findings = shelfOf(answer.shelves, "findings");
  const revisions = shelfOf(answer.shelves, "revisions");
  const suggestions = shelfOf(answer.shelves, "suggestions");
  const name = subject.ref.label || subject.ref.id;
  return (
    <View className="gap-1">
      <View
        testID="explore-voice-card"
        className="bg-card border-border mx-4 gap-2 rounded-2xl border p-4"
      >
        <View className="flex-row items-center gap-1.5">
          <KindIcon kind="voice" />
          <Text className="text-muted-foreground text-xs uppercase">Voice profile</Text>
        </View>
        <Text className="text-foreground text-2xl font-semibold">{name}</Text>
        <View className="flex-row gap-6">
          <View>
            <Text className="text-foreground text-xl font-semibold tabular-nums">
              {subject.weight ?? 0}
            </Text>
            <Text className="text-muted-foreground text-sm">blocks</Text>
          </View>
          {governs ? (
            <View>
              <Text className="text-foreground text-xl font-semibold tabular-nums">
                {governs.total}
              </Text>
              <Text className="text-muted-foreground text-sm">places</Text>
            </View>
          ) : null}
        </View>
        <PinButton scope={scope} subject={{ ...subject.ref, label: name }} />
      </View>
      {governs ? (
        <PagedShelf
          scope={scope}
          node={node}
          subject="voice"
          shelf={governs}
          onOpen={onOpen}
          title="Governs"
          empty={t("Governs no place yet")}
        />
      ) : null}
      {rules ? (
        <ListedShelf
          scope={scope}
          node={node}
          shelf={rules}
          title="Rules"
          empty={rules.note ? t("Not available here") : t("No rules")}
          row={RuleRow}
        />
      ) : null}
      {findings ? (
        <ListedShelf
          scope={scope}
          node={node}
          shelf={findings}
          title="Findings"
          empty={t("The last checks found nothing")}
          row={(p) => <FindingRow {...p} onOpen={onOpen} />}
        />
      ) : null}
      {revisions ? (
        <ListedShelf
          scope={scope}
          node={node}
          shelf={revisions}
          title="Revisions"
          empty={t("Not revised yet")}
          row={OperationRow}
        />
      ) : null}
      {suggestions ? (
        <ListedShelf
          scope={scope}
          node={node}
          shelf={suggestions}
          title="Suggestions"
          empty={t("No open suggestion")}
          row={OperationRow}
        />
      ) : null}
    </View>
  );
}
