// The segmented control that narrows a deck by who wrote its cards: every
// card, those an agent co-authored, or those of them the reader directed.
// The server applies the choice; the app only sends it. With counts, each
// choice names how many cards it holds.
import type { CoAuthored } from "@neokapi/bowrain-client";
import { Pressable, Text, View } from "react-native";
import { useTranslation } from "react-i18next";

const CHOICES = ["all", "agent", "mine"] as const;

export function CoAuthoredToggle({
  value,
  onChange,
  counts,
}: {
  value: CoAuthored | undefined;
  onChange: (next: CoAuthored | undefined) => void;
  counts?: { all: number; agent: number; mine: number };
}) {
  const { t } = useTranslation();
  return (
    <View
      accessibilityRole="tablist"
      accessibilityLabel={t("coauthored.label")}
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
              {counts ? t(`coauthored.${c}Count`, { count: counts[c] }) : t(`coauthored.${c}`)}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}
