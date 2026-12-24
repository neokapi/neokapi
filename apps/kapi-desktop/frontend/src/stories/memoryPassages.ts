/**
 * An in-memory reader of passages, for Storybook stories and component tests: a
 * few documents held as their units, and a check run whose findings are the
 * marks on them. It stands in for the Passage binding, which the Go tests drive
 * for real.
 */

import type {
  Passage,
  PassageAddress,
  PassageMark,
  PassageUnit,
  Run,
} from "@neokapi/contract-types";
import { PassageRefused, type PassageRead } from "@neokapi/ui-primitives/passage";
import { runsText } from "@neokapi/ui-primitives/preview";
import type { CheckRunResult, DesktopFinding } from "../types/api";

export interface MemoryDocument {
  doc: string;
  title: string;
  format: string;
  /** The heading the units sit under; the document's title when it has none. */
  section?: string;
  units: PassageUnit[];
}

/** The revision a text has here: its content, so a changed text has another one. */
export function memoryRev(runs: readonly Run[]): string {
  return `r:${JSON.stringify(runs)}`;
}

/** One unit of a document, with its translations by language. */
export function memoryUnit(
  doc: string,
  block: string,
  role: PassageUnit["role"],
  source: string | Run[],
  over: Partial<PassageUnit> = {},
): PassageUnit {
  const runs = typeof source === "string" ? [{ text: source }] : source;
  return { ref: { doc, block }, role, source: { rev: memoryRev(runs), runs }, ...over };
}

/** A finding's place and the revision there, as the backend writes them. */
export function placeAt(
  documents: readonly MemoryDocument[],
  at: PassageAddress,
): Pick<DesktopFinding, "place" | "rev"> {
  const unit = unitAt(documents, at);
  return { place: JSON.stringify(at), rev: (at.edition ? unit?.edition : unit?.source)?.rev };
}

function unitAt(documents: readonly MemoryDocument[], at: PassageAddress) {
  return documents.find((d) => d.doc === at.doc)?.units.find((u) => u.ref.block === at.block);
}

/** Reads the documents, with the findings of a check run as marks. */
export function memoryPassages(
  documents: readonly MemoryDocument[],
  result?: CheckRunResult,
): PassageRead {
  const marks: PassageMark[] = (result?.files ?? []).flatMap((file) =>
    file.findings.flatMap((f, i) => {
      if (!f.place) return [];
      const { doc, block, edition } = JSON.parse(f.place) as PassageAddress;
      return [
        {
          kind: "finding" as const,
          id: `${file.path}#${i}`,
          ref: { doc, block, ...(edition && !f.position ? { edition } : {}) },
          title: f.message,
          ...(f.position ? { span: f.position } : {}),
          ...(f.suggestion ? { suggestion: f.suggestion } : {}),
          ...(f.fails ? { fails: true } : {}),
        },
      ];
    }),
  );
  return ({ ref }) => {
    const document = documents.find((d) => d.doc === ref.doc);
    const refuse = (field: string, message: string) =>
      Promise.reject(new PassageRefused({ code: "not_found", field, message }));
    if (!document) return refuse("doc", `${ref.doc} is not in the project`);
    const unit = document.units.find((u) => u.ref.block === ref.block);
    if (ref.block && !unit) return refuse("block", `${ref.doc} has no block ${ref.block}`);
    const passage: Passage = {
      schema: "kapi.passage/v1",
      ref,
      document: {
        doc: document.doc,
        title: document.title,
        format: document.format,
        language: "en",
      },
      container: {
        kind: document.section ? "section" : "document",
        title: document.section ?? document.title,
        more_before: false,
        more_after: false,
      },
      // A translation is read only when its language is asked for.
      units: document.units.map(({ edition, ...u }) =>
        ref.edition ? { ...u, edition: edition ?? { rev: "absent", runs: [] } } : u,
      ),
      rung: "laid_out",
      ladder: [
        { rung: "live", reached: false, why: "no_component" },
        { rung: "rendered", reached: false, why: "no_rendering" },
        { rung: "laid_out", reached: true },
        { rung: "neighbours", reached: true },
      ],
      marks: marks.filter((m) => m.ref.doc === ref.doc),
      ...(ref.words && unit ? { words: wordsIn(marks, ref, unit) } : {}),
    };
    return Promise.resolve(passage);
  };
}

/** Where the words an address names sit: the span of the finding that named them. */
function wordsIn(
  marks: readonly PassageMark[],
  ref: PassageAddress,
  unit: PassageUnit,
): Passage["words"] {
  const text = (ref.edition ? unit.edition : unit.source)?.runs ?? [];
  if (!runsText(text).includes(ref.words ?? "")) return { found: false };
  const span = marks.find((m) => {
    if (m.ref.block !== ref.block || m.span?.kind !== "range") return false;
    const run = text[m.span.start?.run ?? 0];
    const from = m.span.start?.offset ?? 0;
    return run && "text" in run && run.text?.startsWith(ref.words ?? "", from);
  })?.span;
  return { found: true, ...(span ? { span } : {}), count: 1 };
}
