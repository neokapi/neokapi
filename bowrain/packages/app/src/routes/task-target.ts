import type { TaskInfo } from "@neokapi/ui";
import { REVIEW_TASK_TYPES } from "../queries";
import { inProject } from "./project-scope";
import { changeAddress, sourceAddress } from "./workspace/review-address";

/**
 * The page a task is done on: a change, a proposed source change and review work
 * on Review, and any other task on the documents, narrowed to the ones with
 * something to translate into the task's language. Undefined for a task that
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
  const proposal = task.data?.proposal_id;
  if (proposal) {
    return {
      to: "/$workspace/review",
      params: { workspace },
      search: { ...search, kind: "source" as const, item: sourceAddress(proposal) },
    } as const;
  }
  if (REVIEW_TASK_TYPES.includes(task.type)) {
    return { to: "/$workspace/review", params: { workspace }, search } as const;
  }
  const locale = task.data?.locale;
  return {
    to: "/$workspace/content",
    params: { workspace },
    search: { ...search, ...(locale && { locale, show: "untranslated" as const }) },
  } as const;
}
