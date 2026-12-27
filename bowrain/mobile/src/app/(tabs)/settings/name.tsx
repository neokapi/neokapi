// The name the person shows under, on their feed entries and their reviews.
// Left empty, Bowrain shows their handle instead.
import { router } from "expo-router";
import { useState } from "react";
import { Pressable, Text, TextInput, View } from "react-native";

import { useProfile, useSetName } from "../../../lib/profile";
import { useOnline } from "../../../lib/online";
import { OnlineOnly } from "../../../components/OnlineOnly";

/** The longest name the server takes, in characters. */
const MAX_NAME = 80;

export default function Name() {
  const profile = useProfile();
  const setName = useSetName();
  const online = useOnline();
  const [value, setValue] = useState(profile.ownName ?? "");

  const save = () => {
    if (!online) return;
    setName.mutate(value.trim(), { onSuccess: () => router.back() });
  };

  return (
    <View className="bg-background flex-1 gap-3 px-4 pt-6">
      <TextInput
        testID="account-name-input"
        accessibilityLabel="Name"
        className="bg-card border-border text-foreground rounded-xl border p-4 text-base"
        value={value}
        onChangeText={setValue}
        placeholder={profile.name}
        maxLength={MAX_NAME}
        autoCapitalize="words"
        autoComplete="name"
        textContentType="name"
        autoFocus
        returnKeyType="done"
        onSubmitEditing={save}
      />
      <Text className="text-muted-foreground px-2 text-sm">
        Your name shows on your activity and your reviews. Left empty, your handle shows instead.
      </Text>
      {setName.isError ? (
        <Text testID="account-name-error" className="text-corrective px-2 text-sm">
          The name could not be saved. Try again.
        </Text>
      ) : null}
      <OnlineOnly className="min-h-14 rounded-2xl">
        <Pressable
          testID="account-name-save"
          accessibilityRole="button"
          disabled={setName.isPending}
          onPress={save}
          className="bg-primary items-center rounded-2xl py-4 active:opacity-80 disabled:opacity-50"
        >
          <Text className="text-primary-foreground text-base font-semibold">Save</Text>
        </Pressable>
      </OnlineOnly>
    </View>
  );
}
