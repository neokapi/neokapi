// Which project the app shows. Activity, Content and Context show the one the
// person last opened: the button at the top of each names it and opens the
// sheet that picks another, and with none opened yet the projects are listed
// in place of the screen. Every project of every workspace the person belongs
// to is listed, under a header per workspace.
import type { Project, Workspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueries, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { router } from "expo-router";
import type { ReactElement } from "react";
import { Pressable, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { Cell, Section } from "./Grouped";
import { QueryState } from "./List";
import { Skeleton } from "./Skeleton";
import { useAuth } from "../lib/auth";
import { useProjectOpening } from "../lib/linkedPage";
import { setRecentProject, useRecentProject, type RecentProject } from "../lib/recentProject";
import { useReadState } from "../lib/readState";

/** The button that names the project on view and opens the sheet that picks another. */
export function ProjectButton({ recent }: { recent: RecentProject }) {
  const primary = String(useCSSVariable("--color-primary"));
  const name = recent.name ?? recent.project;
  return (
    <View className="flex-row px-4">
      <Pressable
        testID="project-button"
        accessibilityRole="button"
        accessibilityLabel={t("Project: {name}", { name })}
        accessibilityHint="Shows another project"
        onPress={() => router.push("/pick")}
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
  query,
  onPicked,
}: {
  workspace: Workspace;
  query: UseQueryResult<Project[]>;
  onPicked?: () => void;
}) {
  const recent = useRecentProject();
  const read = useReadState(query);
  if (read !== "ready") {
    return (
      <Section header={workspace.name}>
        <View className="px-4 py-1">
          <QueryState query={query} shape="lines" size="inline" />
        </View>
      </Section>
    );
  }
  const projects = query.data;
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
            onPicked?.();
          }}
        />
      ))}
    </Section>
  );
}

/** Every project the person can open; choosing one makes it the project on view. */
function Projects({ onPicked }: { onPicked?: () => void }) {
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
  if (!workspaces.data) return <QueryState query={workspaces} shape="sections" />;
  return workspaces.data.map((w, i) => {
    const query = projects[i];
    return query ? (
      <WorkspaceProjects key={w.id} workspace={w} query={query} onPicked={onPicked} />
    ) : null;
  });
}

/** The sheet that picks the project on view. */
export function ProjectPicker() {
  return (
    <ScrollView className="bg-background flex-1" contentContainerClassName="gap-6 pt-6 pb-10">
      <Text accessibilityRole="header" className="text-foreground px-8 text-xl font-semibold">
        Choose a project
      </Text>
      <Projects onPicked={() => router.back()} />
    </ScrollView>
  );
}

/**
 * A screen about one project, before the person has opened any. Beside a page
 * that is about to open its project, it is the grey shape of a list.
 */
export function OpenProjectFirst({
  header,
  title = t("Open a project first"),
}: {
  header?: ReactElement;
  title?: string;
}) {
  const opening = useProjectOpening();
  return (
    <ScrollView
      testID="open-project-first"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName="gap-6 pt-2 pb-10"
    >
      {header}
      {opening ? (
        <Skeleton shape="rows" />
      ) : (
        <>
          <Text accessibilityRole="header" className="text-foreground px-8 text-lg font-semibold">
            {title}
          </Text>
          <Projects />
        </>
      )}
    </ScrollView>
  );
}
