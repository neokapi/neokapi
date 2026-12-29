// The cards the phone leaves for a computer, listed when the deck is through.
// Each opens its text in the document.
import type { DeckCard, ProjectScope } from "@neokapi/bowrain-client";
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { openText } from "../lib/documents";
import { RunText } from "./RunText";

export function DeskList({ scope, cards }: { scope: ProjectScope; cards: DeckCard[] }) {
  return (
    <View className="gap-3">
      <Text className="text-foreground text-base font-semibold">
        {t(
          "{count, plural, one {1 card for the desk} other {{count, number} cards for the desk}}",
          { count: cards.length },
        )}
      </Text>
      <Text className="text-muted-foreground text-sm">
        These need a closer look than this app allows. Review them in Bowrain on a computer.
      </Text>
      {cards.map((c) => (
        <Pressable
          key={c.key}
          testID="desk-card"
          accessibilityRole="link"
          accessibilityHint="Opens the document at this block."
          onPress={() => openText(scope, c)}
          className="bg-card border-border gap-2 rounded-xl border p-3 active:opacity-70"
        >
          <RunText runs={c.source} />
          {c.reason ? <Text className="text-muted-foreground text-xs">{c.reason}</Text> : null}
        </Pressable>
      ))}
    </View>
  );
}
