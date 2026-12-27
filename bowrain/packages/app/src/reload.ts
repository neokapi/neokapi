import { flushPendingSaves } from "./pendingSaves";

/**
 * Reloading the page when its code is not on the server any more.
 *
 * A deployment deletes the scripts and stylesheets of the build before it. A
 * tab that was open then cannot load the code of a page it has not shown yet.
 * A reload opens the same address with the current build.
 */

/** Holds the builds this tab was reloaded from: a JSON list of entry scripts. */
const RELOADED_KEY = "bowrain.reloaded-builds";

/** The longest time a reload is delayed to send unsaved edits. */
const SAVE_WAIT_MS = 5_000;

/** The build this page runs. The name of its entry script changes with its code. */
function currentBuild(): string {
  return document.querySelector<HTMLScriptElement>('script[type="module"][src]')?.src ?? "";
}

/**
 * Records that the page is reloaded from this build. Returns false when it was
 * reloaded from this build before, or when nothing can be stored: in both cases
 * another reload could start a loop.
 */
function recordReload(): boolean {
  try {
    const builds = JSON.parse(sessionStorage.getItem(RELOADED_KEY) ?? "[]") as string[];
    if (builds.includes(currentBuild())) return false;
    sessionStorage.setItem(RELOADED_KEY, JSON.stringify([...builds, currentBuild()]));
    return true;
  } catch {
    return false;
  }
}

/** The fields a person has changed, including some that are no longer on the page. */
const changedFields = new Set<Element>();

/** Records which fields a person changes, until the returned function is called. */
export function watchInput(): () => void {
  const note = (event: Event) => {
    for (const field of changedFields) if (!field.isConnected) changedFields.delete(field);
    if (event.target instanceof Element) changedFields.add(event.target);
  };
  document.addEventListener("input", note, true);
  return () => {
    document.removeEventListener("input", note, true);
    changedFields.clear();
  };
}

/** Whether a field on the page holds something a person entered. */
function hasInput(): boolean {
  return [...changedFields].some(
    (field) =>
      field.isConnected && ("value" in field ? field.value !== "" : field.textContent !== ""),
  );
}

/** Sends the unsaved edits. Returns false when one of them was not saved. */
export async function sendEdits(): Promise<boolean> {
  return (await flushPendingSaves(SAVE_WAIT_MS)).ok;
}

/**
 * The result of an automatic reload: it has started; it is held, because input
 * would be lost or there is no network; or it is of no use, because the page was
 * reloaded from this build before.
 */
export type ReloadOutcome = "reloading" | "held" | "no-use";

/**
 * Reloads the page to get the current build: once for each build in a tab, so
 * never in a loop, and only while nothing a person entered would be lost.
 */
export async function reloadForCurrentBuild(): Promise<ReloadOutcome> {
  // A reload without a network replaces the app with the browser's error page.
  if (!navigator.onLine) return "held";
  if (!(await sendEdits()) || hasInput()) return "held";
  if (!recordReload()) return "no-use";
  window.location.reload();
  return "reloading";
}
