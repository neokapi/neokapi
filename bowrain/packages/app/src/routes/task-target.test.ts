import { describe, it, expect } from "vite-plus/test";
import { taskTarget } from "./task-target";

describe("taskTarget", () => {
  it("opens the change a task is about, whether or not it names a project", () => {
    for (const project_id of ["", "p-1"]) {
      expect(
        taskTarget("acme", {
          type: "review",
          project_id,
          stream: "main",
          data: { changeset_id: "ch-1" },
        }),
      ).toEqual({
        to: "/$workspace/review",
        params: { workspace: "acme" },
        search: { item: "change:ch-1" },
      });
    }
  });

  it("opens the proposed source change a task is about", () => {
    const data = { proposal_id: "p_1" };
    expect(
      taskTarget("acme", { type: "source_review", project_id: "p-1", stream: "v2", data }),
    ).toEqual({
      to: "/$workspace/review",
      params: { workspace: "acme" },
      search: { project: "p-1", stream: "v2", kind: "source", item: "source:p_1" },
    });
  });

  it("opens Review for review work, on the task's project and stream", () => {
    for (const type of ["review", "review_terms", "source_review"] as const) {
      expect(taskTarget("acme", { type, project_id: "p-1", stream: "v2" })).toEqual({
        to: "/$workspace/review",
        params: { workspace: "acme" },
        search: { project: "p-1", stream: "v2" },
      });
    }
  });

  it("opens what there is to translate for any other task", () => {
    const task = { type: "translate", project_id: "p-1", stream: "" } as const;
    expect(taskTarget("acme", { ...task, data: { locale: "fr" } })).toEqual({
      to: "/$workspace/content",
      params: { workspace: "acme" },
      search: { project: "p-1", locale: "fr", show: "untranslated" },
    });
    expect(taskTarget("acme", task)).toEqual({
      to: "/$workspace/content",
      params: { workspace: "acme" },
      search: { project: "p-1" },
    });
  });

  it("opens nothing for a task on neither a change nor a project", () => {
    expect(taskTarget("acme", { type: "review", project_id: "", stream: "" })).toBeUndefined();
  });
});
