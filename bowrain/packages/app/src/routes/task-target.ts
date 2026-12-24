import type { TaskInfo } from "@neokapi/ui";
import { REVIEW_TASK_TYPES } from "../queries";
import { inProject } from "./project-scope";
import { changeAddress } from "./workspace/review-address";

/**
 * The page a task is done on: a change and review work on Review, and any
 * other task on the project's languages. Undefined for a task that
 * names neither a change nor a project.
 */
export function taskTarget(
  workspace: string,
  task: Pick<TaskInfo, "type" | "project_id" | "stream" | "data">,
) {
  const change = task.data?.changeset_id;
  if (change) {
    return {
      to: "/$workspace/review",
      params: { workspace },
      search: { item: changeAddress(change) },
    } as const;
  }
  if (!task.project_id) return undefined;
  const search = inProject(task.project_id, task.stream);
  return REVIEW_TASK_TYPES.includes(task.type)
    ? ({ to: "/$workspace/review", params: { workspace }, search } as const)
    : ({ to: "/$workspace/content/languages", params: { workspace }, search } as const);
}
