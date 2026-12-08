// Share and Open on web for one Explore page, in the page's header. Both use
// the page's link: the web explorer's URL on the server the app is signed in
// to. Share hands it to the system share sheet (React Native's Share, which
// needs no native module of its own); Open on web opens it in the browser.
import Ionicons from "@expo/vector-icons/Ionicons";
import type { RelationSubject } from "@neokapi/bowrain-client";
import { Linking, Platform, Pressable, Share, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { useAuth } from "../../lib/auth";
import { exploreLink, webLinkOf } from "../../lib/exploreLink";

export interface ShareActionsProps {
  ws: string;
  project: string;
  node: Pick<RelationSubject, "kind" | "id">;
  /** The page's title, offered with the link. */
  title?: string;
}

export function ShareActions({ ws, project, node, title }: ShareActionsProps) {
  const { t } = useTranslation();
  const { session } = useAuth();
  const primary = useCSSVariable("--color-primary");
  if (!session) return null;
  const link = exploreLink(session.serverUrl, { workspace: ws, project, node });

  const share = () => {
    // iOS shares a URL as a link; Android's share sheet takes text only.
    const content = Platform.OS === "ios" ? { url: link, title } : { message: link, title };
    void Share.share(content).catch(() => undefined);
  };
  const openOnWeb = () => {
    void Linking.openURL(webLinkOf(link)).catch(() => undefined);
  };

  return (
    <View className="flex-row items-center gap-1">
      <Pressable
        testID="explore-share"
        accessibilityRole="button"
        accessibilityLabel={t("explore.share")}
        hitSlop={6}
        onPress={share}
        className="size-11 items-center justify-center active:opacity-70"
      >
        <Ionicons name="share-outline" size={22} color={String(primary)} />
      </Pressable>
      <Pressable
        testID="explore-open-web"
        accessibilityRole="link"
        accessibilityLabel={t("explore.openOnWeb")}
        hitSlop={6}
        onPress={openOnWeb}
        className="size-11 items-center justify-center active:opacity-70"
      >
        <Ionicons name="globe-outline" size={22} color={String(primary)} />
      </Pressable>
    </View>
  );
}
