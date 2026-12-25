// What a change does to the terms, as one line of words for each of its
// operations. A line names a term by what it says, and never by an id.
import { shown } from "@neokapi/project-screens";
import { t } from "@neokapi/i18n-react/runtime";
import { relationWord, termStatusLabel } from "../../context-hub/concepts/TermStatusChip";
import type {
  ChangeSetDetail,
  ChangeSetOp,
  ConceptCreatePayload,
  ConceptDeletePayload,
  ConceptRelation,
  ConceptUpdatePayload,
  LogReleasePayload,
  RelationAddPayload,
  RelationRemovePayload,
  TermAddPayload,
  TermRemovePayload,
  TermStatus,
  TermStatusPayload,
  TermUpdatePayload,
} from "../../types/brand-graph";

/** One thing a change does. */
export interface ChangeLine {
  text: string;
  /** The language of the term it is about. */
  locale?: string;
  /** What the line changes the term's definition or note to. */
  detail?: string;
}

/** Names a concept by one of its terms. */
type NameOf = (conceptId: string) => string;

/** The names of a change's concepts, and of the ones it makes. */
export function changeNames(change: Pick<ChangeSetDetail, "ops" | "concept_names">): NameOf {
  const made = new Map<string, string>();
  for (const op of change.ops) {
    if (op.op !== "concept.create") continue;
    const { concept } = op.payload as ConceptCreatePayload;
    const text = concept.terms?.[0]?.text;
    if (text) made.set(concept.id, text);
  }
  return (id) => {
    const name = change.concept_names?.[id] ?? made.get(id);
    return name === undefined ? t("a term that is not in the list") : shown(name);
  };
}

/** A relation as a phrase, with its note and the limits it holds in. */
function relationText(r: ConceptRelation, nameOf: NameOf): string {
  const limits = [
    r.validity?.valid_from && t("from {date}", { date: r.validity.valid_from }),
    r.validity?.valid_to && t("until {date}", { date: r.validity.valid_to }),
    ...Object.entries(r.validity?.tags ?? {}).map(([name, value]) => `${name}: ${value}`),
  ].filter(Boolean);
  const said =
    r.relation_type === "REPLACED_BY"
      ? t("Write “{use}”, not “{avoid}”", {
          use: nameOf(r.target_id),
          avoid: nameOf(r.source_id),
        })
      : `“${nameOf(r.source_id)}” ${relationWord(r.relation_type)} “${nameOf(r.target_id)}”`;
  return limits.length > 0 ? `${said} (${limits.join(", ")})` : said;
}

/** What taking a relation out does. */
function relationRemovedText(r: ConceptRelation, nameOf: NameOf): string {
  return r.relation_type === "REPLACED_BY"
    ? t("Stop asking for “{use}” in place of “{avoid}”", {
        use: nameOf(r.target_id),
        avoid: nameOf(r.source_id),
      })
    : t("Remove the link: {link}", { link: relationText(r, nameOf) });
}

/**
 * The lines of a change's operations. What a push also recorded says nothing
 * twice: its line goes, and what that says beside the words stays.
 */
export function changeSetLines(
  ops: ChangeSetOp[],
  nameOf: NameOf,
): { op: ChangeSetOp; lines: ChangeLine[] }[] {
  const all = ops.map((op) => ({ op, lines: changeLines(op, nameOf) }));
  const words = (l: ChangeLine) => JSON.stringify([l.text, l.locale ?? ""]);
  const said = new Map<string, ChangeLine>();
  for (const { op, lines } of all) {
    if (op.op !== "log.release") lines.forEach((l) => said.set(words(l), l));
  }
  return all.map(({ op, lines }) => ({
    op,
    lines:
      op.op !== "log.release"
        ? lines
        : lines.filter((l) => {
            const line = said.get(words(l));
            if (!line) return true;
            line.detail ??= l.detail;
            return l.detail !== undefined && l.detail !== line.detail;
          }),
  }));
}

/** What giving a term a status does. */
function statusText(term: string, to: TermStatus, from?: string): string {
  if (from === "forbidden" && to !== "forbidden" && to !== "preferred") {
    return t("Allow “{term}”", { term });
  }
  switch (to) {
    case "forbidden":
      return t("Avoid “{term}”", { term });
    case "preferred":
      return t("Prefer “{term}”", { term });
    default:
      return t("Set “{term}” to {status}", { term, status: termStatusLabel(to).toLowerCase() });
  }
}

/** What one operation does, in one line, or several for a push that waits. */
export function changeLines(op: ChangeSetOp, nameOf: NameOf): ChangeLine[] {
  switch (op.op) {
    case "concept.create": {
      const { concept } = op.payload as ConceptCreatePayload;
      const [first, ...others] = concept.terms ?? [];
      if (!first) return [{ text: t("Add a term"), detail: concept.definition }];
      return [
        {
          text: concept.do_not_translate
            ? t("Add “{term}”, and leave it untranslated", { term: first.text })
            : first.status === "forbidden"
              ? statusText(first.text, first.status)
              : t("Add “{term}”", { term: first.text }),
          locale: first.locale,
          detail: concept.definition,
        },
        ...others.map((o) => ({
          text:
            o.status === "forbidden"
              ? statusText(o.text, o.status)
              : t("Add “{term}”", { term: o.text }),
          locale: o.locale,
        })),
      ];
    }
    case "concept.update": {
      const p = op.payload as ConceptUpdatePayload;
      const term = nameOf(p.concept_id);
      const lines: ChangeLine[] = [];
      if (p.do_not_translate != null) {
        lines.push({
          text: p.do_not_translate
            ? t("Leave “{term}” untranslated", { term })
            : t("Allow a translation of “{term}”", { term }),
        });
      }
      if (p.definition != null) {
        lines.push({ text: t("Define “{term}”", { term }), detail: p.definition });
      }
      if (p.domain != null) {
        lines.push({ text: t("Set the subject of “{term}”", { term }), detail: p.domain });
      }
      return lines.length > 0 ? lines : [{ text: t("Edit “{term}”", { term }) }];
    }
    case "concept.delete": {
      const p = op.payload as ConceptDeletePayload;
      return [{ text: t("Remove “{term}”", { term: nameOf(p.concept_id) }) }];
    }
    case "term.add": {
      const p = op.payload as TermAddPayload;
      const { text, locale, status } = p.term;
      return [
        {
          text:
            status === "forbidden"
              ? statusText(text, status)
              : t("Add “{term}” for “{name}”", { term: text, name: nameOf(p.concept_id) }),
          locale,
        },
      ];
    }
    case "term.update": {
      const p = op.payload as TermUpdatePayload;
      return [
        {
          text:
            p.term.text !== p.text
              ? t("Write “{after}” for “{before}”", { after: p.term.text, before: p.text })
              : p.term.status === "forbidden"
                ? statusText(p.text, p.term.status)
                : t("Edit “{term}”", { term: p.text }),
          locale: p.locale,
          // An update replaces them all, so one without forms takes them out.
          detail: t("Other forms: {forms}", { forms: listed(p.term.forms) }),
        },
      ];
    }
    case "term.remove": {
      const p = op.payload as TermRemovePayload;
      return [{ text: t("Remove “{term}”", { term: p.text }), locale: p.locale }];
    }
    case "term.status": {
      const p = op.payload as TermStatusPayload;
      return [{ text: statusText(p.text, p.to, p.from), locale: p.locale }];
    }
    case "relation.add": {
      const { relation, replaces } = op.payload as RelationAddPayload;
      const text = relationText(relation, nameOf);
      return [
        {
          text: replaces
            ? t("Change {before} to {after}", {
                before: relationText(replaces, nameOf),
                after: text,
              })
            : text,
          detail: relation.note,
        },
      ];
    }
    case "relation.remove": {
      const { relation } = op.payload as RelationRemovePayload;
      if (!relation) return [{ text: t("Remove a link between two terms") }];
      return [
        {
          text: relationRemovedText(relation, nameOf),
          detail: relation.note,
        },
      ];
    }
    case "log.release":
      return releaseLines(op.payload as LogReleasePayload, nameOf);
    default:
      return [{ text: t("An edit this page can’t name. Reload it to read the edit.") }];
  }
}

type ReleasedChange = LogReleasePayload["changes"][number];

/** The replacement a push recorded, as the relation it is. */
function releasedReplacement(c: ReleasedChange): ConceptRelation | undefined {
  try {
    const { source, target, note, validity } = JSON.parse(c.after || c.before || "");
    if (typeof source !== "string" || typeof target !== "string") return undefined;
    return {
      id: c.id ?? "",
      source_id: source,
      target_id: target,
      relation_type: "REPLACED_BY",
      note,
      validity,
      created_at: "",
    };
  } catch {
    return undefined;
  }
}

/** The digests of what a change releases, which an approval of it names. */
export function releaseDigests(ops: ChangeSetOp[]): string[] {
  return ops.flatMap((op) =>
    op.op === "log.release" ? [(op.payload as LogReleasePayload).digest] : [],
  );
}

/** What a push says of a term, before or after. */
interface ReleasedTerm {
  text?: string;
  locale?: string;
  status?: TermStatus;
  forms?: string[];
  note?: string;
  where?: { projects?: string[]; widened?: boolean; stream?: string };
}

function releasedTerm(rules?: string): ReleasedTerm {
  try {
    return JSON.parse(rules ?? "")[0] ?? {};
  } catch {
    return {};
  }
}

/** The part of the content a rule is limited to, in words, empty for all of it. */
function pointOf(rules?: string): string {
  try {
    const parsed = JSON.parse(rules ?? "");
    const { coordinates = {}, profile } = (Array.isArray(parsed) ? parsed[0] : parsed) ?? {};
    const at = Object.entries(coordinates as Record<string, string>)
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([axis, value]) => `${axis} ${value}`);
    return [...at, ...(profile ? [`“${profile}”`] : [])].join(", ");
  } catch {
    return "";
  }
}

/** Says which content a rule applies to, where a push limits or moves it. */
function appliesTo(c: ReleasedChange): string[] {
  const [was, is] = [pointOf(c.before), pointOf(c.after)];
  if (was === is) return [];
  const now = is ? t("Applies only to {point}", { point: is }) : t("Applies to all content now");
  if (!c.before) return [now];
  return [
    now,
    was ? t("Until now only to {point}", { point: was }) : t("Until now to all content"),
  ];
}

/** Forms as a line lists them. */
function listed(forms: string[] = []): string {
  return forms.length > 0 ? forms.map((form) => `“${form}”`).join(", ") : t("none");
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** Says the other forms of a term, and what they were until now where a push changes them. */
function otherForms(c: ReleasedChange, was: ReleasedTerm, is: ReleasedTerm): string[] {
  const [before, after] = [was.forms ?? [], is.forms ?? []];
  const changed = Boolean(c.before) && !same(before, after);
  return [
    ...(changed || after.length > 0 ? [t("Other forms: {forms}", { forms: listed(after) })] : []),
    ...(changed ? [t("Until now: {forms}", { forms: listed(before) })] : []),
  ];
}

/** Says the other forms of the names that a rule keeps in every language, where they change. */
function keptForms(c: ReleasedChange): string[] {
  const keeps = (rule?: string): ReleasedTerm[] => {
    try {
      return JSON.parse(rule ?? "").keeps ?? [];
    } catch {
      return [];
    }
  };
  const before = keeps(c.before);
  return keeps(c.after).flatMap((name) => {
    const was = before.find((b) => b.text === name.text && b.locale === name.locale)?.forms ?? [];
    const is = name.forms ?? [];
    if (same(was, is)) return [];
    return [
      t("Other forms of “{term}”: {forms}", { term: name.text ?? "", forms: listed(is) }),
      ...(c.before ? [t("Until now: {forms}", { forms: listed(was) })] : []),
    ];
  });
}

/** What a term says beside its words, its status, its note and its point, such as its dates. */
function besideWords(rules?: string): string {
  try {
    const [{ where, ...rest }, ...more] = JSON.parse(rules ?? "");
    for (const shown of ["text", "locale", "status", "forms", "note", "coordinates", "profile"])
      delete rest[shown];
    const { projects, ...wider } = where ?? {};
    return JSON.stringify([rest, wider, projects?.length > 1 ? projects : [], more]);
  } catch {
    return rules ?? "";
  }
}

/** Says that a term has or changes something its line does not name. */
function unnamed(c: ReleasedChange, was: ReleasedTerm, is: ReleasedTerm): string | false {
  if (!c.before) {
    return (
      besideWords(c.after) !== besideWords("[{}]") &&
      t("It also has details that aren’t shown here.")
    );
  }
  const moved = JSON.stringify(was.where?.projects) !== JSON.stringify(is.where?.projects);
  return (
    (moved || besideWords(c.before) !== besideWords(c.after)) &&
    t("It also changes details that aren’t shown here.")
  );
}

/** Says the note a term had. One that begins with "use:" names what to write instead. */
function noteUntilNow(note: string): string {
  const use = /^use: (.+)$/.exec(note)?.[1];
  return use
    ? t("Written instead until now: “{use}”", { use })
    : t("Note until now: {note}", { note });
}

/** Says the note a term gets. */
function noteNow(note: string): string {
  const use = /^use: (.+)$/.exec(note)?.[1];
  return use ? t("Write “{use}” instead", { use }) : t("Note: {note}", { note });
}

/** The line of a term that a push adds or changes. */
function releasedTermLine(c: ReleasedChange, named: string): ChangeLine {
  const [was, is] = [releasedTerm(c.before), releasedTerm(c.after)];
  const term = is.text ?? named;
  const adds = !c.before && is.status !== "forbidden" && is.status !== "preferred";
  const details = [
    was.status &&
      was.status !== is.status &&
      t("Status until now: {status}", { status: termStatusLabel(was.status).toLowerCase() }),
    was.note && was.note !== is.note && noteUntilNow(was.note),
    is.note && is.note !== was.note && noteNow(is.note),
    ...otherForms(c, was, is),
    ...appliesTo(c),
    unnamed(c, was, is),
  ].filter(Boolean);
  return {
    text: !is.status
      ? `“${term}”`
      : adds
        ? t("Add “{term}”", { term })
        : statusText(term, is.status, was.status),
    locale: c.locale,
    detail: details.join(". ") || undefined,
  };
}

/**
 * What a push changes of the rules, each once. A term that one of its rules
 * states in full, as the server marks it, has no line of its own.
 */
function releaseLines({ changes }: LogReleasePayload, nameOf: NameOf): ChangeLine[] {
  const lines = new Map<string, ChangeLine>();
  for (const c of changes) {
    if (c.stated) continue;
    if (c.kind === "replaced_by") {
      const relation = releasedReplacement(c);
      if (relation) {
        const text = c.after
          ? relationText(relation, nameOf)
          : relationRemovedText(relation, nameOf);
        lines.set(text, { text, detail: relation.note });
        continue;
      }
    }
    if (c.kind === "term" && c.text && c.after) {
      const line = releasedTermLine(c, c.text);
      lines.set(JSON.stringify([line.text, c.locale]), line);
      continue;
    }
    const named = c.text || c.kind === "ledger" ? c.text : nameOf(c.id ?? "");
    const text = !named
      ? t("A rule whose words were not recorded")
      : c.kind === "ledger"
        ? named
        : `“${named}”`;
    // One rule can change more than once in a push.
    lines.set(JSON.stringify([text, c.locale]), {
      text: c.after ? text : t("Remove {rule}", { rule: text }),
      locale: c.locale,
      ...(c.kind === "do_not_translate" &&
        c.after && { detail: [...keptForms(c), ...appliesTo(c)].join(". ") || undefined }),
    });
  }
  return [...lines.values()];
}
