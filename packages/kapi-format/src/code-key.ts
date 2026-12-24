import type { Run } from "./block.ts";
import { projectRuns, type ModelRunSpec } from "./run-projection.ts";

const key = (role: string, type: string, form: string) => JSON.stringify([role, type, form]);

const KEYS: ModelRunSpec<string | undefined> = {
  text: { dropped: "text is no code" },
  ph: ({ ph }) => key("ph", ph.type, ph.data || ph.id),
  pcOpen: ({ pcOpen }) => key("open", pcOpen.type, pcOpen.data || pcOpen.id),
  pcClose: ({ pcClose }) => key("close", pcClose.type, pcClose.data || pcClose.id),
  sub: ({ sub }) => key("sub", "", sub.ref),
  plural: { dropped: "a plural is a structure of the text" },
  select: { dropped: "a select is a structure of the text" },
  fallback: (kind) => key("unknown", kind, ""),
};

/**
 * A key to compare the codes of two texts by: equal for two that the file
 * writes the same, whatever their ids. Undefined for a run that is no code.
 *
 * It holds the native form, so no surface shows it. `codeDisplays` makes what a
 * person sees.
 */
export function codeKey(run: Run): string | undefined {
  return projectRuns([run], KEYS)[0];
}
