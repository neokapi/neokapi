import { describe, it, expect } from "vite-plus/test";
import { reduceRun, applyEvent, emptyRunModel } from "../convergence-fold";
import type { ConvergenceEvent } from "../convergence-fold";
import { runLocales } from "../convergence-model";

/** A representative two-locale, single-pass converging run. */
function convergingRun(): ConvergenceEvent[] {
  return [
    { type: "pass_start", pass: 1, max_passes: 3, pending: ["fr-FR", "de-DE"] },
    { type: "locale_start", pass: 1, locale: "fr-FR", units: 10 },
    { type: "unit_progress", pass: 1, locale: "fr-FR", done: 4, via_memory: 3, via_ai: 1 },
    { type: "locale_start", pass: 1, locale: "de-DE", units: 6 },
    { type: "unit_progress", pass: 1, locale: "fr-FR", done: 10, via_memory: 6, via_ai: 4 },
    {
      type: "locale_done",
      pass: 1,
      locale: "fr-FR",
      units: 10,
      done: 10,
      via_memory: 6,
      via_ai: 4,
      state: "shippable",
    },
    { type: "unit_progress", pass: 1, locale: "de-DE", done: 6, via_memory: 2, via_ai: 4 },
    {
      type: "locale_done",
      pass: 1,
      locale: "de-DE",
      units: 6,
      done: 6,
      via_memory: 2,
      via_ai: 4,
      state: "shippable",
    },
    {
      type: "pass_done",
      pass: 1,
      produced: 16,
      produced_delta: 16,
      failing_checks: 0,
      pending: [],
    },
    { type: "materialized", files: 2 },
    { type: "done", state: "converged" },
  ];
}

describe("reduceRun", () => {
  it("folds a converging run into one settled pass with per-locale rows", () => {
    const m = reduceRun(convergingRun());

    expect(m.done).toBe(true);
    expect(m.materializedFiles).toBe(2);
    expect(m.passes).toHaveLength(1);

    const pass = m.passes[0];
    expect(pass.pass).toBe(1);
    expect(pass.maxPasses).toBe(3);
    expect(pass.failing).toEqual({});

    const fr = pass.rows.find((r) => r.locale === "fr-FR")!;
    expect(fr.state).toBe("done");
    expect(fr.units).toBe(10);
    expect(fr.done).toBe(10);
    expect(fr.viaMemory).toBe(6);
    expect(fr.viaAI).toBe(4);
  });

  it("tracks the queued -> running -> done lifecycle from pass_start", () => {
    const events = convergingRun();
    // After only pass_start, both locales are queued at zero.
    const queued = reduceRun(events.slice(0, 1));
    expect(queued.passes[0].rows.map((r) => r.state)).toEqual(["queued", "queued"]);

    // After the first locale_start, fr-FR is running with its denominator set.
    const started = reduceRun(events.slice(0, 2));
    const fr = started.passes[0].rows.find((r) => r.locale === "fr-FR")!;
    expect(fr.state).toBe("running");
    expect(fr.units).toBe(10);
    expect(fr.done).toBe(0);
  });

  it("carries how many translations fail a check, by locale", () => {
    const m = reduceRun([
      { type: "pass_start", pass: 1, max_passes: 2, pending: ["ja-JP"] },
      { type: "locale_start", pass: 1, locale: "ja-JP", units: 8 },
      {
        type: "locale_done",
        pass: 1,
        locale: "ja-JP",
        units: 8,
        done: 5,
        via_ai: 5,
        state: "parked",
      },
      {
        type: "pass_done",
        pass: 1,
        produced: 5,
        produced_delta: 5,
        failing_checks: 3,
        failing_by_locale: { "ja-JP": 3 },
        pending: ["ja-JP"],
      },
      { type: "done", state: "parked" },
    ]);

    expect(m.passes[0].failing).toEqual({ "ja-JP": 3 });
    expect(m.passes[0].failingChecks).toBe(3);
    expect(m.passes[0].rows[0].done).toBe(5);
  });

  it("accumulates multiple passes and resets rows per pass", () => {
    const m = reduceRun([
      { type: "pass_start", pass: 1, max_passes: 3, pending: ["fr-FR"] },
      { type: "locale_done", pass: 1, locale: "fr-FR", units: 10, done: 7, state: "pending" },
      {
        type: "pass_done",
        pass: 1,
        produced: 7,
        produced_delta: 7,
        failing_checks: 1,
        pending: ["fr-FR"],
      },
      { type: "pass_start", pass: 2, max_passes: 3, pending: ["fr-FR"] },
      { type: "locale_done", pass: 2, locale: "fr-FR", units: 10, done: 10, state: "shippable" },
      {
        type: "pass_done",
        pass: 2,
        produced: 10,
        produced_delta: 3,
        failing_checks: 0,
        pending: [],
      },
      { type: "done", state: "converged" },
    ]);

    expect(m.passes).toHaveLength(2);
    // Each pass carries its own row for the locale — pass 1 short, pass 2 full.
    expect(m.passes[0].rows[0].done).toBe(7);
    expect(m.passes[1].rows[0].done).toBe(10);
  });

  it("routes a locale event to the pass named by its pass stamp, not just the latest", () => {
    // A late unit_progress stamped pass 1 must land in pass 1 even after pass 2
    // has opened (out-of-order delivery on reconnect).
    const m = reduceRun([
      { type: "pass_start", pass: 1, max_passes: 3, pending: ["fr-FR"] },
      { type: "pass_start", pass: 2, max_passes: 3, pending: ["fr-FR"] },
      { type: "unit_progress", pass: 1, locale: "fr-FR", done: 3, via_memory: 3 },
    ]);
    expect(m.passes[0].rows[0].done).toBe(3);
    expect(m.passes[1].rows[0].done).toBe(0);
  });

  it("collects log lines and pre-pass extraction notes", () => {
    const m = reduceRun([
      {
        type: "pass_start",
        pass: 1,
        max_passes: 1,
        pending: ["fr-FR"],
        extracted_files: 2,
        extracted_blocks: 40,
      },
      { type: "log", message: "connector transport: pushed 2 files" },
      { type: "done", state: "converged" },
    ]);
    expect(m.logs).toContain("Extracted 40 blocks from 2 files");
    expect(m.logs).toContain("connector transport: pushed 2 files");
  });

  it("applyEvent folds incrementally the same way reduceRun folds in bulk", () => {
    const events = convergingRun();
    const incremental = events.reduce(applyEvent, emptyRunModel());
    expect(incremental).toEqual(reduceRun(events));
  });

  it("derives the streaming row lifecycle from coverage (done/units), not from state", () => {
    // Full coverage mid-stream reads as done even before locale_done arrives.
    const covered = reduceRun([
      { type: "pass_start", pass: 1, max_passes: 1, pending: ["de-DE"] },
      { type: "locale_start", pass: 1, locale: "de-DE", units: 5 },
      { type: "unit_progress", pass: 1, locale: "de-DE", done: 5, via_ai: 5 },
    ]);
    expect(covered.passes[0].rows[0].state).toBe("done");

    // Partial coverage reads as running.
    const partial = reduceRun([
      { type: "pass_start", pass: 1, max_passes: 1, pending: ["de-DE"] },
      { type: "locale_start", pass: 1, locale: "de-DE", units: 5 },
      { type: "unit_progress", pass: 1, locale: "de-DE", done: 2, via_ai: 2 },
    ]);
    expect(partial.passes[0].rows[0].state).toBe("running");
  });
});

describe("runLocales", () => {
  /** A pass over German: drafted, recycled, with AI, found drafted. */
  const pass = (
    n: number,
    [done, memory, ai, drafts]: number[],
    type: "locale_done" | "unit_progress" = "locale_done",
  ): ConvergenceEvent[] => [
    { type: "pass_start", pass: n, pending: ["de"] },
    { type: "locale_start", pass: n, locale: "de", units: 40 },
    { type, pass: n, locale: "de", done, via_memory: memory, via_ai: ai, via_drafts: drafts },
  ];
  const first = pass(1, [35, 20, 10, 5]);

  // The same runs as TestStanding_PassesAddUp in core/convergence, so the page
  // of a run says the same from its events and from its record.
  it.each<[string, ConvergenceEvent[], number[]]>([
    ["one pass", [], [35, 20, 10, 5]],
    ["a pass that has only begun", pass(2, [5, 0, 0, 5], "unit_progress"), [35, 20, 10, 5]],
    ["a pass with nothing to do", pass(2, [0, 0, 0, 0]), [35, 20, 10, 5]],
    ["three drafted again, server", pass(2, [35, 0, 3, 32]), [35, 20, 13, 2]],
    ["three drafted again, local", pass(2, [35, 20, 3, 12]), [35, 20, 13, 2]],
    ["nine drafted again", pass(2, [35, 0, 9, 26]), [35, 20, 15, 0]],
    ["two more drafted, server", pass(2, [37, 0, 2, 35]), [37, 20, 12, 5]],
    ["two more drafted, local", pass(2, [37, 20, 2, 15]), [37, 20, 12, 5]],
    ["four more recycled, server", pass(2, [39, 4, 0, 35]), [39, 24, 10, 5]],
    ["four more recycled, local", pass(2, [39, 24, 0, 15]), [39, 24, 10, 5]],
    ["one drafted again from memory", pass(2, [35, 1, 0, 34]), [35, 21, 10, 4]],
    ["four recycled and three drafted again", pass(2, [39, 4, 3, 32]), [39, 24, 13, 2]],
    ["more drafted again than were recycled", pass(2, [35, 0, 15, 20]), [35, 20, 15, 0]],
    ["three passes", [...pass(2, [37, 0, 2, 35]), ...pass(3, [40, 1, 2, 37])], [40, 21, 14, 5]],
  ])("adds the passes up: %s", (_, later, expected) => {
    const [de, ...others] = runLocales(reduceRun([...first, ...later]).passes);
    expect(others).toEqual([]);
    expect([de.done, de.viaMemory, de.viaAI, de.viaDraft]).toEqual(expected);
    expect(de.units).toBe(40);
  });

  it("is working while a later pass is", () => {
    const begun = [...first, ...pass(2, [5, 0, 0, 5], "unit_progress")];
    expect(runLocales(reduceRun(first).passes)[0].state).toBe("done");
    expect(runLocales(reduceRun(begun).passes)[0].state).toBe("running");
  });

  it("counts the texts that fail a check as the last pass found them", () => {
    const events: ConvergenceEvent[] = [
      { type: "pass_start", pass: 1, pending: ["de", "fr"] },
      { type: "pass_done", pass: 1, failing_by_locale: { de: 1, fr: 2 } },
      { type: "pass_start", pass: 2, pending: ["fr"] },
    ];
    const failing = (all: ConvergenceEvent[]) =>
      runLocales(reduceRun(all).passes).map((l) => [l.locale, l.failing]);
    expect(failing(events)).toEqual([
      ["de", 1],
      ["fr", 2],
    ]);
    expect(failing([...events, { type: "pass_done", pass: 2, failing_checks: 0 }])).toEqual([
      ["de", 0],
      ["fr", 0],
    ]);
  });
});
