// One side of a block on a review card: its language as a chip, then its
// runs. The source reads in the muted ink and the sans face; the translation
// in the translation's teal ink and a serif face, its chip tinted to match,
// so the two never read alike. Every review card draws its runs through this
// one component, so the run renderer behind it changes in one place.
import type { Run } from "@neokapi/kapi-format";
import type { ReactNode } from "react";
import { Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

import { RunText } from "./RunText";

export type ReviewSide = "source" | "translation";

/** The language chip beside a side: its tag, exactly as given. */
export function LanguageChip({
  locale,
  side,
  testID,
}: {
  locale: string;
  side: ReviewSide;
  testID?: string;
}) {
  const translation = side === "translation";
  return (
    <View
      testID={testID}
      accessibilityLabel={
        translation ? t("Translation, {locale}", { locale }) : t("Source, {locale}", { locale })
      }
      className={`rounded-md px-1.5 py-0.5 ${translation ? "bg-translation-chip" : "bg-muted"}`}
    >
      <Text
        className={`font-mono text-[11px] font-semibold ${translation ? "text-translation" : "text-muted-foreground"}`}
      >
        {locale}
      </Text>
    </View>
  );
}

export function ReviewRuns({
  runs,
  side,
  locale,
  size,
  testID,
  badge,
}: {
  runs: readonly Run[];
  side: ReviewSide;
  /** The side's language tag; without one the chip is left out. */
  locale?: string;
  size: "base" | "lg" | "xl";
  testID?: string;
  /** Drawn after the language chip, on the side's label line. */
  badge?: ReactNode;
}) {
  const translation = side === "translation";
  return (
    <View className="gap-1.5">
      <View testID={testID ? `${testID}-label` : undefined} className="flex-row items-center gap-2">
        <Text
          className={`text-xs font-semibold tracking-wide uppercase ${translation ? "text-translation" : "text-muted-foreground"}`}
        >
          {translation ? t("Translation") : t("Source")}
        </Text>
        {locale ? <LanguageChip locale={locale} side={side} testID={`${testID}-locale`} /> : null}
        {badge}
      </View>
      {runs.length > 0 ? (
        <RunText
          runs={runs}
          size={size}
          muted={!translation}
          tone={translation ? "translation" : undefined}
          testID={testID}
        />
      ) : (
        <Text className="text-muted-foreground text-lg italic">
          {translation ? t("No translation yet.") : t("No source text.")}
        </Text>
      )}
    </View>
  );
}
