import { t } from "@neokapi/i18n-react/runtime";

/** What a voice profile scores, by the name a reader sees. */
export function dimensionLabel(dimension: string): string {
  switch (dimension) {
    case "vocabulary":
      return t("Vocabulary");
    case "tone":
      return t("Tone");
    case "style":
      return t("Style");
    case "clarity":
      return t("Clarity");
    case "compliance":
      return t("Compliance");
    default:
      return dimension;
  }
}
