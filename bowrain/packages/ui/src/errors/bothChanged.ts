import { t } from "@neokapi/i18n-react/runtime";
import { BOTH_CHANGED } from "@neokapi/contract-types";
import type { BothChanged, ConceptField, FieldConflict, VoiceField } from "@neokapi/contract-types";
import { ApiError } from "./ApiError";

/** The refusal of a save that names a field somebody else changed, or null for another error. */
export function asBothChanged(err: unknown): BothChanged | null {
  if (!(err instanceof ApiError) || err.status !== 409) return null;
  const body = err.body as Partial<BothChanged> | undefined;
  return body?.code === BOTH_CHANGED && Array.isArray(body.fields) ? (body as BothChanged) : null;
}

/** What the screen calls the field, or the entry of it, that both changed. */
export function changedFieldName({ change, theirs }: FieldConflict): string {
  const entry = (change.was ?? change.now ?? theirs) as Record<string, unknown> | undefined;
  const called = change.key ?? entry?.text ?? (entry?.description || entry?.regex) ?? entry?.before;
  return typeof called === "string" && called ? called : fieldLabel(change.field);
}

function fieldLabel(field: ConceptField | VoiceField): string {
  switch (field) {
    case "definition":
      return t("Definition");
    case "domain":
      return t("Domain");
    case "do_not_translate":
      return t("Do not translate");
    case "terms":
      return t("Terms");
    case "name":
      return t("Name");
    case "description":
      return t("Description");
    case "min_score":
      return t("On-brand bar");
    case "tone.personality":
      return t("Personality");
    case "tone.formality":
      return t("Formality");
    case "tone.emotion":
      return t("Emotion");
    case "tone.humor":
      return t("Humor");
    case "tone.guidelines":
      return t("Guidelines");
    case "style.active_voice":
      return t("Active Voice");
    case "style.sentence_length":
      return t("Sentence Length");
    case "style.person_pov":
      return t("Point of View");
    case "style.contractions":
      return t("Contractions");
    case "style.prohibited_patterns":
      return t("Prohibited Patterns");
    case "style.required_patterns":
      return t("Required Patterns");
    case "style.comments":
      return t("Code comments");
    case "examples":
      return t("Examples");
    case "personas":
      return t("Personas");
    case "channels":
      return t("Channels");
    case "locales":
      return t("Languages");
  }
}
