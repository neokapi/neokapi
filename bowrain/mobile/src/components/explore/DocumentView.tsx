// A block's document, read in the app: every block of the file in order,
// opened at the block it was asked for, which is marked. Each block is laid
// out by the role the server gives it (a heading as a heading, a list item
// with its bullet, code in a box) and drawn from its runs, Markdown as the
// document reads when the server marks it so. A data file's values carry
// their key above them. The chips switch between the source and a
// translation; a block with no translation in that language reads as its
// source, muted. Colours, sizes and edges are the document's, as far as they
// can be read on this screen (drawLook). A cell that shows the text of an
// earlier one has that text's translation.
import type { DocumentBlock, DocumentPage, ProjectScope } from "@neokapi/bowrain-client";
import {
  drawLook,
  placeLooks,
  textLook,
  type DrawnLook,
  type PlacedLook,
} from "@neokapi/kapi-format";
import { useInfiniteQuery } from "@tanstack/react-query";
import { useMemo, useRef, useState, type ComponentRef } from "react";
import {
  ActivityIndicator,
  FlatList,
  Platform,
  Pressable,
  Text,
  useColorScheme,
  View,
  type ListViewToken,
} from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../../lib/auth";
import { languageLabel } from "../../lib/feed";
import { MarkdownText } from "../MarkdownText";
import { RunText } from "../RunText";
import { Chip } from "./parts";

const MONO = Platform.select({ ios: "Menlo", default: "monospace" });

/**
 * How many pages the first load reads looking for the block it opens at. A
 * document longer than this opens at its start, and the rest arrives as the
 * reader scrolls.
 */
const FIND_PAGES = 10;

/** A row counts as on screen when all of it is. */
const VIEWABLE = { itemVisiblePercentThreshold: 100 };

/** The query key of one document in one reading. */
export function documentKey(scope: ProjectScope, item: string, locale: string) {
  return ["explore-document", scope.workspace, scope.project, item, locale] as const;
}

/** A block and what the list says over it. */
interface Row {
  block: DocumentBlock;
  /** The document hides the block, or all that it heads. */
  hidden: boolean;
  /** The first of the texts that are on no page of the document. */
  others: boolean;
}

/** The blocks as the document shows them. */
function rowsOf(blocks: readonly DocumentBlock[]): Row[] {
  const texts = new Map(blocks.filter((b) => b.translatable).map((b) => [b.name, b]));
  let beside = blocks.length;
  while (blocks[beside - 1]?.outside) beside--;
  return blocks.map((block, i) => {
    const text = block.repeats && !block.translatable ? texts.get(block.repeats) : undefined;
    return {
      block: text ? { ...block, source: text.source, target: text.target } : block,
      hidden: !!block.hidden && (block.role === "heading" || !blocks[i - 1]?.hidden),
      others: i === beside && i > 0,
    };
  });
}

/** One block, laid out by its role. */
function DocumentRow({
  row: { block, hidden, others },
  locale,
  focused,
}: {
  row: Row;
  locale: string;
  focused: boolean;
}) {
  const translated = locale !== "" && block.target !== undefined;
  const runs = translated ? block.target! : block.source;
  const muted = locale !== "" && !translated;
  const tone = translated ? ("translation" as const) : undefined;
  const theme = useColorScheme() === "dark" ? "dark" : "light";
  const { look, looks } = useMemo(() => blockLook(block, translated), [block, translated]);
  const shown = { muted, tone, look, looks };
  let body;
  if (block.role === "heading") {
    body = (
      <View accessibilityRole="header">
        <RunText runs={runs} size={(block.level ?? 1) <= 2 ? "xl" : "lg"} {...shown} />
      </View>
    );
  } else if (block.role === "code") {
    body = (
      <View className="bg-muted rounded-lg px-3 py-2">
        <RunText runs={runs} size="base" muted={muted} tone={tone} />
      </View>
    );
  } else if (block.markup === "markdown") {
    body = <MarkdownText runs={runs} size="base" />;
  } else if (block.role === "list_item") {
    body = (
      <View className="flex-row gap-2">
        <Text
          className="text-muted-foreground text-base leading-6"
          style={look?.background && look.color ? { color: look.color[theme] } : undefined}
        >
          {"•"}
        </Text>
        <View className="flex-1">
          <RunText runs={runs} size="base" {...shown} />
        </View>
      </View>
    );
  } else {
    body = <RunText runs={runs} size="base" {...shown} />;
  }
  const drawn = (
    <View
      testID={focused ? "explore-document-focus" : undefined}
      accessibilityState={focused ? { selected: true } : undefined}
      className={`mx-4 gap-0.5 rounded-lg px-3 py-1.5 ${
        focused ? "bg-primary/10 border-primary border-l-4" : ""
      }`}
    >
      {hidden ? (
        <Text className="text-muted-foreground text-xs">{t("Hidden in the document")}</Text>
      ) : null}
      {block.key ? (
        <Text className="text-muted-foreground text-xs" style={{ fontFamily: MONO }}>
          {block.key}
        </Text>
      ) : null}
      {look?.background ? (
        <View
          testID="explore-document-ground"
          className="-mx-2 rounded-md px-2 py-1"
          style={{ backgroundColor: look.background[theme] }}
        >
          {body}
        </View>
      ) : (
        body
      )}
      {focused && block.others ? (
        <Text className="text-muted-foreground text-xs">
          {t("{count, plural, one {Also in # other cell} other {Also in # other cells}}", {
            count: block.others,
          })}
        </Text>
      ) : null}
    </View>
  );
  if (!others) return drawn;
  return (
    <View className="border-border mt-6 gap-1 border-t pt-3">
      <Text accessibilityRole="header" className="text-muted-foreground px-7 text-xs font-medium">
        {t("Other texts in this file")}
      </Text>
      {drawn}
    </View>
  );
}

/**
 * What to draw for the look of a block and of the parts of its source. A cell's
 * colour goes behind its text, since a table is read here as a list of texts.
 * Code keeps the box it is drawn in.
 */
function blockLook(
  block: DocumentBlock,
  translated: boolean,
): { look?: DrawnLook; looks?: PlacedLook[] } {
  if (block.role === "code") return {};
  const heading = block.role === "heading";
  const cell = drawLook({ background: block.cellBackground });
  const look = { ...cell, ...textLook(block.appearance, heading, cell.background) };
  return {
    look,
    looks: translated ? undefined : placeLooks(block.source, block.looks, heading, look.background),
  };
}

export interface DocumentViewProps {
  scope: ProjectScope;
  /** The document, by item name. */
  item: string;
  /** The key the document marks the block to open at with. */
  unit?: string;
  /** The languages the block is translated into, for the reading chips. */
  locales: string[];
  /** The reading to open in: a locale, or empty for the source. */
  initialLocale?: string;
}

export function DocumentView({
  scope,
  item,
  unit,
  locales,
  initialLocale = "",
}: DocumentViewProps) {
  const { client } = useAuth();
  const [locale, setLocale] = useState(initialLocale);
  const list = useRef<ComponentRef<typeof FlatList<Row>>>(null);
  const placed = useRef<string | null>(null);

  const doc = useInfiniteQuery({
    queryKey: documentKey(scope, item, locale),
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }): Promise<DocumentPage> => {
      const c = client.with({ signal });
      const opts = { locale: locale || undefined };
      if (pageParam !== 0 || !unit)
        return c.documentBlocks(scope, item, { ...opts, offset: pageParam });
      // The first load reads on until it holds the block it opens at.
      const blocks: DocumentBlock[] = [];
      let next: number | undefined = 0;
      for (let i = 0; i < FIND_PAGES && next !== undefined; i++) {
        const page: DocumentPage = await c.documentBlocks(scope, item, { ...opts, offset: next });
        blocks.push(...page.blocks);
        next = page.nextOffset;
        if (page.blocks.some((b) => b.unit === unit)) break;
      }
      return { blocks, nextOffset: next };
    },
    getNextPageParam: (last) => last.nextOffset,
    staleTime: 60_000,
  });

  const blocks = useMemo(() => doc.data?.pages.flatMap((p) => p.blocks) ?? [], [doc.data]);
  const rows = useMemo(() => rowsOf(blocks), [blocks]);
  const focus = unit ? blocks.findIndex((b) => b.unit === unit) : -1;

  // Open at the block: once the list first reports what is on screen, and
  // only when the block is not wholly there. A list that fits the screen
  // stays put; a jump there would land under the header, because the list
  // counts offsets from its content's top while the header's inset sits above
  // it. Each reading mounts a list of its own and is placed once.
  const latest = useRef({ focus, locale });
  latest.current = { focus, locale };
  const onViewable = useRef(({ viewableItems }: { viewableItems: ListViewToken[] }) => {
    const { focus: f, locale: l } = latest.current;
    if (placed.current === l) return;
    placed.current = l;
    if (f < 0 || viewableItems.some((v) => v.index === f)) return;
    list.current?.scrollToIndex({ index: f, viewPosition: 0.3, animated: false });
  }).current;

  const label = (l: string) => languageLabel(l.split(";")[0], activeLocale());
  const header = (
    <View className="gap-2 px-4 pt-2 pb-3">
      <Text className="text-muted-foreground text-sm" numberOfLines={2}>
        {item}
      </Text>
      {locales.length > 0 ? (
        <View className="flex-row flex-wrap gap-2">
          <Chip
            testID="explore-document-source"
            label="Source"
            selected={locale === ""}
            onPress={() => setLocale("")}
          />
          {locales.map((l) => (
            <Chip
              key={l}
              testID={`explore-document-locale-${l}`}
              label={label(l)}
              selected={locale === l}
              onPress={() => setLocale(l)}
            />
          ))}
        </View>
      ) : null}
    </View>
  );

  if (doc.isPending) {
    return (
      <View className="bg-background flex-1">
        {header}
        <ActivityIndicator className="mt-6" />
      </View>
    );
  }
  if (doc.isError) {
    return (
      <View className="bg-background flex-1">
        {header}
        <View className="items-start gap-2 px-5">
          <Text className="text-muted-foreground text-base">
            Could not load this. Check your connection.
          </Text>
          <Pressable accessibilityRole="button" onPress={() => void doc.refetch()}>
            <Text className="text-primary text-base">Try again</Text>
          </Pressable>
        </View>
      </View>
    );
  }

  return (
    <FlatList
      ref={list}
      testID="explore-document"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName="gap-1 pb-10"
      data={rows}
      keyExtractor={(r) => r.block.id}
      renderItem={({ item: r, index }) => (
        <DocumentRow row={r} locale={locale} focused={index === focus} />
      )}
      ListHeaderComponent={
        <>
          {header}
          {unit && focus < 0 && !doc.hasNextPage ? (
            <Text
              testID="explore-document-missing"
              className="text-muted-foreground px-5 pb-2 text-sm"
            >
              This block is not in the file as the server holds it now.
            </Text>
          ) : null}
        </>
      }
      ListEmptyComponent={
        <Text className="text-muted-foreground px-5 text-base">The file holds no text.</Text>
      }
      ListFooterComponent={
        doc.isFetchingNextPage ? <ActivityIndicator className="my-4" /> : undefined
      }
      onEndReached={() => {
        if (doc.hasNextPage && !doc.isFetchingNextPage) void doc.fetchNextPage();
      }}
      onEndReachedThreshold={0.5}
      onViewableItemsChanged={onViewable}
      viewabilityConfig={VIEWABLE}
      // Rows have no fixed height, so a jump past the drawn rows lands near
      // the block first and then on it once the rows around it are measured.
      onScrollToIndexFailed={(info) => {
        list.current?.scrollToOffset({
          offset: info.averageItemLength * info.index,
          animated: false,
        });
        requestAnimationFrame(() =>
          list.current?.scrollToIndex({ index: info.index, viewPosition: 0.3, animated: false }),
        );
      }}
    />
  );
}
