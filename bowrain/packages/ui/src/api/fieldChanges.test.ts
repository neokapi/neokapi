import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vite-plus/test";
import type { FieldChange } from "@neokapi/contract-types";
import { conceptChanges, voiceChanges, type ConceptFields, type VoiceFields } from "./fieldChanges";

interface Case<T> {
  name: string;
  was: T;
  now: T;
  changes: FieldChange[];
}

/** The cases the Go diff is held to as well (core/venue.TestChangesFile). */
const cases = JSON.parse(
  readFileSync(
    join(import.meta.dirname, "../../../../../core/venue/testdata/changes.json"),
    "utf8",
  ),
) as { concept: Case<ConceptFields>[]; voice: Case<VoiceFields>[] };

/** What reaches the server, without the parts that say nothing. */
const sent = (changes: FieldChange[]) =>
  changes.map(({ field, key, was, now }) => ({ field, key, was: filled(was), now: filled(now) }));

function filled(v: unknown): unknown {
  if (v === "" || v === false || v === null) return undefined;
  if (typeof v !== "object" || Array.isArray(v)) return v;
  return Object.fromEntries(
    Object.entries(v as object)
      .map(([k, inner]) => [k, filled(inner)])
      .filter(([, inner]) => inner !== undefined),
  );
}

describe("the changes a save sends", () => {
  it.each(cases.concept)("a concept: $name", ({ was, now, changes }) => {
    expect(sent(conceptChanges(was, now))).toEqual(sent(changes));
  });

  it.each(cases.voice)("a voice: $name", ({ was, now, changes }) => {
    expect(sent(voiceChanges(was, now))).toEqual(sent(changes));
  });
});
