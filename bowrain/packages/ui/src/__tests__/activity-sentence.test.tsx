import { describe, expect, it } from "vite-plus/test";
import { render } from "@testing-library/react";
import type { ActivityInfo } from "../types/api";
import { activityNote, activitySentence } from "../project-feed/activitySentence";

/** A row whose stored summary must not show where the page has words of its own. */
function row(over: Partial<ActivityInfo>): ActivityInfo {
  return {
    id: "a1",
    workspace_id: "acme",
    actor_id: "u1",
    actor_name: "Ada",
    type: "project.created",
    summary: "STORED",
    created_at: "2026-12-24T09:10:00Z",
    ...over,
  };
}

const said = (over: Partial<ActivityInfo>) => activitySentence(row(over), "en");

describe("what an activity says beside its sentence", () => {
  it("is that the owner approved their own work alone", () => {
    const note = (review_basis: string) =>
      activityNote(row({ kind: "change_set", data: { state: "approved", review_basis } }));
    expect(note("solo_owner")).toBe("Approved alone, as the only reviewer");
    expect(note("peer")).toBeUndefined();
  });
});

describe("the sentence of an activity", () => {
  const gate = (type: string, gate_name: string, actual = "0", required = "0") =>
    said({ type, actor_name: "", data: { gate_name, actual, required, locale: "de" } });

  it("says what a quality gate found, and names no actor", () => {
    expect(gate("gate.passed", "translated")).toBe("All content is translated into German");
    expect(gate("gate.passed", "checks")).toBe("No German translation fails a check");
    expect(gate("gate.passed", "terms")).toBe("The terms of every German translation are checked");
    expect(gate("gate.passed", "stale")).toBe(
      "No German decision is about source text that has changed",
    );
    expect(gate("gate.passed", "rejected")).toBe("No German translation is rejected");
    expect(gate("gate.failed", "translated", "3", "1200")).toBe(
      "3 of 1,200 blocks are translated into German",
    );
    expect(gate("gate.failed", "translated", "0", "1")).toBe(
      "0 of 1 block is translated into German",
    );
    expect(gate("gate.failed", "translated")).toBe("There is nothing to translate into German");
    expect(gate("gate.failed", "checks", "1")).toBe("1 German translation fails a check");
    expect(gate("gate.failed", "checks", "2")).toBe("2 German translations fail a check");
    expect(gate("gate.failed", "terms", "4")).toBe(
      "The terms of 4 German translations are not checked",
    );
    expect(gate("gate.failed", "stale", "1")).toBe(
      "1 German decision is about source text that has changed",
    );
    expect(gate("gate.failed", "rejected", "1")).toBe("1 German translation is rejected");
    expect(gate("gate.failed", "rejected", "2")).toBe("2 German translations are rejected");
  });

  it("words a row of the project feed as that feed does", () => {
    const run = (data: Record<string, string>, produced = 0, locales = ["de"]) =>
      said({
        type: "flow.completed",
        kind: "convergence_activity",
        actor_name: "convergence",
        counts: { produced, locales: locales.length },
        locales,
        data,
      });
    expect(run({ state: "converged" }, 41, ["de", "fr"])).toBe(
      "Bowrain drafted 41 translations in 2 languages",
    );
    expect(run({ state: "converged" })).toBe("Bowrain had nothing to draft");
    expect(run({ state: "failed" })).toBe("Bowrain could not finish drafting");
    expect(run({ state: "parked", stall_reason: "needs_credits" })).toBe(
      "Bowrain stopped because the workspace is out of AI credits",
    );
    expect(run({ state: "parked", stall_reason: "no_progress" }, 2)).toBe(
      "Bowrain drafted 2 translations in German for review",
    );
    expect(run({ state: "parked", stall_reason: "checks_failing" }, 1)).toBe(
      "Bowrain drafted 1 translation in German, and it fails checks",
    );
    expect(run({ state: "parked", stall_reason: "something_new" })).toBe(
      "Bowrain stopped before finishing",
    );

    expect(
      said({ type: "item.pushed", kind: "push", stream: "main", counts: { files: 3, blocks: 15 } }),
    ).toBe("Ada pushed 15 texts");
    expect(said({ type: "item.pushed", kind: "push", counts: { files_removed: 1 } })).toBe(
      "Ada removed 1 file",
    );
    expect(
      said({
        type: "review.summary",
        kind: "review_summary",
        locales: ["nb"],
        counts: { approved: 2, bulk_approved: 40 },
      }),
    ).toBe("Ada approved 42 translations in Norwegian Bokmål");
    expect(
      said({
        type: "recipe.changed",
        kind: "recipe_change",
        data: { recipe_diff: JSON.stringify({ targets: { before: ["de"], after: ["de", "fr"] } }) },
      }),
    ).toBe("Ada added French");
    expect(
      said({
        type: "review.decided",
        kind: "change_set",
        data: { state: "merged", changeset_name: "Checkout terms" },
      }),
    ).toBe("Ada put a change into effect");
    expect(
      said({ type: "context.changed", kind: "context_change", counts: { term_rule: 3, keep: 3 } }),
    ).toBe("Ada kept 3 term rules");
    expect(
      said({
        type: "context.changed",
        kind: "context_change",
        counts: { note: 2, term_rule: 3, add: 5 },
      }),
    ).toBe("Ada added 2 notes and 3 term rules");
    expect(
      said({
        type: "context.changed",
        kind: "context_change",
        counts: { note: 2, term_rule: 3, add: 4, propose: 1 },
      }),
    ).toBe("Ada added 4 items");
  });

  it("names what a failed job was for, and never its marker", () => {
    const failed = (data: Record<string, string>) => said({ type: "flow.failed", data });
    expect(failed({ job_kind: "translation", item: "docs/billing.md", target_locale: "fr" })).toBe(
      "docs/billing.md could not be translated into French",
    );
    expect(failed({ job_kind: "sync", item: "__sync_push__", error: "disk full" })).toBe(
      "A push could not be finished: disk full",
    );
    expect(failed({ job_kind: "translation" })).toBe("A translation could not be finished");
  });

  it("words the other rows by their type", () => {
    const rows: [Partial<ActivityInfo>, string][] = [
      [
        { type: "project.created", data: { name: "Help Center" } },
        "Ada created the project Help Center",
      ],
      [
        { type: "project.updated", data: { name: "Help Center" } },
        "Ada changed the project Help Center",
      ],
      [{ type: "project.deleted" }, "Ada deleted a project"],
      [{ type: "collection.created", data: { name: "docs" } }, "Ada created the collection docs"],
      [{ type: "version.created", data: { label: "1.5" } }, "Ada created the version 1.5"],
      [{ type: "stream.merged", data: { stream: "spring" } }, "Ada merged the stream spring"],
      [
        { type: "stream.tagged", data: { stream: "main", tag: "v2" } },
        "Ada tagged the stream main as v2",
      ],
      [
        { type: "work.tried_again", data: { reopened_count: "1", locale: "fr" } },
        "Ada sent 1 file that needed a person back to drafting in French",
      ],
      [
        { type: "work.rechecked", data: { locale: "fr" } },
        "Ada asked for the French translations to be checked again",
      ],
      [
        { type: "work.older_prompt_decided", data: { decision: "keep", count: "4" } },
        "Ada kept 4 AI translations made with an older prompt",
      ],
      [
        { type: "voice.drift", data: { baseline_avg: "92.1", recent_avg: "80.0" } },
        "The voice score fell from 92.1 to 80",
      ],
      [{ type: "pilot.started", data: { stream: "main" } }, "Ada started trying a change on main"],
      [{ type: "concept.created", actor_name: "" }, "System created a concept"],
    ];
    for (const [over, want] of rows) expect(said(over)).toBe(want);
  });

  it("shows the stored summary for a type or a kind it does not know", () => {
    expect(said({ type: "something.new" })).toBe("Ada STORED");
    expect(said({ type: "something.new", kind: "something_new" })).toBe("Ada STORED");
    expect(said({ type: "something.new", summary: "x".repeat(400) }).length).toBeLessThan(220);
  });

  it("shows the stored summary where the data lacks a field of the sentence", () => {
    const lacking: Partial<ActivityInfo>[] = [
      { type: "project.created" },
      { type: "project.updated", data: {} },
      { type: "collection.created", data: {} },
      { type: "version.created", data: {} },
      { type: "stream.created", data: {} },
      { type: "stream.tagged", data: { stream: "main" } },
      { type: "work.tried_again", data: { locale: "fr" } },
      { type: "work.older_prompt_decided", data: { decision: "keep" } },
      { type: "voice.drift", data: { baseline_avg: "92.1" } },
      { type: "pilot.started", data: {} },
      { type: "flow.failed", data: { error: "timeout" } },
      { type: "flow.failed", data: { job_kind: "something_new", item: "__marker__" } },
      { type: "gate.passed", data: { gate_name: "checks" } },
      { type: "gate.failed", data: { gate_name: "new", locale: "de", actual: "1" } },
      { type: "gate.failed", data: { gate_name: "checks", locale: "de" } },
      { type: "gate.failed", data: { gate_name: "translated", locale: "de", actual: "3" } },
      { type: "item.pushed", kind: "push" },
      { type: "item.pushed", kind: "push", counts: { files: 474 } },
      { type: "flow.completed", kind: "convergence_activity", counts: { produced: 3 } },
      { type: "review.summary", kind: "review_summary", locales: ["nb"] },
      { type: "recipe.changed", kind: "recipe_change", data: { recipe_diff: "{" } },
      { type: "context.changed", kind: "context_change", counts: { term_rule: 3 } },
      { type: "review.decided", kind: "change_set", data: { changeset_name: "Checkout terms" } },
    ];
    for (const over of lacking) {
      expect(said(over), JSON.stringify(over)).toBe("Ada STORED");
    }
  });

  it("calls a test language that, and never by its code", () => {
    for (const locale of ["qps", "qaa", "qtz", "qps-ploc"]) {
      expect(said({ type: "gate.passed", data: { gate_name: "translated", locale } })).toBe(
        "All content is translated into a test language",
      );
    }
    expect(said({ type: "work.tried_again", data: { locale: "qps", reopened_count: "1" } })).toBe(
      "Ada sent 1 file that needed a person back to drafting in a test language",
    );
    expect(said({ type: "gate.passed", data: { gate_name: "checks", locale: "qps" } })).toBe(
      "No Test language translation fails a check",
    );
    expect(said({ type: "gate.passed", data: { gate_name: "translated", locale: "qu" } })).toBe(
      "All content is translated into Quechua",
    );
  });

  it("draws the actor node inside the sentence", () => {
    const { container } = render(
      <p>{activitySentence(row({ data: { name: "{actor}" } }), "en", <b>Ada</b>)}</p>,
    );
    expect(container.innerHTML).toBe("<p><b>Ada</b> created the project {actor}</p>");
  });
});
