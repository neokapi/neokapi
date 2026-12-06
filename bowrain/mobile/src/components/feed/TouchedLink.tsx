// The row on a feed entry's detail that opens everything the entry touched.
import Ionicons from "@expo/vector-icons/Ionicons";
import { router } from "expo-router";
import { Pressable, Text } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

/** The feed entries the server lists what they touched for. */
export const TOUCHED_KINDS: readonly string[] = ["push", "review_summary", "context_change"];

/** Opens what a feed entry touched. */
export function openTouched(ws: string, project: string, entry: string) {
  router.push({ pathname: "/activity/[ws]/[project]/touched", params: { ws, project, entry } });
}

/** The row on an entry's detail that opens everything it touched. */
export function TouchedLink({
  ws,
  project,
  entry,
}: {
  ws: string;
  project: string;
  entry: string;
}) {
  const { t } = useTranslation();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  return (
    <Pressable
      testID="detail-touched"
      accessibilityRole="button"
      onPress={() =>
        router.push({
          pathname: "/activity/[ws]/[project]/touched",
          params: { ws, project, entry },
        })
      }
      className="bg-card border-border mx-4 mt-4 min-h-12 flex-row items-center justify-between rounded-2xl border px-4 py-3 active:opacity-70"
    >
      <Text className="text-primary text-base font-semibold">{t("feed.touched.link")}</Text>
      <Ionicons name="chevron-forward" size={18} color={muted} />
    </Pressable>
  );
}
