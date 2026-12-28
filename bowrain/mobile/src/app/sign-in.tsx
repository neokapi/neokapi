// Sign in to a Bowrain server. The server sends the browser to the
// workspace's identity provider and back to the app. The server is the
// build's default; the cog opens the sheet that chooses another. With a
// session, the screen leads to the workspaces, or to the page of a link that
// arrived before sign-in.
import Ionicons from "@expo/vector-icons/Ionicons";
import { serverHost } from "@neokapi/bowrain-client";
import { Redirect, router, type Href } from "expo-router";
import { useState } from "react";
import { Image, Platform, Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { SafeAreaView } from "../components/SafeArea";
import { ButtonSpinner } from "../components/Spinner";
import { useAuth } from "../lib/auth";
import { waitingForSignIn } from "../lib/decisionStore";
import { heldLink } from "../lib/exploreLink";
import { useServerChoice } from "../lib/serverChoice";

const mark = require("../../assets/images/splash-icon.png") as number;

// Bowrain's display face is a serif (Fraunces on the web). The app uses the
// platform's own serif rather than bundling a font: New York on iOS.
const displayFont = Platform.select({ ios: "ui-serif", default: "serif" });

/**
 * The Bowrain atmosphere behind the sign-in: the prism ramp of the mark,
 * faded into the page, as on the Bowrain web front page.
 */
function Atmosphere() {
  return (
    <View pointerEvents="none" className="absolute inset-x-0 top-0 h-[560px]">
      <View className="from-prism-1 via-prism-2 to-prism-4 absolute inset-0 bg-linear-to-r opacity-25" />
      <View className="from-background/0 via-background/60 to-background absolute inset-0 bg-linear-to-b" />
    </View>
  );
}

export default function SignIn() {
  const { signIn, session } = useAuth();
  const { server, isDefault } = useServerChoice();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [mutedForeground, primaryForeground] = useCSSVariable([
    "--color-muted-foreground",
    "--color-primary-foreground",
  ]);

  // The server ended the last session while decisions waited: they are sent
  // once the same person signs in.
  const [waiting] = useState(() => waitingForSignIn(server));

  const start = async () => {
    setBusy(true);
    setError(null);
    try {
      const res = await signIn(server);
      if (!res.ok && res.reason === "failed") setError(t("Sign-in did not finish. Try again."));
    } catch {
      setError(t("Could not reach the server."));
    } finally {
      setBusy(false);
    }
  };

  // A link that arrived signed out opens now; otherwise the workspaces.
  if (session) return <Redirect href={(heldLink() ?? "/workspaces") as Href} />;

  return (
    <View className="bg-background flex-1">
      <Atmosphere />
      <SafeAreaView className="flex-1">
        <View className="flex-row justify-end px-3 pt-1">
          <Pressable
            testID="server-settings"
            accessibilityRole="button"
            accessibilityLabel="Server settings"
            hitSlop={8}
            onPress={() => router.push("/server")}
            className="h-11 w-11 items-center justify-center rounded-full active:opacity-60"
          >
            <Ionicons name="settings-outline" size={24} color={String(mutedForeground)} />
          </Pressable>
        </View>
        <View className="flex-1 items-center justify-center gap-4 px-6">
          <Image source={mark} className="h-32 w-32" accessibilityIgnoresInvertColors />
          <Text
            accessibilityRole="header"
            className="text-foreground text-5xl font-semibold tracking-tight"
            style={{ fontFamily: displayFont }}
          >
            Bowrain
          </Text>
          <View className="from-prism-1 via-prism-3 to-prism-5 h-1 w-20 rounded-full bg-linear-to-r" />
          {isDefault ? null : (
            <Text testID="server-host" className="text-muted-foreground text-sm">
              {serverHost(server)}
            </Text>
          )}
        </View>
        <View className="w-full max-w-110 gap-4 self-center px-6 pb-6">
          {waiting && !error ? (
            <View testID="sign-in-waiting" className="items-center gap-1">
              <Text className="text-foreground text-center text-base font-medium">
                {t(
                  "{count, plural, one {{count, number} decision waits to be sent} other {{count, number} decisions wait to be sent}}",
                  { count: waiting.count },
                )}
              </Text>
              {waiting.email ? (
                <Text className="text-muted-foreground text-center text-sm">
                  {t("Sign in as {email}", { email: waiting.email })}
                </Text>
              ) : null}
            </View>
          ) : null}
          {error ? (
            <Text testID="sign-in-error" className="text-corrective text-center text-base">
              {error}
            </Text>
          ) : null}
          <Pressable
            testID="sign-in"
            accessibilityRole="button"
            disabled={busy}
            accessibilityLabel={busy ? t("Sign in") : undefined}
            accessibilityState={{ disabled: busy, busy }}
            onPress={start}
            className="bg-primary items-center rounded-2xl py-4 active:opacity-80"
          >
            {busy ? (
              <ButtonSpinner color={String(primaryForeground)} />
            ) : (
              <Text className="text-primary-foreground text-base font-semibold">Sign in</Text>
            )}
          </Pressable>
        </View>
      </SafeAreaView>
    </View>
  );
}
