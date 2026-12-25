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

/** The lines of a change's operations. What a push also recorded says nothing twice. */
export function changeSetLines(
  ops: ChangeSetOp[],
  nameOf: NameOf,
): { op: ChangeSetOp; lines: ChangeLine[] }[] {
  const all = ops.map((op) => ({ op, lines: changeLines(op, nameOf) }));
  const said = new Set(
    all.flatMap(({ op, lines }) => (op.op === "log.release" ? [] : lines.map((l) => l.text))),
  );
  return all.map(({ op, lines }) => ({
    op,
    lines: op.op === "log.release" ? lines.filter((l) => !said.has(l.text)) : lines,
  }));
}

/** What giving a term a status does. */
function statusText(term: string, to: TermStatus): string {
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
        },
      ];
    }
    case "term.remove": {
      const p = op.payload as TermRemovePayload;
      return [{ text: t("Remove “{term}”", { term: p.text }), locale: p.locale }];
    }
    case "term.status": {
      const p = op.payload as TermStatusPayload;
      return [
        {
          text:
            p.from === "forbidden" && p.to !== "preferred"
              ? t("Allow “{term}”", { term: p.text })
              : statusText(p.text, p.to),
          locale: p.locale,
        },
      ];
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

/** The replacement a push recorded, as the relation it is. */
function releasedReplacement(c: LogReleasePayload["changes"][number]): ConceptRelation | undefined {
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

/** The status a released rule gives a term, before or after. */
function releasedStatus(rules?: string): TermStatus | undefined {
  try {
    return JSON.parse(rules ?? "")[0]?.status;
  } catch {
    return undefined;
  }
}

/** The rules a push brought, each once. */
function releaseLines({ changes }: LogReleasePayload, nameOf: NameOf): ChangeLine[] {
  // A recorded rule says what it holds the text to, so it stands for the
  // terms it names.
  const rules = changes.flatMap((c) =>
    c.kind === "ledger" && c.text ? [c.text.toLowerCase()] : [],
  );
  const lines = new Map<string, ChangeLine>();
  for (const c of changes) {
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
    if (c.kind === "term" && c.text) {
      const [was, is] = [releasedStatus(c.before), releasedStatus(c.after)];
      if (was && is && was !== is) {
        // The rule does not say that the term had another status until now.
        lines.set(JSON.stringify([c.text, c.locale]), {
          text: statusText(c.text, is),
          locale: c.locale,
          detail: t("Status until now: {status}", { status: termStatusLabel(was).toLowerCase() }),
        });
        continue;
      }
      const quoted = JSON.stringify(c.text).toLowerCase();
      if (rules.some((r) => r.includes(quoted))) continue;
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
    });
  }
  return [...lines.values()];
}
