// The sheet that picks a project: every project of every workspace the
// person belongs to, under a header per workspace. The project picked is the
// one the person last opened, which the Activity, Explore and Pinned tabs
// show. The button that opens it names the project.
import type { Project, Workspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueries, useQuery } from "@tanstack/react-query";
import { router } from "expo-router";
import { ActivityIndicator, Pressable, ScrollView, Text, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { Cell, Section } from "./Grouped";
import { QueryState } from "./List";
import { useAuth } from "../lib/auth";
import { setRecentProject, useRecentProject } from "../lib/recentProject";

/** The button at the top of a tab that names its project and opens the picker. */
export function ProjectButton({
  name,
  hint,
  onPress,
  testID,
}: {
  name: string;
  hint: string;
  onPress: () => void;
  testID: string;
}) {
  const { t } = useTranslation();
  const primary = String(useCSSVariable("--color-primary"));
  return (
    <View className="flex-row px-4 pt-2">
      <Pressable
        testID={testID}
        accessibilityRole="button"
        accessibilityLabel={t("activity.projectLabel", { name })}
        accessibilityHint={hint}
        onPress={onPress}
        className="bg-card border-border min-h-11 max-w-full flex-row items-center gap-2 rounded-full border px-3.5 active:opacity-70"
      >
        <Ionicons name="folder-open-outline" size={17} color={primary} />
        <Text className="text-foreground shrink text-base font-medium" numberOfLines={1}>
          {name}
        </Text>
        <Ionicons name="chevron-down" size={15} color={primary} />
      </Pressable>
    </View>
  );
}

function WorkspaceProjects({
  workspace,
  projects,
  pending,
}: {
  workspace: Workspace;
  projects: Project[] | undefined;
  pending: boolean;
}) {
  const recent = useRecentProject();
  if (pending) {
    return (
      <View className="items-center p-4">
        <ActivityIndicator />
      </View>
    );
  }
  if (!projects?.length) return null;
  return (
    <Section header={workspace.name}>
      {projects.map((p) => (
        <Cell
          key={p.id}
          testID={`pick-${p.id}`}
          title={p.name}
          selected={recent?.ws === workspace.slug && recent.project === p.id}
          onPress={() => {
            setRecentProject({ ws: workspace.slug, project: p.id, name: p.name });
            router.back();
          }}
        />
      ))}
    </Section>
  );
}

export function ProjectPicker({ title }: { title: string }) {
  const { client } = useAuth();
  const workspaces = useQuery({
    queryKey: ["workspaces"],
    queryFn: ({ signal }) => client.with({ signal }).workspaces(),
  });
  const projects = useQueries({
    queries: (workspaces.data ?? []).map((w) => ({
      queryKey: ["projects", w.slug],
      queryFn: ({ signal }) => client.with({ signal }).projects(w.slug),
    })),
  });

  return (
    <ScrollView className="bg-background flex-1" contentContainerClassName="gap-6 pt-6 pb-10">
      <Text accessibilityRole="header" className="text-foreground px-8 text-xl font-semibold">
        {title}
      </Text>
      {workspaces.data ? (
        workspaces.data.map((w, i) => (
          <WorkspaceProjects
            key={w.id}
            workspace={w}
            projects={projects[i]?.data}
            pending={projects[i]?.isPending ?? true}
          />
        ))
      ) : (
        <QueryState query={workspaces} />
      )}
    </ScrollView>
  );
}
