// The compact segmented control that picks which side of a block to read:
// Translation, Source or Both. The choice is the person's, remembered on the
// device (lib/reading.ts), so the deck and the context page agree.
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { READINGS, type Reading } from "../lib/reading";

export function ReadingToggle({
  value,
  onChange,
  testIDPrefix = "reading",
}: {
  value: Reading;
  onChange: (next: Reading) => void;
  /** Each segment's testID is `${testIDPrefix}-${reading}`. */
  testIDPrefix?: string;
}) {
  return (
    <View
      accessibilityRole="tablist"
      accessibilityLabel="Show"
      className="bg-muted flex-row self-start rounded-lg p-0.5"
    >
      {READINGS.map((r) => {
        const on = value === r;
        return (
          <Pressable
            key={r}
            testID={`${testIDPrefix}-${r}`}
            accessibilityRole="tab"
            accessibilityState={{ selected: on }}
            onPress={() => onChange(r)}
            hitSlop={{ top: 6, bottom: 6 }}
            className={`min-h-8 justify-center rounded-md px-3 ${on ? "bg-card" : ""}`}
          >
            <Text
              className={`text-sm ${on ? "text-foreground font-semibold" : "text-muted-foreground"}`}
            >
              {r === "translation" ? t("Translation") : r === "source" ? t("Source") : t("Both")}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}
