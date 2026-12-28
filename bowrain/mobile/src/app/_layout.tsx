// The app shell: gestures, the session, the data kept on the device
// (QueryProvider.tsx), and the screen stack. The stack holds the tabs
// ((tabs)/_layout.tsx), the sign-in screen and its server sheet, and the
// review deck, which opens over the tabs from Home, Review or Content so a
// reviewer has the whole screen.
import "../global.css";
import "../lib/translations";

import { DarkTheme, DefaultTheme, router, Stack, ThemeProvider } from "expo-router";
import * as SplashScreen from "expo-splash-screen";
import { StatusBar } from "expo-status-bar";
import { useEffect, useMemo, type ReactElement, type ReactNode } from "react";
import { NeokapiProvider, t } from "@neokapi/i18n-react/runtime";
import { useColorScheme } from "react-native";
import { GestureHandlerRootView } from "react-native-gesture-handler";
import { SafeAreaProvider } from "react-native-safe-area-context";
import { useCSSVariable } from "uniwind";

import { loadAppearance } from "../lib/appearance";
import { AuthProvider, useAuth } from "../lib/auth";
import { OfflineFrame } from "../components/OfflineLine";
import { QueryProvider } from "../components/QueryProvider";
import { wireAppSignals } from "../lib/queryClient";
import { loadLastOpened } from "../lib/lastOpened";
import { loadRecentProject } from "../lib/recentProject";
import { useRenderRoute } from "../lib/renderLocations";

void SplashScreen.preventAutoHideAsync();
wireAppSignals();
void loadAppearance();
loadRecentProject();
loadLastOpened();

// A deep link to the deck opens it over the tabs, so Back leads into the app.
export const unstable_settings = { anchor: "(tabs)" };

/**
 * The navigation theme in the app's colours, so a screen's background, the
 * headers and the tab bar's glass match the page in light and dark.
 */
function useNavigationTheme() {
  const scheme = useColorScheme();
  const [background, card, foreground, border, primary] = useCSSVariable([
    "--color-background",
    "--color-card",
    "--color-foreground",
    "--color-border",
    "--color-primary",
  ]);
  return useMemo(() => {
    const base = scheme === "dark" ? DarkTheme : DefaultTheme;
    return {
      ...base,
      colors: {
        ...base.colors,
        background: String(background),
        card: String(card),
        text: String(foreground),
        border: String(border),
        primary: String(primary),
      },
    };
  }, [scheme, background, card, foreground, border, primary]);
}

/** Signed-out screens, and the tabs, whose stacks frame their own screens. */
const FRAMELESS = new Set(["index", "(tabs)", "sign-in", "server"]);
/** The review deck shows the offline line in its own header. */
const DECK = "[ws]/[project]/[locale]";

function screenLayout({ route, children }: { route: { name: string }; children: ReactElement }) {
  if (FRAMELESS.has(route.name)) return children;
  return <OfflineFrame line={route.name !== DECK}>{children}</OfflineFrame>;
}

function Screens() {
  // The transparent iOS header keeps a dark title in dark mode unless it is
  // given the foreground colour.
  const foreground = useCSSVariable("--color-foreground");
  // The tabs and the deck exist only while signed in. The sign-in screen stays
  // registered and leads to the workspaces itself once a session exists
  // (sign-in.tsx). Removed while it is the focused screen, the stack falls back
  // to its anchor, (tabs), and the projects screen opens with "(tabs)" as its
  // workspace (#3652).
  const { session, ended } = useAuth();
  const signedIn = !!session;
  // A session the server ends takes the screen on view with it, and the stack
  // is left empty. A person who signs out is led on by Settings.
  useEffect(() => {
    if (ended === "refused") router.replace("/sign-in");
  }, [ended]);
  useRenderRoute();
  return (
    <Stack
      screenLayout={screenLayout}
      screenOptions={{
        headerBackButtonDisplayMode: "minimal",
        headerTitleStyle: { color: String(foreground) },
      }}
    >
      <Stack.Screen name="index" options={{ headerShown: false }} />
      <Stack.Protected guard={signedIn}>
        <Stack.Screen name="(tabs)" options={{ headerShown: false }} />
        {/* On iOS 26 expo-router makes headers transparent, and scrolling
            lists inset themselves below one. The deck is a fixed layout, so
            it takes an opaque header and starts below it. */}
        <Stack.Screen
          name="[ws]/[project]/[locale]"
          options={{ title: t("Review"), headerTransparent: false }}
        />
        <Stack.Screen name="[ws]/[project]/reviewed" options={{ title: t("Reviewed") }} />
        <Stack.Screen
          name="[ws]/[project]/page"
          options={{ title: t("Pages"), headerTransparent: false }}
        />
        <Stack.Screen name="[ws]/[project]/document" options={{ title: t("Document") }} />
        <Stack.Screen name="[ws]/[project]/plan" options={{ title: t("Review plan") }} />
        <Stack.Screen
          name="[ws]/[project]/languages"
          options={{ title: t("Languages you review") }}
        />
        <Stack.Screen name="review-languages" options={{ title: t("Languages you review") }} />
        <Stack.Screen
          name="[ws]/[project]/coordinates"
          options={{ title: t("Your content in context") }}
        />
        <Stack.Screen
          name="[ws]/[project]/context"
          options={{ title: t("Suggestions"), headerTransparent: false }}
        />
        <Stack.Screen
          name="pick"
          options={{
            headerShown: false,
            presentation: "formSheet",
            sheetAllowedDetents: [0.6, 1],
            sheetGrabberVisible: true,
          }}
        />
        <Stack.Screen
          name="[ws]/[project]/pin"
          options={{
            headerShown: false,
            presentation: "formSheet",
            sheetAllowedDetents: [0.6, 1],
            sheetGrabberVisible: true,
          }}
        />
        <Stack.Screen
          name="[ws]/[project]/why"
          options={{
            headerShown: false,
            presentation: "formSheet",
            sheetAllowedDetents: [0.6, 1],
            sheetGrabberVisible: true,
          }}
        />
      </Stack.Protected>
      <Stack.Screen name="sign-in" options={{ headerShown: false }} />
      <Stack.Screen
        name="server"
        options={{
          headerShown: false,
          presentation: "formSheet",
          sheetAllowedDetents: [0.6, 1],
          sheetGrabberVisible: true,
        }}
      />
    </Stack>
  );
}

function Themed({ children }: { children: ReactNode }) {
  return <ThemeProvider value={useNavigationTheme()}>{children}</ThemeProvider>;
}

export default function RootLayout() {
  return (
    <GestureHandlerRootView style={{ flex: 1 }}>
      <SafeAreaProvider>
        <AuthProvider>
          <QueryProvider>
            <Themed>
              <StatusBar style="auto" />
              {/* A language chosen on the account screen remounts the screens
                  against its dictionary (lib/translations.ts). */}
              <NeokapiProvider>
                <Screens />
              </NeokapiProvider>
            </Themed>
          </QueryProvider>
        </AuthProvider>
      </SafeAreaProvider>
    </GestureHandlerRootView>
  );
}
