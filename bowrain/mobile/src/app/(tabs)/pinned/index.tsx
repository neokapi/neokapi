// The Pinned tab: the team's pinned collections in the project the person
// last opened, shared with Activity and Explore. Each card names the
// collection, counts its items by kind, and opens it. A field at the end
// starts a new, empty collection; a node is pinned from its page.
import type { PinnedCollection, ShelfKind } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { router } from "expo-router";
import { useState } from "react";
import { Pressable, RefreshControl, ScrollView, Text, TextInput, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { KindIcon } from "../../../components/explore/parts";
import { QueryState } from "../../../components/List";
import { ProjectButton } from "../../../components/ProjectPicker";
import { pinnedKey, usePinned, usePinnedChanges } from "../../../lib/pinned";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { useRecentProject, type RecentProject } from "../../../lib/recentProject";
import { useQueryClient } from "@tanstack/react-query";

function openPicker() {
  router.push("/pinned/pick");
}

/** A collection's items counted by kind, most first. */
function kindsOf(c: PinnedCollection): { kind: ShelfKind; count: number }[] {
  const by = new Map<ShelfKind, number>();
  for (const it of c.items) by.set(it.ref.kind, (by.get(it.ref.kind) ?? 0) + 1);
  return [...by.entries()]
    .map(([kind, count]) => ({ kind, count }))
    .sort((a, b) => b.count - a.count);
}

function CollectionCard({ c, recent }: { c: PinnedCollection; recent: RecentProject }) {
  const { t, i18n } = useTranslation();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const kinds = kindsOf(c);
  const updated = c.updated_at ? new Date(c.updated_at).toLocaleDateString(i18n.language) : "";
  return (
    <Pressable
      testID={`pinned-collection-${c.id}`}
      accessibilityRole="button"
      onPress={() =>
        router.push({
          pathname: "/pinned/[ws]/[project]/[cid]",
          params: { ws: recent.ws, project: recent.project, cid: c.id },
        })
      }
      className="bg-card border-border mx-4 min-h-20 gap-2 rounded-2xl border p-4 active:opacity-70"
    >
      <View className="flex-row items-center gap-2">
        <Text className="text-foreground flex-1 text-lg font-semibold" numberOfLines={2}>
          {c.name}
        </Text>
        <Ionicons name="chevron-forward" size={18} color={muted} />
      </View>
      <View className="flex-row flex-wrap items-center gap-x-3 gap-y-1">
        {kinds.length === 0 ? (
          <Text className="text-muted-foreground text-sm">{t("pinned.empty")}</Text>
        ) : (
          kinds.map((k) => (
            <View key={k.kind} className="flex-row items-center gap-1">
              <KindIcon kind={k.kind} size={14} />
              <Text className="text-muted-foreground text-sm tabular-nums">{k.count}</Text>
            </View>
          ))
        )}
        {updated ? <Text className="text-muted-foreground text-sm">· {updated}</Text> : null}
      </View>
    </Pressable>
  );
}

function NewCollection({ recent }: { recent: RecentProject }) {
  const { t } = useTranslation();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const changes = usePinnedChanges({ workspace: recent.ws, project: recent.project });
  const [name, setName] = useState("");
  const create = () => {
    const n = name.trim();
    if (!n) return;
    changes.create.mutate({ name: n }, { onSuccess: () => setName("") });
  };
  return (
    <View className="gap-2 px-4">
      <View className="flex-row items-center gap-2">
        <TextInput
          testID="pinned-new-name"
          value={name}
          onChangeText={setName}
          placeholder={t("pinned.namePlaceholder")}
          placeholderTextColor={muted}
          accessibilityLabel={t("pinned.newCollection")}
          returnKeyType="done"
          onSubmitEditing={create}
          className="bg-card border-border text-foreground min-h-11 flex-1 rounded-xl border px-3 text-base"
        />
        <Pressable
          testID="pinned-new-create"
          accessibilityRole="button"
          disabled={!name.trim() || changes.create.isPending}
          onPress={create}
          className={`bg-primary min-h-11 justify-center rounded-full px-4 active:opacity-80 ${
            !name.trim() ? "opacity-40" : ""
          }`}
        >
          <Text className="text-primary-foreground text-base font-semibold">
            {t("pinned.create")}
          </Text>
        </Pressable>
      </View>
      {changes.create.isError ? (
        <Text className="text-reject px-2 text-sm">{t("pinned.failed")}</Text>
      ) : null}
    </View>
  );
}

function Collections({ recent }: { recent: RecentProject }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const scope = { workspace: recent.ws, project: recent.project };
  const pinned = usePinned(scope);
  const pull = usePullRefresh(() => qc.invalidateQueries({ queryKey: pinnedKey(scope) }));
  const list = [...(pinned.data ?? [])].sort((a, b) =>
    (b.updated_at ?? "").localeCompare(a.updated_at ?? ""),
  );
  return (
    <ScrollView
      testID="pinned-list"
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerClassName="gap-3 pb-10"
      refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
    >
      <ProjectButton
        testID="pinned-project"
        name={recent.name ?? recent.project}
        hint={t("pinned.pickHint")}
        onPress={openPicker}
      />
      {pinned.data ? (
        list.length === 0 ? (
          <View className="gap-1 px-5 py-4">
            <Text className="text-foreground text-base font-semibold">{t("pinned.none")}</Text>
            <Text className="text-muted-foreground text-base">{t("pinned.noneBody")}</Text>
          </View>
        ) : (
          list.map((c) => <CollectionCard key={c.id} c={c} recent={recent} />)
        )
      ) : (
        <QueryState query={pinned} />
      )}
      <Text className="text-muted-foreground px-6 pt-2 text-sm uppercase">
        {t("pinned.newCollection")}
      </Text>
      <NewCollection recent={recent} />
    </ScrollView>
  );
}

function NoProject() {
  const { t } = useTranslation();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  return (
    <View className="items-center gap-3 px-8 pt-24">
      <Ionicons name="pin-outline" size={44} color={muted} />
      <Text className="text-foreground text-center text-lg font-semibold">
        {t("activity.noProject")}
      </Text>
      <Pressable
        testID="pinned-pick"
        accessibilityRole="button"
        onPress={openPicker}
        className="bg-primary mt-2 min-h-11 justify-center rounded-full px-5 active:opacity-80"
      >
        <Text className="text-primary-foreground text-base font-semibold">
          {t("activity.pick")}
        </Text>
      </Pressable>
    </View>
  );
}

export default function Pinned() {
  const recent = useRecentProject();
  return (
    <View collapsable={false} className="bg-background flex-1">
      {recent ? (
        <Collections key={`${recent.ws}/${recent.project}`} recent={recent} />
      ) : (
        <NoProject />
      )}
    </View>
  );
}
