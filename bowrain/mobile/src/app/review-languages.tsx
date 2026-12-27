// Picks the project whose review languages to set: every project of every
// workspace the person belongs to. Reached from the Review tab's header chip
// and from the Account tab.
import { useQuery } from "@tanstack/react-query";
import { router, Stack } from "expo-router";
import { ScrollView, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { Cell, Section } from "../components/Grouped";
import { QueryState } from "../components/List";
import { EmptyState } from "../components/home/parts";
import { useAuth } from "../lib/auth";
import { useReadState } from "../lib/readState";
import { readable } from "../lib/wide";

export default function ReviewLanguagesPicker() {
  const { client } = useAuth();
  const all = useQuery({
    queryKey: ["projects-everywhere"],
    queryFn: async ({ signal }) => {
      const c = client.with({ signal });
      const workspaces = await c.workspaces();
      return Promise.all(
        workspaces.map(async (w) => ({ workspace: w, projects: await c.projects(w.slug) })),
      );
    },
  });

  useReadState(all);
  if (!all.data) {
    return (
      <View className="bg-background flex-1">
        <Stack.Screen options={{ title: t("Languages you review") }} />
        <QueryState query={all} shape="sections" size="screen" />
      </View>
    );
  }
  const groups = all.data.filter((g) => g.projects.length > 0);
  return (
    <ScrollView
      testID="follow-picker"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName={`gap-7 pt-4 pb-12 ${readable}`}
    >
      <Stack.Screen options={{ title: t("Languages you review") }} />
      {groups.length === 0 ? (
        <EmptyState icon="folder-open" title="You are not a member of any project yet." />
      ) : null}
      {groups.map((g, i) => (
        <Section
          key={g.workspace.slug}
          header={g.workspace.name}
          footer={
            i === groups.length - 1
              ? t("Pick a project to choose the languages you review there.")
              : undefined
          }
        >
          {g.projects.map((p) => (
            <Cell
              key={p.id}
              testID={`follow-pick-${p.id}`}
              title={p.name}
              chevron
              onPress={() =>
                router.push({
                  pathname: "/[ws]/[project]/languages",
                  params: { ws: g.workspace.slug, project: p.id },
                })
              }
            />
          ))}
        </Section>
      ))}
    </ScrollView>
  );
}
