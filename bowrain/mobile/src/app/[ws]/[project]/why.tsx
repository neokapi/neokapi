// The "Why this?" sheet over a review card or a block's page: short rows
// that say what governs the block, each opening that thing's page in
// Explore, and "Open in Explore" at the bottom. A block's page names the
// block by its content key (`block`); a review card names its file (`path`),
// which is as fine as governance resolves today.
import type { RelationSubject } from "@neokapi/bowrain-client";
import { router, useLocalSearchParams } from "expo-router";
import { ActivityIndicator, Pressable, ScrollView, Text, View } from "react-native";
import { useTranslation } from "react-i18next";

import { whyRows, WhyRowList } from "../../../components/explore/WhyRows";
import { openNode, useExplainOf, useNode } from "../../../lib/explore";
import { routeValue } from "../../../lib/routeParams";

export default function WhySheet() {
  const { t, i18n } = useTranslation();
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    block?: string;
    path?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const block = routeValue(params.block);
  const path = routeValue(params.path);
  const scope = { workspace: ws, project };
  const explain = useExplainOf(scope, block ? { block } : { path: path ?? "" });
  const node = useNode(scope, block ? `block:${block}` : "");
  const rows = whyRows(explain.data, node.data, t, i18n.language);
  const loading = explain.isPending || (Boolean(block) && node.isPending);

  // The sheet closes first, so the page opens in the Explore tab rather
  // than under the sheet.
  const open = (ref: RelationSubject) => {
    router.dismiss();
    openNode(ws, project, ref);
  };
  const here: RelationSubject | undefined = block
    ? { kind: "block", id: block }
    : path
      ? { kind: "document", id: path }
      : undefined;

  return (
    <ScrollView
      testID="why-sheet"
      className="bg-background flex-1"
      contentContainerClassName="gap-4 pt-6 pb-10"
    >
      <Text accessibilityRole="header" className="text-foreground px-6 text-xl font-semibold">
        {t("why.title")}
      </Text>
      {loading ? (
        <View className="h-24 justify-center">
          <ActivityIndicator />
        </View>
      ) : explain.isError ? (
        <Text className="text-muted-foreground px-6 text-base">{t("common.loadFailed")}</Text>
      ) : (
        <WhyRowList rows={rows} onOpen={open} />
      )}
      {here ? (
        <Pressable
          testID="why-open-explore"
          accessibilityRole="button"
          onPress={() => open(here)}
          className="bg-primary mx-4 min-h-11 items-center justify-center rounded-full px-5 active:opacity-80"
        >
          <Text className="text-primary-foreground text-base font-semibold">
            {t("why.openInExplore")}
          </Text>
        </Pressable>
      ) : null}
    </ScrollView>
  );
}
