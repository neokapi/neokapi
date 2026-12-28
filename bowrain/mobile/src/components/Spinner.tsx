// The two places a spinner is drawn: in a button somebody pressed, and at the
// end of a list while its next rows load. A first load shows a skeleton
// (Skeleton.tsx), and pull to refresh has the system's own spinner.
import { t } from "@neokapi/i18n-react/runtime";
import { ActivityIndicator, View } from "react-native";

/** In a button somebody pressed. A screen reader reads the button, which is busy. */
export function ButtonSpinner({ color }: { color?: string }) {
  return (
    <ActivityIndicator
      color={color}
      accessible={false}
      accessibilityElementsHidden
      importantForAccessibility="no-hide-descendants"
    />
  );
}

/** At the end of a list, while its next rows load. */
export function MoreSpinner() {
  return (
    <View className="items-center p-4">
      <ActivityIndicator accessibilityLabel={t("Loading")} />
    </View>
  );
}
