import type { ConceptField, FieldChange, VoiceField } from "@neokapi/contract-types";
import type { ConceptInfo, TermInfo } from "../types/api";
import type { LocaleOverride, VoiceProfile } from "../voice/types";

/** The parts of a concept a save can change. */
export type ConceptFields = Pick<
  ConceptInfo,
  "definition" | "domain" | "do_not_translate" | "terms"
>;

/** The parts of a voice profile a save can change. */
export type VoiceFields = Omit<
  VoiceProfile,
  "id" | "workspace_id" | "version" | "revision" | "created_at" | "updated_at" | "created_by"
>;

/**
 * The changes that take a concept from the version somebody opened to the one
 * they want. `was` is that opened version, never one read again since: the
 * server compares it with what the concept holds now, and refuses to write over
 * another person's change. Mirrors core/venue.ConceptChanges.
 */
export function conceptChanges(was: ConceptFields, now: ConceptFields): FieldChange[] {
  const d = new Diff<ConceptField>();
  d.single("definition", was.definition, now.definition);
  d.single("domain", was.domain, now.domain);
  d.single("do_not_translate", was.do_not_translate, now.do_not_translate);
  d.entries("terms", was.terms, now.terms, termName);
  return d.changes;
}

/** conceptChanges for a voice profile. Mirrors core/venue.VoiceChanges. */
export function voiceChanges(was: VoiceFields, now: VoiceFields): FieldChange[] {
  const d = new Diff<VoiceField>();
  d.single("name", was.name, now.name);
  d.single("description", was.description, now.description);
  d.single("min_score", was.min_score ?? 0, now.min_score ?? 0);
  for (const part of ["personality", "formality", "emotion", "humor", "guidelines"] as const) {
    d.single(`tone.${part}`, was.tone[part], now.tone[part]);
  }
  for (const part of ["active_voice", "sentence_length", "person_pov", "contractions"] as const) {
    d.single(`style.${part}`, was.style[part], now.style[part]);
  }
  for (const part of ["prohibited_patterns", "required_patterns"] as const) {
    d.placed(`style.${part}`, was.style[part], now.style[part], (p) => p.regex);
  }
  d.single("style.comments", was.style.comments, now.style.comments);
  d.placed("examples", was.examples, now.examples, (e) => e.before);
  d.named("personas", was.personas, now.personas);
  d.named("channels", was.channels, now.channels);
  d.named("locales", was.locales, now.locales, sameInLanguage);
  return d.changes;
}

function termName(term: TermInfo): string {
  return `${term.locale}\u0000${term.text.toLowerCase()}`;
}

type List<E> = E[] | null | undefined;

/** Collects the changes between two versions of a record. */
class Diff<Field extends ConceptField | VoiceField> {
  readonly changes: FieldChange[] = [];

  single(field: Field, was: unknown, now: unknown): void {
    if (!same(was, now)) this.changes.push({ field, was, now });
  }

  entries<E>(field: Field, was: List<E>, now: List<E>, name: (entry: E) => string): void {
    for (const e of this.pair(field, was, now, name)) this.changes.push({ field, now: e });
  }

  /** `entries` for a list whose order counts: an added entry is recorded with its place. */
  placed<E>(field: Field, was: List<E>, now: List<E>, name: (entry: E) => string): void {
    const added = this.pair(field, was, now, name);
    for (const e of added) {
      const next = now?.slice(now.indexOf(e) + 1).find((n) => !added.includes(n));
      this.changes.push({ field, now: e, before: next && name(next) });
    }
  }

  /**
   * Pairs the entries both lists have, then those of one name, and records what
   * changed and what went. Returns the entries that were added.
   */
  private pair<E>(field: Field, was: List<E>, now: List<E>, name: (entry: E) => string): E[] {
    const left = [...(now ?? [])];
    const take = (match: (entry: E) => boolean): E | undefined => {
      const at = left.findIndex(match);
      return at < 0 ? undefined : left.splice(at, 1)[0];
    };
    const changed = (was ?? []).filter((e) => take((n) => same(e, n)) === undefined);
    for (const e of changed) {
      this.changes.push({ field, was: e, now: take((n) => name(n) === name(e)) });
    }
    return left;
  }

  named<E>(
    field: Field,
    was: Record<string, E> = {},
    now: Record<string, E> = {},
    equal: (a: E, b: E) => boolean = same,
  ): void {
    for (const key of [...new Set([...Object.keys(was), ...Object.keys(now)])].sort()) {
      const kept = key in was && key in now;
      if (!kept || !equal(was[key], now[key])) {
        this.changes.push({ field, key, was: was[key], now: now[key] });
      }
    }
  }
}

/**
 * Whether a voice sets the same for a language. An empty list and a false are
 * values of their own here: they turn off what the voice sets elsewhere.
 */
function sameInLanguage(a: LocaleOverride, b: LocaleOverride): boolean {
  const sets = (v: LocaleOverride) =>
    [v.active_voice, v.prohibited_patterns, v.required_patterns].map((part) => part != null);
  return same(a, b) && sets(a).join() === sets(b).join();
}

/** Whether two values say the same: the wire leaves out what is empty. */
function same(a: unknown, b: unknown): boolean {
  if (isEmpty(a) || isEmpty(b)) return isEmpty(a) && isEmpty(b);
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((v, i) => same(v, b[i]));
  }
  if (isRecord(a) && isRecord(b)) {
    return [...new Set([...Object.keys(a), ...Object.keys(b)])].every((k) => same(a[k], b[k]));
  }
  return a === b;
}

function isEmpty(v: unknown): boolean {
  if (v === undefined || v === null || v === "" || v === false) return true;
  if (Array.isArray(v)) return v.length === 0;
  return isRecord(v) && Object.values(v).every(isEmpty);
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}
