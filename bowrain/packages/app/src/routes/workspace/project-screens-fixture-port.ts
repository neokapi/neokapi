// A port over the project screens' Fernwell fixtures, for the route
// components' stories and tests.

import type { ProjectScreensPort, ScreenMember } from "@neokapi/project-screens";
import {
  DECIDE_VIEW,
  KEPT_RULES,
  MAP_PENDING,
  READER_WITH_FIXES,
  readKapiMart,
} from "@neokapi/project-screens/fixtures";

/** The Fernwell team: the reader, and a teammate. */
export const FERNWELL_MEMBERS: ScreenMember[] = [
  { id: "u-ada", name: "Ada Lind", me: true },
  { id: "u-mira", name: "Mira Holt" },
];

/** The Fernwell fixtures through a port with every action. */
export function fixtureScreensPort(over: Partial<ProjectScreensPort> = {}): ProjectScreensPort {
  return {
    overviewSummary: async () => MAP_PENDING,
    readerFile: async () => READER_WITH_FIXES,
    decideView: async () => DECIDE_VIEW,
    keptRules: async () => KEPT_RULES,
    passage: readKapiMart,
    decideConsequence: async (_id, form) => ({
      consequence: `${form} becomes the name in 3 blocks.`,
    }),
    decide: async (_id, answer) => ({
      answer,
      kept: answer === "keep" ? 1 : 0,
      dropped: answer === "drop" ? 1 : 0,
      later: answer === "later" ? 1 : 0,
    }),
    assign: async () => {},
    members: async () => FERNWELL_MEMBERS,
    runChecks: async () => {},
    ...over,
  };
}
