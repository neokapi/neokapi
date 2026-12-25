// One item of each kind that waits for a decision, for the stories and the
// tests of the review queue's panes.
import type { ContextCard, ContextItemRef } from "@neokapi/bowrain-client";
import type { PassageRole, PassageUnit } from "@neokapi/contract-types";
import type { Run } from "@neokapi/kapi-format";
import type { QueueConflict, QueueEntry } from "@neokapi/project-screens";
import { reportedIn } from "@neokapi/project-screens/fixtures";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import type { BlockInfo, SourceProposal } from "../types/api";
import type { ChangeSetDetail } from "../types/brand-graph";
import { sampleProject } from "./fixtures";
import { mockRevision, mockSourceRevision } from "./mockContentChanges";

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
    source: { rev: mockSourceRevision(waitingBlock()), runs: [{ text: source }] },
    edition: {
      rev: mockRevision(waitingBlock(), waitingPlace.edition),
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
  may_withdraw: true,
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
  translation: {
    term: "tracking page",
    proposed: "sporingsside",
    forms: ["sporingssiden", "sporingssider", "sporingssidene"],
    locale: "nb",
  },
  writes: [
    {
      definition: "Where a parcel is now.",
      applies: "project",
      terms: [
        { text: "tracking page", locale: "en", status: "approved" },
        { text: "sporing", locale: "nb", status: "deprecated" },
        {
          text: "sporingsside",
          locale: "nb",
          status: "preferred",
          forms: ["sporingssiden", "sporingssider", "sporingssidene"],
        },
      ],
      was: {
        definition: "Where a parcel is now.",
        applies: "project",
        terms: [
          { text: "tracking page", locale: "en", status: "approved" },
          { text: "sporing", locale: "nb", status: "deprecated" },
        ],
      },
    },
  ],
  write_count: 1,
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

/** A change to a term that a translator suggested. */
export const suggestedTermEntry: QueueEntry = {
  id: "op-1",
  kind: "suggestion",
  line: "Change the term “tracking page”",
  term: { item: { kind: "op", id: "op-1" }, text: "tracking page", edit: true },
};

export const suggestedTermCard = {
  item: { kind: "op", id: "op-1" },
  kind: "concept",
  revision: "op-1",
  base_revision: "base-1",
  status: "suggested",
  writes: [
    {
      definition: "The page that shows where an order is.",
      advisory: true,
      applies: "projects",
      projects: ["Returns portal", "Storefront"],
      more_details: true,
      terms: [
        {
          text: "tracking page",
          locale: "en",
          status: "approved",
          forms: ["tracking pages"],
          validity: { valid_to: "2027-06-30T00:00:00Z" },
        },
        { text: "sporingsside", locale: "nb", status: "approved" },
        { text: "suivi", locale: "fr", status: "forbidden" },
      ],
      was: {
        definition: "Where an order is.",
        applies: "projects",
        projects: ["Returns portal", "Storefront"],
        terms: [
          { text: "tracking page", locale: "en", status: "approved" },
          { text: "sporing", locale: "nb", status: "approved" },
          { text: "suivi", locale: "fr", status: "admitted" },
        ],
      },
    },
  ],
  write_count: 1,
  where: { level: "project" },
  author: { name: "Maria Schmidt", kind: "person" },
  own_work: false,
  actions: ["keep", "reject"],
} as ContextCard;

/** A suggestion that takes terms out and changes the links between others. */
export const removedTermsEntry: QueueEntry = {
  id: "op-2",
  kind: "suggestion",
  line: "Remove “parcel page” from the terms, and 1 more · Change links between terms: 3",
  term: {
    item: { kind: "op", id: "op-2" },
    text: "",
    removes: "parcel page",
    removes_more: 1,
    links: 3,
  },
};

export const removedTermsCard = {
  ...suggestedTermCard,
  item: { kind: "op", id: "op-2" },
  revision: "op-2",
  writes: undefined,
  write_count: undefined,
  removed: [
    { text: "parcel page", locale: "en", applies: "project" },
    { text: "waybill", locale: "en", applies: "projects", stays: true },
  ],
  removed_count: 2,
  links: { added: 1, removed: 2 },
} as ContextCard;

/** A suggested term that also applies where the reader does not manage terms. */
export const elsewhereTermCard = {
  ...suggestedTermCard,
  actions: ["reject"],
  keep_refused: "elsewhere",
} as ContextCard;

/** A suggestion that names a term of a project the card does not belong to. */
export const otherProjectTermEntry: QueueEntry = {
  id: "op-3",
  kind: "suggestion",
  line: "Change a term of another project",
  term: { item: { kind: "op", id: "op-3" }, text: "tracking page", other_project: true },
};

export const otherProjectTermCard = {
  ...suggestedTermCard,
  item: { kind: "op", id: "op-3" },
  revision: "op-3",
  writes: [
    {
      definition: "The page that shows where an order is.",
      terms: [{ text: "tracking page", locale: "en", status: "approved" }],
      other_project: true,
    },
  ],
  actions: ["reject"],
  keep_refused: "other_project",
} as ContextCard;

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

const link = (href: string) => ({
  id: "1",
  type: "link:hyperlink",
  data: `<a href="${href}">`,
  equiv: "",
  attrs: { href },
});
const linkEnd = { pcClose: { id: "1", type: "link:hyperlink", data: "</a>" } };
const seats = { ph: { id: "2", type: "code:variable", data: "{seats}", equiv: "{seats}" } };
const plan = { ph: { id: "2", type: "code:variable", data: "{plan}", equiv: "{plan}" } };

/** A text that changed in Bowrain and in its file, in words alone. */
export const conflictTexts: QueueConflict = {
  field: "source",
  server_runs: [{ text: "Each invoice lists every seat on your plan." }],
  pushed_runs: [{ text: "An invoice names the seats of your plan." }],
  by: { id: "u-maria", name: "Maria Lind" },
  revision: "r:01+r:02",
};

/** The same, where the codes of the two texts differ as well. */
export const conflictWithCodes: QueueConflict = {
  ...conflictTexts,
  server_runs: [
    { text: "Your plan has " },
    seats,
    { text: " seats. " },
    { pcOpen: link("/billing/seats") },
    { text: "Change the number of seats" },
    linkEnd,
    { text: " when your team grows." },
  ],
  pushed_runs: [
    { text: "Your " },
    plan,
    { text: " plan has enough seats. " },
    { pcOpen: link("/account/plan") },
    { text: "Change the number of seats" },
    linkEnd,
    { text: " when your team grows." },
  ],
};

const paragraph = [
  "You pay for each seat from the day you add it.",
  "When you remove a seat, the rest of the month is taken off your next invoice.",
  "The administrator of the workspace gets a copy of every invoice by email,",
  "and finds the earlier ones on the billing page for seven years.",
  "If your company needs an order number on its invoices, write it in the billing details",
  "before the first day of the month, and it is on every invoice after that.",
].join(" ");

/** The same, for a long text that differs in a few words. */
export const conflictLong: QueueConflict = {
  ...conflictTexts,
  server_runs: [{ text: `${paragraph} ${paragraph}` }],
  pushed_runs: [
    {
      text: `${paragraph.replace("the rest of the month", "what is left of the month")} ${paragraph.replace("seven years", "ten years")}`,
    },
  ],
};

/** A text that somebody changed in Bowrain and that its file no longer has. */
export const conflictRemoved: QueueConflict = {
  field: "removed",
  server_runs: conflictTexts.server_runs,
  tool: "github",
  revision: "r:01+",
};

/** Where the text of a conflict stands: a section of a help page. */
export const conflictPlace = { doc: "help/billing.html", block: "u-invoice" };

/** An entry of the queue about a conflict. */
export const conflictEntry = (conflict: QueueConflict = conflictTexts): QueueEntry => ({
  id: "cf-1",
  kind: "conflict",
  line: "An invoice names the seats of your plan.",
  project: sampleProject.id,
  stream: "main",
  place: conflictPlace,
  at: "2026-12-21T09:00:00Z",
  conflict,
});

/** Reads the document of a conflict, which holds the server's text. */
export const readConflict =
  ({ server_runs }: QueueConflict = conflictTexts): PassageRead =>
  async ({ ref }) => {
    const { doc } = conflictPlace;
    const unit = (block: string, role: PassageRole, runs: Run[]): PassageUnit => ({
      ref: { doc, block },
      role,
      ...(role === "heading" ? { level: 2 } : {}),
      source: { rev: "r:0a1b2c3d4e5f6071", runs },
    });
    return {
      schema: "kapi.passage/v1",
      ref: { ...ref, block: conflictPlace.block },
      document: {
        doc,
        title: "Billing",
        format: "html",
        language: "en-US",
        owner: { kind: "repository", name: "acme/billing" },
      },
      container: { kind: "section", title: "Your invoices", more_before: true, more_after: true },
      units: [
        unit("u-title", "heading", [{ text: "Your invoices" }]),
        unit("u-when", "paragraph", [{ text: "You get an invoice on the first of the month." }]),
        unit(conflictPlace.block, "paragraph", server_runs),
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
