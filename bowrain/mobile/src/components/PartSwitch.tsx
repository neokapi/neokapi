// The switch between the parts of a tab, at the top of the tab's first
// screen. A part may carry the count of what waits on it.
import { Pressable, Text, View } from "react-native";
import { activeLocale } from "@neokapi/i18n-react/runtime";

import { formatCount } from "../lib/format";
import { useLargeText } from "../lib/textScale";

export interface TabPart<P extends string> {
  key: P;
  label: string;
  /** What waits on the part. */
  count?: number;
  /** What a screen reader says for the part, when that is more than its label. */
  spoken?: string;
}

export function PartSwitch<P extends string>({
  parts,
  value,
  onChange,
  testID,
}: {
  parts: readonly TabPart<P>[];
  value: P;
  onChange: (part: P) => void;
  /** Names the switch; each part is `<testID>-<key>`. */
  testID: string;
}) {
  // Side by side, two labels at a large text size are cut off.
  const { large } = useLargeText();
  return (
    <View
      accessibilityRole="tablist"
      className={`bg-muted mx-4 rounded-xl p-1 ${large ? "" : "flex-row"}`}
      testID={testID}
    >
      {parts.map(({ key, label, count = 0, spoken }) => {
        const on = value === key;
        return (
          <Pressable
            key={key}
            testID={`${testID}-${key}`}
            accessibilityRole="tab"
            accessibilityState={{ selected: on }}
            accessibilityLabel={spoken ?? label}
            onPress={() => onChange(key)}
            className={`min-h-10 flex-row items-center justify-center gap-1.5 rounded-lg px-2 ${large ? "" : "flex-1"} ${on ? "bg-card" : ""}`}
          >
            <Text
              numberOfLines={1}
              className={`shrink text-sm ${on ? "text-foreground font-semibold" : "text-muted-foreground"}`}
            >
              {label}
            </Text>
            {count > 0 ? (
              <View className={`rounded-full px-1.5 ${on ? "bg-primary/10" : "bg-card"}`}>
                <Text
                  className={`text-[11px] font-semibold tabular-nums ${on ? "text-primary" : "text-muted-foreground"}`}
                >
                  {formatCount(count, activeLocale())}
                </Text>
              </View>
            ) : null}
          </Pressable>
        );
      })}
    </View>
  );
}
