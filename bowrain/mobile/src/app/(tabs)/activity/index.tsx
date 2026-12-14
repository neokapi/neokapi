// The Activity tab: a project's feed, how the project changed, newest first,
// as cards under a header per day. The project is the one the person last
// opened, and the button at the top picks another. A card opens what it links
// to (a language's deck, or the entry's detail); a language chip in a card
// opens that language's deck. Quiet runs are left out and one actor's changes
// close together fold into one card. New entries arrive over the workspace
// event stream.
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueryClient } from "@tanstack/react-query";
import { router } from "expo-router";
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { FeedList } from "../../../components/feed/FeedList";
import { feedKey, useFeed } from "../../../lib/feed";
import { useFeedEvents } from "../../../lib/feedEvents";
import { useRecentProject, type RecentProject } from "../../../lib/recentProject";

function openPicker() {
  router.push("/activity/pick");
}

/** The button that names the feed's project and picks another. */
function ProjectButton({ name }: { name: string }) {
  const [primary] = useCSSVariable(["--color-primary"]);
  return (
    <View className="flex-row px-4 pt-2 pb-1">
      <Pressable
        testID="activity-project"
        accessibilityRole="button"
        accessibilityLabel={t("Project: {name}", { name })}
        accessibilityHint="Shows the activity of another project"
        onPress={openPicker}
        className="bg-card border-border max-w-full flex-row items-center gap-2 rounded-full border px-3.5 py-2 active:opacity-70"
      >
        <Ionicons name="folder-open-outline" size={17} color={String(primary)} />
        <Text className="text-foreground shrink text-base font-medium" numberOfLines={1}>
          {name}
        </Text>
        <Ionicons name="chevron-down" size={15} color={String(primary)} />
      </Pressable>
    </View>
  );
}

function ProjectFeed({ recent }: { recent: RecentProject }) {
  const { ws, project } = recent;
  const qc = useQueryClient();
  const feed = useFeed(ws, project);
  useFeedEvents(ws, project);
  return (
    <FeedList
      ws={ws}
      project={project}
      feed={feed}
      reload={() => qc.invalidateQueries({ queryKey: feedKey(ws, project) })}
      header={<ProjectButton name={recent.name ?? project} />}
    />
  );
}

function NoProject() {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View className="items-center gap-3 px-8 pt-24">
      <Ionicons name="time-outline" size={44} color={String(muted)} />
      <Text className="text-foreground text-center text-lg font-semibold">No project chosen</Text>
      <Text className="text-muted-foreground text-center text-base">
        Activity follows the project you open last. Choose one to see how it changed.
      </Text>
      <Pressable
        testID="activity-pick"
        accessibilityRole="button"
        onPress={openPicker}
        className="bg-primary mt-2 rounded-full px-5 py-3 active:opacity-80"
      >
        <Text className="text-primary-foreground text-base font-semibold">Choose a project</Text>
      </Pressable>
    </View>
  );
}

export default function Activity() {
  const recent = useRecentProject();
  return (
    <View collapsable={false} className="bg-background flex-1">
      {recent ? (
        <ProjectFeed key={`${recent.ws}/${recent.project}`} recent={recent} />
      ) : (
        <NoProject />
      )}
    </View>
  );
}
