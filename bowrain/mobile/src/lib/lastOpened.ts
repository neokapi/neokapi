// What a wide window shows beside the list of Content and of Context before the
// person opens something there: the document, or the page, they opened the last
// time in this project. Kept on the device; signing out forgets it.
//
// A tab opens on one place, and the place stays until the app starts again, so
// Back from something opened later leads to it.
import Storage from "expo-sqlite/kv-store";
import { useSyncExternalStore } from "react";

interface InProject {
  ws: string;
  project: string;
}

/** What each tab can open on, with what its route needs. */
export interface Places {
  content: InProject & { item: string; locales: string[] };
  context: InProject & { ref: string; label: string };
}
type Tab = keyof Places;
type ByTab = { [T in Tab]?: Places[T] };

const KEY = "bowrain.last-opened";

/** What was opened last in each tab, as the device keeps it. */
let opened: ByTab = {};
/** What each tab opens on. */
let opensOn: ByTab = {};
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) l();
}

function store() {
  const write = Object.values(opened).some(Boolean)
    ? Storage.setItem(KEY, JSON.stringify(opened))
    : Storage.removeItem(KEY);
  void write.catch(() => undefined);
}

const strings = (o: Record<string, unknown>, ...keys: string[]) =>
  keys.every((k) => typeof o[k] === "string");

/** Read a stored value, leaving out a place that is not well formed. */
export function parseLastOpened(raw: string | null): ByTab {
  if (!raw) return {};
  try {
    const { content, context } = JSON.parse(raw) as Record<Tab, Record<string, unknown>>;
    const places: ByTab = {};
    if (
      content &&
      strings(content, "ws", "project", "item") &&
      Array.isArray(content.locales) &&
      content.locales.every((l) => typeof l === "string")
    ) {
      places.content = content as unknown as Places["content"];
    }
    if (context && strings(context, "ws", "project", "ref", "label")) {
      places.context = context as unknown as Places["context"];
    }
    return places;
  } catch {
    return {};
  }
}

/** Read what was opened last, once at start-up. */
export function loadLastOpened(): void {
  opensOn = {};
  try {
    opened = parseLastOpened(Storage.getItemSync(KEY));
  } catch {
    opened = {};
  }
  emit();
}

/** Remember what the person opened, for the next time the app starts. */
export function rememberOpened<T extends Tab>(tab: T, place: Places[T]): void {
  opened = { ...opened, [tab]: place };
  store();
}

/** Forget everything: the session ended. */
export function forgetOpened(): void {
  opened = {};
  opensOn = {};
  emit();
  store();
}

/** Set what a tab opens on, so its list and its right side agree. */
export function setOpensOn<T extends Tab>(tab: T, place: Places[T]): void {
  opensOn = { ...opensOn, [tab]: place };
  emit();
}

/** Forget a place that is not in the project any more. */
export function forgetPlace(tab: Tab): void {
  if (!opened[tab]) return;
  opened = { ...opened, [tab]: undefined };
  opensOn = { ...opensOn, [tab]: undefined };
  emit();
  store();
}

const within = <P extends InProject>(place: P | undefined, at: InProject): P | undefined =>
  place?.ws === at.ws && place.project === at.project ? place : undefined;

/** What was opened last in a tab, when that was in this project. */
export function lastOpened<T extends Tab>(tab: T, at: InProject): Places[T] | undefined {
  return within<Places[T]>(opened[tab], at);
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** What a tab opens on in this project, once that is known. */
export function useOpensOn<T extends Tab>(tab: T, at: InProject): Places[T] | undefined {
  return within<Places[T]>(
    useSyncExternalStore(subscribe, () => opensOn[tab]),
    at,
  );
}
