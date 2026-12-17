// Who worked on a project lately, as the feed records it: the avatars of the
// last few people and agents, and the newest entry as a sentence. It opens the
// Activity tab, which shows the project's feed whole.
import type { FeedEntry } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { Avatar } from "../feed/Avatar";
import { actorLabel, actorName, ageLabel, authorOf, entrySentence } from "../../lib/feed";

const MAX_AVATARS = 4;

/** The newest entry of each actor, newest first, at most `max`. */
export function recentActors(entries: FeedEntry[], max = MAX_AVATARS): FeedEntry[] {
  const seen = new Set<string>();
  const out: FeedEntry[] = [];
  for (const e of entries) {
    const id = `${e.actor.kind}:${e.actor.id || e.actor.name || ""}`;
    if (seen.has(id)) continue;
    seen.add(id);
    out.push(e);
    if (out.length === max) break;
  }
  return out;
}

export function ActivityStrip({ entries, onPress }: { entries: FeedEntry[]; onPress: () => void }) {
  const muted = useCSSVariable("--color-muted-foreground");
  const latest = entries[0];
  if (!latest) return null;
  const actors = recentActors(entries);
  const sentence = entrySentence(latest, activeLocale());
  const age = ageLabel(latest.at, activeLocale());
  return (
    <Pressable
      testID="project-activity"
      accessibilityRole="button"
      accessibilityLabel={`${t("Recent activity")}: ${sentence}, ${age}`}
      onPress={onPress}
      className="bg-card border-border mx-4 mb-3 gap-3 rounded-3xl border p-4 active:opacity-80"
    >
      <View className="flex-row items-center justify-between">
        <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
          Recent activity
        </Text>
        <Ionicons name="chevron-forward" size={16} color={String(muted)} />
      </View>
      <View className="flex-row items-center gap-3">
        <View className="flex-row">
          {actors.map((e, i) => (
            <View
              key={e.id}
              style={{ marginLeft: i === 0 ? 0 : -10, zIndex: actors.length - i }}
              className="border-card rounded-full border-2"
            >
              <Avatar actor={authorOf(e)} name={actorLabel(e)} size={32} />
            </View>
          ))}
        </View>
        <View className="flex-1 gap-0.5">
          <Text className="text-foreground text-sm" numberOfLines={2}>
            {entrySentence(
              latest,
              activeLocale(),
              <Text className="font-semibold">{actorName(latest)}</Text>,
            )}
          </Text>
          <Text className="text-muted-foreground text-xs">{age}</Text>
        </View>
      </View>
    </Pressable>
  );
}
