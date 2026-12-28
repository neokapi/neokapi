// The project the person last opened, which Activity, Content and Context show until
// they pick another. Kept on the device; signing out forgets it.
import Storage from "expo-sqlite/kv-store";
import { useSyncExternalStore } from "react";

export interface RecentProject {
  ws: string;
  project: string;
  name?: string;
}

const KEY = "bowrain.recent-project";

let current: RecentProject | null = null;
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) l();
}

/** Read a stored value as a project, or null. */
export function parseRecentProject(raw: string | null): RecentProject | null {
  if (!raw) return null;
  try {
    const p = JSON.parse(raw) as Partial<RecentProject> | null;
    if (!p || typeof p.ws !== "string" || typeof p.project !== "string") return null;
    return { ws: p.ws, project: p.project, name: typeof p.name === "string" ? p.name : undefined };
  } catch {
    return null;
  }
}

/**
 * Read the stored project once at start-up. It is read before the first screen
 * draws, so a tab opens with the project that was open the last time.
 */
export function loadRecentProject(): void {
  try {
    current = parseRecentProject(Storage.getItemSync(KEY));
  } catch {
    current = null;
  }
  emit();
}

/**
 * Remember a project, or forget it with null. A screen that has not loaded the
 * project's name yet leaves the name kept here.
 */
export function setRecentProject(project: RecentProject | null): void {
  let next = project;
  if (next && !next.name && next.ws === current?.ws && next.project === current.project) {
    next = current;
  }
  if (
    next?.ws === current?.ws &&
    next?.project === current?.project &&
    next?.name === current?.name
  ) {
    return;
  }
  current = next;
  emit();
  const write = next ? Storage.setItem(KEY, JSON.stringify(next)) : Storage.removeItem(KEY);
  void write.catch(() => undefined);
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** The project last opened, outside a component. */
export function getRecentProject(): RecentProject | null {
  return current;
}

export function useRecentProject(): RecentProject | null {
  return useSyncExternalStore(subscribe, () => current);
}
