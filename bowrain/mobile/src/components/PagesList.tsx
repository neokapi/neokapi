// A language's review deck by page: each component and each document with the
// translations waiting in it. A page opens its container, where the reviewer
// decides its translations together; the swipe deck stays one tap away for
// quick strings. The server groups the pages and counts them
// (GET …/review-deck/:ref/pages); the app lists what it is given.
import type { DeckPage, DeckPages } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { FlatList, Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { pageKey } from "../lib/pages";
import { useLargeText } from "../lib/textScale";
import { fileName } from "../lib/where";

export interface PagesListProps {
  pages: DeckPages;
  onOpen: (page: DeckPage) => void;
  /** The page on view beside the list, whose row is marked. */
  beside?: DeckPage;
}

export function PagesList({ pages, onOpen, beside }: PagesListProps) {
  const shown = beside && pageKey(beside);
  if (pages.pages.length === 0) {
    return (
      <View testID="pages-empty" className="flex-1 items-center justify-center px-6">
        <Text className="text-muted-foreground text-center text-base">
          Nothing in this language is waiting for review.
        </Text>
      </View>
    );
  }
  return (
    <FlatList
      testID="pages-list"
      data={pages.pages}
      keyExtractor={pageKey}
      contentContainerClassName="gap-2 pb-6"
      ListHeaderComponent={
        <Text className="text-muted-foreground pb-2 text-sm">
          Each page is a component or a document. Review its translations together, the way a reader
          meets them.
        </Text>
      }
      ListFooterComponent={
        pages.more ? (
          <Text className="text-muted-foreground pt-2 text-xs">
            More pages wait past these. Review these first, or switch to Cards.
          </Text>
        ) : undefined
      }
      extraData={shown}
      renderItem={({ item }) => (
        <PageRow page={item} marked={pageKey(item) === shown} onPress={() => onOpen(item)} />
      )}
    />
  );
}

function PageRow({
  page,
  marked,
  onPress,
}: {
  page: DeckPage;
  marked: boolean;
  onPress: () => void;
}) {
  const [muted] = useCSSVariable(["--color-muted-foreground"]);
  const { large, lines } = useLargeText();
  const kind = page.kind === "component" ? t("Component") : t("Document");
  const waiting = (
    <Text className="text-muted-foreground text-sm tabular-nums">
      {t("{count, plural, one {1 waiting} other {{count, number} waiting}}", {
        count: page.waiting,
      })}
    </Text>
  );
  return (
    <Pressable
      testID={`page-${page.firstBlockId}`}
      accessibilityRole="button"
      accessibilityLabel={t(
        "{count, plural, one {{kind} {title}, 1 translation waiting} other {{kind} {title}, {count, number} translations waiting}}",
        { kind, title: page.title, count: page.waiting },
      )}
      accessibilityState={{ selected: marked }}
      onPress={onPress}
      className={`bg-card flex-row items-center gap-3 rounded-xl border px-4 py-3 active:opacity-80 ${marked ? "border-primary" : "border-border"}`}
    >
      <Ionicons
        name={page.kind === "component" ? "cube-outline" : "document-text-outline"}
        size={20}
        color={String(muted)}
      />
      <View className="flex-1 gap-0.5">
        <Text
          translate="no"
          className="text-foreground text-base font-semibold"
          numberOfLines={large ? lines : 1}
        >
          {page.title}
        </Text>
        <Text className="text-muted-foreground font-mono text-xs" numberOfLines={large ? lines : 1}>
          {page.kind === "component" ? `${kind} · ${fileName(page.item)}` : kind}
        </Text>
        {/* Beside a large name the number leaves no room for it. */}
        {large ? waiting : null}
      </View>
      {large ? null : waiting}
      <Ionicons name="chevron-forward" size={16} color={String(muted)} />
    </Pressable>
  );
}
