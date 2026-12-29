// The numbers and dates that a fix changes: each old value with its new one, and a
// mark on a value that is gone or new. An empty list gives "Same numbers and
// dates", and without a list the view is left out.
import type { ValueChange } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { Text, View } from "react-native";

export function ChangedValues({ values }: { values?: readonly ValueChange[] | null }) {
  if (!values) return null;
  if (values.length === 0) {
    return (
      <Text testID="changed-values" className="text-muted-foreground text-sm">
        {t("Same numbers and dates")}
      </Text>
    );
  }
  return (
    <View testID="changed-values" className="gap-1">
      <Text className="text-muted-foreground text-sm">{t("Changed numbers and dates")}</Text>
      {values.map(({ was, now }, i) => (
        <View
          key={i}
          accessible
          accessibilityLabel={label(was, now)}
          className="flex-row flex-wrap items-center gap-2"
        >
          {was ? <Text className="text-muted-foreground text-base line-through">{was}</Text> : null}
          {was && now ? <Text className="text-muted-foreground text-base">→</Text> : null}
          {now ? <Text className="text-foreground text-base font-medium">{now}</Text> : null}
          {was && now ? null : (
            <Text className="bg-muted text-muted-foreground rounded-md px-1.5 text-xs">
              {now
                ? t("New", "a number or a date that a proposed text adds")
                : t("Gone", "a number or a date that a proposed text leaves out")}
            </Text>
          )}
        </View>
      ))}
    </View>
  );
}

function label(was?: string, now?: string): string {
  if (was && now) return t("{was} becomes {now}", { was, now });
  return now ? t("New: {value}", { value: now }) : t("Gone: {value}", { value: was ?? "" });
}
