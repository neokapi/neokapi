// What a project's Home reads beside its summary: what waits in Review, the
// newest sessions, and where the languages stand.

import type { QueueCounts } from "@neokapi/project-screens";
import type { ConvergenceRead } from "../../hooks/useConvergence";
import type {
  ContextFeed,
  ContextFeedEntry,
  ConvergenceReport,
  LocaleCoverage,
} from "../../types/api";
import { CANDIDATE, IN_FORCE, feedEntry, feedGroup } from "./contextFeed";

const hour = 3_600_000;
const ago = (hours: number) => new Date(Date.now() - hours * hour).toISOString();

export const WAITING: QueueCounts = {
  kinds: [
    { kind: "suggestion", waiting: 5 },
    { kind: "source", waiting: 0 },
    { kind: "translation", waiting: 1240 },
  ],
  languages: [
    { locale: "de", waiting: 1040 },
    { locale: "nb", waiting: 200 },
  ],
};

export const NOTHING_WAITING: QueueCounts = {
  kinds: WAITING.kinds.map((k) => ({ ...k, waiting: 0 })),
  languages: [],
};

const language = (
  locale: string,
  collection: string,
  total: number,
  translated: number,
  established: number,
  shippable: boolean,
): LocaleCoverage => ({
  locale,
  collection,
  total,
  pct: { translated, established },
  gated: true,
  shippable,
});

export const REPORT: ConvergenceReport = {
  locales: [
    language("de", "docs", 1000, 100, 60, true),
    language("de", "app", 200, 88, 0, false),
    language("nb", "docs", 1000, 100, 100, true),
    language("nb", "app", 200, 100, 100, true),
  ],
  review: [],
};

export function convergenceRead(over: Partial<ConvergenceRead> = {}): ConvergenceRead {
  return {
    convergence: REPORT,
    plan: null,
    server: null,
    lastRunError: null,
    filesMissing: false,
    derivationError: null,
    isSuccess: true,
    ...over,
  };
}

/** What kapi counts by itself while it checks, which changes no rule. */
export const COUNTED = feedGroup({
  id: "check",
  actor: { kind: "tool", name: "check" },
  last: ago(0.2),
  entries: [
    feedEntry({ id: "31", kind: "signal", target: CANDIDATE.short, about: CANDIDATE.subject }),
  ],
});

/** A person's day: a rule recorded and kept at once, which is one change. */
export const KEPT_DAY = feedGroup({
  id: "day",
  actor: { kind: "person", name: "Ada" },
  last: ago(5),
  recorded: 1,
  kept: 1,
  entries: [
    feedEntry({
      id: "22",
      kind: "keep",
      status: "established",
      target: "21",
      about: IN_FORCE.subject,
    }),
    feedEntry({ id: "21", kind: "observe", status: "established", subject: IN_FORCE.subject }),
  ],
});

const insteadOf = (term: string, replacement: string): ContextFeedEntry["subject"] => ({
  kind: "term",
  term,
  replacement,
  describe: `term "${term}", use "${replacement}"`,
});

/** What an agent suggests after it read the files of the first-project sample. */
const SUGGESTED: ContextFeedEntry["subject"][] = [
  insteadOf("log in", "sign in"),
  insteadOf("e-mail", "email"),
  { kind: "note", text: "Address the reader as you" },
  insteadOf("help centre", "help center"),
  { kind: "note", text: "Write headings in sentence case" },
];

/** An agent's session with more rules than Home lists. */
export const AGENT_SESSION = feedGroup({
  id: "sess-1",
  last: ago(1),
  recorded: SUGGESTED.length,
  entries: SUGGESTED.map((subject, i) => feedEntry({ id: `4${i + 1}`, subject })),
});

export const HOME_FEED: ContextFeed = {
  groups: [COUNTED, AGENT_SESSION, KEPT_DAY],
  truncated: false,
  read_only: false,
};
