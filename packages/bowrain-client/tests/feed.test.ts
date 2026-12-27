import { describe, expect, it } from "vite-plus/test";

import {
  ageOf,
  cardEntry,
  contextChangeLead,
  contextSamples,
  foldFeed,
  groupFeedByDay,
  initialsOf,
  isFeedSourceEvent,
  mainCount,
  paletteIndex,
  settingChanges,
  targetChanges,
  type FeedEntry,
} from "../src/index.ts";

function entry(kind: string, at: Date, counts: Record<string, number> = {}): FeedEntry {
  return {
    id: `${kind}-${at.getTime()}`,
    kind,
    at: at.toISOString(),
    actor: { id: "u1", kind: "person" },
    counts,
    link: { screen: "stream" },
  };
}

describe("feed", () => {
  it("groups entries by local day, newest first", () => {
    const now = new Date(2026, 10, 14, 15, 0);
    const days = groupFeedByDay(
      [
        entry("push", new Date(2026, 10, 14, 9, 0)),
        entry("push", new Date(2026, 10, 14, 0, 5)),
        entry("convergence_activity", new Date(2026, 10, 13, 23, 55)),
        entry("change_set", new Date(2026, 10, 10, 12, 0)),
      ],
      now,
    );
    expect(days.map((d) => [d.key, d.daysAgo, d.entries.length])).toEqual([
      ["2026-11-14", 0, 2],
      ["2026-11-13", 1, 1],
      ["2026-11-10", 4, 1],
    ]);
  });

  it("leads each kind with the count that matters", () => {
    const at = new Date();
    expect(mainCount(entry("push", at, { files: 3, blocks: 40 }))).toEqual({
      key: "blocks",
      n: 40,
    });
    expect(
      mainCount(entry("review_summary", at, { approved: 4, rejected: 1, bulk_approved: 7 })),
    ).toEqual({
      key: "decisions",
      n: 12,
    });
    expect(
      mainCount(entry("review_summary", at, { source_accepted: 2, source_declined: 1 })),
    ).toEqual({ key: "decisions", n: 3 });
    expect(mainCount(entry("context_change", at, { term_rule: 6, add: 6 }))).toEqual({
      key: "term_rule",
      n: 6,
    });
    expect(mainCount(entry("context_change", at, { term_rule: 2, note: 1, keep: 3 }))).toEqual({
      key: "items",
      n: 3,
    });
    expect(mainCount(entry("recipe_change", at, { targets_added: 2 }))).toEqual({
      key: "targets_added",
      n: 2,
    });
    expect(mainCount(entry("change_set", at))).toBeUndefined();
  });

  it("never counts what waits for review together with what is in force", () => {
    const at = new Date();
    const lead = (counts: Record<string, number>, kind: "person" | "agent" = "person") =>
      contextChangeLead({
        ...entry("context_change", at, counts),
        actor: { id: "u1", kind },
      });
    expect(lead({ term_rule: 1, propose: 1 })).toEqual({
      op: "propose",
      count: { key: "term_rule", n: 1 },
      waiting: 0,
    });
    expect(lead({ term_rule: 3, keep: 1, propose: 2 })).toEqual({
      op: "keep",
      count: { key: "term_rule", n: 1 },
      waiting: 2,
    });
    expect(lead({ term_rule: 2, note: 1, add: 2, keep: 1 })).toEqual({
      op: "add",
      count: { key: "items", n: 2 },
      waiting: 0,
    });
    // What an agent adds waits for a person as much as what it proposes.
    expect(lead({ term_rule: 3, add: 2, propose: 1 }, "agent")).toEqual({
      op: "propose",
      count: { key: "term_rule", n: 3 },
      waiting: 0,
    });
    expect(lead({ term_rule: 1, renamed: 1 })).toBeUndefined();
  });

  it("names a rule once when one push records and proposes it", () => {
    const rule = { kind: "term_rule", term: "payment option", replacement: "payment method" };
    const e: FeedEntry = {
      ...entry("context_change", new Date(2026, 10, 14, 12, 0), {
        term_rule: 4,
        add: 1,
        propose: 3,
      }),
      samples: [
        { ...rule, operation: "add" },
        { ...rule, operation: "propose" },
        { kind: "term_rule", term: "team members", replacement: "teammates", operation: "propose" },
      ],
    };
    const { samples, more } = contextSamples(e);
    expect(samples.map((s) => s.replacement)).toEqual(["payment method", "teammates"]);
    expect(more).toBe(1);
  });

  it("knows which relayed events file feed entries", () => {
    expect(isFeedSourceEvent("connector.push.completed")).toBe(true);
    expect(isFeedSourceEvent("changeset.merged")).toBe(true);
    expect(isFeedSourceEvent("concept.updated")).toBe(true);
    expect(isFeedSourceEvent("content.changed")).toBe(true);
    expect(isFeedSourceEvent("block.updated")).toBe(false);
  });

  it("drops quiet runs and folds one actor's runs into one card", () => {
    const t0 = new Date(2026, 10, 14, 12, 0);
    const run = (minutesAgo: number, produced: number, state = "converged") => ({
      ...entry("convergence_activity", new Date(t0.getTime() - minutesAgo * 60_000), { produced }),
      id: `r${minutesAgo}`,
      state,
      actor: { id: "system", kind: "tool" as const, name: "convergence" },
    });
    const cards = foldFeed([
      run(0, 40),
      run(5, 0),
      run(10, 12),
      run(20, 0, "failed"),
      entry("push", new Date(t0.getTime() - 25 * 60_000)),
      run(90, 3),
    ]);
    expect(cards.map((c) => c.entries.map((e) => e.id))).toEqual([
      ["r0", "r10", "r20"],
      [`push-${t0.getTime() - 25 * 60_000}`],
      ["r90"],
    ]);
  });

  it("gives a decision that led to something a card of its own", () => {
    const change = (minutesAgo: number, led_to?: FeedEntry["led_to"]): FeedEntry => ({
      ...entry("context_change", new Date(Date.now() - minutesAgo * 60_000), { term_rule: 1 }),
      id: `c${minutesAgo}`,
      led_to,
    });
    const cards = foldFeed([change(1), change(2, { checked: 4 }), change(3)]);
    expect(cards.map((c) => c.entries.map((e) => e.id))).toEqual([["c1", "c3"], ["c2"]]);
    const uncounted = { checked: 0, uncounted: true };
    expect(foldFeed([change(1, uncounted), change(2, uncounted)])).toHaveLength(1);
  });

  it("leaves out a run that drafted nothing, unless it stopped on something else", () => {
    const run = (stall_reason: string, produced = 0): FeedEntry => ({
      ...entry("convergence_activity", new Date(), { produced }),
      state: "parked",
      stall_reason,
    });
    expect(foldFeed([run("no_progress")])).toEqual([]);
    expect(foldFeed([run("checks_failing")])).toEqual([]);
    expect(foldFeed([run("checks_failing", 2)])).toHaveLength(1);
    expect(foldFeed([run("needs_credits")])).toHaveLength(1);
  });

  it("folds one actor's entries over another kind between them, each project apart", () => {
    // Noon, because pushes fold within one local day.
    const t0 = new Date(2026, 10, 14, 12, 0).getTime();
    const at = (kind: string, minutesAgo: number, project: string): FeedEntry => ({
      ...entry(kind, new Date(t0 - minutesAgo * 60_000)),
      id: `${kind}-${minutesAgo}`,
      project: { id: project, name: project },
    });
    const cards = foldFeed([
      at("push", 1, "web"),
      at("recipe_change", 2, "web"),
      at("push", 3, "app"),
      at("push", 4, "web"),
      at("recipe_change", 5, "web"),
    ]);
    expect(cards.map((c) => c.entries.map((e) => e.id))).toEqual([
      ["push-1", "push-4"],
      ["recipe_change-2", "recipe_change-5"],
      ["push-3"],
    ]);
  });

  it("folds the steps of one change, whoever took them, and no two changes", () => {
    const step = (id: string, state: string, hoursAgo: number, actor: string): FeedEntry => ({
      ...entry("change_set", new Date(Date.now() - hoursAgo * 3_600_000)),
      id: `${id}-${state}`,
      actor: { id: actor, kind: "person" },
      state,
      link: { screen: "change_set", id },
    });
    const cards = foldFeed([
      step("c1", "merged", 1, "u1"),
      step("c2", "submitted", 2, "u2"),
      step("c1", "approved", 3, "u1"),
      step("c1", "submitted", 5, "u2"),
    ]);
    expect(cards.map((c) => c.entries.map((e) => e.id))).toEqual([
      ["c1-merged", "c1-approved", "c1-submitted"],
      ["c2-submitted"],
    ]);
  });

  it("counts a thing once, however often somebody changed it", () => {
    const save = (term: string, over: Partial<FeedEntry> = {}): FeedEntry => ({
      ...entry("context_change", new Date(), { voice_profile: 1, edit: 1 }),
      samples: [{ kind: "voice_profile", term, operation: "edit" }],
      ...over,
    });
    const card = (...entries: FeedEntry[]) => cardEntry({ key: "c", entries });
    const twice = card(save("Docs"), save("Docs"), save("Support"));
    expect(twice.counts).toEqual({ voice_profile: 2, edit: 2 });
    expect(contextChangeLead(twice)?.count).toEqual({ key: "voice_profile", n: 2 });
    expect(contextSamples(twice)).toMatchObject({
      samples: [{ term: "Docs" }, { term: "Support" }],
      more: 0,
    });
    // A rule somebody added and then kept is one rule, in both.
    const rule = (operation: string): FeedEntry =>
      save("", {
        counts: { term_rule: 1, [operation]: 1 },
        samples: [{ kind: "term_rule", term: "utilize", replacement: "use", operation }],
      });
    expect(card(rule("keep"), rule("add")).counts).toEqual({ term_rule: 1, keep: 1, add: 1 });
    // A change that names less than it did is counted as it says.
    const unnamed = card(save("Docs"), save("Docs", { samples: undefined }));
    expect(unnamed.counts).toEqual({ voice_profile: 2, edit: 2 });
  });

  it("shows several context changes, and several runs, as one that did all of it", () => {
    const change = (term: string, counts: Record<string, number>): FeedEntry => ({
      ...entry("context_change", new Date(), counts),
      samples: [{ kind: "term", term, operation: "add" }],
    });
    const shown = cardEntry({
      key: "c",
      entries: [change("seat", { term: 1, add: 1 }), change("plan", { term: 2, add: 2 })],
    });
    expect(shown.counts).toEqual({ term: 3, add: 3 });
    expect(shown.samples?.map((s) => s.term)).toEqual(["seat", "plan"]);
    const run = (locale: string, produced: number): FeedEntry => ({
      ...entry("convergence_activity", new Date(), { produced, locales: 1 }),
      locales: [locale],
      standing: [{ locale, state: "shippable", units: 9, produced }],
    });
    const runs = cardEntry({ key: "r", entries: [run("de", 2), run("fr", 1), run("de", 3)] });
    expect(runs.counts).toEqual({ produced: 6, locales: 2 });
    expect(runs.locales).toEqual(["de", "fr"]);
    expect(runs.standing?.map((s) => [s.locale, s.produced])).toEqual([
      ["de", 5],
      ["fr", 1],
    ]);
  });

  it("puts the pushes of a day to one stream on one card, and leaves out empty ones", () => {
    const noon = new Date(2026, 10, 14, 12, 0);
    const push = (id: string, hoursAgo: number, over: Partial<FeedEntry> = {}): FeedEntry => ({
      ...entry("push", new Date(noon.getTime() - hoursAgo * 3_600_000), { blocks: 2 }),
      id,
      stream: "main",
      ...over,
    });
    const cards = foldFeed([
      push("a", 0),
      push("empty", 1, { counts: { files: 0, blocks: 0, files_removed: 0 } }),
      push("branch", 2, { stream: "next" }),
      push("removed", 5, { counts: { blocks: 0, files_removed: 1 } }),
      push("b", 11),
      push("yesterday", 13),
    ]);
    expect(cards.map((c) => c.entries.map((e) => e.id))).toEqual([
      ["a", "removed", "b"],
      ["branch"],
      ["yesterday"],
    ]);
    expect(cardEntry(cards[0]).counts).toEqual({ blocks: 4, files_removed: 1, pushes: 3 });
    expect(cardEntry(cards[1])).toBe(cards[1].entries[0]);
  });

  it("shows a text that several pushes wrote once, with all that changed in it", () => {
    const run = (text: string) => [{ text }];
    const text = (block: string, now: string, was?: string) => ({
      place: { doc: "a.json", block },
      locale: "en",
      source: run(now),
      was: was === undefined ? undefined : run(was),
    });
    const push = (...texts: FeedEntry["texts"] & object): FeedEntry => ({
      ...entry("push", new Date(), { blocks: texts.length }),
      texts,
    });
    const shown = cardEntry({
      key: "p",
      entries: [
        push(text("new", "New")),
        push(text("a", "Three", "Two"), text("later", "Later")),
        push(text("a", "Two", "One"), text("b", "B2", "B")),
      ],
    });
    expect(shown.texts).toEqual([
      text("a", "Three", "One"),
      text("b", "B2", "B"),
      text("new", "New"),
    ]);
  });

  it("gives an actor initials and a stable colour", () => {
    expect(initialsOf("Ada Lindqvist")).toBe("AL");
    expect(initialsOf("claude-code")).toBe("CC");
    expect(initialsOf("asgeir")).toBe("AS");
    expect(initialsOf("asgeirf@gmail.com")).toBe("AS");
    expect(paletteIndex("u-ada", 8)).toBe(paletteIndex("u-ada", 8));
  });

  it("states an age as now, minutes, hours, yesterday or a date", () => {
    const now = new Date(2026, 10, 14, 15, 0);
    const ago = (ms: number) => new Date(now.getTime() - ms).toISOString();
    expect(ageOf(ago(10_000), now)).toEqual({ unit: "now" });
    expect(ageOf(ago(5 * 60_000), now)).toEqual({ unit: "minutes", n: 5 });
    expect(ageOf(ago(2 * 3_600_000), now)).toEqual({ unit: "hours", n: 2 });
    expect(ageOf(ago(20 * 3_600_000), now)).toEqual({ unit: "yesterday" });
    expect(ageOf(ago(4 * 86_400_000), now).unit).toBe("date");
  });

  it("reads the target languages from the setting that lists them, and names it no second time", () => {
    const voice = { name: "voice", before: "a", after: "b" };
    const languages = { name: "target_languages", before: "de,fr", after: "de,nb" };
    const changed = { ...entry("recipe", new Date()), diff: { settings: [languages, voice] } };
    expect(targetChanges(changed)).toEqual({ added: ["nb"], removed: ["fr"] });
    expect(settingChanges(changed)).toEqual([voice]);
    // The same languages in another order are no change of them.
    const ordered = { ...languages, after: "fr,de" };
    const same = { ...changed, diff: { settings: [ordered] } };
    expect(targetChanges(same)).toEqual({ added: [], removed: [] });
    expect(settingChanges(same)).toEqual([ordered]);
    expect(settingChanges(entry("push", new Date()))).toEqual([]);
  });
});
