// The words for values the server sends as identifiers: a node's kind, a
// map tone, a review involvement, where a context change applies. Each value
// has its own t() call with the whole phrase, so the extractor reads every
// phrase and a translator sees each one on its own. A value the app does not
// know yet is shown as the server sent it.
import type {
  ContextCard,
  ContextRuleExamples,
  ContextUses,
  RuleWhereGroup,
} from "@neokapi/bowrain-client";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

type Phrases = Record<string, () => string>;

/**
 * The entry a table holds for a value the server sent, or undefined. Only the
 * table's own keys count: a value such as "constructor" or "__proto__" would
 * otherwise reach a function of Object.prototype.
 */
export function entryOf<T>(table: Record<string, T>, value: string): T | undefined {
  return Object.hasOwn(table, value) ? table[value] : undefined;
}

function phrase(phrases: Phrases, value: string): string {
  return entryOf(phrases, value)?.() ?? value;
}

const KINDS: Phrases = {
  block: () => t("Block"),
  concept: () => t("Term"),
  point: () => t("Place"),
  collection: () => t("Collection"),
  document: () => t("File"),
  voice: () => t("Voice profile"),
  decision: () => t("Decision"),
  person: () => t("Person"),
  version: () => t("Previous version"),
  rule: () => t("Rule"),
  operation: () => t("Change"),
};

/** A node's kind in Explore, as a noun: "Term", "File". */
export function kindLabel(kind: string): string {
  return phrase(KINDS, kind);
}

const TONES: Phrases = {
  over_limit: () => t("Over a limit"),
  stale: () => t("Stale"),
  awaiting_review: () => t("Awaiting review"),
  settled: () => t("Settled"),
  empty: () => t("Empty"),
};

/** The state a place on the map is in. */
export function toneLabel(tone: string): string {
  return phrase(TONES, tone);
}

const INVOLVEMENTS: Phrases = {
  context: () => t("A sample of the pages"),
  interfaces: () => t("Every page"),
  every: () => t("Every translation"),
};

/** How much of a language a person reads in review. */
export function involvementLabel(involvement: string): string {
  return phrase(INVOLVEMENTS, involvement);
}

const WHERE: Phrases = {
  project: () => t("This project"),
  workspace: () => t("Every project"),
};

/** One collection a rule applies to, or the files of it that it does. */
function whereGroupLabel({ name, files = [], more_files: more = 0 }: RuleWhereGroup): string {
  const root = name === ".";
  if (files.length === 0) return root ? t("The project’s root folder") : name;
  const group = root ? t("the project’s root folder", "after the files in it") : name;
  const names = files.join(", ");
  return more > 0
    ? t("{files} and {count, plural, one {# more file} other {# more files}} in {name}", {
        files: names,
        count: more,
        name: group,
      })
    : t("{files} in {name}", "files in a collection", { files: names, name: group });
}

/**
 * Where a context change applies once it is kept, and for how long: the parts
 * of the project, each a phrase of its own.
 */
export function contextWhereLabels(where: ContextCard["where"]): string[] {
  const { level, coordinates = {}, in: part } = where;
  let out: string[];
  if (part?.kind === "part" && part.groups) out = part.groups.map(whereGroupLabel);
  else if (part?.kind === "nowhere") out = [t("No file of this project")];
  else {
    // A voice rule has the kind of text it reads, and no part of the project.
    const kinds = part ? {} : coordinates;
    out = [
      phrase(WHERE, level),
      ...Object.entries(kinds).map(([axis, value]) => `${axis}: ${value}`),
    ];
  }
  const date = (iso: string) => new Date(iso).toLocaleDateString(activeLocale());
  if (where.valid_from) out.push(t("from {date}", { date: date(where.valid_from) }));
  if (where.valid_to) out.push(t("until {date}", { date: date(where.valid_to) }));
  return out;
}

const CONTEXT_KINDS: Phrases = {
  voice_rule: () => t("Voice rule"),
  concept: () => t("Term"),
  term_translation: () => t("Proposed translation"),
  term_rule: () => t("Term rule"),
  note: () => t("Note"),
};

/** What a context change is. */
export function contextKindLabel(kind: string): string {
  return phrase(CONTEXT_KINDS, kind);
}

const CONTEXT_STATUSES: Phrases = {
  suggested: () => t("Suggested"),
  contested: () => t("Contested"),
};

/** The state of a context change: a suggestion, or one people disagree on. */
export function contextStatusLabel(status: string): string {
  return phrase(CONTEXT_STATUSES, status);
}

type Counted = Record<string, (count: number) => string>;

/** A count with the unit `value` names; an unknown unit is the number alone. */
function counted(units: Counted, value: string, count: number): string {
  return entryOf(units, value)?.(count) ?? String(count);
}

const LENSES: Phrases = {
  places: () => t("Places"),
  terms: () => t("Terms"),
  voices: () => t("Voices"),
  people: () => t("People"),
  time: () => t("Time"),
};

/** The name of an Explore lens. */
export function lensLabel(lens: string): string {
  return phrase(LENSES, lens);
}

const AXES: Phrases = {
  product: () => t("Product"),
  channel: () => t("Channel"),
  collection: () => t("Collection"),
  file: () => t("File"),
};

/** The app's name for a coordinate axis it knows. */
export function axisLabel(axis: string): string {
  return phrase(AXES, axis);
}

const ACTOR_KINDS: Phrases = {
  person: () => t("Person"),
  agent: () => t("Agent"),
  tool: () => t("Tool"),
};

/** Who acted, by kind: a person, an agent or a tool. */
export function actorKindLabel(kind: string): string {
  return phrase(ACTOR_KINDS, kind);
}

const TERM_GROUPS: Phrases = {
  approved: () => t("Approved"),
  suggested: () => t("Suggested"),
  forbidden: () => t("Forbidden"),
  never_translate: () => t("Kept as is"),
};

/** The heading of a group of terms in the terms lens. */
export function termGroupLabel(status: string): string {
  return phrase(TERM_GROUPS, status);
}

const TERM_STATUSES: Phrases = {
  preferred: () => t("Preferred"),
  admitted: () => t("Admitted"),
  approved: () => t("Approved"),
  proposed: () => t("Proposed"),
  deprecated: () => t("Deprecated"),
  forbidden: () => t("Forbidden"),
};

/** A term's status in the terms store. */
export function termStatusLabel(status: string): string {
  return phrase(TERM_STATUSES, status);
}

const CONTEXT_FLAGS: Phrases = {
  fails: () => t("Fails"),
  advisory: () => t("Reports"),
  competitor: () => t("Competitor"),
  do_not_translate: () => t("Do not translate"),
  rate: () => t("Ceiling"),
};

/** A flag on a context change: whether a rule fails a check, and how. */
export function contextFlagLabel(flag: string): string {
  return phrase(CONTEXT_FLAGS, flag);
}

const PATTERN_LISTS: Phrases = {
  prohibited: () => t("Never write"),
  required: () => t("Always write"),
};

/** Which list a voice pattern is on. */
export function patternListLabel(list: string): string {
  return phrase(PATTERN_LISTS, list);
}

const DECISION_STATUSES: Phrases = {
  approved: () => t("Approved"),
  rejected: () => t("Sent back"),
  established: () => t("Approved"),
  translated: () => t("Translated"),
  draft: () => t("Draft"),
};

/** The state a decision left a translation in. */
export function decisionStatusLabel(status: string): string {
  return phrase(DECISION_STATUSES, status);
}

const DECIDED: Phrases = {
  approve: () => t("Approved"),
  reject: () => t("Rejected"),
  fix: () => t("Corrected"),
  withdraw: () => t("Withdrawn"),
};

/** A decision in the undo list, by what it did. */
export function decidedLabel(kind: string): string {
  return phrase(DECIDED, kind);
}

const FIX_KINDS: Phrases = {
  term: () => t("Term fix"),
  memory: () => t("From the content memory"),
  ai: () => t("AI rewrite"),
};

/** Where a suggested fix comes from. */
export function fixKindLabel(kind: string): string {
  return phrase(FIX_KINDS, kind);
}

const STANDINGS: Phrases = {
  shippable: () => t("Ready"),
  pending: () => t("In progress"),
  parked: () => t("Ready for review"),
  needs_person: () => t("Needs a person"),
  stopped: () => t("Stopped"),
};

/** How far a language got in a run. */
export function standingLabel(state: string): string {
  return phrase(STANDINGS, state);
}

const PLAN_STEPS: Phrases = {
  coordinates: () => t("Where context applies"),
  context: () => t("Terms and rules"),
  exceptions: () => t("Failed checks"),
  interfaces: () => t("Pages to read"),
  policy: () => t("Approve the rest"),
};

/** A step of the review plan, by its short name. */
export function planStepLabel(level: string): string {
  return phrase(PLAN_STEPS, level);
}

const PLAN_TITLES: Phrases = {
  coordinates: () => t("Check where your context applies"),
  context: () => t("Review terms and rules"),
  exceptions: () => t("Review the failed checks"),
  interfaces: () => t("Read the pages"),
  policy: () => t("Approve the rest"),
};

/** A step of the review plan, as the next thing to do. */
export function planStepTitle(level: string): string {
  return phrase(PLAN_TITLES, level);
}

/** The suggestions waiting: "3 suggestions". */
export function suggestionsLabel(count: number): string {
  return t(
    "{count, plural, one {{count, number} suggestion} other {{count, number} suggestions}}",
    { count },
  );
}

/**
 * What the person can decide in the context: the suggestions, by the name and
 * the number they have on Home and Review, then the terms without a word yet in
 * a language they follow. Empty when neither is open.
 */
export function contextOpenFact(suggestions: number, missing: number): string {
  const parts: string[] = [];
  if (suggestions > 0) parts.push(suggestionsLabel(suggestions));
  if (missing > 0)
    parts.push(
      t(
        "{count, plural, one {{count, number} term missing in your languages} other {{count, number} terms missing in your languages}}",
        { count: missing },
      ),
    );
  return parts.join(" · ");
}

/** The terms missing in the languages the person does not follow. */
export function termsMissingElsewhere(count: number): string {
  return t(
    "{count, plural, one {{count, number} term missing in languages reviewed by others} other {{count, number} terms missing in languages reviewed by others}}",
    { count },
  );
}

/** The button that opens the step on where context applies. */
export function contextPlacesAction(changed: boolean): string {
  return changed ? t("See what changed") : t("Take a look");
}

const APPEARANCES: Phrases = {
  system: () => t("System"),
  light: () => t("Light"),
  dark: () => t("Dark"),
};

/** An appearance setting: the system's, light or dark. */
export function appearanceLabel(appearance: string): string {
  return phrase(APPEARANCES, appearance);
}

const LENS_EMPTY: Phrases = {
  terms: () => t("No term is used here"),
  voices: () => t("No voice profile governs these files"),
  people: () => t("No one has decided anything here"),
  time: () => t("Nothing happened here yet"),
};

/** What a lens says when it has nothing to show. */
export function lensEmptyLabel(lens: string): string {
  return phrase(LENS_EMPTY, lens);
}

const LENS_WAITING: Phrases = {
  terms: () => t("Open suggestions"),
  voices: () => t("Open suggestions"),
  people: () => t("Waiting or suggested"),
  time: () => t("Open suggestions"),
};

const LENS_ALERT: Phrases = {
  terms: () => t("Breaks"),
  voices: () => t("Findings or failing tone"),
};

const LENS_TONES: Record<string, (lens: string) => string | undefined> = {
  alert: (lens) => entryOf(LENS_ALERT, lens)?.(),
  attention: (lens) => entryOf(LENS_WAITING, lens)?.(),
  unanswered: () => t("Not available"),
};

/**
 * The key's entry for a tile's tone in a lens: what an outline means. A tone
 * the lens never draws, such as breaks among people, has none.
 */
export function lensToneLabel(lens: string, tone: string): string | undefined {
  return entryOf(LENS_TONES, tone)?.(lens);
}

const SIZED_BY: Phrases = {
  blocks: () => t("Sized by the blocks each one is in"),
  decisions: () => t("Sized by the decisions each one made"),
  operations: () => t("Sized by the changes in each period"),
};

/** What a lens's tiles are sized by. */
export function sizedByLabel(size: string): string {
  return phrase(SIZED_BY, size);
}

const LENS_SIZES: Counted = {
  blocks: (count) => t("{count, plural, one {{count} block} other {{count} blocks}}", { count }),
  decisions: (count) =>
    t("{count, plural, one {{count} decision} other {{count} decisions}}", { count }),
  operations: (count) =>
    t("{count, plural, one {{count} change} other {{count} changes}}", { count }),
};

/** A tile's size, with what it counts: "40 blocks". */
export function lensSizeLabel(size: string, count: number): string {
  return counted(LENS_SIZES, size, count);
}

const MEASURES: Counted = {
  breaks: (count) => t("{count, plural, one {{count} break} other {{count} breaks}}", { count }),
  suggestions: (count) =>
    t("{count, plural, one {{count} suggestion} other {{count} suggestions}}", { count }),
  findings: (count) =>
    t("{count, plural, one {{count} finding} other {{count} findings}}", { count }),
  failing_tone: (count) =>
    t("{count, plural, one {{count} failing tone rule} other {{count} failing tone rules}}", {
      count,
    }),
  waiting: (count) =>
    t("{count, plural, one {{count} waiting} other {{count} waiting}}", { count }),
};

/** One of a tile's measures, with its count: "3 breaks". */
export function measureLabel(measure: string, count: number): string {
  return counted(MEASURES, measure, count);
}

const UNANSWERED: Phrases = {
  breaks: () => t("Breaks: not available"),
  suggestions: () => t("Suggestions: not available"),
  findings: () => t("Findings: not available"),
  failing_tone: () => t("Failing tone rules: not available"),
  waiting: () => t("Waiting: not available"),
};

/** A measure of a tile that the server's answer leaves out. */
export function unansweredLabel(measure: string): string {
  return phrase(UNANSWERED, measure);
}

const OP_KIND_NAMES: Phrases = {
  decision: () => t("Decisions"),
  rule: () => t("Rule changes"),
  suggestion: () => t("Suggestions"),
  check: () => t("Checks"),
  push: () => t("Pushes"),
};

/** A kind of change in the time lens, by name. */
export function opKindName(kind: string): string {
  return phrase(OP_KIND_NAMES, kind);
}

const OP_KINDS_UNANSWERED: Phrases = {
  decision: () => t("Decisions: not available"),
  rule: () => t("Rule changes: not available"),
  suggestion: () => t("Suggestions: not available"),
  check: () => t("Checks: not available"),
  push: () => t("Pushes: not available"),
};

/** A kind of change the server could not count in the time lens. */
export function opKindUnansweredLabel(kind: string): string {
  return phrase(OP_KINDS_UNANSWERED, kind);
}

const OP_KINDS: Counted = {
  decision: (count) =>
    t("{count, plural, one {{count} decision} other {{count} decisions}}", { count }),
  rule: (count) =>
    t("{count, plural, one {{count} rule change} other {{count} rule changes}}", { count }),
  suggestion: (count) =>
    t("{count, plural, one {{count} suggestion} other {{count} suggestions}}", { count }),
  check: (count) => t("{count, plural, one {{count} check} other {{count} checks}}", { count }),
  push: (count) => t("{count, plural, one {{count} push} other {{count} pushes}}", { count }),
};

/** A kind of change in the time lens, with its count: "3 pushes". */
export function opKindCount(kind: string, count: number): string {
  return counted(OP_KINDS, kind, count);
}

const SHELVES: Phrases = {
  uses_term: () => t("Terms in it"),
  used_in: () => t("Used in"),
  used_with: () => t("Often used with"),
  sits_at: () => t("Shown on"),
  in_collection: () => t("In collection"),
  same_document: () => t("Next to it in the file"),
  blessed_by: () => t("Decided"),
  blesses: () => t("Applies to"),
  decided_by: () => t("Decided by"),
  decided: () => t("Decisions"),
  holds: () => t("Contains"),
  binds: () => t("Voice profile"),
  governs: () => t("Governs"),
  previous_versions: () => t("Previous versions"),
};

/** A shelf's title, from the relation the server names. A term's places read "Where it's used". */
export function shelfLabel(relation: string, subjectIsTerm = false): string {
  if (relation === "sits_at" && subjectIsTerm) return t("Where it's used");
  return phrase(SHELVES, relation);
}

const MIX: Counted = {
  fast: (count) =>
    t("{count, plural, one {{count, number} quick} other {{count, number} quick}}", { count }),
  closer: (count) =>
    t(
      "{count, plural, one {{count, number} to look closer} other {{count, number} to look closer}}",
      { count },
    ),
  desk: (count) =>
    t("{count, plural, one {{count, number} for the desk} other {{count, number} for the desk}}", {
      count,
    }),
  unclassified: (count) =>
    t("{count, plural, one {{count, number} being sorted} other {{count, number} being sorted}}", {
      count,
    }),
};

/** One group of the review mix, with its count: "4 quick". */
export function mixLabel(group: string, count: number): string {
  return counted(MIX, group, count);
}

const FEED_KINDS: Phrases = {
  push: () => t("Push"),
  convergence_activity: () => t("AI drafts"),
  review_summary: () => t("Review"),
  recipe_change: () => t("Project settings"),
  context_change: () => t("Context"),
  change_set: () => t("Change"),
  coverage_milestone: () => t("Coverage"),
};

/** A feed entry's kind: Push, AI drafts, Review. An unknown kind is a change. */
export function feedKindLabel(kind: string): string {
  return entryOf(FEED_KINDS, kind)?.() ?? t("Change");
}

const FEED_STATES: Phrases = {
  converged: () => t("finished"),
  parked: () => t("waiting for review"),
  needs_person: () => t("needs a person"),
  stopped: () => t("stopped"),
  failed: () => t("not finished"),
  canceled: () => t("stopped"),
  submitted: () => t("suggested"),
  approved: () => t("approved"),
  rejected: () => t("rejected"),
  merged: () => t("in effect"),
  created: () => t("suggested"),
  abandoned: () => t("withdrawn"),
  superseded: () => t("replaced"),
  returned: () => t("waiting for approval"),
};

/** How a run ended or where a change stands; an unknown one as sent. */
export function feedStateLabel(state: string): string {
  return phrase(FEED_STATES, state);
}

const UNITS: Counted = {
  files: (count) =>
    t("{count, plural, one {{count, number} file} other {{count, number} files}}", { count }),
  blocks: (count) =>
    t("{count, plural, one {{count, number} text} other {{count, number} texts}}", { count }),
  passes: (count) =>
    t("{count, plural, one {{count, number} pass} other {{count, number} passes}}", { count }),
  locales: (count) =>
    t("{count, plural, one {{count, number} language} other {{count, number} languages}}", {
      count,
    }),
  produced: (count) =>
    t("{count, plural, one {{count, number} translation} other {{count, number} translations}}", {
      count,
    }),
  decisions: (count) =>
    t("{count, plural, one {{count, number} decision} other {{count, number} decisions}}", {
      count,
    }),
  approved: (count) =>
    t("{count, plural, one {{count, number} approved} other {{count, number} approved}}", {
      count,
    }),
  rejected: (count) =>
    t("{count, plural, one {{count, number} rejected} other {{count, number} rejected}}", {
      count,
    }),
  unreviewed: (count) =>
    t("{count, plural, one {{count, number} sent back} other {{count, number} sent back}}", {
      count,
    }),
  edited: (count) =>
    t("{count, plural, one {{count, number} changed} other {{count, number} changed}}", { count }),
  bulk_approved: (count) =>
    t(
      "{count, plural, one {{count, number} approved in bulk} other {{count, number} approved in bulk}}",
      { count },
    ),
  source_proposed: (count) =>
    t(
      "{count, plural, one {{count, number} source approval sent for review} other {{count, number} source approvals sent for review}}",
      { count },
    ),
  source_accepted: (count) =>
    t(
      "{count, plural, one {{count, number} source approval accepted} other {{count, number} source approvals accepted}}",
      { count },
    ),
  source_declined: (count) =>
    t(
      "{count, plural, one {{count, number} source approval declined} other {{count, number} source approvals declined}}",
      { count },
    ),
  collections_added: (count) =>
    t(
      "{count, plural, one {{count, number} collection added} other {{count, number} collections added}}",
      { count },
    ),
  collections_removed: (count) =>
    t(
      "{count, plural, one {{count, number} collection removed} other {{count, number} collections removed}}",
      { count },
    ),
  coordinates_changed: (count) =>
    t(
      "{count, plural, one {{count, number} collection moved} other {{count, number} collections moved}}",
      { count },
    ),
  targets_added: (count) =>
    t(
      "{count, plural, one {{count, number} language added} other {{count, number} languages added}}",
      { count },
    ),
  targets_removed: (count) =>
    t(
      "{count, plural, one {{count, number} language removed} other {{count, number} languages removed}}",
      { count },
    ),
  settings_changed: (count) =>
    t(
      "{count, plural, one {{count, number} setting changed} other {{count, number} settings changed}}",
      { count },
    ),
  term: (count) =>
    t("{count, plural, one {{count, number} term} other {{count, number} terms}}", { count }),
  term_rule: (count) =>
    t("{count, plural, one {{count, number} term rule} other {{count, number} term rules}}", {
      count,
    }),
  voice_rule: (count) =>
    t("{count, plural, one {{count, number} voice rule} other {{count, number} voice rules}}", {
      count,
    }),
  voice_profile: (count) =>
    t(
      "{count, plural, one {{count, number} voice profile} other {{count, number} voice profiles}}",
      { count },
    ),
  note: (count) =>
    t("{count, plural, one {{count, number} note} other {{count, number} notes}}", { count }),
  decision: (count) =>
    t("{count, plural, one {{count, number} decision} other {{count, number} decisions}}", {
      count,
    }),
  memory: (count) =>
    t("{count, plural, one {{count, number} memory pair} other {{count, number} memory pairs}}", {
      count,
    }),
  binding: (count) =>
    t("{count, plural, one {{count, number} binding} other {{count, number} bindings}}", {
      count,
    }),
  items: (count) =>
    t("{count, plural, one {{count, number} item} other {{count, number} items}}", { count }),
  add: (count) =>
    t("{count, plural, one {{count, number} added} other {{count, number} added}}", { count }),
  edit: (count) =>
    t("{count, plural, one {{count, number} edited} other {{count, number} edited}}", { count }),
  retire: (count) =>
    t("{count, plural, one {{count, number} retired} other {{count, number} retired}}", {
      count,
    }),
  keep: (count) =>
    t("{count, plural, one {{count, number} kept} other {{count, number} kept}}", { count }),
  drop: (count) =>
    t("{count, plural, one {{count, number} dropped} other {{count, number} dropped}}", {
      count,
    }),
  attest: (count) =>
    t("{count, plural, one {{count, number} reviewed} other {{count, number} reviewed}}", {
      count,
    }),
  propose: (count) =>
    t(
      "{count, plural, one {{count, number} waiting for review} other {{count, number} waiting for review}}",
      { count },
    ),
};

/** A feed count with its unit: "40 texts", "6 term rules". An unknown unit is the number. */
export function unitLabel(unit: string, count: number, locale: string): string {
  return entryOf(UNITS, unit)?.(count) ?? new Intl.NumberFormat(locale).format(count);
}

const OPS: Counted = {
  concept_create: (count) =>
    t(
      "{count, plural, one {{count, number} concept added} other {{count, number} concepts added}}",
      { count },
    ),
  concept_update: (count) =>
    t(
      "{count, plural, one {{count, number} concept edited} other {{count, number} concepts edited}}",
      { count },
    ),
  concept_delete: (count) =>
    t(
      "{count, plural, one {{count, number} concept removed} other {{count, number} concepts removed}}",
      { count },
    ),
  term_add: (count) =>
    t("{count, plural, one {{count, number} term added} other {{count, number} terms added}}", {
      count,
    }),
  term_update: (count) =>
    t("{count, plural, one {{count, number} term edited} other {{count, number} terms edited}}", {
      count,
    }),
  term_remove: (count) =>
    t("{count, plural, one {{count, number} term removed} other {{count, number} terms removed}}", {
      count,
    }),
  term_status: (count) =>
    t(
      "{count, plural, one {{count, number} status change} other {{count, number} status changes}}",
      { count },
    ),
  relation_add: (count) =>
    t(
      "{count, plural, one {{count, number} relation added} other {{count, number} relations added}}",
      { count },
    ),
  relation_remove: (count) =>
    t(
      "{count, plural, one {{count, number} relation removed} other {{count, number} relations removed}}",
      { count },
    ),
};

/** A change to the terms store, by operation, with its count. Undefined for an unknown one. */
export function termsOpLabel(op: string, count: number): string | undefined {
  return entryOf(OPS, op)?.(count);
}

const LANGUAGES: Phrases = {
  ar: () => t("Arabic"),
  cs: () => t("Czech"),
  da: () => t("Danish"),
  de: () => t("German"),
  el: () => t("Greek"),
  en: () => t("English"),
  es: () => t("Spanish"),
  fi: () => t("Finnish"),
  fr: () => t("French"),
  he: () => t("Hebrew"),
  hi: () => t("Hindi"),
  hu: () => t("Hungarian"),
  id: () => t("Indonesian"),
  is: () => t("Icelandic"),
  it: () => t("Italian"),
  ja: () => t("Japanese"),
  ko: () => t("Korean"),
  nb: () => t("Norwegian Bokmål"),
  nl: () => t("Dutch"),
  nn: () => t("Norwegian Nynorsk"),
  pl: () => t("Polish"),
  pt: () => t("Portuguese"),
  "pt-BR": () => t("Brazilian Portuguese"),
  ro: () => t("Romanian"),
  ru: () => t("Russian"),
  sv: () => t("Swedish"),
  th: () => t("Thai"),
  tr: () => t("Turkish"),
  uk: () => t("Ukrainian"),
  vi: () => t("Vietnamese"),
  zh: () => t("Chinese"),
  "zh-Hans": () => t("Simplified Chinese"),
  "zh-Hant": () => t("Traditional Chinese"),
};

/**
 * A common language's name from the catalog, for a runtime without
 * Intl.DisplayNames: the whole code, then its language. Undefined for one the
 * catalog does not name.
 */
export function catalogLanguageName(code: string): string | undefined {
  return (entryOf(LANGUAGES, code) ?? entryOf(LANGUAGES, code.split(/[-_]/)[0]))?.();
}

/** How many blocks use a term, by the server's count. */
export function reachLabel(blocks: number): string {
  if (blocks === 0) return t("Not used in any text");
  return t("{count, plural, one {Used in 1 text} other {Used in {count, number} texts}}", {
    count: blocks,
  });
}

/**
 * How many texts have the words of a suggestion, as a search of the source
 * counted them. `anyLanguage` is a term rule: its word can be one of a
 * translation, which the search leaves out.
 */
export function usesText(
  { blocks, complete }: Pick<ContextUses, "blocks" | "complete">,
  anyLanguage = false,
): string {
  if (blocks === 0) {
    if (!complete) return t("No match in the part searched");
    return anyLanguage
      ? t("Nothing in the source texts matches")
      : t("Nothing in your content matches");
  }
  return complete
    ? reachLabel(blocks)
    : t(
        "{count, plural, one {Used in at least 1 text} other {Used in at least {count, number} texts}}",
        { count: blocks },
      );
}

/** How many places a voice rule matches: the server stops at the last example it returns. */
export function matchesText({ examples, complete }: ContextRuleExamples): string {
  const count = examples.length;
  if (count === 0) return usesText({ blocks: 0, complete });
  return complete
    ? t(
        "{count, plural, one {1 match in your content} other {{count, number} matches in your content}}",
        { count },
      )
    : t("{count, plural, one {At least 1 match} other {At least {count, number} matches}}", {
        count,
      });
}

/** Which words a context card's actions use: an item's, a proposed term's, a proposed translation's, a voice rule's. */
export type ContextCopyKind = "item" | "candidate" | "translation" | "voice";

/** The words of a context card's two actions. */
export interface ContextCopy {
  keep: string;
  keepHint: string;
  retire: string;
  retireHint: string;
  retireTitle: string;
  /** What the retire does, below its question, when it reaches past this project. */
  retireText?: string;
}

/**
 * The actions' words for an item, a proposed term, a proposed translation or a
 * voice rule.
 * suggests is a card whose keep stands as the reader's suggestion.
 */
export function contextCopy(kind: ContextCopyKind, suggests?: boolean): ContextCopy {
  if (suggests)
    return {
      ...contextCopy(kind),
      keep: t("Suggest"),
      keepHint: t("Saves it as your suggestion. Another member decides it."),
    };
  switch (kind) {
    case "candidate":
      return {
        keep: t("Keep as a term"),
        keepHint: t("Keeps it as a term of this project. Same as swiping right."),
        retire: t("Not a term"),
        retireHint: t("Removes the proposal, and later scans skip it. Same as swiping left."),
        retireTitle: t("Not a term?"),
      };
    case "translation":
      return {
        keep: t("Keep"),
        keepHint: t("Adds this term to the concept in this language. Same as swiping right."),
        retire: t("Not this term"),
        retireHint: t("Removes the proposal, and it is not proposed again. Same as swiping left."),
        retireTitle: t("Not this term?"),
      };
    case "voice":
      return {
        keep: t("Keep"),
        keepHint: t("Records that you reviewed this. Same as swiping right."),
        retire: t("Drop"),
        retireHint: t("Removes the rule from the voice profile. Same as swiping left."),
        retireTitle: t("Drop this rule?"),
        retireText: t("It is removed from the voice profile, in every project that uses it."),
      };
    default:
      return {
        keep: t("Keep"),
        keepHint: t("Records that you reviewed this. Same as swiping right."),
        retire: t("Retire"),
        retireHint: t("Retires the item. Same as swiping left."),
        retireTitle: t("Retire this item?"),
      };
  }
}

const KEEP_REFUSED: Phrases = {
  own_work: () => t("You wrote this, so another person keeps it."),
  unknown_author: () =>
    t(
      "Nobody is recorded as writing this, so no one can keep it. You can still retire it. In a workspace with one member, that member can keep it.",
    ),
  no_permission: () => t("You can't decide this in this project."),
  suggested: () => t("You suggested this. Another member decides it."),
  contested: () => t("People disagree about this. It can be kept once that is settled."),
  dates: () => t("The dates of this rule are too far away, so nobody can keep it. Reject it."),
};

/** Says that a rule was kept before and why it waits again. */
export function keptBeforeText(lapsed?: { by?: string; why: string }): string | undefined {
  switch (lapsed?.why) {
    case "rights":
      return lapsed.by
        ? t("Kept by {name}, who can no longer decide about this term.", { name: lapsed.by })
        : t("Kept by a member who can no longer decide about this term.");
    case "token":
      return lapsed.by
        ? t("Kept by {name} with an API token that no longer works for this term.", {
            name: lapsed.by,
          })
        : t("Kept with an API token that no longer works for this term.");
    case "terms":
      return lapsed.by
        ? t("Kept by {name}, but this word is now the one to use.", { name: lapsed.by })
        : t("Kept before, but this word is now the one to use.");
    default:
      return undefined;
  }
}

/** Why a card offers no keep, from the reason the server sends. canRetire is a card that offers a retire. */
export function keepRefusedText(reason: string, canRetire: boolean): string {
  if (reason === "unknown_author" && !canRetire)
    return t(
      "Nobody is recorded as writing this, so no one can keep it. In a workspace with one member, that member can keep it.",
    );
  return phrase(KEEP_REFUSED, reason);
}

const DROP_REFUSED: Phrases = {
  starter_pack: () => t("This rule is from a starter pack in kapi.yaml. You can't drop it here."),
  override: () => t("A channel or a persona of this voice has the rule too. Remove it on the web."),
  no_permission: () => t("You can't change voice profiles, so you can't drop this rule."),
  elsewhere: () =>
    t("This voice is also used in a project where you can't change it, so you can't drop this."),
};

/** Why the card of a voice rule offers no drop, from the reason the server sends. */
export function dropRefusedText(reason: string): string {
  return phrase(DROP_REFUSED, reason);
}

const REFUSED: Phrases = {
  stale: () => t("This item changed. It is back at the end of the deck."),
  update_app: () => t("Update the app, then open the deck again to decide on this item."),
  not_pending: () => t("Someone reviewed this item already."),
  action_not_offered: () => t("You cannot do that with this item."),
  retire_needs_approval: () => t("Retiring this needs a second person's approval."),
  edit_needs_approval: () =>
    t("Keeping this in your own wording needs a second person's approval."),
  no_context_key: () => t("Push this project from kapi before you keep items."),
  held: () => t("This item is open in someone else's session."),
};

/** Why the server refused a decision on a context card. Undefined for a code the app does not know. */
export function contextRefusedText(code: string): string | undefined {
  return entryOf(REFUSED, code)?.();
}

/** Who decided a context card before the reader's decision arrived, and how. */
export function decidedByText(action: string, name: string): string {
  return action === "reject"
    ? t("{name} rejected this item before your decision arrived.", { name })
    : t("{name} kept this item before your decision arrived.", { name });
}

/** A reject that is a suggestion, and whose change still waits for a reviewer. */
export function stillWaitingText(proposedBy: readonly string[] = []): string {
  return proposedBy.length > 0
    ? t("Saved as a suggestion. A reviewer decides the change proposed by {names}.", {
        names: proposedBy.join(", "),
      })
    : t("Saved as a suggestion. A reviewer decides the change that waits.");
}

const REASONS: Phrases = {
  wrong_term: () => t("Wrong term"),
  meaning: () => t("Meaning"),
  tone: () => t("Tone"),
  placeholder: () => t("Placeholder"),
  grammar: () => t("Grammar"),
  review_policy: () => t("Cleared the review policy"),
};

/** A decision's reason code as a phrase; a code with no phrase as recorded. */
export function reasonLabel(code: string): string {
  return phrase(REASONS, code);
}
