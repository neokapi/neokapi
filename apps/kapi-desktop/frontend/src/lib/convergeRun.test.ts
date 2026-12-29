import { describe, it, expect } from "vite-plus/test";
import { languageTranslated, reduceConvergeRun } from "./convergeRun";
import type { RunEvent } from "../context/JobFeedContext";
import type { ConvergeEvent } from "../types/api";

/** Wrap a typed convergence event as the RunEvent the job feed stores. */
function ce(event: ConvergeEvent): RunEvent {
  return { type: "converge_event", flow_id: "up", converge_event: event };
}

describe("reduceConvergeRun (typed converge_event stream)", () => {
  it("builds a pass with one queued row per pending locale on pass_start", () => {
    const model = reduceConvergeRun([
      ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr-FR", "de-DE"] }),
    ]);
    expect(model.passes).toHaveLength(1);
    expect(model.passes[0]).toMatchObject({ pass: 1, maxPasses: 6 });
    expect(model.passes[0].rows.map((r) => [r.locale, r.state])).toEqual([
      ["fr-FR", "queued"],
      ["de-DE", "queued"],
    ]);
  });

  it("advances a locale row through running → done with content memory/AI split", () => {
    const model = reduceConvergeRun([
      ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr-FR"] }),
      ce({ type: "locale_start", pass: 1, locale: "fr-FR", units: 20 }),
      ce({ type: "unit_progress", pass: 1, locale: "fr-FR", done: 8, via_memory: 5, via_ai: 3 }),
      ce({
        type: "locale_done",
        pass: 1,
        locale: "fr-FR",
        units: 20,
        done: 20,
        via_memory: 12,
        via_ai: 8,
      }),
    ]);
    const row = model.passes[0].rows[0];
    // The incoming events carry the wire field `via_memory`; the render model calls
    // the same number `viaMemory`. Asserting on the model side uses the model
    // name: a `via_memory` expectation here passes vacuously under toMatchObject.
    expect(row).toMatchObject({
      locale: "fr-FR",
      state: "done",
      units: 20,
      done: 20,
      viaMemory: 12,
      viaAI: 8,
    });
  });

  it("mid-flight unit_progress leaves the row running with partial counts", () => {
    const model = reduceConvergeRun([
      ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr-FR"] }),
      ce({ type: "locale_start", pass: 1, locale: "fr-FR", units: 20 }),
      ce({ type: "unit_progress", pass: 1, locale: "fr-FR", done: 8, via_memory: 5, via_ai: 3 }),
    ]);
    expect(model.passes[0].rows[0]).toMatchObject({ state: "running", done: 8, units: 20 });
  });

  it("records which translations fail a check on pass_done", () => {
    const model = reduceConvergeRun([
      ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr-FR", "de-DE"] }),
      ce({ type: "locale_done", pass: 1, locale: "fr-FR", units: 20, done: 20 }),
      ce({
        type: "pass_done",
        pass: 1,
        produced: 40,
        produced_delta: 40,
        failing_checks: 3,
        failing_by_locale: { "de-DE": 3 },
        pending: ["de-DE"],
      }),
    ]);
    expect(model.passes[0].failing).toEqual({ "de-DE": 3 });
  });

  it("accumulates multiple passes and the run outcome", () => {
    const model = reduceConvergeRun([
      ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["de-DE"] }),
      ce({ type: "pass_done", pass: 1, produced: 40, produced_delta: 40, pending: ["de-DE"] }),
      ce({ type: "pass_start", pass: 2, max_passes: 6, pending: ["de-DE"] }),
      ce({ type: "pass_done", pass: 2, produced: 43, produced_delta: 3, pending: [] }),
      ce({ type: "materialized", files: 12 }),
      ce({ type: "done", state: "converged" }),
    ]);
    expect(model.passes.map((p) => p.pass)).toEqual([1, 2]);
    expect(model.materializedFiles).toBe(12);
  });
});

describe("languageTranslated", () => {
  const into = (locale: string, counts: Partial<ConvergeEvent>) =>
    ce({ type: "locale_done", pass: 1, locale, units: 3, done: 3, ...counts });
  const start = ce({ type: "pass_start", pass: 1, max_passes: 6, pending: ["fr", "de"] });

  it.each([
    ["one language", [into("fr", { via_ai: 1 }), into("de", {})], "fr"],
    ["one language from the content memory", [into("de", { via_memory: 2 })], "de"],
    ["two languages", [into("fr", { via_ai: 1 }), into("de", { via_memory: 1 })], undefined],
    ["nothing", [into("fr", {}), into("de", {})], undefined],
  ])("is the language of a run that translated %s", (_, events, language) => {
    expect(languageTranslated([start, ...events])).toBe(language);
  });
});
