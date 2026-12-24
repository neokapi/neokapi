import type { TaskInfo } from "@neokapi/ui";
import { REVIEW_TASK_TYPES } from "../queries";
import { inProject } from "./project-scope";

/**
 * The page a task is done on: a change to its own page, review work to Review
 * and any other task to the project's languages. Undefined for a task that
 * names neither a change nor a project.
 */
export function taskTarget(
  workspace: string,
  task: Pick<TaskInfo, "type" | "project_id" | "stream" | "data">,
) {
  const change = task.data?.changeset_id;
  if (change) {
    return { to: "/$workspace/review/changes/$id", params: { workspace, id: change } } as const;
  }
  if (!task.project_id) return undefined;
  const search = inProject(task.project_id, task.stream);
  return REVIEW_TASK_TYPES.includes(task.type)
    ? ({ to: "/$workspace/review", params: { workspace }, search } as const)
    : ({ to: "/$workspace/content/languages", params: { workspace }, search } as const);
}
