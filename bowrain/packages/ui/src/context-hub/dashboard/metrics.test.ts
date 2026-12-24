import { describe, it, expect } from "vite-plus/test";
import type { ChangeSet } from "../../types/brand-graph";
import {
  waitingSince,
  sortByWaiting,
  sortByRecent,
  openChanges,
  pendingDecisions,
} from "./metrics";

function changeset(id: string, partial: Partial<ChangeSet>): ChangeSet {
  return {
    id,
    workspace_id: "ws-1",
    name: id,
    status: "draft",
    created_by: "alex",
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-01T00:00:00Z",
    ...partial,
  };
}

describe("change-set ordering", () => {
  const a = changeset("a", { status: "in_review", submitted_at: "2026-06-05T00:00:00Z" });
  const b = changeset("b", { status: "approved", submitted_at: "2026-06-02T00:00:00Z" });
  const c = changeset("c", { status: "draft", updated_at: "2026-06-09T00:00:00Z" });
  const d = changeset("d", { status: "merged", updated_at: "2026-06-10T00:00:00Z" });

  it("waitingSince prefers submitted_at", () => {
    expect(waitingSince(a)).toBe("2026-06-05T00:00:00Z");
    expect(waitingSince(c)).toBe("2026-06-09T00:00:00Z");
  });

  it("sortByWaiting is oldest-first", () => {
    expect(sortByWaiting([a, b]).map((x) => x.id)).toEqual(["b", "a"]);
  });

  it("sortByRecent is newest-first", () => {
    expect(sortByRecent([a, c, d]).map((x) => x.id)).toEqual(["d", "c", "a"]);
  });

  it("openChanges drops merged and abandoned", () => {
    expect(openChanges([a, b, c, d]).map((x) => x.id)).toEqual(["a", "b", "c"]);
  });

  it("pendingDecisions keeps in_review and approved, oldest-first", () => {
    expect(pendingDecisions([a, b, c, d]).map((x) => x.id)).toEqual(["b", "a"]);
  });
});
