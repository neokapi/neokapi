import { describe, it, expect } from "vite-plus/test";
import type { ChangeSetOp, ChangeSetOpPayload, OpType } from "../../types/brand-graph";
import {
  isGovernedTermTransition,
  isGovernedOp,
  opDiffRow,
  opSummary,
  opCategory,
  groupOps,
  governedOpCount,
  CATEGORY_LABEL,
} from "./ops";

let seq = 0;
function mkOp(op: OpType, payload: ChangeSetOpPayload): ChangeSetOp {
  return {
    workspace_id: "ws-1",
    changeset_id: "cs-1",
    seq: ++seq,
    op,
    payload,
    base_rev: 0,
    created_by: "tester",
    created_at: "2026-06-13T10:00:00Z",
  };
}

describe("isGovernedTermTransition", () => {
  it("is governed when targeting forbidden or preferred", () => {
    expect(isGovernedTermTransition("proposed", "forbidden")).toBe(true);
    expect(isGovernedTermTransition("approved", "preferred")).toBe(true);
  });
  it("is governed when moving away from forbidden", () => {
    expect(isGovernedTermTransition("forbidden", "deprecated")).toBe(true);
  });
  it("is ordinary otherwise", () => {
    expect(isGovernedTermTransition("approved", "admitted")).toBe(false);
    expect(isGovernedTermTransition("preferred", "admitted")).toBe(false);
  });
  it("never governs a no-op transition", () => {
    expect(isGovernedTermTransition("forbidden", "forbidden")).toBe(false);
    expect(isGovernedTermTransition("preferred", "preferred")).toBe(false);
  });
});

describe("isGovernedOp", () => {
  // Keep the status cases in sync with TestGovernanceForNewTerms in Go.
  it.each([
    ["preferred", true],
    ["forbidden", true],
    ["proposed", false],
    ["approved", false],
    ["admitted", false],
    ["deprecated", false],
  ] as const)("classifies a new %s term on either path", (status, governed) => {
    const term = { text: "Warnung", locale: "de", status };
    const add = mkOp("term.add", { concept_id: "c-1", term });
    const create = mkOp("concept.create", {
      concept: {
        id: "c-1",
        terms: [{ text: "warning", locale: "en", status: "approved" }, term],
      },
    });
    expect(isGovernedOp(add)).toBe(governed);
    expect(isGovernedOp(create)).toBe(governed);
    const remove = mkOp("term.remove", {
      concept_id: "c-1",
      locale: term.locale,
      text: term.text,
      from: status,
    });
    expect(isGovernedOp(remove)).toBe(governed);
    expect(opDiffRow(remove).summary).toContain(status);
  });
  it("displays a removal without a recorded status", () => {
    const remove = mkOp("term.remove", { concept_id: "c-1", locale: "de", text: "Warnung" });
    expect(isGovernedOp(remove)).toBe(false);
    expect(opDiffRow(remove).summary).toBe("Remove term “Warnung” (de)");
  });
  it("flags a ban (term.status → forbidden)", () => {
    const op = mkOp("term.status", {
      concept_id: "c-1",
      locale: "en-US",
      text: "utilize",
      from: "approved",
      to: "forbidden",
    });
    expect(isGovernedOp(op)).toBe(true);
  });
  it("flags a REPLACED_BY relation but not an ordinary one", () => {
    const replaced = mkOp("relation.add", {
      relation: {
        id: "r-1",
        source_id: "c-1",
        target_id: "c-2",
        relation_type: "REPLACED_BY",
        created_at: "2026-06-13T10:00:00Z",
      },
    });
    const related = mkOp("relation.add", {
      relation: {
        id: "r-2",
        source_id: "c-1",
        target_id: "c-2",
        relation_type: "RELATED",
        created_at: "2026-06-13T10:00:00Z",
      },
    });
    expect(isGovernedOp(replaced)).toBe(true);
    expect(isGovernedOp(related)).toBe(false);
  });
  it("always flags concept.delete", () => {
    expect(isGovernedOp(mkOp("concept.delete", { concept_id: "c-1" }))).toBe(true);
  });
  it("treats ordinary term/relation/concept edits as ungoverned", () => {
    expect(
      isGovernedOp(
        mkOp("term.add", {
          concept_id: "c-1",
          term: { text: "x", locale: "en-US", status: "proposed" },
        }),
      ),
    ).toBe(false);
    expect(isGovernedOp(mkOp("relation.remove", { relation_id: "r-1" }))).toBe(false);
    expect(isGovernedOp(mkOp("concept.update", { concept_id: "c-1", definition: "d" }))).toBe(
      false,
    );
  });
});

describe("opDiffRow / opSummary", () => {
  it("bans a term with a destructive tone", () => {
    const row = opDiffRow(
      mkOp("term.status", {
        concept_id: "c-1",
        locale: "en-US",
        text: "utilize",
        from: "approved",
        to: "forbidden",
      }),
    );
    expect(row.verb).toBe("Ban");
    expect(row.summary).toBe("Ban “utilize” (en-US)");
    expect(row.tone).toBe("destructive");
    expect(row.governed).toBe(true);
    expect(row.category).toBe("term");
  });
  it("prefers a term with a success tone", () => {
    const row = opDiffRow(
      mkOp("term.status", {
        concept_id: "c-1",
        locale: "fr-FR",
        text: "Paiement",
        from: "proposed",
        to: "preferred",
      }),
    );
    expect(row.verb).toBe("Prefer");
    expect(row.summary).toBe("Prefer “Paiement” (fr-FR)");
    expect(row.tone).toBe("success");
  });
  it("renders a relation as a readable phrase", () => {
    expect(
      opSummary(
        mkOp("relation.add", {
          relation: {
            id: "r-1",
            source_id: "cloud",
            target_id: "cloud-services",
            relation_type: "USE_INSTEAD",
            created_at: "2026-06-13T10:00:00Z",
          },
        }),
      ),
    ).toBe("cloud use instead cloud-services");
  });
  it("shows what a changed relation said before and says now", () => {
    const held = {
      id: "r-1",
      source_id: "cloud",
      target_id: "cloud-services",
      relation_type: "REPLACED_BY" as const,
      note: "old name",
      created_at: "2026-06-13T10:00:00Z",
    };
    const op = mkOp("relation.add", {
      relation: {
        ...held,
        relation_type: "RELATED",
        note: "",
        validity: { tags: { market: "no" } },
      },
      replaces: held,
    });
    expect(opDiffRow(op).verb).toBe("Change relation");
    expect(opSummary(op)).toBe(
      "cloud replaced by cloud-services (old name) → cloud related to cloud-services [market: no]",
    );
    expect(isGovernedOp(op)).toBe(true);
  });
  it("summarises a concept update by the field it touches", () => {
    expect(opSummary(mkOp("concept.update", { concept_id: "c-1", definition: "x" }))).toBe(
      "Edit concept c-1 (definition)",
    );
  });
});

describe("opCategory", () => {
  it("maps each op to its part of the graph", () => {
    expect(opCategory("term.status")).toBe("term");
    expect(opCategory("relation.remove")).toBe("relation");
    expect(opCategory("concept.create")).toBe("concept");
  });
});

describe("groupOps + governedOpCount", () => {
  it("groups ops by category in a stable order and counts governed ops", () => {
    seq = 0;
    const ops = [
      mkOp("concept.update", { concept_id: "c-1", definition: "d" }),
      mkOp("term.status", {
        concept_id: "c-1",
        locale: "en-US",
        text: "utilize",
        from: "approved",
        to: "forbidden",
      }),
      mkOp("relation.remove", { relation_id: "r-1" }),
    ];
    const groups = groupOps(ops);
    expect(groups.map((g) => g.category)).toEqual(["term", "relation", "concept"]);
    expect(groups[0].rows).toHaveLength(1);
    expect(CATEGORY_LABEL.term).toBe("Terms");
    expect(governedOpCount(ops)).toBe(1);
  });
});

describe("do-not-translate", () => {
  it("treats setting, clearing or creating with the flag as governed", () => {
    expect(
      isGovernedOp(
        mkOp("concept.update", { concept_id: "c-1", do_not_translate: true } as ChangeSetOpPayload),
      ),
    ).toBe(true);
    expect(
      isGovernedOp(
        mkOp("concept.update", {
          concept_id: "c-1",
          do_not_translate: false,
        } as ChangeSetOpPayload),
      ),
    ).toBe(true);
    expect(
      isGovernedOp(
        mkOp("concept.create", {
          concept: { id: "c-1", do_not_translate: true },
        } as ChangeSetOpPayload),
      ),
    ).toBe(true);
    expect(
      isGovernedOp(mkOp("concept.create", { concept: { id: "c-2" } } as ChangeSetOpPayload)),
    ).toBe(false);
  });

  it("summarises a do-not-translate change", () => {
    expect(
      opSummary(
        mkOp("concept.update", { concept_id: "c-1", do_not_translate: true } as ChangeSetOpPayload),
      ),
    ).toBe("Mark concept c-1 do-not-translate");
    expect(
      opSummary(
        mkOp("concept.update", {
          concept_id: "c-1",
          do_not_translate: false,
        } as ChangeSetOpPayload),
      ),
    ).toBe("Clear do-not-translate on concept c-1");
  });
});

describe("a release of pushed changes", () => {
  const release = mkOp("log.release", {
    project_id: "p-1",
    ops: ["op-1", "op-2"],
    changes: [
      { kind: "term", id: "c-1", locale: "en", text: "banword", after: "{}" },
      { kind: "term", id: "c-1", locale: "en", text: "banword", before: "{}", after: "{ }" },
      { kind: "do_not_translate", id: "c-2", after: "{}" },
    ],
    digest: "d1",
  });

  it("is governed, as the server classifies it", () => {
    expect(isGovernedOp(release)).toBe(true);
    expect(governedOpCount([release])).toBe(1);
  });

  it("names each rule it puts in force once", () => {
    const row = opDiffRow(release);
    expect(row.verb).toBe("Put in force");
    expect(row.summary).toBe("Put in force what was pushed: banword (en); c-2");
    expect(row.governed).toBe(true);
  });

  it("names a kept rule by what it says, and its terms with it", () => {
    const kept = mkOp("log.release", {
      project_id: "p-1",
      ops: ["op-1", "op-2"],
      changes: [
        { kind: "ledger", id: "0wr1", text: '"teammates", not "team members"', after: "{}" },
        { kind: "term", id: "c-1", locale: "en", text: "team members", after: "{}" },
        { kind: "term", id: "c-1", locale: "en", text: "teammates", after: "{}" },
        { kind: "term", id: "c-2", locale: "en", text: "banword", after: "{}" },
      ],
      digest: "d1",
    });
    expect(opSummary(kept)).toBe(
      'Put in force what was pushed: "teammates", not "team members"; banword (en)',
    );
  });
});
