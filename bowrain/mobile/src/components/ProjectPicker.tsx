// The sheet that picks a project: every project of every workspace the
// person belongs to, under a header per workspace. The project picked is the
// one the person last opened, which the Activity and Explore tabs both show.
import type { Project, Workspace } from "@neokapi/bowrain-client";
import { useQueries, useQuery } from "@tanstack/react-query";
import { router } from "expo-router";
import { ActivityIndicator, ScrollView, Text, View } from "react-native";

import { Cell, Section } from "./Grouped";
import { QueryState } from "./List";
import { useAuth } from "../lib/auth";
import { setRecentProject, useRecentProject } from "../lib/recentProject";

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
