// The words and marks Explore's pages use for kinds and relations (Apache-2.0).

import type { ComponentType } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { AudioLines, FileText, Folder, MapPin, Pilcrow, Stamp, Tag, User } from "lucide-react";
import type { NodeKind } from "../types";

/** The mark drawn beside a node of each kind. */
export const KIND_ICON: Record<NodeKind, ComponentType<{ className?: string }>> = {
  block: Pilcrow,
  concept: Tag,
  point: MapPin,
  collection: Folder,
  document: FileText,
  voice: AudioLines,
  decision: Stamp,
  person: User,
};

/** A node kind's name, singular, in sentence case. */
export function kindLabel(kind: NodeKind): string {
  switch (kind) {
    case "block":
      return t("Block");
    case "concept":
      return t("Term");
    case "point":
      return t("Place");
    case "collection":
      return t("Collection");
    case "document":
      return t("File");
    case "voice":
      return t("Voice profile");
    case "decision":
      return t("Decision");
    case "person":
      return t("Person");
  }
}

/**
 * A shelf's title, from the subject's side. `kind` is the subject's kind,
 * because one relation reads differently from each end: a block's `sits_at` is
 * where it is shown, a term's is where it is used.
 */
export function shelfTitle(relation: string, subject: NodeKind): string {
  switch (relation) {
    case "uses_term":
      return t("Terms in it");
    case "used_in":
      return t("Used in");
    case "used_with":
      return t("Often used with");
    case "sits_at":
      return subject === "concept" ? t("Where it's used") : t("Shown on");
    case "in_collection":
      return t("In collection");
    case "same_document":
      return t("Next to it in the file");
    case "blessed_by":
      return t("Decided");
    case "blesses":
      return t("Decides");
    case "decided_by":
      return t("Decided by");
    case "decided":
      return t("Decisions");
    case "holds":
      return t("Holds");
    case "binds":
      return t("Voice profile");
    case "governs":
      return t("Governs");
    case "same_point_kind":
      return t("Same place and kind");
    case "similar_wording":
      return t("Similar wording");
    case "previous_versions":
      return t("Previous versions");
    case "same_terms":
      return t("Same terms");
    default:
      return relation;
  }
}
