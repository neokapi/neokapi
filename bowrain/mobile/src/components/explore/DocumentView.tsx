// A document read in the app, opened at the text it was asked for. It is read
// as Bowrain web reads it (kapi.passage/v1): each text by its role, a table as a
// table, and what is recorded about a text on the words it is about. The chips
// switch between the document's own language and a translation, and a text with
// no translation in that language reads as its source, muted.
import type { ProjectScope } from "@neokapi/bowrain-client";
import type { PassageMark } from "@neokapi/contract-types";
import { useCallback, useEffect, useMemo, useRef, useState, type ComponentRef } from "react";
import {
  FlatList,
  Pressable,
  ScrollView,
  Text,
  useWindowDimensions,
  View,
  type ListViewToken,
} from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { languageLabel } from "../../lib/feed";
import { useDocument } from "../../lib/passage";
import { documentRows, focusRow, type DocumentRow } from "../../lib/passageRows";
import { notRead } from "../../lib/passageWords";
import { MarkSheet } from "../passage/MarkSheet";
import { TablePiece, useTableFrames } from "../passage/TablePiece";
import { DocumentText, type OpenMarks } from "../passage/UnitText";
import { Chip } from "./parts";
import { useOnline } from "../../lib/online";
import { MoreRows, QueryState } from "../List";
import { ButtonSpinner, MoreSpinner } from "../Spinner";
import { useNoteShown } from "../../lib/shownData";
import { readable } from "../../lib/wide";

/** A row counts as on screen when all of it is. */
const VIEWABLE = { itemVisiblePercentThreshold: 100 };

/** How much of the screen is above the place when the document opens at it. */
const ABOVE = 0.25;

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
  /** Called when the project has no such document. */
  onAbsent?: () => void;
}

export function DocumentView({ initialLocale = "", ...document }: DocumentViewProps) {
  const [locale, setLocale] = useState(initialLocale);
  // Each reading is a list of its own, which opens at the place.
  return <Reading key={locale} {...document} locale={locale} onLocale={setLocale} />;
}

function Reading({
  scope,
  item,
  unit,
  locales,
  locale,
  onLocale,
  onAbsent,
}: Omit<DocumentViewProps, "initialLocale"> & {
  locale: string;
  onLocale: (locale: string) => void;
}) {
  const asked = locale || undefined;
  const read = useDocument(scope, { doc: item, block: unit, edition: asked });
  const { passage, starts, absent } = read;
  useEffect(() => {
    if (absent) onAbsent?.();
  }, [absent, onAbsent]);
  const online = useOnline();
  useNoteShown(read.pages.dataUpdatedAt);
  const rows = useMemo(() => (passage ? documentRows(passage, starts) : []), [passage, starts]);
  const framesOf = useTableFrames(asked !== undefined);
  const frames = framesOf(rows.filter((r) => r.kind === "table"));
  const [marks, setMarks] = useState<readonly PassageMark[] | null>(null);
  const openMarks = useCallback<OpenMarks>((found) => setMarks(found), []);

  const { height } = useWindowDimensions();
  const list = useRef<ComponentRef<typeof FlatList<DocumentRow>>>(null);
  const focus = focusRow(rows);
  const show = (index: number) =>
    // A piece of a table can be higher than the screen, so its top is placed.
    list.current?.scrollToIndex({ index, viewOffset: height * ABOVE, animated: false });

  // The list opens at the place once it first reports what is on screen, and
  // only when the place is not wholly there. A list that fits the screen stays
  // put: a jump there would land under the header, because the list counts
  // offsets from its content's top while the header's inset sits above it.
  const latest = useRef({ focus, show });
  latest.current = { focus, show };
  const placed = useRef(false);
  const onViewable = useRef(({ viewableItems }: { viewableItems: ListViewToken[] }) => {
    if (placed.current) return;
    placed.current = true;
    const { focus: at, show: open } = latest.current;
    if (at >= 0 && !viewableItems.some((v) => v.index === at)) open(at);
  }).current;

  const title = passage?.document.title;
  const unread = passage ? notRead(passage) : [];
  const header = (
    <View className="gap-2 px-4 pt-2 pb-3">
      <View>
        {title && title !== item ? (
          <Text className="text-foreground text-base font-semibold" translate="no">
            {title}
          </Text>
        ) : null}
        <Text className="text-muted-foreground text-sm" numberOfLines={2} translate="no">
          {item}
        </Text>
      </View>
      {locales.length > 0 ? (
        <View className="flex-row flex-wrap gap-2">
          <Chip
            testID="explore-document-source"
            label={t("Source")}
            selected={locale === ""}
            onPress={() => onLocale("")}
          />
          {locales.map((l) => (
            <Chip
              key={l}
              testID={`explore-document-locale-${l}`}
              label={languageLabel(l.split(";")[0], activeLocale())}
              selected={locale === l}
              onPress={() => onLocale(l)}
            />
          ))}
        </View>
      ) : null}
      {read.gone ? (
        <Text testID="explore-document-missing" className="text-foreground text-sm">
          {t("This block is no longer in the document. Here is the document from its start.")}
        </Text>
      ) : null}
      {unread.map((line) => (
        <Text key={line} className="text-muted-foreground text-xs">
          {line}
        </Text>
      ))}
    </View>
  );

  if (!passage) {
    return (
      <ScrollView
        className="bg-background flex-1"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={readable}
      >
        {header}
        {absent ? (
          <Text testID="explore-document-absent" className="text-foreground px-5 text-base">
            {t("This document is not in the project.")}
          </Text>
        ) : (
          <QueryState query={read.pages} shape="document" />
        )}
      </ScrollView>
    );
  }

  return (
    <>
      <FlatList
        ref={list}
        testID="explore-document"
        className="bg-background flex-1"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`pb-10 ${readable}`}
        data={rows}
        keyExtractor={(r) => r.id}
        renderItem={({ item: row }) =>
          row.kind === "before" ? (
            !online ? (
              <MoreRows query={read.pages} />
            ) : read.failedBefore && !read.readingBefore ? (
              <NotLoaded onRetry={read.readBefore} />
            ) : (
              <Before reading={read.readingBefore} onPress={read.readBefore} />
            )
          ) : row.kind === "table" ? (
            <TablePiece
              piece={row}
              frame={frames.get(row.table)!}
              asked={asked}
              onOpenMarks={openMarks}
            />
          ) : (
            <TextRow row={row} asked={asked} onOpenMarks={openMarks} />
          )
        }
        // The rows up to the place are drawn first, so the list can open there.
        initialNumToRender={Math.max(10, focus + 2)}
        // What is on the screen stays there when the texts above it arrive.
        maintainVisibleContentPosition={{
          minIndexForVisible: rows.findIndex((r) => r.kind === "before") + 1,
        }}
        ListHeaderComponent={header}
        ListEmptyComponent={
          <Text className="text-muted-foreground px-5 text-base">The file contains no text.</Text>
        }
        ListFooterComponent={
          read.readingAfter ? (
            <MoreSpinner />
          ) : read.readAfter && !online ? (
            <MoreRows query={read.pages} />
          ) : read.failedAfter ? (
            <NotLoaded onRetry={read.readAfter} />
          ) : undefined
        }
        onEndReached={() => {
          if (!read.readingAfter && !read.failedAfter) read.readAfter?.();
        }}
        onEndReachedThreshold={0.5}
        onViewableItemsChanged={onViewable}
        viewabilityConfig={VIEWABLE}
        // Rows have no fixed height, so a jump past the drawn rows lands near
        // the place first and then on it once the rows around it are measured.
        onScrollToIndexFailed={(info) => {
          list.current?.scrollToOffset({
            offset: info.averageItemLength * info.index,
            animated: false,
          });
          requestAnimationFrame(() => show(info.index));
        }}
      />
      <MarkSheet marks={marks} onClose={() => setMarks(null)} />
    </>
  );
}

/** Stands where the document, or more of it, could not be read. */
function NotLoaded({ onRetry }: { onRetry?: () => void }) {
  return (
    <View testID="explore-document-failed" className="items-start gap-2 px-5 py-3">
      <Text className="text-muted-foreground text-base">
        Could not load this. Check your connection.
      </Text>
      <Pressable accessibilityRole="button" onPress={onRetry}>
        <Text className="text-primary text-base">Try again</Text>
      </Pressable>
    </View>
  );
}

/** The button that reads the texts before the first one. */
function Before({ reading, onPress }: { reading: boolean; onPress?: () => void }) {
  return (
    <Pressable
      testID="explore-document-before"
      accessibilityRole="button"
      accessibilityLabel={t("Show more before")}
      accessibilityState={{ disabled: reading || !onPress, busy: reading }}
      disabled={reading || !onPress}
      onPress={onPress}
      className="mx-4 my-1 min-h-11 items-center justify-center"
    >
      {reading ? (
        <ButtonSpinner />
      ) : (
        <Text className="text-primary text-base">{t("Show more before")}</Text>
      )}
    </Pressable>
  );
}

/** A text outside a table, on a row of its own. */
function TextRow({
  row,
  asked,
  onOpenMarks,
}: {
  row: Extract<DocumentRow, { kind: "text" }>;
  asked: string | undefined;
  onOpenMarks: OpenMarks;
}) {
  const drawn = (
    <View
      testID={row.focus ? "explore-document-focus" : undefined}
      accessibilityState={row.focus ? { selected: true } : undefined}
      className={`mx-4 my-0.5 rounded-lg px-3 py-1.5 ${
        row.focus ? "bg-primary/10 border-primary border-l-4" : ""
      }`}
    >
      <DocumentText text={row} asked={asked} onOpenMarks={onOpenMarks} />
    </View>
  );
  if (!row.others) return drawn;
  return (
    <View className="border-border mt-6 gap-1 border-t pt-3">
      <Text accessibilityRole="header" className="text-muted-foreground px-7 text-xs font-medium">
        {t("Other blocks in this file")}
      </Text>
      {drawn}
    </View>
  );
}
