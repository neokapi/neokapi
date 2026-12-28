// A project's files by name, read a page at a time as the list scrolls. Each
// row names the file and the folder it sits in, and opens it. A project with
// more than one collection has a row of them above the files, and choosing one
// lists its files alone.
import type { DocumentCollection, ProjectDocument } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { memo, useCallback, useMemo, useState, type ReactElement } from "react";
import { FlatList, Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { documentName, documentsOf, openDocument, useDocuments } from "../../lib/documents";
import { useOpensOn } from "../../lib/lastOpened";
import { useOpened } from "../../lib/parts";
import { usePullRefresh } from "../../lib/pullRefresh";
import type { RecentProject } from "../../lib/recentProject";
import { Chip } from "../explore/parts";
import { EmptyState } from "../home/parts";
import { MoreRows, QueryState } from "../List";
import { useOpenBeside, useOpenDetail } from "../Pane";
import { useReadState } from "../../lib/readState";

const DocumentRow = memo(function DocumentRow({
  doc,
  base,
  open,
  onOpen,
}: {
  doc: ProjectDocument;
  base: string;
  /** Its text is open beside the list. */
  open: boolean;
  onOpen: (doc: ProjectDocument) => void;
}) {
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const { name, folder } = documentName(doc.path, base);
  return (
    <Pressable
      testID={`document-${doc.id}`}
      accessibilityRole="button"
      accessibilityLabel={[name, folder].filter(Boolean).join(", ")}
      accessibilityState={{ selected: open }}
      onPress={() => onOpen(doc)}
      className={`border-border min-h-14 flex-row items-center gap-3 border-b px-4 py-3 active:opacity-70 ${open ? "bg-primary/10" : "bg-card"}`}
    >
      <Ionicons name="document-text-outline" size={20} color={muted} />
      <View className="min-w-0 flex-1 gap-0.5">
        <Text translate="no" className="text-foreground text-base font-medium" numberOfLines={2}>
          {name}
        </Text>
        {folder ? (
          <Text translate="no" className="text-muted-foreground text-sm" numberOfLines={1}>
            {folder}
          </Text>
        ) : null}
      </View>
      <Ionicons name="chevron-forward" size={18} color={muted} />
    </Pressable>
  );
});

/** The collections as chips; `selected` undefined is every file. */
function Collections({
  collections,
  selected,
  onSelect,
}: {
  collections: DocumentCollection[];
  selected: string | undefined;
  onSelect: (id: string | undefined) => void;
}) {
  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator={false}
      contentContainerClassName="gap-2 px-4"
      testID="document-collections"
    >
      <Chip
        testID="document-collection-all"
        label={t("All")}
        selected={selected === undefined}
        onPress={() => onSelect(undefined)}
      />
      {collections.map((c) => (
        <Chip
          key={c.id}
          testID={`document-collection-${c.id || "none"}`}
          label={c.id === "" ? t("Not in a collection") : c.name}
          selected={selected === c.id}
          onPress={() => onSelect(c.id)}
        />
      ))}
    </ScrollView>
  );
}

export function DocumentList({
  recent,
  header,
}: {
  recent: RecentProject;
  /** Drawn above the files, inside what scrolls. */
  header?: ReactElement;
}) {
  const { ws, project } = recent;
  const [collection, setCollection] = useState<string>();
  // The first read computes the project's figures on the server, so it waits
  // until the person comes here.
  const opened = useOpened();
  const files = useDocuments({ workspace: ws, project }, collection, opened);
  const read = useReadState(files);
  const { refetch, hasNextPage, isFetchingNextPage, fetchNextPage } = files;
  const pull = usePullRefresh(refetch);
  const pages = files.data?.pages;
  const documents = useMemo(() => documentsOf(pages), [pages]);
  const last = pages?.[pages.length - 1];
  const base = last?.base ?? "";
  // The collections stay while another one's files load.
  const [collections, setCollections] = useState<DocumentCollection[]>([]);
  if (last && last.collections !== collections) setCollections(last.collections);

  const openDetail = useOpenDetail();
  const openItem = useOpenBeside("item", project, useOpensOn("content", recent)?.item);
  const open = useCallback(
    (doc: ProjectDocument) =>
      openDetail(() => openDocument(ws, project, doc), doc.item === openItem),
    [openDetail, ws, project, openItem],
  );
  const renderItem = useCallback(
    ({ item }: { item: ProjectDocument }) => (
      <DocumentRow doc={item} base={base} open={item.item === openItem} onOpen={open} />
    ),
    [base, open, openItem],
  );
  return (
    <FlatList
      testID="document-list"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName="pb-8"
      data={documents}
      keyExtractor={(d) => d.id}
      renderItem={renderItem}
      refreshing={pull.refreshing}
      onRefresh={pull.onRefresh}
      onEndReached={() => {
        if (hasNextPage && !isFetchingNextPage) void fetchNextPage();
      }}
      onEndReachedThreshold={0.5}
      ListHeaderComponent={
        <>
          {header}
          {collections.length > 1 ? (
            <View className="pb-4">
              <Collections
                collections={collections}
                selected={collection}
                onSelect={setCollection}
              />
            </View>
          ) : null}
          {last && documents.length > 0 ? (
            <Text
              testID="document-total"
              className="text-muted-foreground px-5 pb-2 text-sm tabular-nums"
            >
              {t("{count, plural, one {1 document} other {{count, number} documents}}", {
                count: last.total,
              })}
            </Text>
          ) : null}
        </>
      }
      ListEmptyComponent={
        read === "ready" ? (
          <EmptyState icon="document-text-outline" title={t("No documents yet")} />
        ) : (
          <QueryState query={files} shape="rows" />
        )
      }
      ListFooterComponent={<MoreRows query={files} />}
    />
  );
}
