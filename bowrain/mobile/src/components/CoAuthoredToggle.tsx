// The segmented control that narrows a deck by who wrote its cards: every
// card, those an agent co-authored, or those of them the reader directed.
// The server applies the choice; the app only sends it. With counts, each
// choice names how many cards it holds.
import type { CoAuthored } from "@neokapi/bowrain-client";
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

const CHOICES = ["all", "agent", "mine"] as const;

/** A choice's label, with its count when the server sent one. */
function choiceLabel(choice: (typeof CHOICES)[number], count: number | undefined): string {
  if (count === undefined) {
    if (choice === "all") return t("All");
    if (choice === "agent") return t("Co-authored");
    return t("Mine");
  }
  if (choice === "all") return t("All ({count, number})", { count });
  if (choice === "agent") return t("Co-authored ({count, number})", { count });
  return t("Mine ({count, number})", { count });
}

export function CoAuthoredToggle({
  value,
  onChange,
  counts,
}: {
  value: CoAuthored | undefined;
  onChange: (next: CoAuthored | undefined) => void;
  counts?: { all: number; agent: number; mine: number };
}) {
  return (
    <View
      accessibilityRole="tablist"
      accessibilityLabel="Who wrote it"
      className="bg-muted flex-row self-start rounded-lg p-0.5"
    >
      {CHOICES.map((c) => {
        const on = (value ?? "all") === c;
        return (
          <Pressable
            key={c}
            testID={`coauthored-${c}`}
            accessibilityRole="tab"
            accessibilityState={{ selected: on }}
            onPress={() => onChange(c === "all" ? undefined : c)}
            hitSlop={{ top: 6, bottom: 6 }}
            className={`min-h-8 justify-center rounded-md px-3 ${on ? "bg-card" : ""}`}
          >
            <Text
              className={`text-sm ${on ? "text-foreground font-semibold" : "text-muted-foreground"}`}
            >
              {choiceLabel(c, counts?.[c])}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}
