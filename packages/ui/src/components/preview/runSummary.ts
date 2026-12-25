import {
  CODE_KIND_WORDS,
  humanCodeName,
  pageTexts,
  placeholderWord,
  projectRunsText,
  type PageTexts,
  type RunSpec,
} from "@neokapi/kapi-format";
import type { Run } from "./types";

// A collapsed inspector label carries code tokens as well as literal text.
// Annotation-offset projections deliberately give codes zero width and cannot
// serve as a display summary.
const summary = (texts: PageTexts): RunSpec<Run, string> => ({
  text: (run) => run.text ?? "",
  // What the page shows as text is text; any other placeholder is named.
  ph: (run) => texts(run.ph ?? {}) ?? `⟨${placeholderWord(run.ph ?? {}, texts)}⟩`,
  // A paired code's content reads as it is; the code itself adds no word.
  pcOpen: () => "",
  pcClose: () => "",
  sub: (run) => `⟨${humanCodeName(run.sub?.equiv, run.sub?.ref) ?? CODE_KIND_WORDS.content}⟩`,
  plural: (run) =>
    `⟨${humanCodeName(run.plural?.pivot) ?? "value"}: ${branches(run.plural?.forms ?? {})}⟩`,
  select: (run) =>
    `⟨${humanCodeName(run.select?.pivot) ?? "value"}: ${branches(run.select?.cases ?? {})}⟩`,
  fallback: () => `⟨${CODE_KIND_WORDS.unknown}⟩`,
});

function branches(values: Record<string, Run[]>): string {
  return Object.entries(values)
    .map(([key, runs]) => `${key}: ${runSummary(runs)}`)
    .join("; ");
}

export function runSummary(runs: Run[] | undefined): string {
  return projectRunsText(runs, summary(pageTexts(runs)));
}
