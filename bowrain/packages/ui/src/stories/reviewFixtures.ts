// One item of each kind that waits for a decision, for the stories and the
// tests of the review queue's panes.
import type { ContextCard, ContextItemRef } from "@neokapi/bowrain-client";
import type { PassageRole, PassageUnit } from "@neokapi/contract-types";
import type { QueueEntry } from "@neokapi/project-screens";
import { reportedIn } from "@neokapi/project-screens/fixtures";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import type { BlockInfo, SourceProposal } from "../types/api";
import type { ChangeSetDetail } from "../types/brand-graph";
import { sampleProject } from "./fixtures";

/** Where the KapiMart site writes "shop". */
export const [shopPlace, ...morePlaces] = reportedIn("shop", "store").places;

/** A block with one translation that waits. */
export function waitingBlock(over: Partial<BlockInfo> = {}): BlockInfo {
  return {
    id: "b1",
    source: "Reset your password",
    targets: { "fr-FR": { text: "Réinitialisez votre mot de passe", status: "translated" } },
    translatable: true,
    properties: {},
    ...over,
  };
}

export const translationEntry: QueueEntry = {
  id: "b1::fr-FR",
  kind: "translation",
  line: "Reset your password",
  project: sampleProject.id,
  stream: "main",
  block_id: "b1",
  locale: "fr-FR",
};

/** Where the waiting translation stands: a help page, in the section it opens. */
export const waitingPlace = { doc: "help/account.html", block: "b1", edition: "fr-FR" };

/** Reads that page, with the waiting translation as it was last saved. */
export const readWaiting: PassageRead = async ({ ref }) => {
  const unit = (
    block: string,
    role: PassageRole,
    source: string,
    edition: string,
  ): PassageUnit => ({
    ref: { doc: waitingPlace.doc, block },
    role,
    ...(role === "heading" ? { level: 2 } : {}),
    source: { rev: "r:0a1b2c3d4e5f6071", runs: [{ text: source }] },
    edition: {
      rev: "r:1b2c3d4e5f60718a",
      runs: [{ text: edition }],
      status: block === "b1" ? "translated" : "established",
      waiting: block === "b1",
    },
  });
  return {
    schema: "kapi.passage/v1",
    ref: { ...ref, block: "b1" },
    document: { doc: waitingPlace.doc, title: "Your account", format: "html", language: "en-US" },
    container: {
      kind: "section",
      title: "Reset your password",
      more_before: true,
      more_after: false,
    },
    units: [
      unit("b1", "heading", "Reset your password", "Réinitialisez votre mot de passe"),
      unit(
        "b2",
        "paragraph",
        "We send you a link that works for an hour.",
        "Nous vous envoyons un lien valable une heure.",
      ),
    ],
    rung: "laid_out",
    ladder: [
      { rung: "live", reached: false, why: "no_component" },
      { rung: "rendered", reached: false, why: "no_copy" },
      { rung: "laid_out", reached: true },
      { rung: "neighbours", reached: true },
    ],
    marks: [],
  };
};

export const sampleProposal: SourceProposal = {
  id: "sp-1",
  workspace_id: "ws",
  project_id: sampleProject.id,
  item_name: "ui.json",
  block_id: "b1",
  kind: "text-fix",
  original_source: "Colour picker",
  proposed_source: "Color picker",
  rationale: "US English",
  found_in_locale: "fr-FR",
  finder_user: "u-maria",
  status: "open",
  created_at: "2026-12-20T09:00:00Z",
  updated_at: "2026-12-20T09:00:00Z",
};

export const sourceEntry: QueueEntry = {
  id: sampleProposal.id,
  kind: "source",
  line: sampleProposal.original_source,
  project: sampleProject.id,
};

/** A change to the terms that asks for "shop" where the site writes "store". */
export const sampleChange: ChangeSetDetail = {
  id: "cs-1",
  workspace_id: "ws-1",
  name: "Say shop",
  description: "One word for the place people buy.",
  status: "in_review",
  created_by: "u-alex",
  created_at: "2026-12-19T09:00:00Z",
  updated_at: "2026-12-19T09:00:00Z",
  governed: true,
  solo_review: false,
  ops: [
    {
      workspace_id: "ws-1",
      changeset_id: "cs-1",
      seq: 1,
      op: "term.status",
      payload: {
        concept_id: "c-shop",
        locale: "en-US",
        text: "store",
        from: "approved",
        to: "forbidden",
      },
      base_rev: 0,
      created_by: "u-alex",
      created_at: "2026-12-19T09:00:00Z",
    },
  ],
  reviews: [],
  pilots: [],
  concept_names: { "c-shop": "shop" },
  impact_summary: {
    total_blocks: 40,
    affected_blocks: 2,
    new_violations: 2,
    resolved: 0,
    words: 12,
    projects: 1,
    computed_at: "2026-12-19T09:00:00Z",
  },
  affected: [
    {
      project: "p1",
      project_name: "KapiMart",
      stream: "main",
      place: shopPlace,
      new_violations: 1,
    },
  ],
};

export const changeEntry: QueueEntry = {
  id: sampleChange.id,
  kind: "change",
  line: sampleChange.name,
};

export const termItem = {
  kind: "term_proposal",
  id: "c-1/nb",
} satisfies ContextItemRef;

export const termCard = {
  item: termItem,
  kind: "term_translation",
  revision: "r1",
  base_revision: "c1",
  translation: { term: "tracking page", proposed: "sporingsside", locale: "nb" },
  where: { level: "project" },
  author: { name: "claude", kind: "agent" },
  own_work: false,
  actions: ["keep", "edit", "reject"],
} as ContextCard;

export const termEntry: QueueEntry = {
  id: termItem.id,
  kind: "suggestion",
  line: "tracking page",
  locale: "nb",
  term: { item: termItem, text: "tracking page", translation: "sporingsside" },
};

export const sampleCorrection = {
  profile_id: "vp-1",
  term: "utilize",
  replacement: "use",
  corrections: 4,
  dimension: "vocabulary",
};

export const correctionEntry: QueueEntry = {
  id: "vp-1/utilize/use",
  kind: "suggestion",
  line: "utilize",
  correction: sampleCorrection,
};
