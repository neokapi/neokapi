// The other forms of the words a term rule avoids, each with what to write in
// its place and a button that takes it out. A keep takes the ones that are shown.
import { shown } from "@neokapi/kapi-format";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Pressable, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { formText, type WordForms } from "../lib/wordForms";

export function WordFormsLine({ forms }: { forms: WordForms }) {
  const muted = String(useCSSVariable("--color-muted-foreground"));
  return (
    <View testID="word-forms" className="flex-row flex-wrap items-center gap-2">
      <Text className="text-muted-foreground text-sm">
        {t("Also:", "before the other forms of the words a rule avoids")}
      </Text>
      {forms.left.map((f) => (
        <View
          key={f.form}
          className="border-border min-h-11 max-w-full flex-row items-center rounded-xl border pl-3"
        >
          <Text testID="word-form" translate="no" className="text-foreground shrink text-base">
            {formText(f)}
          </Text>
          <Pressable
            testID="word-form-remove"
            accessibilityRole="button"
            accessibilityLabel={t("Leave out {form}", "a form of a word, on Suggestions", {
              form: shown(f.form),
            })}
            disabled={forms.fixed}
            onPress={() => forms.leaveOut(f.form)}
            className={`min-h-11 min-w-11 items-center justify-center ${forms.fixed ? "opacity-35" : "active:opacity-70"}`}
          >
            <Ionicons name="close" size={16} color={muted} />
          </Pressable>
        </View>
      ))}
      {forms.changed ? (
        <Pressable
          testID="word-forms-undo"
          accessibilityRole="button"
          disabled={forms.fixed}
          onPress={forms.undo}
          className={`min-h-11 justify-center px-2 ${forms.fixed ? "opacity-35" : "active:opacity-70"}`}
        >
          <Text className="text-primary text-sm font-medium">
            {t("Undo", "put back the forms that were left out")}
          </Text>
        </Pressable>
      ) : null}
    </View>
  );
}
