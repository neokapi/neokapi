// The Settings tab: who is signed in, the server and the app's appearance,
// and the name the person shows under.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function SettingsLayout() {
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Settings") }} />
      <Stack.Screen name="name" options={{ title: t("Name") }} />
    </Stack>
  );
}
