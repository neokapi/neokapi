// The fields a reviewer edits a proposed wording in before keeping it: the
// term, and for a proposed translation its other forms, each of which can be
// changed or taken out.
import {
  wordingForms,
  type ContextTermSuggestion,
  type ProposedWording,
  type WordingEdit,
} from "@neokapi/bowrain-client";
import { shown } from "@neokapi/kapi-format";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Pressable, Text, TextInput, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

/**
 * The size of the text in a field, without a line height. The classes `text-lg`
 * and `text-base` set one, and iOS cuts the letters below the line then.
 */
const FIELD_LARGE = "text-[18px]";
const FIELD = "text-[16px]";

/**
 * The text of a field with its hidden characters written as codes, where it
 * holds any: the field shows them as nothing, or shows the others out of order.
 */
function HiddenIn({ text }: { text: string }) {
  const said = shown(text);
  if (said === text) return null;
  return (
    <Text testID="wording-hidden" className="text-muted-foreground text-sm">
      {t("With its hidden characters: {text}", { text: said })}
    </Text>
  );
}

export function WordingFields({
  wording,
  withForms,
  edit,
  onEdit,
  testID,
}: {
  wording: ProposedWording & {
    /** What other members suggest, each of which a tap takes over. */
    suggested?: readonly ContextTermSuggestion[];
  };
  /** A proposed translation is kept with its forms; a rule's replacement has none. */
  withForms: boolean;
  edit: WordingEdit;
  onEdit: (edit: WordingEdit) => void;
  /** Names the term's field. */
  testID: string;
}) {
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const primary = String(useCSSVariable("--color-primary"));
  const forms = wordingForms(wording, edit);
  const setForms = (next: string[]) => onEdit({ text: edit.text, forms: next });
  return (
    <View className="gap-2">
      <TextInput
        testID={testID}
        accessibilityLabel={t("Your wording")}
        value={edit.text}
        onChangeText={(text) => onEdit({ ...edit, text })}
        autoFocus
        autoCapitalize="none"
        autoCorrect={false}
        className={`border-border text-foreground min-h-12 rounded-xl border px-3 py-2.5 ${FIELD_LARGE}`}
      />
      <HiddenIn text={edit.text} />
      {wording.suggested?.length ? (
        <View className="flex-row flex-wrap gap-2">
          {wording.suggested.map((s, i) => (
            <Pressable
              key={i}
              testID="wording-suggested"
              accessibilityRole="button"
              accessibilityLabel={t("Use “{term}”", { term: shown(s.text) })}
              onPress={() => onEdit({ text: s.text, forms: s.forms ?? [] })}
              className="bg-muted min-h-11 justify-center rounded-xl px-3 active:opacity-70"
            >
              <Text translate="no" className="text-foreground text-base">
                {shown(s.text)}
              </Text>
            </Pressable>
          ))}
        </View>
      ) : null}
      {withForms ? (
        <View testID="wording-forms" className="flex-row flex-wrap items-center gap-2">
          {forms.map((form, i) => (
            <View
              key={i}
              className="border-border min-h-11 max-w-full flex-row items-center rounded-xl border"
            >
              <TextInput
                testID="wording-form"
                accessibilityLabel={t("Form", "of a term")}
                value={form}
                onChangeText={(text) => setForms(forms.map((f, at) => (at === i ? text : f)))}
                autoFocus={form === ""}
                autoCapitalize="none"
                autoCorrect={false}
                className={`text-foreground min-w-16 shrink py-2 pl-3 ${FIELD}`}
              />
              <Pressable
                testID="wording-form-remove"
                accessibilityRole="button"
                accessibilityLabel={t("Remove “{form}”", { form: shown(form) })}
                onPress={() => setForms(forms.filter((_, at) => at !== i))}
                className="min-h-11 min-w-11 items-center justify-center active:opacity-70"
              >
                <Ionicons name="close" size={16} color={muted} />
              </Pressable>
            </View>
          ))}
          <Pressable
            testID="wording-form-add"
            accessibilityRole="button"
            onPress={() => setForms([...forms, ""])}
            className="min-h-11 flex-row items-center gap-1 px-2 active:opacity-70"
          >
            <Ionicons name="add" size={16} color={primary} />
            <Text className="text-primary text-sm font-medium">{t("Add form", "of a term")}</Text>
          </Pressable>
        </View>
      ) : null}
      {withForms ? <HiddenIn text={forms.join(", ")} /> : null}
    </View>
  );
}
