import { describe, expect, it } from "vite-plus/test";
import { candidateRows } from "./candidateRows";
import type { CandidateRule } from "./types";

const rule = (over: Partial<CandidateRule>): CandidateRule => ({
  term: "utilize",
  replacement: "use",
  correction_count: 3,
  dimension: "vocabulary",
  status: "pending",
  ...over,
});

describe("candidateRows", () => {
  it("puts each status in its group, in the list's order", () => {
    const rows = candidateRows([
      rule({ term: "leverage", status: "promoted", decided_at: "2026-10-01T00:00:00Z" }),
      rule({ term: "disrupt", status: "rejected", decided_at: "2026-10-02T00:00:00Z" }),
      rule({ term: "Globex", replacement: "", status: "approved" }),
      rule({ term: "synergy", replacement: "teamwork" }),
    ]);
    expect(rows.map((r) => r.group)).toEqual(["suggested", "approved", "promoted", "rejected"]);
  });

  it("makes a phrasing corrected to two forms one disagreement, most corrected form first", () => {
    const rows = candidateRows([
      rule({ replacement: "employ", correction_count: 3 }),
      rule({ replacement: "use", correction_count: 5 }),
      rule({ term: "synergy", replacement: "teamwork" }),
    ]);
    expect(rows[0].group).toBe("conflict");
    expect(rows[0].sides?.map((s) => s.replacement)).toEqual(["use", "employ"]);
    expect(rows[0].candidate.replacement).toBe("use");
    expect(rows).toHaveLength(2);
  });

  it("matches phrasings the way the server matches decisions, ignoring case", () => {
    const rows = candidateRows([
      rule({ term: "Utilize", replacement: "use" }),
      rule({ term: "utilize ", replacement: "employ" }),
    ]);
    expect(rows).toHaveLength(1);
    expect(rows[0].group).toBe("conflict");
  });

  it("folds one correction counted under two dimensions into one rule", () => {
    const rows = candidateRows([
      rule({ dimension: "vocabulary", correction_count: 4 }),
      rule({ dimension: "style", correction_count: 2 }),
    ]);
    expect(rows).toHaveLength(1);
    expect(rows[0].group).toBe("suggested");
    expect(rows[0].candidate.correction_count).toBe(6);
    expect(rows[0].candidate.dimension).toBe("vocabulary");
  });

  it("keeps a decided phrasing's forms apart, since the decision names none of them", () => {
    const rows = candidateRows([
      rule({ replacement: "use", status: "promoted" }),
      rule({ replacement: "employ", status: "promoted" }),
    ]);
    expect(rows.map((r) => r.group)).toEqual(["promoted", "promoted"]);
    expect(new Set(rows.map((r) => r.key)).size).toBe(2);
  });

  it("orders decided rows newest decision first", () => {
    const rows = candidateRows([
      rule({ term: "a", status: "promoted", decided_at: "2026-01-01T00:00:00Z" }),
      rule({ term: "b", status: "promoted", decided_at: "2026-03-01T00:00:00Z" }),
    ]);
    expect(rows.map((r) => r.candidate.term)).toEqual(["b", "a"]);
  });
});
