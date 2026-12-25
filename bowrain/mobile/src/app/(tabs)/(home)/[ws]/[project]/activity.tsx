// One project's activity, opened from the project's page.
import { Redirect, useLocalSearchParams } from "expo-router";
import { View } from "react-native";

import { ProjectActivity } from "../../../../../components/feed/ProjectActivity";
import { routeValue } from "../../../../../lib/routeParams";

export default function ActivityOfProject() {
  const params = useLocalSearchParams<{ ws: string; project: string }>();
  const ws = routeValue(params.ws);
  const project = routeValue(params.project);
  if (ws === undefined || project === undefined) return <Redirect href="/workspaces" />;
  return (
    <View collapsable={false} className="bg-background flex-1">
      <ProjectActivity ws={ws} project={project} />
    </View>
  );
}
