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
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";
import { useQueryClient } from "@tanstack/react-query";

import { KindIcon } from "../../../../../components/explore/parts";
import { QueryState } from "../../../../../components/List";
import { useAuth } from "../../../../../lib/auth";
import { itemTitle, openNode, refString, subjectQuery } from "../../../../../lib/explore";
import { languageLabel } from "../../../../../lib/feed";
import { pinnedKey, usePinned, usePinnedChanges } from "../../../../../lib/pinned";
import { usePullRefresh } from "../../../../../lib/pullRefresh";
import { routeValue } from "../../../../../lib/routeParams";

/** What each item is called: the node's own answer, read once per item. */
function useItemTitles(scope: ProjectScope, items: PinnedItem[]) {
  const { client } = useAuth();
  const { t } = useTranslation();
  const answers = useQueries({ queries: items.map((it) => subjectQuery(client, scope, it.ref)) });
  return items.map((it, i) => {
    const subject = answers[i]?.data?.subject;
    if (subject && subject.ref.id) {
      return itemTitle(
        { ...subject, ref: { ...subject.ref, kind: it.ref.kind } },
        t("explore.projectDefault"),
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
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const params = useLocalSearchParams<{ ws: string; project: string; cid: string }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const cid = routeValue(params.cid) ?? "";
  const scope = { workspace: ws, project };
  const pinned = usePinned(scope);
  const changes = usePinnedChanges(scope);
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
      message: t("pinned.shareMessage", {
        name: col?.name ?? "",
        link: `bowrain://pinned/${ws}/${project}/${cid}`,
      }),
    });
  const confirmDelete = () =>
    Alert.alert(t("pinned.deleteTitle", { name: col?.name ?? "" }), t("pinned.deleteBody"), [
      { text: t("common.cancel"), style: "cancel" },
      {
        text: t("pinned.delete"),
        style: "destructive",
        onPress: () => changes.remove.mutate(cid, { onSuccess: () => router.back() }),
      },
    ]);
  const saveName = () => {
    const n = (renaming ?? "").trim();
    if (!n) return;
    changes.rename.mutate({ id: cid, name: n }, { onSuccess: () => setRenaming(null) });
  };

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: t("pinned.collection") }} />
      <ScrollView
        testID="pinned-collection"
        contentInsetAdjustmentBehavior="automatic"
        keyboardShouldPersistTaps="handled"
        contentContainerClassName="gap-4 pt-2 pb-10"
        refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
      >
        {!col ? (
          <QueryState query={pinned} empty={pinned.isSuccess && t("pinned.gone")} />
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
                    accessibilityLabel={t("pinned.rename")}
                    className="bg-card border-border text-foreground min-h-11 flex-1 rounded-xl border px-3 text-lg"
                  />
                  <Pressable
                    testID="pinned-rename-save"
                    accessibilityRole="button"
                    onPress={saveName}
                    className="bg-primary min-h-11 justify-center rounded-full px-4 active:opacity-80"
                  >
                    <Text className="text-primary-foreground text-base font-semibold">
                      {t("pinned.save")}
                    </Text>
                  </Pressable>
                </View>
              ) : (
                <Text accessibilityRole="header" className="text-foreground text-2xl font-semibold">
                  {col.name}
                </Text>
              )}
              <Text className="text-muted-foreground text-sm">
                {[
                  t("pinned.items", { count: items.length }),
                  col.updated_at && new Date(col.updated_at).toLocaleDateString(i18n.language),
                  t("pinned.team"),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </Text>
            </View>
            <ScrollView
              horizontal
              showsHorizontalScrollIndicator={false}
              contentContainerClassName="gap-2 px-4"
            >
              <Action
                testID="pinned-batch"
                icon="albums-outline"
                label={t("pinned.batch")}
                disabled={!batchable}
                hint={batchable ? t("pinned.batchHint") : t("pinned.batchNeedsBlocks")}
                onPress={() => setBatchOpen((v) => !v)}
              />
              <Action
                testID="pinned-preview"
                icon="analytics-outline"
                label={t("pinned.previewChange")}
                disabled={!hasTerm}
                hint={hasTerm ? undefined : t("pinned.previewNeedsTerm")}
                onPress={() =>
                  router.push({
                    pathname: "/pinned/[ws]/[project]/preview",
                    params: { ws, project, cid },
                  })
                }
              />
              <Action
                testID="pinned-share"
                icon="share-outline"
                label={t("pinned.share")}
                onPress={share}
              />
              <Action
                testID="pinned-rename"
                icon="create-outline"
                label={t("pinned.rename")}
                onPress={() => setRenaming(col.name)}
              />
              <Action
                testID="pinned-delete"
                icon="trash-outline"
                label={t("pinned.delete")}
                onPress={confirmDelete}
              />
            </ScrollView>
            {batchOpen && batchable ? (
              <View
                testID="pinned-batch-languages"
                className="bg-card mx-4 overflow-hidden rounded-2xl"
              >
                {batch.data ? (
                  <>
                    <Text className="text-muted-foreground px-4 pt-3 text-sm">
                      {batch.data.scope.capped
                        ? t("pinned.batchBlocksCapped", { count: batch.data.scope.blocks })
                        : t("pinned.batchBlocks", { count: batch.data.scope.blocks })}
                    </Text>
                    {batch.data.languages.length === 0 ? (
                      <Text className="text-muted-foreground px-4 py-3 text-base">
                        {t("pinned.batchNoLanguages")}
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
                            {languageLabel(l.locale, i18n.language)}
                          </Text>
                          <Text className="text-muted-foreground text-sm">
                            {t("pinned.batchWaiting", { count: l.waiting })}
                          </Text>
                          <Ionicons name="chevron-forward" size={18} color={muted} />
                        </Pressable>
                      ))
                    )}
                  </>
                ) : (
                  <QueryState query={batch} />
                )}
              </View>
            ) : null}
            {refused ? (
              <Text testID="pinned-refused" className="text-reject px-5 text-sm">
                {t("pinned.refused")}
              </Text>
            ) : changes.rename.isError || changes.remove.isError || changes.unpin.isError ? (
              <Text className="text-reject px-5 text-sm">{t("pinned.failed")}</Text>
            ) : null}
            {items.length === 0 ? (
              <Text className="text-muted-foreground px-5 text-base">{t("pinned.emptyBody")}</Text>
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
                          {t(`explore.kind.${it.ref.kind}`)}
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
                      accessibilityLabel={t("pinned.unpin")}
                      onPress={() => changes.unpin.mutate({ id: cid, ref: it.ref })}
                      className="size-14 items-center justify-center active:opacity-70"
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
