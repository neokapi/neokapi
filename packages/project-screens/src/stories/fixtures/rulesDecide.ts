// The questions Decide asks about the KapiMart sample, in the shape
// RulesDecideView answers with: a name written three ways, a word the files
// avoid, two assistants disagreeing about one word, and a note.

import type { RuleDecision, RulesDecideView, ScreenMember } from "../../types";
import { reportedIn } from "./passages";

export const DECIDE_IDS = {
  quickcast: "0njy7pfhjp00000000000000",
  business: "0njy7pfhjp00000000000001",
  market: "0njy7pfhjp00000000000002",
  store: "0njy7pfhjp00000000000003",
  tone: "0njy7pfhjp00000000000004",
  voice: "0njy7pfhjp00000000000005",
  plan: "0njy7pfhjp00000000000006",
} as const;

const claude = { kind: "agent", name: "claude-code", session: "sess-1" };
const codex = { kind: "agent", name: "codex", session: "sess-2" };

export const NAME_DECISION: RuleDecision = {
  id: DECIDE_IDS.quickcast,
  short: "0njy7pfhjp",
  kind: "name",
  question: "Which spelling should the project use?",
  sentence: 'Write "Quickcast", not "Quick cast" or "QuickCast"',
  label: "Quickcast",
  avoided: 0,
  options: [
    {
      form: "Quickcast",
      blocks: 12,
      files: 5,
      consequence:
        'If you keep "Quickcast": the other 2 forms become findings in 4 blocks. Applies to the whole project.',
      reported: reportedIn("Quick cast", "QuickCast"),
    },
    {
      form: "Quick cast",
      blocks: 3,
      files: 2,
      consequence:
        'If you keep "Quick cast": the other 2 forms become findings in 13 blocks. Applies to the whole project.',
      reported: reportedIn("Quickcast", "QuickCast"),
    },
    {
      form: "QuickCast",
      blocks: 1,
      files: 1,
      consequence:
        'If you keep "QuickCast": the other 2 forms become findings in 15 blocks. Applies to the whole project.',
      reported: reportedIn("Quickcast", "Quick cast"),
    },
  ],
  chosen: 0,
  other: true,
  seen: { path: "site/products/index.html", quote: "Try Quick cast today." },
  seen_at: { doc: "site/products/index.html", block: "p2", words: "Quick cast" },
  applies: "the whole project",
  recorded_by: claude,
};

export const WORD_DECISION: RuleDecision = {
  id: DECIDE_IDS.business,
  short: "0njy7pfhjq",
  kind: "word",
  question: "Keep this as a rule?",
  sentence: 'Write "studio", not "business"',
  label: "business",
  avoided: 1,
  options: [],
  chosen: 0,
  other: false,
  consequence:
    'If you keep it: "business" becomes a finding in 3 blocks. Applies to the whole project.',
  reported: reportedIn("business"),
  seen: { path: "site/about.html", quote: "Our business plan." },
  seen_at: { doc: "site/about.html", block: "p2", words: "business" },
  applies: "the whole project",
  recorded_by: claude,
};

const WITH_PLANS = reportedIn("plans", "plan");
const PLAN_ALONE = WITH_PLANS.places.filter((p) => p.words === "plan");

/** A word whose other forms the rule leaves out: a keep adds the ones that are shown. */
export const FORMS_DECISION: RuleDecision = {
  id: DECIDE_IDS.plan,
  short: "0njy7pfhjv",
  kind: "word",
  question: "Keep this as a rule?",
  sentence: 'Write "package", not "plan" or "tier"',
  label: "plan",
  avoided: 2,
  options: [],
  chosen: 0,
  other: false,
  consequence:
    'If you keep it: "plan" or "tier" becomes a finding in 4 blocks. Applies to the whole project.',
  reported: { blocks: PLAN_ALONE.length, places: PLAN_ALONE },
  also: {
    forms: [
      { word: "plan", form: "plans", replacement: "packages" },
      { word: "tier", form: "tiers", replacement: "packages" },
    ],
    consequence:
      'If you keep it: "plan", "tier", "plans" or "tiers" becomes a finding in 5 blocks. Applies to the whole project.',
    reported: WITH_PLANS,
  },
  seen: { path: "site/products/plans.html", quote: "Choose a plan" },
  seen_at: { doc: "site/products/plans.html", block: "p1", words: "plan" },
  applies: "the whole project",
  recorded_by: claude,
};

export const DISAGREEMENT: RuleDecision = {
  kind: "disagreement",
  question: "Which one applies?",
  reason: "two suggestions replace one word with different words",
  sentence: "",
  label: "shop",
  avoided: 1,
  options: [
    {
      id: DECIDE_IDS.store,
      short: "0njy7pfhjs",
      sentence: 'Write "store", not "shop"',
      blocks: 6,
      files: 3,
      consequence:
        'If you keep "store": "shop" becomes a finding in 2 blocks. Applies to the whole project.',
      reported: reportedIn("shop"),
      recorded_by: claude,
    },
    {
      id: DECIDE_IDS.market,
      short: "0njy7pfhjr",
      sentence: 'Write "market", not "shop"',
      blocks: 1,
      files: 1,
      consequence:
        'If you keep "market": "shop" becomes a finding in 2 blocks. Applies to the whole project.',
      reported: reportedIn("shop"),
      recorded_by: codex,
    },
  ],
  chosen: 0,
  other: false,
  seen: { path: "site/index.html", quote: "Visit our shop." },
  seen_at: { doc: "site/index.html", block: "p3", words: "shop" },
  applies: "the whole project",
  recorded_by: claude,
};

export const NOTE_DECISION: RuleDecision = {
  id: DECIDE_IDS.tone,
  short: "0njy7pfhjt",
  kind: "note",
  question: "Keep this as a rule?",
  sentence: "Address the reader as you.",
  label: "Address the reader as you.",
  avoided: 0,
  options: [],
  chosen: 0,
  other: false,
  consequence:
    "If you keep it: it is stated to writers and assistants where it applies. No check reads it. Applies to the whole project.",
  seen: { path: "site/help/streaming.html", quote: "Your customers wait for you." },
  seen_at: {
    doc: "site/help/streaming.html",
    block: "p5",
    words: "Your customers wait for you.",
  },
  applies: "the whole project",
  recorded_by: { kind: "person" },
};

/** An edit of a voice an agent suggested twice. */
export const VOICE_DECISION: RuleDecision = {
  id: DECIDE_IDS.voice,
  short: "0njy7pfhjv",
  kind: "voice",
  question: 'Accept this change to the voice "Shop pages"?',
  sentence: 'Edit the voice "Shop pages": tone, style',
  label: 'Edit the voice "Shop pages": tone, style',
  avoided: 0,
  options: [],
  chosen: 0,
  other: false,
  voice: {
    name: "Shop pages",
    revision: "5f1c0a9be21d4c7788e03a6b",
    changes: [
      { field: "tone.formality", from: "neutral", to: "casual" },
      { field: "style.sentence_length", to: "short" },
      { field: "tone.guidelines", from: "Write for a business that buys." },
    ],
  },
  consequence:
    "If you accept it: the voice reads as shown here, and drafts and checks that use it follow.",
  applies: "the whole project",
  recorded_by: claude,
  times: 2,
  last_at: "2026-11-20T09:30:00Z",
};

/** One question: a change to a voice. */
export const VOICE_VIEW: RulesDecideView = {
  project: "kapimart",
  project_name: "KapiMart",
  decisions: [VOICE_DECISION],
  rules: 14,
  suggested: 1,
  narrowed: 0,
};

/** A change to a voice that came without its full text, so nobody can accept it. */
export const VOICE_REFUSED_VIEW: RulesDecideView = {
  ...VOICE_VIEW,
  decisions: [
    {
      ...VOICE_DECISION,
      voice: {
        ...VOICE_DECISION.voice!,
        omitted: 3,
        refused:
          "This suggestion came without the full text of its change. The values shown are shortened, so it cannot be accepted. Make the change in the voice instead, and then set the suggestion aside.",
      },
      consequence:
        "This suggestion came without the full text of its change. The values shown are shortened, so it cannot be accepted. Make the change in the voice instead, and then set the suggestion aside.",
    },
  ],
};

/** KapiMart with four questions waiting. */
export const DECIDE_VIEW: RulesDecideView = {
  project: "kapimart",
  project_name: "KapiMart",
  decisions: [DISAGREEMENT, NAME_DECISION, WORD_DECISION, NOTE_DECISION],
  rules: 14,
  suggested: 5,
  narrowed: 0,
};

/** One question: a name with its forms. */
export const NAME_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [NAME_DECISION],
  suggested: 1,
};

/** One question: a yes-or-no rule. */
export const WORD_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [WORD_DECISION],
  suggested: 1,
};

/** One question: a word with other forms. */
export const FORMS_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [FORMS_DECISION],
  suggested: 1,
};

/** A suggestion whose sentence its document says more than once. */
export const SEVERAL_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [{ ...NOTE_DECISION, seen_at: undefined, seen_lost: "several" }],
  suggested: 1,
};

/** Rules teammates already kept, whose keeps wait for approval: a word, and one side of a disagreement. */
export const PROPOSED_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [
    { ...WORD_DECISION, proposed_by: [{ kind: "person", name: "Mira Holt" }] },
    {
      ...DISAGREEMENT,
      options: DISAGREEMENT.options.map((o, i) =>
        i === 0
          ? {
              ...o,
              proposed_by: [
                { kind: "person", name: "Mira Holt" },
                { kind: "person", name: "Jon Berg" },
              ],
            }
          : o,
      ),
    },
  ],
  suggested: 3,
};

/** Nothing waits. */
/** A question as it is asked before its texts are counted. */
export function uncounted(d: RuleDecision): RuleDecision {
  if (d.kind === "note" || d.kind === "voice") return d;
  const none = { blocks: 0, places: [] };
  return {
    ...d,
    uncounted: true,
    chosen: d.kind === "disagreement" ? 0 : d.chosen,
    ...(d.consequence ? { consequence: "" } : {}),
    ...(d.reported ? { reported: none } : {}),
    also: undefined,
    options: d.options.map((o) => ({
      ...o,
      blocks: 0,
      files: 0,
      consequence: "",
      reported: none,
      also: undefined,
    })),
  };
}

/** The questions of DECIDE_VIEW, not counted yet. */
export const UNCOUNTED_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: DECIDE_VIEW.decisions.map(uncounted),
};

export const EMPTY_DECIDE_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [],
  suggested: 0,
};

/** A name whose forms run long, for truncation. */
export const LONG_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: [
    {
      ...NAME_DECISION,
      label: "KapiMart Quickcast Live Streaming Studio for Independent Retailers",
      options: NAME_DECISION.options.map((o) => ({
        ...o,
        form: `${o.form} Live Streaming Studio for Independent Retailers and Their Customers`,
      })),
      seen: {
        path: "site/products/streaming/independent-retailers/quickcast-live-studio.html",
        quote:
          "Try Quick cast Live Streaming Studio for Independent Retailers today, and bring your customers into the shop wherever they are.",
      },
    },
  ],
};

/** The KapiMart team: the reader and two teammates. */
export const DECIDE_MEMBERS: ScreenMember[] = [
  { id: "u-ada", name: "Ada Lind", me: true },
  { id: "u-mira", name: "Mira Holt" },
  { id: "u-jon", name: "Jon Berg" },
];

/** KapiMart's questions with the name assigned to the reader and the word to a teammate. */
export const ASSIGNED_VIEW: RulesDecideView = {
  ...DECIDE_VIEW,
  decisions: DECIDE_VIEW.decisions.map((d) => {
    if (d.id === DECIDE_IDS.quickcast) {
      return { ...d, assignee: { kind: "person", name: "Ada Lind" }, assignee_id: "u-ada" };
    }
    if (d.id === DECIDE_IDS.business) {
      return { ...d, assignee: { kind: "person", name: "Mira Holt" }, assignee_id: "u-mira" };
    }
    return d;
  }),
};
