import { t } from "@neokapi/i18n-react/runtime";

/** Who decides a change to a voice that the reader may only suggest. */
export function whoDecidesVoices(): string {
  return t("A member who manages voice profiles in the whole workspace decides it.");
}

/** Who decides terms that the reader may only suggest. */
export function whoDecidesTerms(): string {
  return t("A member who manages terms in the whole workspace decides on them.");
}

/** Said before a change to a voice is saved, to a member who may only suggest it. */
export function VoiceIsSuggested() {
  return (
    <p data-slot="voice-suggests" className="text-sm text-muted-foreground">
      {t("Your change is a suggestion.")} {whoDecidesVoices()}
    </p>
  );
}
