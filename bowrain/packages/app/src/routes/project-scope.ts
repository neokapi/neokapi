import { useCallback } from "react";
import { useParams, useSearch } from "@tanstack/react-router";

/**
 * The picked project, as the places carry it: `?project=<id>&stream=<name>`.
 * Without `project` a place shows every project. The stream is absent on the
 * project's main stream.
 */
export interface ProjectSearch {
  project?: string;
  stream?: string;
}

/** Reads the picked project off an address. An absent key stays absent. */
export function projectSearch(search: Record<string, unknown>): ProjectSearch {
  const out: ProjectSearch = {};
  // The router reads a bare number in a search string as a number.
  for (const key of ["project", "stream"] as const) {
    const value = search[key];
    if (typeof value === "number") out[key] = String(value);
    else if (typeof value === "string" && value !== "") out[key] = value;
  }
  return out;
}

/** The search of a place that shows `projectId`, on `stream`. */
export function inProject(projectId: string | undefined, stream?: string): ProjectSearch {
  return {
    project: projectId,
    stream: projectId && stream && stream !== "main" ? stream : undefined,
  };
}

/** The search of a place that shows every project. */
export const allProjects: ProjectSearch = { project: undefined, stream: undefined };

/**
 * The project and stream the page shows. A document names them in its path, a
 * place in its search. `projectId` is absent when a place shows every project.
 */
export function useProjectScope(): { projectId?: string; stream: string } {
  const params = useParams({ strict: false });
  const search = useSearch({ strict: false }) as ProjectSearch;
  return params.projectId
    ? { projectId: params.projectId, stream: params.stream ?? "main" }
    : { projectId: search.project, stream: (search.project && search.stream) || "main" };
}

/**
 * The search with which another place opens on the project picked now. A place
 * reads it off the address, which has a new pick before the page that shows it
 * has loaded. A document names its project in the path.
 */
export function usePickedSearch(): (address: Record<string, unknown>) => ProjectSearch {
  const inPath = !!useParams({ strict: false }).projectId;
  const { projectId, stream } = useProjectScope();
  return useCallback(
    (address) => (inPath ? inProject(projectId, stream) : projectSearch(address)),
    [inPath, projectId, stream],
  );
}
