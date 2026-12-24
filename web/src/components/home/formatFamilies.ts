// What web/plugins/front-page.mjs hands the front page, and the families of
// formats it lists, in its order. The ids of the families are the
// reference's, with "plugin" for a format a plugin brings, which has none.

export const FAMILY_IDS = [
  "office-doc",
  "rich-markup",
  "catalog-keyvalue",
  "data-config",
  "plain-text",
  "subtitle-timedtext",
  "bilingual-interchange",
  "binary-readonly",
  "plugin",
] as const;

export type FamilyId = (typeof FAMILY_IDS)[number];

/** The formats of one family, the best supported first. */
export interface FormatFamily {
  id: FamilyId;
  formats: { id: string; name: string; level: number; writes: boolean }[];
}

export interface FrontPageData {
  families: FormatFamily[];
  /** The size of the engine's download, where the build has one. */
  engineMegabytes: number | null;
}
