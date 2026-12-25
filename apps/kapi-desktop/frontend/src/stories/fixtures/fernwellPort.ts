/**
 * The Fernwell fixtures through the reads of a preview, for its stories and its
 * tests. `docs/billing.md` reads as its findings quote it, and every other
 * place is one of the KapiMart site, which the questions in Rules count.
 */

import type { PassageMark, PassageUnit } from "@neokapi/contract-types";
import type { ProjectScreensPort } from "@neokapi/project-screens";
import {
  DECIDE_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
  readKapiMart,
} from "@neokapi/project-screens/fixtures";
import type { PassageRead } from "@neokapi/ui-primitives/passage";
import { memoryPassages, memoryUnit } from "../memoryPassages";

const DOC = READER_WITH_FIXES.path;

const units: PassageUnit[] = READER_WITH_FIXES.blocks.map((b, i) =>
  memoryUnit(DOC, b.id, i ? "paragraph" : "heading", b.runs, i ? {} : { level: 1 }),
);

const marks: PassageMark[] = READER_WITH_FIXES.blocks.flatMap((b) =>
  b.findings.map((f) => ({
    kind: "finding" as const,
    id: f.id,
    ref: { doc: DOC, block: b.id },
    title: f.label,
    ...(f.position && { span: f.position }),
    ...(f.fails && { fails: true }),
    ...(f.fix && { fix: f.fix }),
  })),
);

const readBilling = memoryPassages([{ doc: DOC, title: "Billing", format: "markdown", units }]);

/** Reads docs/billing.md with its findings, or a place of the KapiMart site. */
export const readFernwell: PassageRead = async (request) =>
  request.ref.doc === DOC ? { ...(await readBilling(request)), marks } : readKapiMart(request);

export const FERNWELL_PORT: ProjectScreensPort = {
  overviewSummary: async () => MAP_PENDING,
  readerFile: async () => READER_WITH_FIXES,
  decideView: async () => DECIDE_VIEW,
  keptRules: async () => KEPT_RULES,
  passage: readFernwell,
};
