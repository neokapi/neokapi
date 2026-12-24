// A block's document, opened from the block's page with View in document or by
// a link to a place in it: the file's blocks in order, at the block. The header
// opens the same place on the web, where the document is drawn as its format
// draws it.
import { Stack, useLocalSearchParams } from "expo-router";
import { Linking, Pressable, Text } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { DocumentView } from "../../../../../components/explore/DocumentView";
import { useAuth } from "../../../../../lib/auth";
import { documentLinkOf } from "../../../../../lib/exploreLink";
import { routeValue } from "../../../../../lib/routeParams";

export default function DocumentScreen() {
  const { session } = useAuth();
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    item: string;
    unit?: string;
    locales?: string;
    locale?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const item = routeValue(params.item) ?? "";
  const unit = routeValue(params.unit);
  const locale = routeValue(params.locale) ?? "";
  const locales = (routeValue(params.locales) ?? "").split(",").filter(Boolean);
  const web = session
    ? documentLinkOf({
        server: session.serverUrl,
        workspace: ws,
        project,
        doc: item,
        block: unit,
        edition: locale || undefined,
      })
    : undefined;
  return (
    <>
      <Stack.Screen
        options={{
          title: t("Document"),
          headerRight: web
            ? () => (
                <Pressable
                  testID="explore-document-web"
                  accessibilityRole="link"
                  hitSlop={8}
                  onPress={() => void Linking.openURL(web).catch(() => undefined)}
                >
                  <Text className="text-primary text-base">Open on web</Text>
                </Pressable>
              )
            : undefined,
        }}
      />
      <DocumentView
        scope={{ workspace: ws, project }}
        item={item}
        unit={unit}
        locales={locales}
        initialLocale={locale}
      />
    </>
  );
}
