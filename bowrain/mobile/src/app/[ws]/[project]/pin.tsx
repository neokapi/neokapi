// The sheet that pins a node: the project's collections, each a toggle that
// pins the node to it or unpins it, and a field that starts a new collection
// with the node in it. Every collection is the team's, so a pin shows for
// everyone in the project.
import Ionicons from "@expo/vector-icons/Ionicons";
import { useLocalSearchParams } from "expo-router";
import { useState } from "react";
import { Pressable, ScrollView, Text, TextInput, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { parseRef, refString } from "../../../lib/explore";
import { usePinned, usePinnedChanges } from "../../../lib/pinned";
import { routeValue } from "../../../lib/routeParams";
import { QueryState } from "../../../components/List";
import { OnlineOnly } from "../../../components/OnlineOnly";
import { useOnline } from "../../../lib/online";
import { useReadState } from "../../../lib/readState";

export default function PinSheet() {
  const [muted, primary] = useCSSVariable(["--color-muted-foreground", "--color-primary"]).map(
    String,
  );
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    ref: string;
    label?: string;
  }>();
  const scope = {
    workspace: routeValue(params.ws) ?? "",
    project: routeValue(params.project) ?? "",
  };
  const parsed = parseRef(routeValue(params.ref));
  const subject = parsed ? { ...parsed, label: routeValue(params.label) } : undefined;
  const pinned = usePinned(scope);
  const changes = usePinnedChanges(scope);
  const read = useReadState(pinned);
  const online = useOnline();
  const [name, setName] = useState("");
  const busy = changes.pin.isPending || changes.unpin.isPending || changes.create.isPending;
  const failed = changes.pin.isError || changes.unpin.isError || changes.create.isError;
  const want = subject ? refString(subject) : "";

  const create = () => {
    const n = name.trim();
    if (!n || !subject) return;
    changes.create.mutate({ name: n, refs: [subject] }, { onSuccess: () => setName("") });
  };

  return (
    <ScrollView
      testID="pin-sheet"
      className="bg-background flex-1"
      keyboardShouldPersistTaps="handled"
      contentContainerClassName="gap-4 pt-6 pb-10"
    >
      <View className="gap-1 px-6">
        <Text accessibilityRole="header" className="text-foreground text-xl font-semibold">
          Pin to a collection
        </Text>
        {subject?.label ? (
          <Text translate="no" className="text-muted-foreground text-base" numberOfLines={2}>
            {subject.label}
          </Text>
        ) : null}
      </View>
      {read !== "ready" ? (
        <View className="px-6">
          <QueryState query={pinned} size="inline" />
        </View>
      ) : (pinned.data ?? []).length > 0 ? (
        <View className="bg-card mx-4 overflow-hidden rounded-2xl">
          {(pinned.data ?? []).map((c, i) => {
            const on = c.items.some((it) => refString(it.ref) === want);
            return (
              <Pressable
                key={c.id}
                testID={`pin-collection-${c.id}`}
                accessibilityRole="switch"
                accessibilityState={{ checked: on, disabled: busy || !online }}
                disabled={busy || !online || !subject}
                onPress={() =>
                  subject && (on ? changes.unpin : changes.pin).mutate({ id: c.id, ref: subject })
                }
                className={`min-h-14 flex-row items-center gap-3 px-4 py-3 active:opacity-70 ${
                  i > 0 ? "border-border border-t" : ""
                }`}
              >
                <Ionicons
                  name={on ? "checkmark-circle" : "ellipse-outline"}
                  size={22}
                  color={on ? primary : muted}
                />
                <View className="min-w-0 flex-1">
                  <Text className="text-foreground text-base" numberOfLines={1}>
                    {c.name}
                  </Text>
                  <Text className="text-muted-foreground text-sm">
                    {t("{count, plural, one {{count} item} other {{count} items}}", {
                      count: c.items.length,
                    })}
                  </Text>
                </View>
              </Pressable>
            );
          })}
        </View>
      ) : null}
      <View className="gap-2 px-4">
        <Text className="text-muted-foreground px-2 text-sm uppercase">New collection</Text>
        <OnlineOnly>
          <View className="flex-row items-center gap-2">
            <TextInput
              testID="pin-new-name"
              value={name}
              onChangeText={setName}
              placeholder="Collection name"
              placeholderTextColor={muted}
              accessibilityLabel="New collection"
              returnKeyType="done"
              onSubmitEditing={create}
              className="bg-card border-border text-foreground min-h-11 flex-1 rounded-xl border px-3 text-base"
            />
            <Pressable
              testID="pin-new-create"
              accessibilityRole="button"
              disabled={!name.trim() || busy}
              onPress={create}
              className={`bg-primary min-h-11 justify-center rounded-full px-4 active:opacity-80 ${
                !name.trim() || busy ? "opacity-40" : ""
              }`}
            >
              <Text className="text-primary-foreground text-base font-semibold">Create</Text>
            </Pressable>
          </View>
        </OnlineOnly>
        {failed ? (
          <Text className="text-reject px-2 text-sm">That did not go through. Try again.</Text>
        ) : (
          <Text className="text-muted-foreground px-2 text-sm">
            Everyone in the project sees the collections.
          </Text>
        )}
      </View>
    </ScrollView>
  );
}
