import type { RunPath, StructureRead } from "@neokapi/contract-types";
import { projectRuns, type ModelRunSpec, type PluralForm, type Run } from "@neokapi/kapi-format";

import { placeholderText } from "./content";

/**
 * The plurals and selects of runs as a change-service read lists them, each
 * with the path that reaches it and every branch in placeholder form. One
 * inside a branch follows the one that holds it, with the path through that
 * branch.
 */
export function structuresOf(runs: readonly Run[], prefix: RunPath = []): StructureRead[] {
  return projectRuns(runs, STRUCTURES).flatMap((at, i) => at([...prefix, i]));
}

type AtPath = (path: RunPath) => StructureRead[];
const none: AtPath = () => [];

const STRUCTURES: ModelRunSpec<AtPath> = {
  text: () => none,
  ph: () => none,
  pcOpen: () => none,
  pcClose: () => none,
  sub: () => none,
  plural:
    ({ plural }) =>
    (path) => {
      const forms = Object.entries(plural.forms) as [PluralForm, Run[] | undefined][];
      return [
        {
          path,
          kind: "plural",
          pivot: plural.pivot,
          branches: Object.fromEntries(forms.map(([f, rs]) => [f, placeholderText(rs ?? [])])),
        },
        ...forms.flatMap(([f, rs]) => structuresOf(rs ?? [], [...path, { plural: f }])),
      ];
    },
  select:
    ({ select }) =>
    (path) => {
      const cases = Object.entries(select.cases);
      return [
        {
          path,
          kind: "select",
          pivot: select.pivot,
          branches: Object.fromEntries(cases.map(([c, rs]) => [c, placeholderText(rs)])),
        },
        ...cases.flatMap(([c, rs]) => structuresOf(rs, [...path, { select: c }])),
      ];
    },
  fallback: () => none,
};
