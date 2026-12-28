// A document as a screen: its blocks in order, opened at one of them when the
// route names it. Content opens it from the list of documents and by a link to
// a place, and Context from a block's page with View in document, each in its
// own tab, so Back leads to where the person was. The header opens the same
// place on the web, where the document is drawn as its format draws it.
import { Stack, useLocalSearchParams } from "expo-router";
import { Linking, Pressable, Text } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { DocumentView } from "./DocumentView";
import { useAuth } from "../../lib/auth";
import { documentLinkOf } from "../../lib/exploreLink";
import { useLinkedPage } from "../../lib/linkedPage";
import { routeValue } from "../../lib/routeParams";

export function DocumentScreen() {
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
  useLinkedPage(ws, project);
  return (
    <DocumentPage
      ws={ws}
      project={project}
      item={item}
      unit={unit}
      locale={locale}
      locales={locales}
    />
  );
}

/** A document with its title and the link to the web in the header. */
export function DocumentPage({
  ws,
  project,
  item,
  unit,
  locale = "",
  locales,
  onAbsent,
}: {
  ws: string;
  project: string;
  item: string;
  unit?: string;
  locale?: string;
  locales: string[];
  /** Called when the project has no such document. */
  onAbsent?: () => void;
}) {
  const { session } = useAuth();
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
        // A link followed from here opens in this screen, at a place of its own.
        key={[ws, project, item, unit, locale].join("\n")}
        scope={{ workspace: ws, project }}
        item={item}
        unit={unit}
        locales={locales}
        initialLocale={locale}
        onAbsent={onAbsent}
      />
    </>
  );
}
