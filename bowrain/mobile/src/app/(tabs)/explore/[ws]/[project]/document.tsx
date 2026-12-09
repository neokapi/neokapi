// A block's document, opened from the block's page with View in document:
// the file's blocks in order, at the block. The header opens the same place
// on the web, where the document preview draws the file as its format does.
import { Stack, useLocalSearchParams } from "expo-router";
import { Linking, Pressable, Text } from "react-native";
import { useTranslation } from "react-i18next";

import { DocumentView } from "../../../../../components/explore/DocumentView";
import { useAuth } from "../../../../../lib/auth";
import { documentLinkOf, exploreLink } from "../../../../../lib/exploreLink";
import { routeValue } from "../../../../../lib/routeParams";

export default function DocumentScreen() {
  const { t } = useTranslation();
  const { session } = useAuth();
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    item: string;
    block?: string;
    unit?: string;
    locales?: string;
    locale?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const item = routeValue(params.item) ?? "";
  const block = routeValue(params.block);
  const locales = (routeValue(params.locales) ?? "").split(",").filter(Boolean);
  const web =
    session && block
      ? documentLinkOf(
          exploreLink(session.serverUrl, {
            workspace: ws,
            project,
            node: { kind: "block", id: block },
          }),
        )
      : undefined;
  return (
    <>
      <Stack.Screen
        options={{
          title: t("explore.document.title"),
          headerRight: web
            ? () => (
                <Pressable
                  testID="explore-document-web"
                  accessibilityRole="link"
                  hitSlop={8}
                  onPress={() => void Linking.openURL(web).catch(() => undefined)}
                >
                  <Text className="text-primary text-base">{t("explore.openOnWeb")}</Text>
                </Pressable>
              )
            : undefined,
        }}
      />
      <DocumentView
        scope={{ workspace: ws, project }}
        item={item}
        unit={routeValue(params.unit)}
        locales={locales}
        initialLocale={routeValue(params.locale) ?? ""}
      />
    </>
  );
}
