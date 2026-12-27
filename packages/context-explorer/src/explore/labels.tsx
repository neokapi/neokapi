// The words and marks Explore's pages use for kinds and relations (Apache-2.0).

import type { ComponentType } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import { AudioLines, FileText, Folder, MapPin, Pilcrow, Stamp, Tag, User } from "lucide-react";
import type { MapAxis, MapTile, NodeKind } from "../types";
import { lastSegment } from "./model";
import { parseRange } from "./slice";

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
 * An axis's name: the recipe's display name when it declares one, else a
 * translated name for the axes kapi knows, else the axis as written.
 */
export function axisLabel(axis: Pick<MapAxis, "name" | "label"> | string): string {
  const name = typeof axis === "string" ? axis : axis.name;
  const label = typeof axis === "string" ? undefined : axis.label;
  if (label) return label;
  switch (name) {
    case "brand":
      return t("Brand");
    case "product":
      return t("Product");
    case "channel":
      return t("Channel");
    case "mode":
      return t("Mode");
    case "market":
      return t("Market");
    case "audience":
      return t("Audience");
    case "surface":
      return t("Surface");
    case "collection":
      return t("Collection");
    case "file":
      return t("File");
    default:
      return name;
  }
}

/** A range value as a person reads it: `13 to 17 years`, `18 and over`. */
export function rangeLabel(value: string, unit?: string): string {
  const r = parseRange(value);
  if (!r) return value;
  if (r.low !== undefined && r.high !== undefined) {
    return unit
      ? t("{low} to {high} {unit}", { low: r.low, high: r.high, unit })
      : t("{low} to {high}", { low: r.low, high: r.high });
  }
  if (r.low !== undefined) {
    return unit
      ? t("{low} {unit} and over", { low: r.low, unit })
      : t("{low} and over", { low: r.low });
  }
  return unit
    ? t("up to {high} {unit}", { high: r.high ?? 0, unit })
    : t("up to {high}", { high: r.high ?? 0 });
}

/**
 * What a slice's tile is called: its label (a place's name), a range by its
 * interval, a file by its name, and the files on no value as "Not set".
 */
export function sliceValueLabel(tile: MapTile, axis: MapAxis | undefined): string {
  const value = tile.value ?? tile.ref.id;
  if (!value) return t("Not set");
  if (tile.ref.label) return tile.ref.label;
  if (axis?.kind === "range") return rangeLabel(value, axis.unit);
  if (tile.ref.kind === "document") return lastSegment(value);
  return value;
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
      return t("Contains");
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
    case "rules":
      return t("Rules");
    case "findings":
      return t("Findings");
    case "revisions":
      return t("Revisions");
    case "suggestions":
      return t("Suggestions");
    default:
      return relation;
  }
}
