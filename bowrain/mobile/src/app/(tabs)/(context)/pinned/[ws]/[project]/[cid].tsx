// One pinned collection: its name, what to do with it, and its items. Each
// item opens its page in Explore and can be unpinned. Preview a change asks
// what replacing a pinned term would make stale. Share sends the
// collection's link; every collection is already the team's, so sharing is
// only telling someone where it is. Rename and delete are the creator's or a
// project manager's: the server refuses anyone else, and the screen says so.
// Start a review batch lists each language the person reviews, with what
// waits among the collection's blocks (GET …/context/pinned/:cid/review); a
// language opens the deck on those blocks.
import type { PinnedItem, ProjectScope, RelationSubject } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueries, useQuery } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useState } from "react";
import {
  Alert,
  Pressable,
  RefreshControl,
  ScrollView,
  Share,
  Text,
  TextInput,
  View,
} from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { kindLabel } from "../../../../../../lib/labels";
import { useCSSVariable } from "uniwind";
import { useQueryClient } from "@tanstack/react-query";

import { KindIcon } from "../../../../../../components/explore/parts";
import { QueryState } from "../../../../../../components/List";
import { useAuth } from "../../../../../../lib/auth";
import { itemTitle, openNode, refString, subjectQuery } from "../../../../../../lib/explore";
import { languageLabel } from "../../../../../../lib/feed";
import { pinnedKey, usePinned, usePinnedChanges } from "../../../../../../lib/pinned";
import { usePullRefresh } from "../../../../../../lib/pullRefresh";
import { routeValue } from "../../../../../../lib/routeParams";
import { ownErrorText } from "../../../../../../lib/serverError";
import { useOnline } from "../../../../../../lib/online";
import { OnlineOnly } from "../../../../../../components/OnlineOnly";
import { useNoteShown } from "../../../../../../lib/shownData";
import { readable } from "../../../../../../lib/wide";

/** What each item is called: the node's own answer, read once per item. */
function useItemTitles(scope: ProjectScope, items: PinnedItem[]) {
  const { client } = useAuth();
  const answers = useQueries({ queries: items.map((it) => subjectQuery(client, scope, it.ref)) });
  return items.map((it, i) => {
    const subject = answers[i]?.data?.subject;
    if (subject && subject.ref.id) {
      return itemTitle(
        { ...subject, ref: { ...subject.ref, kind: it.ref.kind } },
        t("Project default"),
      );
    }
    return it.ref.label || it.ref.id;
  });
}

function Action({
  label,
  icon,
  onPress,
  disabled,
  hint,
  testID,
}: {
  label: string;
  icon: React.ComponentProps<typeof Ionicons>["name"];
  onPress?: () => void;
  disabled?: boolean;
  hint?: string;
  testID: string;
}) {
  const primary = String(useCSSVariable("--color-primary"));
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityHint={hint}
      accessibilityState={{ disabled: !!disabled }}
      disabled={disabled}
      onPress={onPress}
      className={`bg-card border-border min-h-11 flex-row items-center gap-1.5 rounded-full border px-3.5 active:opacity-70 ${
        disabled ? "opacity-40" : ""
      }`}
    >
      <Ionicons name={icon} size={16} color={primary} />
      <Text className="text-primary text-sm font-semibold">{label}</Text>
    </Pressable>
  );
}

export default function PinnedCollectionScreen() {
  const qc = useQueryClient();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const params = useLocalSearchParams<{ ws: string; project: string; cid: string }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const cid = routeValue(params.cid) ?? "";
  const scope = { workspace: ws, project };
  const pinned = usePinned(scope);
  useNoteShown(pinned.dataUpdatedAt);
  const changes = usePinnedChanges(scope);
  const online = useOnline();
  const col = pinned.data?.find((c) => c.id === cid);
  const items = col?.items ?? [];
  const titles = useItemTitles(scope, items);
  const [renaming, setRenaming] = useState<string | null>(null);
  const pull = usePullRefresh(() => qc.invalidateQueries({ queryKey: pinnedKey(scope) }));
  const refused =
    (changes.rename.error as { status?: number } | null)?.status === 403 ||
    (changes.remove.error as { status?: number } | null)?.status === 403;
  const hasTerm = items.some((it) => it.ref.kind === "concept");
  const { client } = useAuth();
  const batchable = items.some((it) => it.ref.kind === "block" || it.ref.kind === "concept");
  const [batchOpen, setBatchOpen] = useState(false);
  const batch = useQuery({
    queryKey: ["pinned-review", ws, project, cid, items.length],
    queryFn: ({ signal }) => client.with({ signal }).pinnedReview(scope, cid),
    enabled: batchOpen && batchable,
  });

  const open = (ref: RelationSubject) => openNode(ws, project, ref);
  const share = () =>
    void Share.share({
      message: t("{name}: {link}", {
        name: col?.name ?? "",
        link: `bowrain://pinned/${ws}/${project}/${cid}`,
      }),
    });
  const confirmDelete = () =>
    Alert.alert(
      t("Delete {name}?", { name: col?.name ?? "" }),
      t("The collection goes for everyone in the project. The pinned things stay where they are."),
      [
        { text: t("Cancel"), style: "cancel" },
        {
          text: t("Delete"),
          style: "destructive",
          onPress: () => changes.remove.mutate(cid, { onSuccess: () => router.back() }),
        },
      ],
    );
  const saveName = () => {
    const n = (renaming ?? "").trim();
    if (!n || !online) return;
    changes.rename.mutate({ id: cid, name: n }, { onSuccess: () => setRenaming(null) });
  };

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: t("Collection") }} />
      <ScrollView
        testID="pinned-collection"
        contentInsetAdjustmentBehavior="automatic"
        keyboardShouldPersistTaps="handled"
        contentContainerClassName={`gap-4 pt-2 pb-10 ${readable}`}
        refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
      >
        {!col ? (
          <QueryState
            query={pinned}
            shape="detail"
            empty={t("This collection is no longer there")}
          />
        ) : (
          <>
            <View className="gap-2 px-5">
              {renaming !== null ? (
                <View className="flex-row items-center gap-2">
                  <TextInput
                    testID="pinned-rename-input"
                    value={renaming}
                    onChangeText={setRenaming}
                    autoFocus
                    returnKeyType="done"
                    onSubmitEditing={saveName}
                    accessibilityLabel="Rename"
                    className="bg-card border-border text-foreground min-h-11 flex-1 rounded-xl border px-3 text-lg"
                  />
                  <Pressable
                    testID="pinned-rename-save"
                    accessibilityRole="button"
                    disabled={!online}
                    onPress={saveName}
                    className={`bg-primary min-h-11 justify-center rounded-full px-4 active:opacity-80 ${online ? "" : "opacity-40"}`}
                  >
                    <Text className="text-primary-foreground text-base font-semibold">Save</Text>
                  </Pressable>
                </View>
              ) : (
                <Text accessibilityRole="header" className="text-foreground text-2xl font-semibold">
                  {col.name}
                </Text>
              )}
              <Text className="text-muted-foreground text-sm">
                {[
                  t("{count, plural, one {{count} item} other {{count} items}}", {
                    count: items.length,
                  }),
                  col.updated_at && new Date(col.updated_at).toLocaleDateString(activeLocale()),
                  t("Shared with the team"),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </Text>
            </View>
            <OnlineOnly className="mx-4 min-h-11">
              <ScrollView
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerClassName="gap-2 px-4"
              >
                <Action
                  testID="pinned-batch"
                  icon="albums-outline"
                  label="Start a review batch"
                  disabled={!batchable}
                  hint={
                    batchable
                      ? t("Lists your languages with what waits for review among these blocks")
                      : t("Pin a block or a term first: a review batch is made of blocks")
                  }
                  onPress={() => setBatchOpen((v) => !v)}
                />
                <Action
                  testID="pinned-preview"
                  icon="analytics-outline"
                  label="Preview a change"
                  disabled={!hasTerm}
                  hint={hasTerm ? undefined : t("Pin a term to preview a change to it")}
                  onPress={() =>
                    router.push({
                      pathname: "/pinned/[ws]/[project]/preview",
                      params: { ws, project, cid },
                    })
                  }
                />
                <Action testID="pinned-share" icon="share-outline" label="Share" onPress={share} />
                <Action
                  testID="pinned-rename"
                  icon="create-outline"
                  label="Rename"
                  onPress={() => setRenaming(col.name)}
                />
                <Action
                  testID="pinned-delete"
                  icon="trash-outline"
                  label="Delete"
                  onPress={confirmDelete}
                />
              </ScrollView>
            </OnlineOnly>
            {batchOpen && batchable ? (
              <View
                testID="pinned-batch-languages"
                className="bg-card mx-4 overflow-hidden rounded-2xl"
              >
                {batch.data ? (
                  <>
                    <Text className="text-muted-foreground px-4 pt-3 text-sm">
                      {batch.data.scope.capped
                        ? t(
                            "{count, plural, one {At least {count} block in the batch} other {At least {count} blocks in the batch}}",
                            { count: batch.data.scope.blocks },
                          )
                        : t(
                            "{count, plural, one {{count} block in the batch} other {{count} blocks in the batch}}",
                            { count: batch.data.scope.blocks },
                          )}
                    </Text>
                    {batch.data.languages.length === 0 ? (
                      <Text className="text-muted-foreground px-4 py-3 text-base">
                        You review no language in this project
                      </Text>
                    ) : (
                      batch.data.languages.map((l, i) => (
                        <Pressable
                          key={l.locale}
                          testID={`pinned-batch-${l.locale}`}
                          accessibilityRole="button"
                          disabled={l.waiting === 0}
                          onPress={() =>
                            router.push({
                              pathname: "/[ws]/[project]/[locale]",
                              params: {
                                ws,
                                project,
                                locale: l.locale,
                                pinned: cid,
                                pinnedName: col?.name ?? "",
                              },
                            })
                          }
                          className={`min-h-12 flex-row items-center gap-3 px-4 py-3 active:opacity-70 ${
                            i > 0 ? "border-border border-t" : ""
                          } ${l.waiting === 0 ? "opacity-50" : ""}`}
                        >
                          <Text className="text-foreground flex-1 text-base">
                            {languageLabel(l.locale, activeLocale())}
                          </Text>
                          <Text className="text-muted-foreground text-sm">
                            {t("{count, plural, one {{count} waiting} other {{count} waiting}}", {
                              count: l.waiting,
                            })}
                          </Text>
                          <Ionicons name="chevron-forward" size={18} color={muted} />
                        </Pressable>
                      ))
                    )}
                  </>
                ) : (
                  <View className="py-3">
                    <QueryState query={batch} shape="lines" size="section" />
                  </View>
                )}
              </View>
            ) : null}
            {refused ? (
              <Text testID="pinned-refused" className="text-reject px-5 text-sm">
                {ownErrorText(changes.rename.error ?? changes.remove.error) ??
                  t("Only the collection's creator or a project manager can rename or delete it")}
              </Text>
            ) : changes.rename.isError || changes.remove.isError || changes.unpin.isError ? (
              <Text className="text-reject px-5 text-sm">That did not go through. Try again.</Text>
            ) : null}
            {items.length === 0 ? (
              <Text className="text-muted-foreground px-5 text-base">
                Pin a block, a term or a feed item from its page.
              </Text>
            ) : (
              <View className="bg-card mx-4 overflow-hidden rounded-2xl">
                {items.map((it, i) => (
                  <View
                    key={refString(it.ref)}
                    className={`min-h-14 flex-row items-center gap-3 pl-4 ${i > 0 ? "border-border border-t" : ""}`}
                  >
                    <Pressable
                      testID={`pinned-item-${it.ref.kind}`}
                      accessibilityRole="button"
                      onPress={() => open({ ...it.ref, label: titles[i] })}
                      className="min-h-14 flex-1 flex-row items-center gap-3 py-3 active:opacity-70"
                    >
                      <KindIcon kind={it.ref.kind} />
                      <View className="min-w-0 flex-1">
                        <Text className="text-muted-foreground text-xs uppercase">
                          {kindLabel(it.ref.kind)}
                        </Text>
                        <Text className="text-foreground text-base" numberOfLines={2}>
                          {titles[i]}
                        </Text>
                        {it.note ? (
                          <Text className="text-muted-foreground text-sm" numberOfLines={2}>
                            {it.note}
                          </Text>
                        ) : null}
                      </View>
                    </Pressable>
                    <Pressable
                      testID={`pinned-unpin-${i}`}
                      accessibilityRole="button"
                      accessibilityLabel="Unpin"
                      accessibilityState={{ disabled: !online }}
                      disabled={!online}
                      onPress={() => changes.unpin.mutate({ id: cid, ref: it.ref })}
                      className={`size-14 items-center justify-center active:opacity-70 ${online ? "" : "opacity-40"}`}
                    >
                      <Ionicons name="close-circle-outline" size={22} color={muted} />
                    </Pressable>
                  </View>
                ))}
              </View>
            )}
          </>
        )}
      </ScrollView>
    </View>
  );
}
