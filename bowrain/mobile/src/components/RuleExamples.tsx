// Where a voice rule matches the project's own text: up to three excerpts
// with the matching words marked, so a reviewer judges the rule by what it
// catches rather than by its regex.
import type { ContextCard as Card } from "@neokapi/bowrain-client";
import { useQuery } from "@tanstack/react-query";
import { Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../lib/auth";
import { useReadState } from "../lib/readState";

export function RuleExamples({ card, ws, project }: { card: Card; ws: string; project: string }) {
  const { client } = useAuth();
  const profile = card.item.profile ?? "";
  const required = card.pattern?.list === "required";
  const q = useQuery({
    queryKey: ["ruleExamples", ws, project, profile, card.item.id],
    queryFn: ({ signal }) =>
      client.with({ signal }).contextRuleExamples(ws, project, { profile, id: card.item.id }),
    enabled: profile !== "",
    staleTime: 5 * 60 * 1000,
  });
  // Examples help to judge the rule. The card stands without them.
  const read = useReadState(q);
  if (!profile || read === "failed" || read === "away") return null;

  let body;
  if (!q.data) {
    body = <Text className="text-muted-foreground text-sm">Looking through your content…</Text>;
  } else if (q.data.examples.length === 0) {
    body = (
      <Text testID="rule-examples-none" className="text-muted-foreground text-sm">
        {q.data.complete
          ? t("Nothing in your content matches this rule.")
          : t(
              "{count, plural, one {No matches in the first {count} block.} other {No matches in the first {count} blocks.}}",
              { count: q.data.scanned },
            )}
      </Text>
    );
  } else {
    body = q.data.examples.map((ex, i) => (
      <View key={i} testID="rule-example" className="bg-muted gap-1 rounded-xl px-3 py-2">
        <Text className="text-foreground text-base">
          {ex.before}
          <Text className={`${required ? "bg-added" : "bg-removed"} font-semibold`}>
            {ex.match}
          </Text>
          {ex.after}
        </Text>
        {ex.item ? (
          <Text className="text-muted-foreground text-xs" numberOfLines={1}>
            {ex.item}
          </Text>
        ) : null}
      </View>
    ));
  }
  return (
    <View className="gap-2">
      <Text className="text-muted-foreground text-xs font-semibold tracking-wide uppercase">
        In your content
      </Text>
      {body}
    </View>
  );
}
