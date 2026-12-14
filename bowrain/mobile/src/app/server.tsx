// The server sheet, opened from the cog on the sign-in screen and from the
// account screen. A choice of rows: Bowrain Cloud, the local stack
// (development builds only), or a server the person types in. The choice is
// the server the next sign-in uses; a signed-in session stays on its own. A
// fixed row applies at once and closes the sheet; the custom row reveals the
// address field and its confirm button. The sheet's content scrolls, so every
// option and the field stay reachable at the largest text sizes.
import Ionicons from "@expo/vector-icons/Ionicons";
import {
  cloudServerUrl,
  localServerUrl,
  normalizeServerUrl,
  optionServer,
  serverHost,
  serverOption,
  type ServerOption,
} from "@neokapi/bowrain-client";
import { router } from "expo-router";
import { useState } from "react";
import { Platform, Pressable, ScrollView, Text, TextInput, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { useAuth } from "../lib/auth";
import { setServerChoice, useServerChoice } from "../lib/serverChoice";

// An address, so the field shows it as it is in every language.
const EXAMPLE_SERVER = "https://bowrain.example.com";

function OptionRow({
  option,
  title,
  detail,
  selected,
  onPress,
  last,
}: {
  option: ServerOption;
  title: string;
  detail?: string;
  selected: boolean;
  onPress: () => void;
  last?: boolean;
}) {
  const primary = useCSSVariable("--color-primary");
  const muted = useCSSVariable("--color-muted-foreground");
  // iOS marks the chosen row with a checkmark; Android uses a radio button.
  const mark =
    Platform.OS === "ios" ? (
      selected ? (
        <Ionicons name="checkmark" size={22} color={String(primary)} />
      ) : null
    ) : (
      <Ionicons
        name={selected ? "radio-button-on" : "radio-button-off"}
        size={22}
        color={String(selected ? primary : muted)}
      />
    );
  return (
    <Pressable
      testID={`server-option-${option}`}
      accessibilityRole="radio"
      accessibilityState={{ selected }}
      onPress={onPress}
      className={`flex-row items-center gap-3 px-4 py-3.5 active:opacity-60 ${
        last ? "" : "border-border border-b"
      }`}
    >
      <View className="flex-1 gap-0.5">
        <Text className="text-foreground text-base">{title}</Text>
        {detail ? <Text className="text-muted-foreground text-sm">{detail}</Text> : null}
      </View>
      <View className="h-6 w-6 items-center justify-center">{mark}</View>
    </Pressable>
  );
}

export default function Server() {
  const { server } = useServerChoice();
  const { session } = useAuth();
  const current = serverOption(server, __DEV__);
  const [selected, setSelected] = useState<ServerOption>(current);
  const [value, setValue] = useState(current === "custom" ? server : "");
  const [invalid, setInvalid] = useState(false);
  const host = session ? serverHost(session.serverUrl) : "";

  const choose = async (option: Exclude<ServerOption, "custom">) => {
    setSelected(option);
    await setServerChoice(optionServer(option));
    router.back();
  };

  const save = async () => {
    const url = normalizeServerUrl(value);
    if (!url) {
      setInvalid(true);
      return;
    }
    await setServerChoice(url);
    router.back();
  };

  return (
    <ScrollView
      testID="server-sheet"
      className="bg-background flex-1"
      contentContainerClassName="gap-4 px-4 pt-6 pb-10"
      keyboardShouldPersistTaps="handled"
      automaticallyAdjustKeyboardInsets
    >
      <Text accessibilityRole="header" className="text-foreground px-2 text-xl font-semibold">
        Server
      </Text>
      <View accessibilityRole="radiogroup" className="bg-card overflow-hidden rounded-xl">
        <OptionRow
          option="cloud"
          title="Use Bowrain Cloud"
          detail={serverHost(cloudServerUrl)}
          selected={selected === "cloud"}
          onPress={() => void choose("cloud")}
        />
        {__DEV__ ? (
          <OptionRow
            option="local"
            title="Local stack"
            detail={serverHost(localServerUrl)}
            selected={selected === "local"}
            onPress={() => void choose("local")}
          />
        ) : null}
        <OptionRow
          option="custom"
          title="Specify a different server"
          selected={selected === "custom"}
          onPress={() => setSelected("custom")}
          last
        />
      </View>
      {session ? (
        <Text testID="server-signed-in" className="text-muted-foreground px-2 text-sm">
          You are signed in to {host}. The server you choose here is used the next time you sign in.
        </Text>
      ) : null}
      {selected === "custom" ? (
        <View className="gap-3">
          <TextInput
            testID="server-url"
            accessibilityLabel="Specify a different server"
            className="bg-card border-border text-foreground rounded-xl border p-4 text-base"
            value={value}
            onChangeText={(v) => {
              setValue(v);
              setInvalid(false);
            }}
            placeholder={EXAMPLE_SERVER}
            autoCapitalize="none"
            autoCorrect={false}
            autoFocus={current !== "custom"}
            keyboardType="url"
            inputMode="url"
            returnKeyType="done"
            onSubmitEditing={() => void save()}
          />
          {invalid ? (
            <Text testID="server-invalid" className="text-corrective px-2 text-sm">
              Enter a web address, such as https://bowrain.example.com.
            </Text>
          ) : null}
          <Pressable
            testID="server-save"
            accessibilityRole="button"
            disabled={value.trim() === ""}
            onPress={() => void save()}
            className="bg-primary items-center rounded-2xl py-4 active:opacity-80 disabled:opacity-50"
          >
            <Text className="text-primary-foreground text-base font-semibold">Use this server</Text>
          </Pressable>
        </View>
      ) : null}
    </ScrollView>
  );
}
